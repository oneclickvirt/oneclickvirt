package resources

import (
	"oneclickvirt/constant"
	"oneclickvirt/global"
	"oneclickvirt/model/dashboard"
	"oneclickvirt/model/provider"
	"oneclickvirt/model/user"
	"oneclickvirt/utils"
	"sort"
	"sync"
	"time"

	"go.uber.org/zap"
)

type DashboardService struct{}

var (
	statsCache      *utils.StatsCache
	statsCacheOnce  sync.Once
	statsCacheMutex sync.RWMutex
	cacheStopChan   chan struct{}
	cacheStopOnce   sync.Once
)

// StopDashboardCache 停止Dashboard缓存刷新任务
func StopDashboardCache() {
	cacheStopOnce.Do(func() {
		if cacheStopChan != nil {
			close(cacheStopChan)
		}
	})
}

// initStatsCache 初始化统计数据缓存
func initStatsCache() {
	statsCacheOnce.Do(func() {
		cacheStopChan = make(chan struct{})

		statsCache = utils.NewStatsCache(func() (interface{}, error) {
			service := &DashboardService{}
			return service.fetchDashboardStats()
		})

		// 启动后台定时刷新（固定5分钟，缓存本身有60秒有效期）
		go func() {
			defer func() {
				if r := recover(); r != nil {
					global.APP_LOG.Error("Dashboard统计缓存刷新goroutine panic", zap.Any("panic", r))
				}
			}()

			ticker := time.NewTicker(5 * time.Minute)
			defer ticker.Stop()

			for {
				select {
				case <-global.APP_SHUTDOWN_CONTEXT.Done():
					global.APP_LOG.Info("Dashboard统计缓存刷新任务已停止")
					return
				case <-cacheStopChan:
					global.APP_LOG.Info("Dashboard统计缓存刷新任务已手动停止")
					return
				case <-ticker.C:
					if _, err := statsCache.Update(); err != nil {
						global.APP_LOG.Warn("定时更新统计数据缓存失败", zap.Error(err))
					} else {
						global.APP_LOG.Debug("定时更新统计数据缓存成功")
					}
				}
			}
		}()
	})
}

// fetchDashboardStats 获取统计数据（不使用缓存）
func (s *DashboardService) fetchDashboardStats() (*dashboard.DashboardStats, error) {
	global.APP_LOG.Debug("获取Dashboard统计信息")

	regionStats, err := s.getRegionStats()
	if err != nil {
		global.APP_LOG.Error("获取地区统计失败", zap.Error(err))
		return nil, err
	}

	quotaStats, err := s.getQuotaStats()
	if err != nil {
		global.APP_LOG.Error("获取配额统计失败", zap.Error(err))
		return nil, err
	}

	userStats, err := s.getUserStats()
	if err != nil {
		global.APP_LOG.Error("获取用户统计失败", zap.Error(err))
		return nil, err
	}

	resourceUsage, err := s.getResourceUsageStats()
	if err != nil {
		global.APP_LOG.Error("获取资源使用统计失败", zap.Error(err))
		return nil, err
	}

	global.APP_LOG.Debug("Dashboard统计信息获取成功",
		zap.Int("regionCount", len(regionStats)),
		zap.Int("totalUsers", userStats.TotalUsers),
		zap.Int64("vmCount", resourceUsage.VMCount),
		zap.Int64("containerCount", resourceUsage.ContainerCount))
	return &dashboard.DashboardStats{
		RegionStats:   regionStats,
		QuotaStats:    *quotaStats,
		UserStats:     *userStats,
		ResourceUsage: *resourceUsage,
	}, nil
}

func (s *DashboardService) GetDashboardStats() (*dashboard.DashboardStats, error) {
	// 初始化缓存（仅第一次）
	initStatsCache()

	// 从缓存获取数据
	data, err := statsCache.Get()
	if err != nil {
		return nil, err
	}

	stats, ok := data.(*dashboard.DashboardStats)
	if !ok {
		// 如果类型不匹配，重新获取
		return s.fetchDashboardStats()
	}

	return stats, nil
}

