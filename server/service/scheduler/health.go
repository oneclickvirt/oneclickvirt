package scheduler

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"oneclickvirt/global"
	providerModel "oneclickvirt/model/provider"
	adminProviderService "oneclickvirt/service/admin/provider"
	providerRuntimeService "oneclickvirt/service/provider"

	"go.uber.org/zap"
)

// autoFreezeThreshold 连续失败多少次后自动冻结Provider（3分钟/次 × 20 = 60分钟）
const autoFreezeThreshold = 20

// ProviderHealthSchedulerService Provider健康检查调度服务
type ProviderHealthSchedulerService struct {
	providerService     *adminProviderService.Service
	stopChan            chan struct{}
	runCancel           context.CancelFunc
	mu                  sync.RWMutex
	isRunning           bool
	stopping            bool
	wg                  sync.WaitGroup
	doneChan            chan struct{}
	maxConcurrency      int // 最大并发数
	consecutiveFailures map[uint]int
	failureMu           sync.Mutex
}

// NewProviderHealthSchedulerService 创建Provider健康检查调度服务
func NewProviderHealthSchedulerService() *ProviderHealthSchedulerService {
	maxConcurrency := 3 // 最多同时检查3个provider
	return &ProviderHealthSchedulerService{
		providerService:     adminProviderService.NewService(),
		stopChan:            make(chan struct{}),
		isRunning:           false,
		maxConcurrency:      maxConcurrency,
		consecutiveFailures: make(map[uint]int),
	}
}

// Start 启动健康检查调度器
func (s *ProviderHealthSchedulerService) Start(ctx context.Context) {
	s.mu.Lock()
	if s.isRunning || s.stopping {
		s.mu.Unlock()
		global.APP_LOG.Warn("Provider健康检查调度器已在运行中")
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.stopChan = make(chan struct{}) // 每次启动时重建，防止复用已关闭的channel
	stopChan := s.stopChan
	s.runCancel = cancel
	s.doneChan = make(chan struct{})
	s.isRunning = true
	s.wg.Add(1)
	s.mu.Unlock()

	global.APP_LOG.Info("启动Provider健康检查调度器")

	// 启动定期健康检查任务
	go s.startHealthCheckTask(runCtx, stopChan)
}

// Stop 停止健康检查调度器
func (s *ProviderHealthSchedulerService) Stop() {
	s.mu.Lock()
	if !s.isRunning {
		done := s.doneChan
		s.mu.Unlock()
		if done != nil {
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				global.APP_LOG.Warn("Provider健康检查后台任务仍未结束")
			}
		}
		return
	}
	s.isRunning = false
	s.stopping = true
	stopChan := s.stopChan
	cancel := s.runCancel
	done := s.doneChan
	close(stopChan)
	if cancel != nil {
		cancel()
	}
	s.mu.Unlock()

	global.APP_LOG.Info("停止Provider健康检查调度器")
	waitDone := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
		if done != nil {
			<-done
		}
		s.finishStop(stopChan)
	case <-time.After(30 * time.Second):
		global.APP_LOG.Warn("Provider健康检查调度器关闭超时，等待后台检查结束后再允许重启")
		go func() {
			<-waitDone
			if done != nil {
				<-done
			}
			s.finishStop(stopChan)
		}()
	}
}

func (s *ProviderHealthSchedulerService) finishStop(stopChan chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopChan == stopChan {
		s.stopping = false
		s.runCancel = nil
		s.doneChan = nil
	}
}

// IsRunning 检查调度器是否正在运行
func (s *ProviderHealthSchedulerService) IsRunning() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.isRunning
}

