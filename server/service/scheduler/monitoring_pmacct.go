package scheduler

import (
	"context"
	"fmt"
	"time"

	"oneclickvirt/global"
	monitoringModel "oneclickvirt/model/monitoring"
	providerModel "oneclickvirt/model/provider"
	"oneclickvirt/service/system"

	"go.uber.org/zap"
)

// startPmacctCollection 启动pmacct流量数据收集任务
// 为每个启用流量控制的Provider独立管理采集周期
func (s *MonitoringSchedulerService) startPmacctCollection(ctx context.Context) {
	defer s.wg.Done()
	// 确保ticker在panic时也能停止，防止goroutine泄漏
	var checkTicker *time.Ticker
	var cleanupTicker *time.Ticker
	defer func() {
		if checkTicker != nil {
			checkTicker.Stop()
		}
		if cleanupTicker != nil {
			cleanupTicker.Stop()
		}
		if r := recover(); r != nil {
			global.APP_LOG.Error("pmacct流量收集主循环panic",
				zap.Any("panic", r),
				zap.Stack("stack"))
		}
		global.APP_LOG.Info("pmacct数据收集任务已停止")
	}()

	global.APP_LOG.Info("启动pmacct流量数据收集任务")

	// 等待数据库初始化
	for global.GetDB() == nil {
		timer := time.NewTimer(10 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-s.stopChan:
			timer.Stop()
			return
		case <-timer.C:
			timer.Stop()
			continue
		}
	}

	// 主循环：周期性检查哪些provider需要采集
	checkInterval := 30 * time.Second
	checkTicker = time.NewTicker(checkInterval)

	// 定期清理已删除provider的状态（3分钟）
	cleanupTicker = time.NewTicker(3 * time.Minute)

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stopChan:
			return

		case <-cleanupTicker.C:
			// 清理过期状态（15分钟未访问）
			s.providerStateManager.CleanupExpired(15 * time.Minute)

			// 重置长时间采集中的状态（防止死锁）
			s.providerStateManager.ResetIfCollectingTooLong(5 * time.Minute)

			// 从数据库查询有效的provider ID并清理已删除的
			var validProviderIDs []uint
			if err := global.GetDB().WithContext(ctx).Model(&providerModel.Provider{}).
				Pluck("id", &validProviderIDs).Error; err == nil {
				s.providerStateManager.CleanupDeleted(validProviderIDs)
			}

			// 清理已删除instance的pmacct重置时间记录
			s.cleanupDeletedInstanceResetTime()

		case <-checkTicker.C:
			// 获取所有启用流量控制且使用pmacct同步方式的Provider（只查询必要字段）
			var providers []struct {
				ID                      uint
				Name                    string
				TrafficCollectInterval  int
				TrafficCollectBatchSize int
			}

			err := global.GetDB().Model(&providerModel.Provider{}).
				Where("enable_traffic_control = ? AND (traffic_sync_method = ? OR traffic_sync_method = '' OR traffic_sync_method IS NULL)", true, "pmacct").
				Select("id, name, traffic_collect_interval, traffic_collect_batch_size").
				Find(&providers).Error

			if err != nil {
				global.APP_LOG.Error("查询启用流量控制的Provider失败", zap.Error(err))
				continue
			}

			if len(providers) == 0 {
				continue
			}

			now := time.Now()

			for _, p := range providers {
				state := s.providerStateManager.GetOrCreate(p.ID)

				// 检查是否正在采集中
				if state.IsCollecting() {
					global.APP_LOG.Debug("Provider正在采集中，跳过",
						zap.Uint("providerID", p.ID),
						zap.String("providerName", p.Name))
					continue
				}

				// 判断是否到达采集间隔
				collectInterval := time.Duration(p.TrafficCollectInterval) * time.Second
				if collectInterval < 60*time.Second {
					collectInterval = 60 * time.Second
				}

				batchSize := p.TrafficCollectBatchSize
				if batchSize <= 0 {
					batchSize = 10
				}

				lastCollect := state.GetLastCollect()
				if !lastCollect.IsZero() && now.Sub(lastCollect) < collectInterval {
					continue
				}

				// 尝试获取采集锁
				collectCtx, started := state.StartCollectingContext(ctx, 5*time.Minute)
				if !started {
					continue // 其他goroutine已经开始采集
				}

				// 更新状态并开始新轮次
				roundID := state.UpdateLastCollect()

				global.APP_LOG.Debug("开始新的流量采集轮次",
					zap.Uint("providerID", p.ID),
					zap.String("providerName", p.Name),
					zap.Int64("roundID", roundID),
					zap.Int("batchSize", batchSize))

				// 使用WaitGroup追踪异步采集goroutine
				s.wg.Add(1)
				go func(providerID uint, providerName string, roundID int64, batchSize int, state *ProviderState, collectCtx context.Context) {
					// 多层 defer 确保状态一定会被释放
					defer s.wg.Done()

					// 第一层：确保状态解锁（最外层，一定会执行）
					defer func() {
						state.FinishCollecting()
						global.APP_LOG.Debug("Provider采集完成，解锁状态",
							zap.Uint("providerID", providerID),
							zap.Int64("roundID", roundID))
					}()

					// 第二层：panic恢复
					defer func() {
						if r := recover(); r != nil {
							global.APP_LOG.Error("Provider流量采集goroutine panic",
								zap.Uint("providerID", providerID),
								zap.String("providerName", providerName),
								zap.Int64("roundID", roundID),
								zap.Any("panic", r),
								zap.Stack("stack"))
						}
					}()

					// 直接执行采集，不再嵌套goroutine
					err := s.collectProviderTrafficInBatches(collectCtx, providerID, batchSize, roundID)
					if err != nil {
						global.APP_LOG.Error("Provider流量批量采集失败",
							zap.Uint("providerID", providerID),
							zap.String("providerName", providerName),
							zap.Int64("roundID", roundID),
							zap.Error(err))
					} else {
						global.APP_LOG.Debug("Provider流量采集完成",
							zap.Uint("providerID", providerID),
							zap.String("providerName", providerName),
							zap.Int64("轮次ID", roundID))
					}
				}(p.ID, p.Name, roundID, batchSize, state, collectCtx)
			}
		}
	}
}

