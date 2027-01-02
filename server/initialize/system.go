package initialize

import (
	"context"
	"sync"
	"time"

	"oneclickvirt/core"
	"oneclickvirt/global"
	agentSvc "oneclickvirt/service/agent"
	"oneclickvirt/service/auth"
	configTaskService "oneclickvirt/service/config"
	"oneclickvirt/service/images"
	"oneclickvirt/service/lifecycle"
	"oneclickvirt/service/log"
	"oneclickvirt/service/pmacct"
	"oneclickvirt/service/remote"
	"oneclickvirt/service/resources"
	"oneclickvirt/service/scheduler"
	"oneclickvirt/service/storage"
	"oneclickvirt/service/system"
	"oneclickvirt/service/task"
	userProviderService "oneclickvirt/service/user/provider"
	"oneclickvirt/source"
	"oneclickvirt/utils"

	// 导入端口映射 providers 以触发其 init() 函数进行注册
	_ "oneclickvirt/provider/portmapping/containerd"
	_ "oneclickvirt/provider/portmapping/docker"
	_ "oneclickvirt/provider/portmapping/incus"
	_ "oneclickvirt/provider/portmapping/iptables"
	_ "oneclickvirt/provider/portmapping/lxd"
	_ "oneclickvirt/provider/portmapping/podman"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

var (
	runtimeInitializationMu sync.Mutex
	runtimeServicesReady    bool
)

// InitializeSystem 初始化系统基础组件
func InitializeSystem() {
	// 初始化核心组件
	global.APP_VP = core.Viper()
	global.APP_LOG = core.Zap()
	zap.ReplaceGlobals(global.APP_LOG)

	global.APP_LOG.Info("系统初始化开始")
	global.APP_LOG.Info("系统配置加载完成",
		zap.String("env", global.GetAppConfig().System.Env),
		zap.Int("addr", global.GetAppConfig().System.Addr),
		zap.Bool("captcha_enabled", global.GetAppConfig().Captcha.Enabled),
	)

	// 创建系统级别的关闭上下文
	global.APP_SHUTDOWN_CONTEXT, global.APP_SHUTDOWN_CANCEL = context.WithCancel(context.Background())

	// 启动日志采样器清理任务（现在 APP_SHUTDOWN_CONTEXT 已初始化）
	core.StartSamplerCleanup(global.APP_SHUTDOWN_CONTEXT)

	// 启动日志速率限制器清理任务
	logRateLimiter := utils.GetLogRateLimiter()
	logRateLimiter.StartCleanupTask(global.APP_SHUTDOWN_CONTEXT)

	// 启动SFTP分片后台清理任务
	remote.StartSFTPChunkCleanupTask(global.APP_SHUTDOWN_CONTEXT, remote.DefaultSFTPChunkCleanupInterval, remote.DefaultChunkPartTTL)

	// 初始化全局SSH连接池
	sshPool := utils.InitGlobalSSHPool(global.APP_LOG)
	global.APP_SSH_POOL = sshPool

	// 初始化 HTTP Client Manager（启动定期清理）
	httpManager := utils.GetHTTPClientManager()
	global.APP_LOG.Debug("HTTP Client Manager已初始化")
	_ = httpManager // 避免未使用警告

	// 初始化LRU验证码缓存
	global.APP_CAPTCHA_STORE = utils.NewLRUCaptchaCache(utils.MaxCaptchaItems)
	global.APP_LOG.Debug("LRU验证码缓存初始化完成", zap.Int("capacity", utils.MaxCaptchaItems))

	// 初始化存储目录结构
	initializeStorage()

	// 启动日志轮转定时任务
	initializeLogRotation()

	// 尝试连接数据库，但不强制要求成功。首次连接失败后由
	// DatabaseManager 持续重连，并通过回调补齐完整运行时初始化。
	GetDatabaseManager().SetConnectionRestoredHandler(handleDatabaseConnectionRestored)
	global.SetDB(Gorm())
	isSystemInitialized := CheckSystemInitialized()

	if isSystemInitialized {
		// 系统已初始化，执行完整的初始化流程
		InitializeFullSystem()
		global.APP_LOG.Info("系统完整初始化完成")
	} else {
		global.APP_LOG.Warn("系统未初始化，运行在待初始化模式")
		global.APP_LOG.Info("请访问前端初始化页面完成系统初始化")
	}
}

// initializeStorage 初始化存储目录结构
func initializeStorage() {
	storageService := storage.GetStorageService()
	if err := storageService.InitializeStorage(); err != nil {
		global.APP_LOG.Error("存储目录初始化失败", zap.Error(err))
		// 不要panic，让应用继续运行，但记录错误
	} else {
		global.APP_LOG.Debug("存储目录初始化完成")
	}
}

// initializeLogRotation 初始化日志轮转定时任务
func initializeLogRotation() {
	if global.GetAppConfig().Zap.RetentionDay > 0 {
		logRotationService := log.GetLogRotationService()

		// 设置cleanup coordinator的上下文
		log.GetCleanupCoordinator().SetContext(global.APP_SHUTDOWN_CONTEXT)

		// 启动定时清理任务（每天凌晨1点执行，避开零点轮换高峰），支持优雅退出
		go func() {
			defer func() {
				if r := recover(); r != nil {
					global.APP_LOG.Error("日志轮转任务panic", zap.Any("panic", r))
				}
			}()

			for {
				now := time.Now()
				// 计算到下一个凌晨1点的时间（避开零点的rotate高峰）
				next := time.Date(now.Year(), now.Month(), now.Day(), 1, 0, 0, 0, now.Location())
				if now.After(next) {
					next = next.Add(24 * time.Hour)
				}

				duration := next.Sub(now)
				global.APP_LOG.Info("日志清理任务已安排",
					zap.Time("nextRun", next),
					zap.Duration("duration", duration))

				// 使用可取消的定时器等待
				timer := time.NewTimer(duration)
				select {
				case <-timer.C:
					// 执行日志清理（通过CleanupOldLogs，它内部也使用coordinator）
					global.APP_LOG.Info("开始执行定时日志清理任务")
					if err := logRotationService.CleanupOldLogs(); err != nil {
						global.APP_LOG.Error("定时日志清理失败", zap.Error(err))
					} else {
						global.APP_LOG.Info("定时日志清理完成")
					}
				case <-global.APP_SHUTDOWN_CONTEXT.Done():
					// 系统关闭，停止日志轮转任务
					timer.Stop()
					global.APP_LOG.Info("日志轮转任务已停止")
					return
				}
				// timer已经被使用或停止，无需再次停止
			}
		}()
	}
}

// CheckSystemInitialized 检查系统是否已经初始化
func CheckSystemInitialized() bool {
	initialized, err := system.IsDatabaseInitialized(global.GetDB())
	if err != nil {
		global.APP_LOG.Debug("数据库尚不可用，无法确认系统初始化状态", zap.Error(err))
		return false
	}
	if !initialized {
		if err := system.RemoveSystemInitializedMarker(); err != nil {
			global.APP_LOG.Warn("清理失效的系统初始化标志文件失败", zap.Error(err))
		}
		global.APP_LOG.Debug("数据库中没有用户，系统未初始化")
		return false
	}
	if err := system.EnsureSystemInitializedMarker(); err != nil {
		global.APP_LOG.Warn("补全系统初始化标志文件失败", zap.Error(err))
	}
	global.APP_LOG.Debug("数据库确认系统已初始化")
	return true
}

// InitializeFullSystem 执行完整的系统初始化（仅在系统已初始化时调用）
func InitializeFullSystem() {
	runtimeInitializationMu.Lock()
	defer runtimeInitializationMu.Unlock()
	initializeFullSystemLocked()
}

func initializeFullSystemLocked() {
	// 确保数据库连接存在
	if global.GetDB() == nil {
		global.APP_LOG.Warn("数据库未连接，跳过完整系统初始化")
		return
	}
	if runtimeServicesReady {
		// DatabaseManager 重建连接池后，ConfigManager 必须切换到新的 *gorm.DB。
		ReInitializeConfigManager()
		return
	}

	InitializeConfigManager()
	global.APP_LOG.Debug("数据库连接和表注册完成")

	// 初始化JWT密钥（从数据库加载或生成新密钥）
	initializeJWTSecret()

	// 初始化JWT密钥管理服务
	initializeJWTService()

	// Provider服务现在采用按需连接，不再预加载
	global.APP_LOG.Debug("Provider服务配置为按需连接模式")

	syncSystemImagesOnStartup()
	source.SeedLocalQEMUProviderIfAvailable()

	// 初始化调度器服务
	initializeSchedulers()
	runtimeServicesReady = true
}

// handleDatabaseConnectionRestored completes startup after an external database
// becomes available. It also rebinds ConfigManager when a running process gets a
// replacement connection pool after an outage.
func handleDatabaseConnectionRestored(db *gorm.DB) {
	if db == nil {
		return
	}
	global.APP_LOG.Info("数据库连接已恢复，开始恢复系统运行服务")
	global.SetDB(db)
	if err := RegisterTables(db); err != nil {
		global.APP_LOG.Error("数据库恢复后迁移失败，服务保持未初始化", zap.Error(err))
		return
	}
	if _, err := system.InitializePersistentJWTSecret(db); err != nil {
		global.APP_LOG.Error("数据库恢复后JWT密钥初始化失败", zap.Error(err))
	}
	if !CheckSystemInitialized() {
		global.APP_LOG.Info("数据库连接已恢复，系统仍处于待初始化模式")
		return
	}
	InitializeFullSystem()
	global.APP_LOG.Info("数据库连接恢复后的系统服务初始化完成")
}

// initializeJWTSecret 初始化JWT密钥（从数据库持久化加载）
func initializeJWTSecret() {
	if _, err := system.InitializePersistentJWTSecret(global.GetDB()); err != nil {
		global.APP_LOG.Error("JWT密钥初始化失败", zap.Error(err))
		// 数据库尚不可用时保留配置回退，供待初始化模式的非鉴权组件使用。
		// 认证接口仍要求数据库连接，因此不会用该回退密钥签发生产 token。
		if global.GetDB() == nil {
			global.SetJWTSecret(global.GetAppConfig().JWT.SigningKey)
		}
	} else {
		global.APP_LOG.Info("JWT密钥初始化成功")
	}
}

// initializeJWTService 初始化JWT密钥管理服务
func initializeJWTService() {
	jwtService := &auth.JWTKeyService{}
	if err := jwtService.InitializeJWTKeys(); err != nil {
		global.APP_LOG.Error("JWT密钥服务初始化失败", zap.Error(err))
	} else {
		global.APP_LOG.Debug("JWT密钥管理服务初始化完成")
	}
}

// syncSystemImagesOnStartup 主控启动时补齐系统镜像。
// 先合并本地重复启用项，再异步补齐目录。远程获取不占用写事务。
func syncSystemImagesOnStartup() {
	// Repair existing choices before a possibly slow or offline feed fetch.
	if err := global.GetDB().Transaction(func(tx *gorm.DB) error { return images.ReconcileActive(tx, nil) }); err != nil {
		global.APP_LOG.Warn("合并同名镜像启用状态失败", zap.Error(err))
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				global.APP_LOG.Error("启动时同步系统镜像panic", zap.Any("panic", r))
			}
		}()
		result, err := source.SyncSystemImages()
		if err != nil {
			global.APP_LOG.Warn("启动时同步系统镜像失败", zap.Error(err))
			return
		}
		global.APP_LOG.Info("启动时同步系统镜像完成",
			zap.Int("processed", result.Processed),
			zap.Int("desired", result.Desired),
			zap.String("source", result.Source))
	}()
}