// startHealthCheckTask 启动自适应健康检查任务
func (s *ProviderHealthSchedulerService) startHealthCheckTask(ctx context.Context, stopChan <-chan struct{}) {
	// defer recover 必须在函数最开始注册，才能保护首次执行（含首次调用checkAllProvidersHealth）
	defer func() {
		if r := recover(); r != nil {
			global.APP_LOG.Error("Provider健康检查goroutine panic",
				zap.Any("panic", r),
				zap.Stack("stack"))
		}
		s.mu.Lock()
		externalExit := false
		var done chan struct{}
		if s.stopChan == stopChan {
			s.isRunning = false
			if !s.stopping {
				s.stopping = true
				externalExit = true
			}
			done = s.doneChan
		}
		s.mu.Unlock()
		global.APP_LOG.Info("Provider健康检查任务已停止")
		if done != nil {
			close(done)
		}
		s.wg.Done()
		if externalExit {
			s.mu.Lock()
			if s.stopChan == stopChan {
				s.stopping = false
				s.runCancel = nil
				s.doneChan = nil
			}
			s.mu.Unlock()
		}
	}()

	// 启动后先等待短暂缓冲，给 Agent 反向连接重建窗口，避免主控重启后瞬时全掉线。
	startupGrace := 45 * time.Second
	select {
	case <-ctx.Done():
		return
	case <-stopChan:
		return
	case <-time.After(startupGrace):
	}

	// 缓冲后执行首次检查
	s.checkAllProvidersHealth(ctx)

	// 确保ticker在panic时也能停止，防止goroutine泄漏
	ticker := time.NewTicker(3 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-stopChan:
			return
		case <-ticker.C:
			// 动态调整检查间隔
			if global.GetDB() == nil {
				continue
			}

			var providerCount int64
			global.GetDB().WithContext(ctx).Model(&providerModel.Provider{}).
				Where("is_frozen = ? AND (expires_at IS NULL OR expires_at > ?)", false, time.Now()).
				Count(&providerCount)

			// 有Provider时3分钟检查，无Provider时10分钟检查（节省资源）
			newInterval := 10 * time.Minute
			if providerCount > 0 {
				newInterval = 3 * time.Minute
			}
			ticker.Reset(newInterval)

			s.checkAllProvidersHealth(ctx)
		}
	}
}

// checkAllProvidersHealth 检查所有Provider的健康状态
func (s *ProviderHealthSchedulerService) checkAllProvidersHealth(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return
	}
	// 获取所有需要检查的Provider（非冻结、未过期）
	var providers []providerModel.Provider
	now := time.Now()
	err := global.GetDB().WithContext(ctx).Where("is_frozen = ? AND (expires_at IS NULL OR expires_at > ?)", false, now).
		Where("recovery_lease_expires_at IS NULL OR recovery_lease_expires_at <= ?", now).
		Find(&providers).Error

	if err != nil {
		global.APP_LOG.Error("获取Provider列表失败", zap.Error(err))
		return
	}

	if len(providers) == 0 {
		global.APP_LOG.Debug("没有需要检查的Provider")
		return
	}

	global.APP_LOG.Debug("开始检查Provider健康状态", zap.Int("count", len(providers)))

	// 使用worker池模式避免创建过多goroutine
	// 对于provider数量较少的情况，直接并发处理
	// 对于provider数量较多的情况，分批处理
	providerChan := make(chan providerModel.Provider, len(providers))
	for _, provider := range providers {
		providerChan <- provider
	}
	close(providerChan)

	// 启动固定数量的worker
	var wg sync.WaitGroup
	for i := 0; i < s.maxConcurrency; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case provider, ok := <-providerChan:
					if !ok {
						return
					}
					s.checkSingleProviderHealth(ctx, provider)
				}
			}
		}(i)
	}

	// 等待所有检查完成
	wg.Wait()
	global.APP_LOG.Debug("所有Provider健康检查完成")

	// 清理 consecutiveFailures 中已不在活跃集的 Provider 条目，
	// 防止 Provider 被删除后其 ID 被新 Provider 复用时继承旧的失败计数。
	activeSet := make(map[uint]struct{}, len(providers))
	for _, p := range providers {
		activeSet[p.ID] = struct{}{}
	}
	s.failureMu.Lock()
	for id := range s.consecutiveFailures {
		if _, active := activeSet[id]; !active {
			delete(s.consecutiveFailures, id)
		}
	}
	s.failureMu.Unlock()
}