// startInstanceRepairTask 定期修复长时间停留在中间状态的实例。
func (s *MonitoringSchedulerService) startInstanceRepairTask(ctx context.Context) {
	defer s.wg.Done()
	// 确俟ticker在panic时也能停止，防止goroutine泄漏
	var ticker *time.Ticker
	defer func() {
		if ticker != nil {
			ticker.Stop()
		}
		if r := recover(); r != nil {
			global.APP_LOG.Error("实例状态修复任务panic",
				zap.Any("panic", r),
				zap.Stack("stack"))
		}
		global.APP_LOG.Info("实例状态修复任务已停止")
	}()

	global.APP_LOG.Info("启动实例状态修复任务")

	// 等待数据库初始化
	for global.GetDB() == nil {
		timer := time.NewTimer(10 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-s.stopChan:
			timer.Stop()
			return
		case <-timer.C:
			timer.Stop()
			continue
		}
	}

	// 每小时执行一次状态确认。原始 pmacct 累计采样不执行保留期清理。
	ticker = time.NewTicker(1 * time.Hour)

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stopChan:
			return
		case <-ticker.C:
			global.APP_LOG.Debug("开始确认卡住的实例状态")
			cleanupService := &system.InstanceCleanupService{}
			if err := cleanupService.RepairStuckInstances(); err != nil {
				global.APP_LOG.Error("确认卡住的实例状态失败", zap.Error(err))
			}
		}
	}
}