// syncProvidersDataOnStartup 启动时同步Provider层面的数据
func syncProvidersDataOnStartup() {
	global.APP_LOG.Info("开始同步Provider层面的数据（资源和流量统计）")

	// 获取所有Provider
	var providers []struct {
		ID   uint
		Name string
	}

	if err := global.GetDB().Model(&struct {
		ID   uint   `gorm:"column:id"`
		Name string `gorm:"column:name"`
	}{}).Table("providers").
		Where("(connection_type <> ? AND status IN (?, ?)) OR (connection_type = ? AND agent_status = ?)", "agent", "active", "partial", "agent", "online").
		Select("id, name").
		Find(&providers).Error; err != nil {
		global.APP_LOG.Error("获取Provider列表失败", zap.Error(err))
		return
	}

	if len(providers) == 0 {
		global.APP_LOG.Debug("没有需要同步的Provider")
		return
	}

	global.APP_LOG.Info("找到需要同步的Provider", zap.Int("count", len(providers)))

	// 同步每个Provider的数据
	successCount := 0
	resourceService := &resources.ResourceService{}

	for _, prov := range providers {
		// 1. 同步资源使用情况（基于数据库中的实例记录）
		if err := resourceService.SyncProviderResources(prov.ID); err != nil {
			global.APP_LOG.Warn("同步Provider资源失败",
				zap.Uint("providerID", prov.ID),
				zap.String("providerName", prov.Name),
				zap.Error(err))
		} else {
			global.APP_LOG.Debug("Provider资源同步成功",
				zap.Uint("providerID", prov.ID),
				zap.String("providerName", prov.Name))
		}

		// 流量数据从pmacct_traffic_records实时查询，无需同步

		successCount++
	}

	global.APP_LOG.Info("Provider数据同步完成",
		zap.Int("total", len(providers)),
		zap.Int("success", successCount))
}