// checkSingleProviderHealth 检查单个Provider的健康状态
func (s *ProviderHealthSchedulerService) checkSingleProviderHealth(parentCtx context.Context, provider providerModel.Provider) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if err := parentCtx.Err(); err != nil {
		return
	}
	// 复制副本避免共享状态，立即创建所有参数的本地副本
	// 这些变量在整个函数执行期间保持不变
	providerID := provider.ID
	providerName := provider.Name
	providerType := provider.Type
	providerEndpoint := provider.Endpoint
	oldSSHStatus := provider.SSHStatus
	oldAPIStatus := provider.APIStatus
	oldStatus := provider.Status

	global.APP_LOG.Debug("开始单个Provider健康检查",
		zap.Uint("providerId", providerID),
		zap.String("providerName", providerName),
		zap.String("providerType", providerType),
		zap.String("endpoint", providerEndpoint))

	// 添加整体超时控制（2分钟）
	ctx, cancel := context.WithTimeout(parentCtx, 2*time.Minute)
	defer cancel()

	// Keep the remote operation on this context.  Do not leave an untracked
	// SSH/API probe running after the scheduler has timed it out or shut down.
	err := s.providerService.CheckProviderHealthWithOptionsContext(ctx, providerID, false)
	if err != nil {
		global.APP_LOG.Warn("Provider健康检查执行出错（可能是超时或网络问题）",
			zap.Uint("provider_id", providerID),
			zap.String("provider_name", providerName),
			zap.Error(err))
	} else {
		global.APP_LOG.Debug("Provider健康检查执行完成",
			zap.Uint("provider_id", providerID),
			zap.String("provider_name", providerName))
	}
	if ctx.Err() != nil {
		return
	}

	// 重新获取Provider以获得最新状态
	var updatedProvider providerModel.Provider
	if err := global.GetDB().WithContext(ctx).First(&updatedProvider, providerID).Error; err != nil {
		global.APP_LOG.Error("获取更新后的Provider失败", zap.Uint("provider_id", providerID), zap.Error(err))
		return
	}

	// Persist the beginning of a real provider outage once.  This makes the
	// recovery decision survive a controller restart and avoids guessing from a
	// stale instance status later.  The helper only performs a write at the
	// inactive/online edge, never on every health probe.
	s.trackProviderRecoveryWindow(updatedProvider)

	// 检测同类型Provider的hostname冲突（仅记录警告，不做任何处理）
	if updatedProvider.HostName != "" {
		s.detectHostnameConflicts(providerID, providerName, providerType, updatedProvider.HostName, updatedProvider.Endpoint)
	}

	// 连续失败计数：inactive 递增，非 inactive 归零
	s.failureMu.Lock()
	if updatedProvider.Status == "inactive" {
		s.consecutiveFailures[providerID]++
	} else {
		delete(s.consecutiveFailures, providerID)
	}
	currentFailures := s.consecutiveFailures[providerID]
	s.failureMu.Unlock()

	// 连续失败超过阈值时自动冻结，停止重复的健康检查噪音
	if currentFailures >= autoFreezeThreshold && !updatedProvider.IsFrozen {
		now := time.Now()
		// 区分 Agent 模式和 SSH 模式的冻结原因，便于排查和自动恢复逻辑识别
		var reason string
		if updatedProvider.IsReverseAgent() {
			reason = fmt.Sprintf("Agent 反向连接连续断开 %d 次（约 %d 分钟），健康检查连续失败，自动冻结", currentFailures, currentFailures*3)
		} else {
			reason = fmt.Sprintf("健康检查连续失败 %d 次（约 %d 分钟），自动冻结", currentFailures, currentFailures*3)
		}
		if dbErr := global.GetDB().WithContext(ctx).Model(&providerModel.Provider{}).
			Where("id = ?", providerID).
			Updates(map[string]interface{}{
				"is_frozen":     true,
				"frozen_reason": reason,
				"frozen_at":     &now,
				"allow_claim":   false,
			}).Error; dbErr != nil {
			global.APP_LOG.Error("自动冻结Provider失败",
				zap.Uint("provider_id", providerID),
				zap.Error(dbErr))
		} else {
			global.APP_LOG.Warn("Provider连续健康检查失败已自动冻结，请检查Provider网络可达性",
				zap.Uint("provider_id", providerID),
				zap.String("provider_name", providerName),
				zap.Int("consecutive_failures", currentFailures),
				zap.String("reason", reason))
			s.failureMu.Lock()
			delete(s.consecutiveFailures, providerID)
			s.failureMu.Unlock()
		}
		return
	}

	// 检查Provider状态是否发生变化
	statusChanged := oldSSHStatus != updatedProvider.SSHStatus ||
		oldAPIStatus != updatedProvider.APIStatus ||
		oldStatus != updatedProvider.Status

	if statusChanged {
		global.APP_LOG.Info("Provider状态发生变化",
			zap.Uint("provider_id", providerID),
			zap.String("provider_name", providerName),
			zap.String("old_status", oldStatus),
			zap.String("new_status", updatedProvider.Status),
			zap.String("old_ssh", oldSSHStatus),
			zap.String("new_ssh", updatedProvider.SSHStatus),
			zap.String("old_api", oldAPIStatus),
			zap.String("new_api", updatedProvider.APIStatus))

		// 根据Provider健康状态更新allow_claim字段，控制是否允许申领新实例
		// 重要原则：
		// 1. 健康检查仅影响新实例的申领（allow_claim字段）
		// 2. 不影响已在进行中的任务和已创建的实例
		// 3. 只有完全offline (inactive)时才禁止申领，partial状态仍允许申领
		// 4. 健康检查超时或网络问题不应该直接禁止申领
		if updatedProvider.Status == "inactive" && oldStatus != "inactive" {
			// Provider变为完全离线，禁止申领新实例
			// 但不取消已在进行中的任务
			s.updateProviderAllowClaim(providerID, false)
			global.APP_LOG.Warn("Provider完全离线，禁止申领新实例（不影响进行中的任务）",
				zap.Uint("provider_id", providerID),
				zap.String("provider_name", providerName),
				zap.String("ssh_status", updatedProvider.SSHStatus),
				zap.String("api_status", updatedProvider.APIStatus))
		} else if updatedProvider.Status == "active" && oldStatus != "active" {
			// Provider恢复在线，允许申领新实例
			s.updateProviderAllowClaim(providerID, true)
			global.APP_LOG.Info("Provider恢复在线，允许申领新实例",
				zap.Uint("provider_id", providerID),
				zap.String("provider_name", providerName))
		} else if updatedProvider.Status == "partial" && oldStatus == "inactive" {
			// Provider从完全离线恢复到部分在线，也应该允许申领
			s.updateProviderAllowClaim(providerID, true)
			global.APP_LOG.Info("Provider部分恢复在线，允许申领新实例",
				zap.Uint("provider_id", providerID),
				zap.String("provider_name", providerName),
				zap.String("ssh_status", updatedProvider.SSHStatus),
				zap.String("api_status", updatedProvider.APIStatus))
		}
	}
}