// startPmacctResetTask 启动pmacct守护进程重置任务
// 每天定期重置所有pmacct守护进程，清空SQLite数据库并重启
// 避免SQLite文件过大和数据累积问题
func (s *MonitoringSchedulerService) startPmacctResetTask(ctx context.Context) {
	defer s.wg.Done()
	// 确俟ticker在panic时也能停止，防止goroutine泄漏
	var ticker *time.Ticker
	defer func() {
		if ticker != nil {
			ticker.Stop()
		}
		if r := recover(); r != nil {
			global.APP_LOG.Error("pmacct守护进程重置任务panic",
				zap.Any("panic", r),
				zap.Stack("stack"))
		}
		global.APP_LOG.Info("pmacct守护进程重置任务已停止")
	}()

	global.APP_LOG.Info("启动pmacct守护进程重置任务")

	// 等待数据库初始化
	for global.GetDB() == nil {
		timer := time.NewTimer(10 * time.Second)
		select {
		case <-s.stopChan:
			timer.Stop()
			return
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			timer.Stop()
			continue
		}
	}

	// 每小时检查一次
	ticker = time.NewTicker(1 * time.Hour)

	for {
		select {
		case <-s.stopChan:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now()

			// 只在凌晨4点执行（与清理任务错开1小时）
			if now.Hour() != 4 {
				continue
			}

			global.APP_LOG.Debug("开始重置pmacct守护进程")

			// 获取所有启用流量控制的Provider（只查询需要的字段）
			var providers []struct {
				ID   uint
				Name string
			}

			if err := global.GetDB().Model(&providerModel.Provider{}).
				Where("enable_traffic_control = ?", true).
				Select("id, name").
				Find(&providers).Error; err != nil {
				global.APP_LOG.Error("查询启用流量控制的Provider失败", zap.Error(err))
				continue
			}

			// 清理已删除provider的重置记录
			validIDSet := make(map[uint]bool)
			for _, p := range providers {
				validIDSet[p.ID] = true
			}

			s.lastResetTime.Range(func(key, value interface{}) bool {
				providerID := key.(uint)
				if !validIDSet[providerID] {
					s.lastResetTime.Delete(providerID)
				}
				return true
			})

			for _, p := range providers {
				// 检查是否需要重置（每天重置一次）
				if value, ok := s.lastResetTime.Load(p.ID); ok {
					lastReset := value.(time.Time)
					if time.Since(lastReset) < 24*time.Hour {
						continue
					}
				}

				// 获取该Provider下所有启用监控的实例
				var monitors []monitoringModel.PmacctMonitor
				if err := global.GetDB().WithContext(ctx).Where("provider_id = ? AND is_enabled = ?", p.ID, true).
					Find(&monitors).Error; err != nil {
					global.APP_LOG.Error("查询Provider监控实例失败",
						zap.Uint("providerID", p.ID),
						zap.Error(err))
					continue
				}

				if len(monitors) == 0 {
					continue
				}

				global.APP_LOG.Debug("开始重置Provider的pmacct守护进程",
					zap.Uint("providerID", p.ID),
					zap.String("providerName", p.Name),
					zap.Int("instanceCount", len(monitors)))

				successCount := 0
				failCount := 0

				// 逐个重置实例的pmacct守护进程
				for _, monitor := range monitors {
					if err := s.resetPmacctDaemonWithTimeout(ctx, monitor.InstanceID, 2*time.Minute); err != nil {
						global.APP_LOG.Error("重置pmacct守护进程失败",
							zap.Uint("instanceID", monitor.InstanceID),
							zap.Error(err))
						failCount++
					} else {
						global.APP_LOG.Debug("重置pmacct守护进程成功",
							zap.Uint("instanceID", monitor.InstanceID))
						successCount++
					}

					// 每个实例之间间隔2秒，避免对provider造成压力
					select {
					case <-s.stopChan:
						return
					case <-ctx.Done():
						return
					case <-time.After(2 * time.Second):
					}
				}

				// 更新最后重置时间
				s.lastResetTime.Store(p.ID, now)

				global.APP_LOG.Debug("Provider的pmacct守护进程重置完成",
					zap.Uint("providerID", p.ID),
					zap.String("providerName", p.Name),
					zap.Int("success", successCount),
					zap.Int("failed", failCount))
			}

			global.APP_LOG.Debug("pmacct守护进程重置任务完成")
		}
	}
}

