package scheduler

import (
	"errors"
	"time"

	"oneclickvirt/global"
	"oneclickvirt/model/provider"
	"oneclickvirt/model/user"
	"oneclickvirt/service/cache"
	"oneclickvirt/service/system"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ExpiryFreezeService 过期冻结服务
type ExpiryFreezeService struct{}

// CheckAndFreezeExpiredProviders 检查并冻结过期的Provider节点
// 节点过期后自动冻结节点和对应的所有实例（未手动设置过期时间的实例）
// 使用游标分页避免一次性加载所有Provider导致内存溢出
func (s *ExpiryFreezeService) CheckAndFreezeExpiredProviders() error {
	const batchSize = 100
	var lastID uint = 0
	totalFrozen := 0
	now := time.Now()

	for {
		var providers []provider.Provider
		err := global.GetDB().
			Where("id > ? AND expires_at IS NOT NULL AND expires_at <= ? AND is_frozen = ?", lastID, now, false).
			Order("id ASC").
			Limit(batchSize).
			Find(&providers).Error
		if err != nil {
			global.APP_LOG.Error("查询过期Provider失败", zap.Error(err))
			return err
		}
		if len(providers) == 0 {
			break
		}

		// 批量处理过期的Provider
		for _, p := range providers {
			if err := s.freezeProvider(&p); err != nil {
				global.APP_LOG.Warn("冻结Provider失败",
					zap.Uint("provider_id", p.ID),
					zap.String("provider_name", p.Name),
					zap.Error(err))
			} else {
				totalFrozen++
			}
			lastID = p.ID
		}

		if len(providers) < batchSize {
			break
		}
	}

	if totalFrozen > 0 {
		global.APP_LOG.Info("已冻结过期Provider", zap.Int("count", totalFrozen))
	}
	return nil
}

// freezeProvider 冻结Provider及其非手动设置过期时间的实例
func (s *ExpiryFreezeService) freezeProvider(p *provider.Provider) error {
	if p == nil {
		return nil
	}
	return global.GetDB().Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		var current provider.Provider
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND expires_at IS NOT NULL AND expires_at <= ? AND is_frozen = ?", p.ID, now, false).
			First(&current).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}

		if err := tx.Model(&current).Updates(map[string]interface{}{
			"is_frozen":     true,
			"frozen_at":     now,
			"frozen_reason": "expired",
		}).Error; err != nil {
			return err
		}
		return tx.Model(&provider.Instance{}).
			Where("provider_id = ? AND is_manual_expiry = ? AND is_frozen = ?", current.ID, false, false).
			Updates(map[string]interface{}{
				"is_frozen":     true,
				"frozen_at":     now,
				"frozen_reason": "node_frozen",
			}).Error
	})
}

// CheckAndFreezeExpiredInstances 检查并冻结过期的实例
// 复用分批清理服务与事务内状态检查。
func (s *ExpiryFreezeService) CheckAndFreezeExpiredInstances() error {
	return system.GetInstanceCleanupService().CleanupExpiredInstances()
}

// CheckAndFreezeExpiredUsers 检查并冻结过期的用户
// 用户过期后自动冻结禁用，不支持登录操作
// 使用游标分页避免一次性加载所有用户导致内存溢出
func (s *ExpiryFreezeService) CheckAndFreezeExpiredUsers() error {
	const batchSize = 200
	var lastID uint = 0
	totalDisabled := 0
	now := time.Now()

	for {
		// 仅加载 ID 用于批量更新，避免加载全部字段
		var userIDs []uint
		err := global.GetDB().Model(&user.User{}).
			Select("id").
			Where("id > ? AND expires_at IS NOT NULL AND expires_at <= ? AND status != ?", lastID, now, 0).
			Order("id ASC").
			Limit(batchSize).
			Pluck("id", &userIDs).Error
		if err != nil {
			global.APP_LOG.Error("查询过期用户失败", zap.Error(err))
			return err
		}
		if len(userIDs) == 0 {
			break
		}

		// 批量禁用
		result := global.GetDB().Model(&user.User{}).
			Where("id IN ? AND expires_at IS NOT NULL AND expires_at <= ? AND status != ?", userIDs, now, 0).
			Update("status", 0)
		if err := result.Error; err != nil {
			global.APP_LOG.Error("批量禁用过期用户失败", zap.Error(err))
			return err
		}

		// 批量清除认证缓存
		cacheService := cache.GetUserCacheService()
		for _, uid := range userIDs {
			cacheService.InvalidateUserCache(uid)
		}

		totalDisabled += int(result.RowsAffected)
		lastID = userIDs[len(userIDs)-1]

		if len(userIDs) < batchSize {
			break
		}
	}

	if totalDisabled > 0 {
		global.APP_LOG.Info("已禁用过期用户", zap.Int("count", totalDisabled))
	}
	return nil
}

// CheckAndFreezeAll 检查并冻结所有过期的资源
// 按照优先级顺序：用户 -> Provider -> 实例
func (s *ExpiryFreezeService) CheckAndFreezeAll() error {
	var errs []error
	if err := s.CheckAndFreezeExpiredUsers(); err != nil {
		global.APP_LOG.Warn("检查过期用户失败", zap.Error(err))
		errs = append(errs, err)
	}
	if err := s.CheckAndFreezeExpiredProviders(); err != nil {
		global.APP_LOG.Warn("检查过期Provider失败", zap.Error(err))
		errs = append(errs, err)
	}
	if err := s.CheckAndFreezeExpiredInstances(); err != nil {
		global.APP_LOG.Warn("检查过期实例失败", zap.Error(err))
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