// trackProviderRecoveryWindow records the first confirmed inactive state and
// clears only short outages.  Long outages intentionally retain their marker
// after the provider becomes reachable so InstanceRecoveryScheduler can do one
// authoritative remote discovery before deciding whether anything should be
// started.
func (s *ProviderHealthSchedulerService) trackProviderRecoveryWindow(provider providerModel.Provider) {
	if provider.ID == 0 {
		return
	}
	now := time.Now()
	if provider.IsReverseAgent() {
		// Agent disconnect/reconnect edges persist this window immediately. While
		// the Agent is still offline, a transitional health status such as partial
		// must not erase that edge before the normal inactive state converges.
		// The Agent-specific helpers also make this stale-snapshot safe if an
		// administrator changes the Provider to SSH/API while this health check is
		// still completing.
		if strings.EqualFold(strings.TrimSpace(provider.AgentStatus), "online") {
			providerRuntimeService.ClearShortAgentProviderRecoveryWindow(provider.ID, now)
		} else if provider.Status == "inactive" {
			providerRuntimeService.RecordAgentProviderRecoveryOffline(provider.ID, now)
		}
		return
	}
	if provider.Status == "inactive" {
		providerRuntimeService.RecordProviderRecoveryOffline(provider.ID, now)
		return
	}
	providerRuntimeService.ClearShortProviderRecoveryWindow(provider.ID, now)
}

