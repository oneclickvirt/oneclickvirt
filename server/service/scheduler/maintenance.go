package scheduler

import (
	"context"
	"time"

	"oneclickvirt/global"
	adminModel "oneclickvirt/model/admin"
	"oneclickvirt/model/provider"
	"oneclickvirt/service/system"
	"oneclickvirt/utils"

	"go.uber.org/zap"
)

const (
	taskCleanupBatchSize  = 500
	taskCleanupMaxBatches = 10
)

func boundedSchedulerContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(parent, timeout)
}

// cleanupTimeoutTasks 清理超时任务
func (s *SchedulerService) cleanupTimeoutTasks() {
	timeoutThreshold := time.Now().Add(-30 * time.Minute)

	// 使用TaskService的新方法清理超时任务并释放锁
	count1, count2 := s.taskService.CleanupTimeoutTasksWithLockRelease(timeoutThreshold)

	if count1 > 0 {
		global.APP_LOG.Info("Cleaned up timeout running tasks",
			zap.Int64("count", count1))
	}

	if count2 > 0 {
		global.APP_LOG.Info("Cleaned up timeout cancelling tasks",
			zap.Int64("count", count2))
	}
}

// performMaintenance 执行系统维护任务
func (s *SchedulerService) performMaintenance() {
	// 清理过期的Provider配置
	s.cleanupExpiredProviders()

	// 清理过期实例
	s.cleanupExpiredInstances()

	// 清理过期或已撤销的临时实例分享授权
	s.cleanupExpiredInstanceShareLinks()

	// 确认用户配额（定期运行，确认因重置、删除等操作导致的配额不准确）
	s.repairUserQuotas()

	// 清理旧的任务记录（可选）
	s.cleanupOldTasks()
}

// cleanupExpiredInstances 清理过期实例
func (s *SchedulerService) cleanupExpiredInstances() {
	cleanupService := system.GetInstanceCleanupService()
	if err := cleanupService.CleanupExpiredInstances(); err != nil {
		global.APP_LOG.Warn("清理过期实例时发生错误", zap.Error(err))
	}
}

func (s *SchedulerService) cleanupExpiredInstanceShareLinks() {
	cleanupService := system.GetInstanceCleanupService()
	if err := cleanupService.CleanupExpiredInstanceShareLinks(); err != nil {
		global.APP_LOG.Warn("清理过期实例分享链接时发生错误", zap.Error(err))
	}
}

// repairUserQuotas 确认用户配额
func (s *SchedulerService) repairUserQuotas() {
	cleanupService := system.GetInstanceCleanupService()
	if err := cleanupService.RepairUserQuotas(); err != nil {
		global.APP_LOG.Warn("确认用户配额时发生错误", zap.Error(err))
	}
}

// cleanupExpiredProviders 清理过期的Provider配置
func (s *SchedulerService) cleanupExpiredProviders() {
	// 检查数据库是否已初始化
	if global.GetDB() == nil {
		global.APP_LOG.Debug("数据库未初始化，跳过Provider清理")
		return
	}

	// 从配置读取不活动阈值，默认72小时（3天）
	inactiveHours := global.GetAppConfig().System.ProviderInactiveHours
	if inactiveHours <= 0 {
		inactiveHours = 72 // 默认72小时
	}

	// 标记长时间未活动的Provider为不可用
	inactiveThreshold := time.Now().Add(-time.Duration(inactiveHours) * time.Hour)

	// 使用带重试的批量更新操作，避免长时间锁表
	ctx, cancel := boundedSchedulerContext(s.ctx, 30*time.Second)
	defer cancel()
	err := utils.RetryableDBOperation(ctx, func() error {
		// 分批处理，每次最多处理100条记录
		var providers []provider.Provider

		// 首先查找需要更新的Provider（使用较短的锁超时）
		if err := global.GetDB().WithContext(ctx).
			Where("allow_claim = ? AND updated_at < ?", true, inactiveThreshold).
			Order("updated_at ASC, id ASC").
			Limit(100).
			Find(&providers).Error; err != nil {
			return err
		}

		if len(providers) == 0 {
			return nil
		}

		// 收集需要更新的ID
		var providerIDs []uint
		for _, p := range providers {
			providerIDs = append(providerIDs, p.ID)
		}

		// 批量更新，使用IN查询减少锁定时间
		result := global.GetDB().WithContext(ctx).
			Model(&provider.Provider{}).
			Where("id IN ? AND allow_claim = ? AND updated_at < ?", providerIDs, true, inactiveThreshold).
			Update("allow_claim", false)

		if result.Error != nil {
			return result.Error
		}

		if result.RowsAffected > 0 {
			global.APP_LOG.Info("禁用不活动的Provider",
				zap.Int64("count", result.RowsAffected),
				zap.Int("inactive_hours", inactiveHours))
		}

		return nil
	}, 3)

	if err != nil {
		global.APP_LOG.Warn("Failed to cleanup inactive provider", zap.Error(err))
	}
}

// cleanupOldTasks 清理旧的任务记录
func (s *SchedulerService) cleanupOldTasks() {
	// 检查数据库是否已初始化
	if global.GetDB() == nil {
		global.APP_LOG.Debug("数据库未初始化，跳过旧任务清理")
		return
	}

	// 清理30天前的已完成任务（使用Unscoped进行硬删除，避免表无限增长）
	oldThreshold := time.Now().Add(-30 * 24 * time.Hour)

	ctx, cancel := boundedSchedulerContext(s.ctx, 30*time.Second)
	defer cancel()
	terminalStatuses := []string{"completed", "failed", "cancelled", "timeout"}
	var deleted int64
	for batch := 0; batch < taskCleanupMaxBatches; batch++ {
		var ids []uint
		if err := global.GetDB().WithContext(ctx).Unscoped().Model(&adminModel.Task{}).
			Where("status IN ? AND updated_at < ?", terminalStatuses, oldThreshold).
			Order("updated_at ASC, id ASC").
			Limit(taskCleanupBatchSize).
			Pluck("id", &ids).Error; err != nil {
			global.APP_LOG.Warn("Failed to select old task cleanup batch", zap.Error(err))
			return
		}
		if len(ids) == 0 {
			break
		}
		result := global.GetDB().WithContext(ctx).Unscoped().
			Where("id IN ? AND status IN ? AND updated_at < ?", ids, terminalStatuses, oldThreshold).
			Delete(&adminModel.Task{})
		if result.Error != nil {
			global.APP_LOG.Warn("Failed to cleanup old task batch", zap.Error(result.Error))
			return
		}
		deleted += result.RowsAffected
		if err := ctx.Err(); err != nil {
			global.APP_LOG.Warn("Old task cleanup reached its deadline", zap.Error(err))
			break
		}
	}

	if deleted > 0 {
		global.APP_LOG.Info("Cleaned up old tasks",
			zap.Int64("count", deleted))
	}
}