// cleanupDeletedInstanceResetTime 清理已删除instance的重置时间记录
// 改进：添加独立的时间过期机制，不依赖数据库查询
func (s *MonitoringSchedulerService) cleanupDeletedInstanceResetTime() {
	s.mu.Lock()
	now := time.Now()

	// 限制清理频率（最多每小时一次）
	if now.Sub(s.lastResetCleanup) < 1*time.Hour {
		s.mu.Unlock()
		return
	}
	s.lastResetCleanup = now
	s.mu.Unlock()

	maxAge := 7 * 24 * time.Hour // 7天未更新的记录视为过期
	cleaned := 0

	// 首先按时间过期清理
	s.lastResetTime.Range(func(key, value interface{}) bool {
		providerID := key.(uint)
		lastReset := value.(time.Time)

		// 超过7天的记录直接删除（防止无限增长）
		if now.Sub(lastReset) > maxAge {
			s.lastResetTime.Delete(providerID)
			cleaned++
			global.APP_LOG.Debug("清理过期的pmacct重置时间记录",
				zap.Uint("providerID", providerID),
				zap.Duration("age", now.Sub(lastReset)))
		}
		return true
	})

	if cleaned > 0 {
		global.APP_LOG.Debug("按时间清理pmacct重置时间记录",
			zap.Int("cleaned", cleaned))
	}

	// 然后尝试按数据库有效性清理（可选，允许失败）
	if global.GetDB() == nil {
		global.APP_LOG.Debug("数据库未初始化，跳过数据库验证清理")
		return
	}

	var validProviderIDs []uint
	if err := global.GetDB().Model(&providerModel.Provider{}).
		Pluck("id", &validProviderIDs).Error; err != nil {
		global.APP_LOG.Warn("查询有效Provider列表失败，跳过数据库验证清理", zap.Error(err))
		return
	}

	// 构建有效ID集合
	validSet := make(map[uint]bool, len(validProviderIDs))
	for _, id := range validProviderIDs {
		validSet[id] = true
	}

	// 清理不在有效列表中的记录
	cleanedDB := 0
	s.lastResetTime.Range(func(key, value interface{}) bool {
		providerID := key.(uint)
		if !validSet[providerID] {
			s.lastResetTime.Delete(providerID)
			cleanedDB++
		}
		return true
	})

	if cleanedDB > 0 {
		global.APP_LOG.Debug("按数据库清理已删除Provider的pmacct重置时间记录",
			zap.Int("cleaned", cleanedDB))
	}
}

func (s *MonitoringSchedulerService) resetPmacctDaemonWithTimeout(parent context.Context, instanceID uint, timeout time.Duration) error {
	if parent == nil {
		parent = context.Background()
	}
	resetCtx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	if cancellable, ok := s.pmacctService.(PmacctServiceContextInterface); ok {
		return cancellable.ResetPmacctDaemonWithContext(resetCtx, instanceID)
	}

	// Keep compatibility with legacy implementations. Their operation is
	// bounded by the provider's own timeouts, but cannot be force-cancelled by
	// this scheduler; the buffered result prevents a blocked worker here.
	done := make(chan error, 1)
	go func() {
		done <- s.pmacctService.ResetPmacctDaemon(instanceID)
	}()
	select {
	case err := <-done:
		return err
	case <-resetCtx.Done():
		if resetCtx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("reset pmacct daemon timeout after %s for instance %d", timeout, instanceID)
		}
		return resetCtx.Err()
	}
}