// initializeSchedulers 初始化调度器服务
func initializeSchedulers() {
	lifecycleMgr := lifecycle.GetManager()

	// 初始化任务服务（只有在数据库已初始化时才创建）
	taskService := task.GetTaskService()
	// 设置全局任务服务实例，避免循环依赖
	userProviderService.SetGlobalTaskService(taskService)
	// 注册任务服务到生命周期管理器
	lifecycleMgr.Register("TaskService", taskService)

	// 初始化配置任务服务，确保主控重启后 configuration_tasks 中的 pending/running
	// 也会被取消，不再残留在任务池统计里。必须在 TaskStateManager 初始化后执行。
	configTaskService.GetTaskService()

	// 启动前先同步Provider层面的数据（资源和流量统计）
	syncProvidersDataOnStartup()

	// 启动调度器服务
	schedulerService := scheduler.NewSchedulerService(taskService)
	global.APP_SCHEDULER = schedulerService
	schedulerService.StartScheduler()
	lifecycleMgr.Register("SchedulerService", schedulerService)

	// 启动监控调度器（使用全局shutdown context确保可以正确关闭）
	pmacctService := pmacct.NewService()
	monitoringSchedulerService := scheduler.NewMonitoringSchedulerService(pmacctService)
	global.APP_MONITORING_SCHEDULER = monitoringSchedulerService
	monitoringSchedulerService.Start(global.APP_SHUTDOWN_CONTEXT)
	lifecycleMgr.Register("MonitoringScheduler", monitoringSchedulerService)

	// 启动Provider健康检查调度器（使用全局shutdown context确保可以正确关闭）
	providerHealthSchedulerService := scheduler.NewProviderHealthSchedulerService()
	global.APP_PROVIDER_HEALTH_SCHEDULER = providerHealthSchedulerService
	providerHealthSchedulerService.Start(global.APP_SHUTDOWN_CONTEXT)
	lifecycleMgr.Register("ProviderHealthScheduler", providerHealthSchedulerService)

	// 启动节点长时间离线后的实例恢复调度器。它只入队明确期望运行的
	// stopped 实例，远端探测和主机级修复均在数据库事务之外执行。
	instanceRecoverySchedulerService := scheduler.NewInstanceRecoverySchedulerService()
	instanceRecoverySchedulerService.Start(global.APP_SHUTDOWN_CONTEXT)
	lifecycleMgr.Register("InstanceRecoveryScheduler", instanceRecoverySchedulerService)

	// 启动Provider实例同步调度器（使用全局shutdown context确保可以正确关闭）
	instanceSyncSchedulerService := scheduler.NewInstanceSyncSchedulerService()
	instanceSyncSchedulerService.Start(global.APP_SHUTDOWN_CONTEXT)
	lifecycleMgr.Register("InstanceSyncScheduler", instanceSyncSchedulerService)

	// 启动计划快照调度器
	snapshotSchedulerService := scheduler.NewSnapshotSchedulerService()
	snapshotSchedulerService.Start(global.APP_SHUTDOWN_CONTEXT)
	lifecycleMgr.Register("SnapshotScheduler", snapshotSchedulerService)

	// 启动控制端端口转发健康检查调度器（使用全局shutdown context确保可以正确关闭）
	controllerPortHealthSchedulerService := scheduler.NewControllerPortHealthSchedulerService()
	controllerPortHealthSchedulerService.Start(global.APP_SHUTDOWN_CONTEXT)
	lifecycleMgr.Register("ControllerPortHealthScheduler", controllerPortHealthSchedulerService)

	// 注册pmacct批处理器
	pmacctBatchProcessor := pmacct.GetBatchProcessor()
	lifecycleMgr.Register("PmacctBatchProcessor", pmacctBatchProcessor)

	// 注册全局SSH连接池
	sshPool := utils.GetGlobalSSHPool()
	lifecycleMgr.Register("GlobalSSHPool", sshPool)

	// 注册资源预留服务
	reservationService := resources.GetResourceReservationService()
	lifecycleMgr.Register("ResourceReservationService", reservationService)

	// 注册JWT黑名单服务
	jwtBlacklistService := auth.GetJWTBlacklistService()
	lifecycleMgr.Register("JWTBlacklistService", jwtBlacklistService)

	// 注册验证码缓存
	if global.APP_CAPTCHA_STORE != nil {
		lifecycleMgr.Register("CaptchaCache", global.APP_CAPTCHA_STORE)
	}

	// 注册HTTP客户端（用于关闭空闲连接）
	httpClientManager := utils.GetHTTPClientManager()
	lifecycleMgr.Register("HTTPClientManager", httpClientManager)

	// 注册日志速率限制器
	logRateLimiter := utils.GetLogRateLimiter()
	lifecycleMgr.Register("LogRateLimiter", logRateLimiter)

	// 注册日志轮转服务
	logRotationService := log.GetLogRotationService()
	lifecycleMgr.Register("LogRotationService", logRotationService)

	global.APP_LOG.Info("所有调度器和全局服务已启动并注册到生命周期管理器")

	// 主控启动：将所有 agent 模式 Provider 标记为 offline，等待 Agent 重连
	agentSvc.MarkAgentProvidersOfflineOnStartup()

	// 启动 AgentHub ping 循环（保持 WebSocket 连接存活）
	agentSvc.GetHub().StartPingLoop()

	// 延迟恢复控制端端口转发（内网穿透）
	// 主控重启后需要等待 Agent 重新连接，多次尝试恢复直到成功
	go recoverControllerPortForwardsWithRetry()
}