// updateProviderAllowClaim 更新Provider的allow_claim字段
// 此方法仅控制是否允许在该Provider上申领新实例
// 不影响现有实例的状态，保持实例的实际运行状态和用户操作意图
func (s *ProviderHealthSchedulerService) updateProviderAllowClaim(providerID uint, allowClaim bool) {
	err := global.GetDB().Model(&providerModel.Provider{}).
		Where("id = ?", providerID).
		Update("allow_claim", allowClaim).Error

	if err != nil {
		global.APP_LOG.Error("更新Provider的allow_claim状态失败",
			zap.Uint("provider_id", providerID),
			zap.Bool("allow_claim", allowClaim),
			zap.Error(err))
		return
	}

	statusMsg := "禁止申领新实例"
	if allowClaim {
		statusMsg = "允许申领新实例"
	}
	global.APP_LOG.Info("Provider申领状态已更新",
		zap.Uint("provider_id", providerID),
		zap.Bool("allow_claim", allowClaim),
		zap.String("message", statusMsg))
}

// detectHostnameConflicts 检测同类型Provider的hostname冲突
// 仅记录警告日志，不做任何实际处理，由管理员决定是否需要调整配置
func (s *ProviderHealthSchedulerService) detectHostnameConflicts(currentProviderID uint, currentProviderName, currentProviderType, currentHostName, currentEndpoint string) {
	// 查询同类型且hostname相同的其他Provider
	var conflictingProviders []providerModel.Provider
	err := global.GetDB().Where("type = ? AND host_name = ? AND id != ? AND host_name != ''",
		currentProviderType, currentHostName, currentProviderID).
		Find(&conflictingProviders).Error

	if err != nil {
		global.APP_LOG.Error("检测hostname冲突时查询失败",
			zap.Uint("provider_id", currentProviderID),
			zap.String("provider_name", currentProviderName),
			zap.String("hostname", currentHostName),
			zap.Error(err))
		return
	}

	// 如果发现冲突，记录警告
	if len(conflictingProviders) > 0 {
		conflictNames := make([]string, 0, len(conflictingProviders))
		conflictIDs := make([]uint, 0, len(conflictingProviders))
		conflictEndpoints := make([]string, 0, len(conflictingProviders))

		for _, cp := range conflictingProviders {
			conflictNames = append(conflictNames, cp.Name)
			conflictIDs = append(conflictIDs, cp.ID)
			conflictEndpoints = append(conflictEndpoints, cp.Endpoint)
		}

		global.APP_LOG.Warn("检测到同类型Provider的hostname冲突",
			zap.Uint("current_provider_id", currentProviderID),
			zap.String("current_provider_name", currentProviderName),
			zap.String("current_provider_type", currentProviderType),
			zap.String("current_endpoint", currentEndpoint),
			zap.String("conflicting_hostname", currentHostName),
			zap.Int("conflict_count", len(conflictingProviders)),
			zap.Uints("conflicting_provider_ids", conflictIDs),
			zap.Strings("conflicting_provider_names", conflictNames),
			zap.Strings("conflicting_endpoints", conflictEndpoints),
			zap.String("suggestion", "请检查这些Provider是否指向同一物理节点，或考虑为节点配置不同的hostname以避免混淆"))
	}
}