// collectProviderTrafficInBatches 分批采集Provider的流量数据，确保一轮内不重复采集
func (s *MonitoringSchedulerService) collectProviderTrafficInBatches(ctx context.Context, providerID uint, batchSize int, roundID int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if batchSize <= 0 {
		batchSize = 10
	}
	db := global.GetDB().WithContext(ctx)
	// 获取该Provider下所有启用的监控实例（只查询需要的字段，避免加载所有数据）
	var boundary struct {
		Total int64
		MaxID uint
	}
	err := db.Model(&monitoringModel.PmacctMonitor{}).
		Where("provider_id = ? AND is_enabled = ?", providerID, true).
		Select("COUNT(*) AS total, COALESCE(MAX(id), 0) AS max_id").Scan(&boundary).Error
	if err != nil {
		return fmt.Errorf("统计Provider监控数量失败: %w", err)
	}

	totalCount := boundary.Total
	if totalCount == 0 {
		global.APP_LOG.Debug("Provider无活跃监控", zap.Uint("providerID", providerID))
		return nil
	}
	if s.pmacctService == nil {
		return fmt.Errorf("pmacct service is unavailable")
	}
	collect := s.pmacctService.CollectTrafficFromSQLite
	if factory, ok := s.pmacctService.(PmacctCollectionFactory); ok {
		collect, err = factory.NewProviderCollector(ctx, providerID)
		if err != nil {
			return err
		}
	}

	global.APP_LOG.Debug("开始分批采集pmacct数据",
		zap.Uint("providerID", providerID),
		zap.Int64("roundID", roundID),
		zap.Int64("totalMonitors", totalCount),
		zap.Int("batchSize", batchSize))

	// 分批查询和处理，避免一次性加载所有数据导致内存暴增
	processedCount := 0
	var cursor uint
	batchIndex := 0
	for cursor < boundary.MaxID {
		if err := ctx.Err(); err != nil {
			return err
		}
		// 批量查询monitors
		var monitors []monitoringModel.PmacctMonitor
		if err := db.Where("provider_id = ? AND is_enabled = ? AND id > ? AND id <= ?", providerID, true, cursor, boundary.MaxID).
			Order("id ASC").
			Limit(batchSize).
			Find(&monitors).Error; err != nil {
			return fmt.Errorf("查询监控实例失败: %w", err)
		}

		if len(monitors) == 0 {
			break
		}
		cursor = monitors[len(monitors)-1].ID
		batchIndex++

		// 批量预加载instances
		instanceIDs := make([]uint, len(monitors))
		for i, m := range monitors {
			instanceIDs[i] = m.InstanceID
		}

		var instances []providerModel.Instance
		if err := db.Where("id IN ? AND provider_id = ?", instanceIDs, providerID).Find(&instances).Error; err != nil {
			return fmt.Errorf("预加载实例数据失败: %w", err)
		}

		// 构建instance映射
		instanceMap := make(map[uint]*providerModel.Instance)
		for i := range instances {
			instanceMap[instances[i].ID] = &instances[i]
		}

		// 为本批次的每个监控实例采集数据（从SQLite同步到MySQL）
		for _, monitor := range monitors {
			if err := ctx.Err(); err != nil {
				return err
			}
			instance := instanceMap[monitor.InstanceID]
			if instance == nil {
				global.APP_LOG.Warn("实例不存在",
					zap.Uint("instanceID", monitor.InstanceID))
				continue
			}

			// 使用 CollectTrafficFromSQLite 从 Provider 的 SQLite 数据库采集数据
			// 传入预加载的数据，避免函数内部重复查询
			if err := collect(instance, &monitor); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				global.APP_LOG.Error("从SQLite采集流量数据失败",
					zap.Uint("monitorID", monitor.ID),
					zap.Uint("instanceID", monitor.InstanceID),
					zap.Error(err))
				// 继续处理其他监控，不中断
			} else {
				global.APP_LOG.Debug("SQLite流量数据采集成功",
					zap.Uint("instanceID", monitor.InstanceID))
			}
			processedCount++
		}

		global.APP_LOG.Debug("完成批次采集",
			zap.Uint("providerID", providerID),
			zap.Int64("roundID", roundID),
			zap.Int("batchIndex", batchIndex),
			zap.Int("batchSize", len(monitors)),
			zap.Int("processedTotal", processedCount),
			zap.Int64("total", totalCount))

		// 批次间短暂延迟，避免过载
		if cursor < boundary.MaxID {
			timer := time.NewTimer(2 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}

	// 从TrafficRecord同步Provider流量统计
	year, month, _ := time.Now().Date()
	var totalUsedFloat float64
	err = db.Model(&monitoringModel.PmacctTrafficRecord{}).
		Where("provider_id = ? AND year = ? AND month = ?", providerID, year, int(month)).
		Select("COALESCE(SUM(total_bytes)/1048576, 0)").
		Scan(&totalUsedFloat).Error

	if err != nil {
		return fmt.Errorf("统计Provider流量失败: %w", err)
	}
	totalUsed := int64(totalUsedFloat)

	// 不再更新Provider.used_traffic字段（已删除）
	// 流量数据统一从pmacct_traffic_records实时聚合查询

	global.APP_LOG.Debug("流量采集轮次完成",
		zap.Uint("providerID", providerID),
		zap.Int64("roundID", roundID),
		zap.Int("processedCount", processedCount),
		zap.Int64("totalCount", totalCount),
		zap.Int64("totalTrafficMB", totalUsed))

	return nil
}

// startAgentCollection starts agent-based traffic collection for providers using agent mode.