// InitializePostSystemInit 系统初始化完成后的完整初始化
func InitializePostSystemInit() {
	runtimeInitializationMu.Lock()
	defer runtimeInitializationMu.Unlock()

	// Step 6: 重新初始化数据库连接（确保使用最新配置）
	global.APP_INIT_PROGRESS.StartStep(6)
	global.SetDB(Gorm())
	if global.GetDB() == nil {
		global.APP_LOG.Error("系统初始化完成后重新连接数据库失败")
		global.APP_INIT_PROGRESS.FailStep(6, "重新连接数据库失败")
		return
	}
	global.APP_INIT_PROGRESS.CompleteStep(6)

	// Step 7: 注册数据库表 + 重新初始化配置管理器
	global.APP_INIT_PROGRESS.StartStep(7)
	if err := RegisterTables(global.GetDB()); err != nil {
		global.APP_LOG.Error("系统初始化后的数据库迁移失败", zap.Error(err))
		global.APP_INIT_PROGRESS.FailStep(7, "数据库迁移失败")
		return
	}
	ReInitializeConfigManager()
	global.APP_LOG.Debug("数据库连接、表注册和配置管理器重新初始化完成")
	global.APP_INIT_PROGRESS.CompleteStep(7)

	// Step 8: 启动调度器服务
	global.APP_INIT_PROGRESS.StartStep(8)
	// 初始化JWT密钥及其管理服务
	initializeJWTSecret()
	initializeJWTService()
	if global.APP_SCHEDULER == nil {
		initializeSchedulers()
	}
	runtimeServicesReady = true
	global.APP_INIT_PROGRESS.CompleteStep(8)

	// 整体完成
	global.APP_INIT_PROGRESS.Complete()
}