func (s *DashboardService) getRegionStats() ([]dashboard.RegionStat, error) {
	var providers []provider.Provider
	if err := global.GetDB().Select("id, region, total_quota").Find(&providers).Error; err != nil {
		return nil, err
	}
	providerIDs := make([]uint, 0, len(providers))
	for _, item := range providers {
		providerIDs = append(providerIDs, item.ID)
	}
	usedByProvider := make(map[uint]int64, len(providerIDs))
	if len(providerIDs) > 0 {
		type usageRow struct {
			ProviderID uint
			Count      int64
		}
		var rows []usageRow
		if err := global.GetDB().Model(&provider.Instance{}).
			Select("provider_id, COUNT(*) AS count").
			Where("provider_id IN ? AND status IN ? AND deleted_at IS NULL", providerIDs, constant.GetQuotaCountableStatuses()).
			Group("provider_id").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			usedByProvider[row.ProviderID] = row.Count
		}
	}
	regions := make(map[string]*dashboard.RegionStat)
	for _, item := range providers {
		stat := regions[item.Region]
		if stat == nil {
			stat = &dashboard.RegionStat{Region: item.Region}
			regions[item.Region] = stat
		}
		stat.Count++
		stat.Used += int(usedByProvider[item.ID])
		stat.Total += item.TotalQuota
	}
	regionStats := make([]dashboard.RegionStat, 0, len(regions))
	for _, stat := range regions {
		regionStats = append(regionStats, *stat)
	}
	sort.Slice(regionStats, func(i, j int) bool { return regionStats[i].Region < regionStats[j].Region })

	return regionStats, nil
}

func (s *DashboardService) getQuotaStats() (*dashboard.QuotaStat, error) {
	var totalQuota int64
	if err := global.GetDB().Model(&provider.Provider{}).Select("COALESCE(SUM(total_quota), 0)").Scan(&totalQuota).Error; err != nil {
		return nil, err
	}
	var usedQuota int64
	if err := global.GetDB().Model(&provider.Instance{}).
		Where("status IN ? AND deleted_at IS NULL", constant.GetQuotaCountableStatuses()).
		Count(&usedQuota).Error; err != nil {
		return nil, err
	}

	return &dashboard.QuotaStat{
		Used:      int(usedQuota),
		Available: int(totalQuota - usedQuota),
		Total:     int(totalQuota),
	}, nil
}

func (s *DashboardService) getUserStats() (*dashboard.UserStat, error) {
	var totalUsers, activeUsers, adminUsers int64

	global.GetDB().Model(&user.User{}).Count(&totalUsers)
	global.GetDB().Model(&user.User{}).Where("status = ?", 1).Count(&activeUsers)
	global.GetDB().Model(&user.User{}).Where("user_type = ?", "admin").Count(&adminUsers)

	return &dashboard.UserStat{
		TotalUsers:  int(totalUsers),
		ActiveUsers: int(activeUsers),
		AdminUsers:  int(adminUsers),
	}, nil
}

func (s *DashboardService) getResourceUsageStats() (*dashboard.ResourceUsageStats, error) {
	type ResourceAggregation struct {
		VMCount        int64
		ContainerCount int64
		UsedCPUCores   int64
		UsedMemory     int64
		UsedDisk       int64
	}

	var instanceCounts struct {
		VMCount        int64
		ContainerCount int64
	}

	// 使用条件聚合一次性获取两种实例数量（排除deleted、deleting、failed状态）
	global.GetDB().Model(&provider.Instance{}).
		Select("SUM(CASE WHEN instance_type = 'vm' AND status NOT IN ('deleting', 'deleted', 'failed') THEN 1 ELSE 0 END) as vm_count, SUM(CASE WHEN instance_type = 'container' AND status NOT IN ('deleting', 'deleted', 'failed') THEN 1 ELSE 0 END) as container_count").
		Scan(&instanceCounts)

	var providerStats struct {
		UsedCPUCores int64
		UsedMemory   int64
		UsedDisk     int64
	}

	// 一次性获取所有provider的资源统计
	global.GetDB().Model(&provider.Provider{}).
		Select("COALESCE(SUM(used_cpu_cores), 0) as used_cpu_cores, COALESCE(SUM(used_memory), 0) as used_memory, COALESCE(SUM(used_disk), 0) as used_disk").
		Scan(&providerStats)

	return &dashboard.ResourceUsageStats{
		VMCount:        instanceCounts.VMCount,
		ContainerCount: instanceCounts.ContainerCount,
		UsedCPUCores:   providerStats.UsedCPUCores,
		UsedMemory:     providerStats.UsedMemory,
		UsedDisk:       providerStats.UsedDisk,
	}, nil
}