// SetSystemInitCallback 设置系统初始化完成后的回调函数
func SetSystemInitCallback() {
	global.APP_SYSTEM_INIT_CALLBACK = func() {
		global.APP_LOG.Info("执行系统初始化完成后的完整初始化")
		InitializePostSystemInit()
	}
}

// recoverControllerPortForwardsWithRetry 延迟并多次尝试恢复控制端端口转发。
// 主控重启后 Agent 需要时间重新连接，此函数会多次重试直到所有活跃端口转发恢复成功。
func recoverControllerPortForwardsWithRetry() {
	// 初始延迟 30 秒，给 Agent 足够时间连接
	initialDelay := 30 * time.Second
	global.APP_LOG.Info("控制端端口转发恢复将在 30 秒后开始",
		zap.Duration("delay", initialDelay))

	select {
	case <-time.After(initialDelay):
	case <-global.APP_SHUTDOWN_CONTEXT.Done():
		return
	}

	// 首次尝试
	agentSvc.RecoverAllControllerPortForwards()

	// 后续重试：每分钟一次，共重试 5 次（总计约 5.5 分钟覆盖窗口）
	retryIntervals := []time.Duration{60 * time.Second, 60 * time.Second, 120 * time.Second, 120 * time.Second, 180 * time.Second}
	for i, interval := range retryIntervals {
		select {
		case <-time.After(interval):
			global.APP_LOG.Debug("重试恢复控制端端口转发",
				zap.Int("attempt", i+1))
			agentSvc.RecoverAllControllerPortForwards()
		case <-global.APP_SHUTDOWN_CONTEXT.Done():
			return
		}
	}

	global.APP_LOG.Info("控制端端口转发恢复重试完成")
}
