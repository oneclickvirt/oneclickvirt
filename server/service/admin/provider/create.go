package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"oneclickvirt/config"
	"oneclickvirt/global"
	"oneclickvirt/model/admin"
	providerModel "oneclickvirt/model/provider"
	agentService "oneclickvirt/service/agent"
	"oneclickvirt/service/database"
	"oneclickvirt/service/ipv6pool"
	"oneclickvirt/service/resources"
	"oneclickvirt/service/taskgate"
	trafficService "oneclickvirt/service/traffic"
	"oneclickvirt/utils"
	"strings"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

func init() {
	agentService.OnAgentConnected = enqueueInitialDiscovery
}

func enqueueInitialDiscovery(tx *gorm.DB, p *providerModel.Provider) error {
	if !p.InstanceDiscoveryEnabled {
		return nil
	}
	if err := taskgate.EnsureAcceptingInTx(tx); err != nil {
		return err
	}
	resolve := func(preferred uint) (uint, error) {
		if preferred > 0 {
			return preferred, nil
		}
		var user struct{ ID uint }
		if err := tx.Table("users").Select("id").Where("user_type IN ?", []string{"admin", "super_admin"}).Order("id ASC").First(&user).Error; err != nil {
			return 0, err
		}
		return user.ID, nil
	}
	owner, err := resolve(p.DiscoveryOwnerUserID)
	if err != nil {
		return err
	}
	requestedBy, err := resolve(p.OwnerAdminID)
	if err != nil {
		return err
	}
	data, err := json.Marshal(providerTaskPayload{InstanceSyncTaskOptions: InstanceSyncTaskOptions{AutoImport: p.DiscoveryAutoImport, AutoAdjustQuota: p.DiscoveryAutoAdjust, AdminUserID: owner}})
	if err != nil {
		return err
	}
	// Reuse only a durable matching request. An unrelated manual sync must not
	// consume a first-import request with different ownership/import options.
	var count int64
	if err := tx.Model(&admin.Task{}).Where("provider_id = ? AND task_type = ? AND task_data = ? AND status IN ?", p.ID, taskTypeProviderInstanceSync, string(data), []string{"pending", "processing", "running"}).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	return tx.Create(&admin.Task{UserID: requestedBy, ProviderID: &p.ID, TaskType: taskTypeProviderInstanceSync, Status: "pending", TaskData: string(data), TimeoutDuration: 1800, EstimatedDuration: 300, IsForceStoppable: true}).Error
}

// maskAuthMethod 掩码认证方法，用于日志输出，避免暴露敏感信息
func maskAuthMethod(password, sshKey string) string {
	if password != "" {
		return "password:***"
	}
	if sshKey != "" {
		return "sshKey:***"
	}
	return "none"
}

// CreateProvider 创建Provider
func (s *Service) CreateProvider(req admin.CreateProviderRequest, ownerAdminID uint) (*providerModel.Provider, error) {
	global.APP_LOG.Info("开始创建Provider",
		zap.String("name", utils.TruncateString(req.Name, 32)),
		zap.String("type", req.Type),
		zap.String("endpoint", utils.TruncateString(req.Endpoint, 64)),
		zap.String("auth", maskAuthMethod(req.Password, req.SSHKey)))

	// 1. 检查Provider名称是否已存在
	var existingNameCount int64
	if err := global.GetDB().Model(&providerModel.Provider{}).Where("name = ?", req.Name).Count(&existingNameCount).Error; err != nil {
		global.APP_LOG.Error("检查Provider名称失败", zap.Error(err))
		return nil, fmt.Errorf("检查Provider名称失败: %v", err)
	}
	if existingNameCount > 0 {
		global.APP_LOG.Warn("Provider创建失败：名称已存在",
			zap.String("name", utils.TruncateString(req.Name, 32)))
		return nil, fmt.Errorf("Provider名称 '%s' 已存在，请使用其他名称", req.Name)
	}

	normalizedEndpoint, normalizedSSHPort := normalizeProviderEndpointAndPort(req.Endpoint, req.SSHPort)
	isLocalConnection := req.ConnectionType == "local"
	if isLocalConnection {
		normalizedEndpoint = "127.0.0.1"
		normalizedSSHPort = 0
	}

	// 2. 检查SSH地址和端口组合是否已存在（防止配置相同节点）
	if normalizedEndpoint != "" {
		var existingEndpointCount int64
		if err := global.GetDB().Model(&providerModel.Provider{}).
			Where("endpoint = ? AND ssh_port = ?", normalizedEndpoint, normalizedSSHPort).
			Count(&existingEndpointCount).Error; err != nil {
			global.APP_LOG.Error("检查Provider SSH地址失败", zap.Error(err))
			return nil, fmt.Errorf("检查Provider SSH地址失败: %v", err)
		}
		if existingEndpointCount > 0 {
			global.APP_LOG.Warn("Provider创建失败：SSH地址和端口组合已存在",
				zap.String("endpoint", utils.TruncateString(normalizedEndpoint, 64)),
				zap.Int("sshPort", normalizedSSHPort))
			return nil, fmt.Errorf("SSH地址 '%s:%d' 已被其他Provider使用，请检查是否重复配置", normalizedEndpoint, normalizedSSHPort)
		}
	}

	// 解析过期时间
	var expiresAt *time.Time
	if req.ExpiresAt != "" {
		// 尝试解析多种时间格式
		var t time.Time
		var err error

		// 首先尝试ISO 8601格式（前端默认格式）
		t, err = time.Parse(time.RFC3339, req.ExpiresAt)
		if err != nil {
			// 尝试标准日期时间格式
			t, err = time.Parse("2006-01-02 15:04:05", req.ExpiresAt)
			if err != nil {
				// 尝试日期格式
				t, err = time.Parse("2006-01-02", req.ExpiresAt)
				if err != nil {
					global.APP_LOG.Warn("Provider创建失败：过期时间格式错误",
						zap.String("name", utils.TruncateString(req.Name, 32)),
						zap.String("expiresAt", utils.TruncateString(req.ExpiresAt, 32)))
					return nil, fmt.Errorf("过期时间格式错误，请使用 'YYYY-MM-DD HH:MM:SS' 或 'YYYY-MM-DD' 格式")
				}
			}
		}
		expiresAt = &t
	} else {
		// 默认31天后过期
		defaultExpiry := time.Now().AddDate(0, 0, 31)
		expiresAt = &defaultExpiry
	}

	// 验证：SSH直连模式下必须提供密码或SSH密钥其中一种；agent模式无需SSH凭据
	if req.ConnectionType != "agent" && req.ConnectionType != "local" && req.Password == "" && req.SSHKey == "" {
		global.APP_LOG.Warn("Provider创建失败：未提供SSH认证方式",
			zap.String("name", utils.TruncateString(req.Name, 32)))
		return nil, fmt.Errorf("SSH直连模式必须提供SSH密码或SSH密钥其中一种认证方式")
	}

	groupID, groupName, groupDescription := uint(0), "", ""

	providerType := utils.NormalizeProviderType(req.Type)
	if isLocalConnection {
		providerType = "qemu"
	}
	var mappingErr error
	if req.IPv4PortMappingMethod, mappingErr = normalizeRequestedPortMappingMethod(req.IPv4PortMappingMethod, "IPv4"); mappingErr != nil {
		return nil, mappingErr
	}
	if req.IPv6PortMappingMethod, mappingErr = normalizeRequestedPortMappingMethod(req.IPv6PortMappingMethod, "IPv6"); mappingErr != nil {
		return nil, mappingErr
	}
	providerUsername := req.Username
	if isLocalConnection && providerUsername == "" {
		providerUsername = "root"
	}
	containerOptionsSupported := utils.IsLXDIncusProvider(providerType)
	containerPrivileged := false
	containerAllowNesting := false
	containerEnableLXCFS := false
	containerCPUAllowance := ""
	containerMemorySwap := false
	containerMaxProcesses := 0
	containerDiskIOLimit := ""
	if containerOptionsSupported {
		containerPrivileged = req.ContainerPrivileged
		containerAllowNesting = req.ContainerAllowNesting
		containerEnableLXCFS = req.ContainerEnableLXCFS
		containerCPUAllowance = req.ContainerCPUAllowance
		containerMemorySwap = req.ContainerMemorySwap
		containerMaxProcesses = req.ContainerMaxProcesses
		containerDiskIOLimit = req.ContainerDiskIOLimit
	}
	gpuEnabled, gpuDeviceIDs, err := normalizeProviderGPUConfig(providerType, req.GpuEnabled, req.GpuDeviceIds)
	if err != nil {
		return nil, err
	}
	containerEnabled, vmEnabled := normalizeProviderInstanceTypeCapabilities(providerType, req.ContainerEnabled, req.VirtualMachineEnabled)
	trafficAction, trafficSpeedKbps := normalizeTrafficOverLimitPolicy(req.TrafficOverLimitAction, req.TrafficSpeedLimitKbps)
	expiryAction, expiryExtendDays := normalizeInstanceExpiryPolicy(req.InstanceExpiryAction, req.InstanceExpiryExtendDays)
	trafficQuotaVisible := true
	if req.TrafficQuotaVisible != nil {
		trafficQuotaVisible = *req.TrafficQuotaVisible
	}
	trafficResetDay, err := trafficService.NormalizeTrafficResetDay(req.TrafficResetDay)
	if err != nil {
		return nil, err
	}
	normalizedIPv6FilePath := strings.TrimSpace(req.IPv6AddressFilePath)
	if normalizedIPv6FilePath != "" {
		normalizedIPv6FilePath, err = ipv6pool.ValidateNodeFilePath(normalizedIPv6FilePath)
		if err != nil {
			return nil, err
		}
	}
	sshKeyPassphrase := ""
	if req.SSHKey != "" {
		sshKeyPassphrase = req.SSHKeyPassphrase
	}

	provider := providerModel.Provider{
		Name:                     req.Name,
		Description:              req.Description,
		Type:                     providerType,
		Endpoint:                 normalizedEndpoint,
		PortIP:                   req.PortIP,
		SSHPort:                  normalizedSSHPort,
		Username:                 providerUsername,
		Password:                 req.Password,
		SSHKey:                   req.SSHKey,
		SSHKeyPassphrase:         sshKeyPassphrase,
		Token:                    req.Token,
		Config:                   req.Config,
		Region:                   req.Region,
		Country:                  req.Country,
		CountryCode:              req.CountryCode,
		City:                     req.City,
		Architecture:             req.Architecture,
		ContainerEnabled:         containerEnabled,
		VirtualMachineEnabled:    vmEnabled,
		TotalQuota:               req.TotalQuota,
		AllowClaim:               req.AllowClaim,
		RedeemCodeOnly:           req.RedeemCodeOnly,
		Status:                   "active",
		ExpiresAt:                expiresAt,
		IsFrozen:                 false,
		MaxContainerInstances:    req.MaxContainerInstances,
		MaxVMInstances:           req.MaxVMInstances,
		AllowConcurrentTasks:     req.AllowConcurrentTasks,
		MaxConcurrentTasks:       req.MaxConcurrentTasks,
		TaskPollInterval:         req.TaskPollInterval,
		EnableTaskPolling:        req.EnableTaskPolling,
		InstanceDiscoveryEnabled: req.DiscoverMode,
		DiscoveryAutoImport:      req.AutoImport,
		DiscoveryAutoAdjust:      req.AutoAdjustQuota,
		// 存储配置（所有Provider类型通用）
		StoragePool: req.StoragePool,
		// StoragePoolPath 将在健康检查时自动检测并填充
		// 操作执行配置
		ExecutionRule: req.ExecutionRule,
		// Proxmox 网桥配置
		NodeInstallType:   req.NodeInstallType,
		BridgeNAT:         req.BridgeNAT,
		BridgeDedicatedV4: req.BridgeDedicatedV4,
		BridgeDedicatedV6: req.BridgeDedicatedV6,
		NATSubnet:         req.NATSubnet,
		// 域名反向代理配置
		EnableDomainBinding:         req.EnableDomainBinding,
		ProxyHTTPPort:               req.ProxyHTTPPort,
		ProxyHTTPSPort:              req.ProxyHTTPSPort,
		ProxyEnableHTTP:             req.ProxyEnableHTTP,
		ProxyEnableHTTPS:            req.ProxyEnableHTTPS,
		ProxyTrustCloudflareHeaders: req.ProxyTrustCloudflareHeaders,
		ProxyTLSCertPath:            req.ProxyTLSCertPath,
		ProxyTLSKeyPath:             req.ProxyTLSKeyPath,
		ProxyAutoSync:               req.ProxyAutoSync,
		EnableVNC:                   req.EnableVNC,
		VNCBasePort:                 req.VNCBasePort,
		VNCHost:                     req.VNCHost,
		// 端口映射配置
		DefaultPortCount:    req.DefaultPortCount,
		PortRangeStart:      req.PortRangeStart,
		PortRangeEnd:        req.PortRangeEnd,
		FixedPorts:          req.FixedPorts,
		NetworkType:         req.NetworkType,
		AllowedNetworkTypes: req.AllowedNetworkTypes,
		IPv6AddressFilePath: normalizedIPv6FilePath,
		// 带宽配置
		DefaultInboundBandwidth:  req.DefaultInboundBandwidth,
		DefaultOutboundBandwidth: req.DefaultOutboundBandwidth,
		MaxInboundBandwidth:      req.MaxInboundBandwidth,
		MaxOutboundBandwidth:     req.MaxOutboundBandwidth,
		ContainerReadIOLimit:     req.ContainerReadIOLimit,
		ContainerWriteIOLimit:    req.ContainerWriteIOLimit,
		VMReadIOLimit:            req.VMReadIOLimit,
		VMWriteIOLimit:           req.VMWriteIOLimit,
		// 流量管理
		MaxTraffic:               req.MaxTraffic,
		TrafficCountMode:         req.TrafficCountMode,
		TrafficMultiplier:        req.TrafficMultiplier,
		TrafficSyncMethod:        req.TrafficSyncMethod,
		EnableTrafficControl:     req.EnableTrafficControl,
		EnableResourceMonitoring: req.EnableResourceMonitoring,
		TrafficOverLimitAction:   trafficAction,
		TrafficSpeedLimitKbps:    trafficSpeedKbps,
		TrafficQuotaVisible:      trafficQuotaVisible,
		TrafficResetDay:          trafficResetDay,
		InstanceExpiryAction:     expiryAction,
		InstanceExpiryExtendDays: expiryExtendDays,
		// 端口映射方式
		IPv4PortMappingMethod: req.IPv4PortMappingMethod,
		IPv6PortMappingMethod: req.IPv6PortMappingMethod,
		// SSH连接配置
		SSHConnectTimeout: req.SSHConnectTimeout,
		SSHExecuteTimeout: req.SSHExecuteTimeout,
		// 容器资源限制配置
		ContainerLimitCPU:    req.ContainerLimitCpu,
		ContainerLimitMemory: req.ContainerLimitMemory,
		ContainerLimitDisk:   req.ContainerLimitDisk,
		// 虚拟机资源限制配置
		VMLimitCPU:    req.VMLimitCpu,
		VMLimitMemory: req.VMLimitMemory,
		VMLimitDisk:   req.VMLimitDisk,
		// 容器特殊配置选项（仅 LXD/Incus 容器）
		ContainerPrivileged:   containerPrivileged,
		ContainerAllowNesting: containerAllowNesting,
		ContainerEnableLXCFS:  containerEnableLXCFS,
		ContainerCPUAllowance: containerCPUAllowance,
		ContainerMemorySwap:   containerMemorySwap,
		ContainerMaxProcesses: containerMaxProcesses,
		ContainerDiskIOLimit:  containerDiskIOLimit,
		// GPU直通配置
		GpuEnabled:   gpuEnabled,
		GpuDeviceIds: gpuDeviceIDs,
		// 内网穿透连接模式（默认 ssh）
		ConnectionType: func() string {
			if req.ConnectionType == "agent" || req.ConnectionType == "local" {
				return req.ConnectionType
			}
			return "ssh"
		}(),
		// 普通管理员归属
		OwnerAdminID:     ownerAdminID,
		ProviderGroupID:  groupID,
		GroupName:        groupName,
		GroupDescription: groupDescription,
	}

	// Agent 模式默认值：已部署 agent，开箱即用
	if provider.ConnectionType == "agent" {
		provider.EnableTrafficControl = true
		provider.EnableResourceMonitoring = true
		provider.TrafficSyncMethod = "agent"
		provider.NetworkType = normalizeAgentNetworkType(req.NetworkType)
	}
	if provider.ConnectionType == "local" {
		provider.Type = "qemu"
		provider.Endpoint = "127.0.0.1"
		provider.SSHPort = 0
		if provider.Username == "" {
			provider.Username = "root"
		}
		if !provider.ContainerEnabled && !provider.VirtualMachineEnabled {
			provider.ContainerEnabled = true
			provider.VirtualMachineEnabled = true
		}
	}

	// 节点级别等级限制配置
	if len(req.LevelLimits) > 0 {
		// 转换前端发送的 camelCase 为存储的 kebab-case
		convertedLimits := make(map[int]map[string]interface{})
		for level, limits := range req.LevelLimits {
			convertedLimit := make(map[string]interface{})
			for key, value := range limits {
				// 转换 camelCase 键为 kebab-case
				switch key {
				case "maxInstances":
					convertedLimit["max-instances"] = value
				case "maxResources":
					convertedLimit["max-resources"] = value
				case "maxTraffic":
					convertedLimit["max-traffic"] = value
				default:
					// 保留其他键不变（已经是正确格式或未知字段）
					convertedLimit[key] = value
				}
			}
			convertedLimits[level] = convertedLimit
		}
		// 将转换后的 map[int]map[string]interface{} 序列化为 JSON 字符串
		levelLimitsJSON, err := json.Marshal(convertedLimits)
		if err != nil {
			global.APP_LOG.Error("序列化节点等级限制配置失败",
				zap.String("providerName", req.Name),
				zap.Error(err))
			return nil, fmt.Errorf("节点等级限制配置格式错误: %v", err)
		}
		provider.LevelLimits = string(levelLimitsJSON)
	} else {
		// 如果没有提供等级限制，写入完整的内置默认等级，避免高等级用户被旧的 100Mbps 兜底限制误伤。
		defaultLevelLimits := config.DefaultLevelLimits()
		levelLimitsJSON, err := json.Marshal(defaultLevelLimits)
		if err != nil {
			global.APP_LOG.Error("序列化默认节点等级限制配置失败",
				zap.String("providerName", req.Name),
				zap.Error(err))
			return nil, fmt.Errorf("节点等级限制配置格式错误: %v", err)
		}
		provider.LevelLimits = string(levelLimitsJSON)
		global.APP_LOG.Debug("使用默认节点等级限制配置",
			zap.String("providerName", req.Name))
	}

	// 设置默认值
	// 并发控制默认值：默认不允许并发，最大并发数为1
	normalizeProviderConcurrencySettings(&provider)
	if provider.TaskPollInterval <= 0 {
		provider.TaskPollInterval = 60
	}
	// 操作执行配置默认值
	if provider.ExecutionRule == "" {
		provider.ExecutionRule = "auto"
	}
	// 端口映射默认值
	if provider.DefaultPortCount <= 0 {
		provider.DefaultPortCount = 10
	}
	if provider.PortRangeStart <= 0 {
		provider.PortRangeStart = 10000
	}
	if provider.PortRangeEnd <= 0 {
		provider.PortRangeEnd = 65535
	}
	if provider.NetworkType == "" {
		provider.NetworkType = "nat_ipv4"
	}
	allowedNetworkTypes, err := providerModel.NormalizeAllowedNetworkTypes(provider.AllowedNetworkTypes)
	if err != nil {
		return nil, err
	}
	provider.AllowedNetworkTypes = allowedNetworkTypes
	fixedPorts, err := resources.NormalizeProviderFixedPorts(provider.FixedPorts, provider.DefaultPortCount)
	if err != nil {
		return nil, err
	}
	provider.FixedPorts = fixedPorts
	// 带宽配置默认值
	if provider.DefaultInboundBandwidth <= 0 {
		provider.DefaultInboundBandwidth = 300
	}
	if provider.DefaultOutboundBandwidth <= 0 {
		provider.DefaultOutboundBandwidth = 300
	}
	if provider.MaxInboundBandwidth <= 0 {
		provider.MaxInboundBandwidth = 1000
	}
	if provider.MaxOutboundBandwidth <= 0 {
		provider.MaxOutboundBandwidth = 1000
	}
	// 流量限制默认值：1TB
	if provider.MaxTraffic <= 0 {
		provider.MaxTraffic = 1048576 // 1TB = 1048576MB
	}
	// 流量统计控制默认值：不启用
	// EnableTrafficControl字段由数据库默认值处理（default:false），这里不需要手动设置
	// 流量统计模式默认值
	if provider.TrafficCountMode == "" {
		provider.TrafficCountMode = "both" // 默认双向统计
	}
	// 流量计费倍率默认值
	if provider.TrafficMultiplier == 0 {
		provider.TrafficMultiplier = 1.0 // 默认1.0倍
	}
	// 流量采集间隔验证：最大不超过5分钟（300秒），因为数据聚合精度为5分钟
	if req.TrafficCollectInterval > 300 {
		return nil, fmt.Errorf("流量采集间隔不能超过300秒（5分钟），当前值: %d秒", req.TrafficCollectInterval)
	}
	provider.IPv4PortMappingMethod, provider.IPv6PortMappingMethod = utils.NormalizeProviderPortMappingMethods(
		provider.Type, provider.NetworkType, provider.IPv4PortMappingMethod, provider.IPv6PortMappingMethod)
	// SSH超时默认值
	if provider.SSHConnectTimeout <= 0 {
		provider.SSHConnectTimeout = 30 // 默认30秒连接超时
	}
	if provider.SSHExecuteTimeout <= 0 {
		provider.SSHExecuteTimeout = 300 // 默认300秒执行超时
	}
	if provider.ProxyHTTPPort <= 0 {
		provider.ProxyHTTPPort = 80
	}
	if provider.ProxyHTTPSPort <= 0 {
		provider.ProxyHTTPSPort = 443
	}
	if !provider.ProxyEnableHTTP && !provider.ProxyEnableHTTPS {
		provider.ProxyEnableHTTP = true
	}
	if provider.VNCBasePort <= 0 {
		provider.VNCBasePort = 5900
	}
	// 容器特殊配置默认值（仅 LXD/Incus 容器）
	if (provider.Type == "lxd" || provider.Type == "incus") && provider.ContainerCPUAllowance == "" {
		provider.ContainerCPUAllowance = "100%" // 默认100% CPU使用率
	}
	provider.NextAvailablePort = provider.PortRangeStart

	// 初始化流量重置时间
	now := time.Now()
	nextReset := trafficService.NextTrafficResetTime(provider.TrafficResetDay, now)
	provider.TrafficResetAt = &nextReset

	dbService := database.GetDatabaseService()
	if err := dbService.ExecuteTransaction(context.Background(), func(tx *gorm.DB) error {
		if err := tx.Create(&provider).Error; err != nil {
			return err
		}
		return syncProviderDomainConfig(tx, provider.ID, provider.EnableDomainBinding)
	}); err != nil {
		global.APP_LOG.Error("Provider创建失败",
			zap.String("name", utils.TruncateString(req.Name, 32)),
			zap.Error(err))
		return nil, err
	}

	global.APP_LOG.Info("Provider创建成功",
		zap.String("name", utils.TruncateString(req.Name, 32)),
		zap.String("type", req.Type),
		zap.String("endpoint", utils.TruncateString(req.Endpoint, 64)))

	// LXD/Incus 节点录入后的强制资源/存储同步可能执行远端命令，必须进入
	// 持久化任务池，避免创建请求等待数分钟或进程重启后丢失执行状态。
	if provider.ConnectionType == "ssh" && isLXDOrIncusProvider(provider.Type) {
		if taskUserID, err := resolveProviderTaskUserID(ownerAdminID); err != nil {
			global.APP_LOG.Warn("Provider已创建，但无法确定健康检查任务管理员", zap.Uint("providerID", provider.ID), zap.Error(err))
		} else if _, err := s.CreateHealthCheckTask(provider.ID, taskUserID, true); err != nil {
			global.APP_LOG.Warn("Provider已创建，但LXD/Incus资源同步任务入队失败，可在操作菜单中重试",
				zap.Uint("providerID", provider.ID), zap.Error(err))
		}
	}

	// 如果启用了实例发现模式，则在创建成功后执行实例发现和导入
	if req.DiscoverMode {
		// 解析导入实例的所有者用户ID
		taskUserID, ownerErr := resolveProviderTaskUserID(ownerAdminID)
		if ownerErr != nil {
			global.APP_LOG.Warn("Provider已创建，但无法确定导入实例所有者，实例同步未入队",
				zap.Uint("providerId", provider.ID), zap.Error(ownerErr))
			return &provider, nil
		}
		ownerUserID := taskUserID
		if req.ImportedInstanceOwner != nil && *req.ImportedInstanceOwner != "" {
			// 根据用户名查询用户ID
			var user struct {
				ID uint
			}
			if err := global.GetDB().Table("users").Select("id").Where("username = ?", *req.ImportedInstanceOwner).First(&user).Error; err != nil {
				global.APP_LOG.Warn("导入实例所有者用户不存在，使用默认管理员",
					zap.String("username", *req.ImportedInstanceOwner),
					zap.Error(err))
				// 保留上面解析出的当前/首个管理员作为安全默认值。
			} else {
				ownerUserID = user.ID
			}
		}
		provider.DiscoveryOwnerUserID = ownerUserID
		provider.DiscoveryAutoImport = req.AutoImport
		provider.DiscoveryAutoAdjust = req.AutoAdjustQuota
		if err := global.GetDB().Model(&provider).Updates(map[string]interface{}{
			"discovery_owner_user_id": ownerUserID,
			"discovery_auto_import":   req.AutoImport,
			"discovery_auto_adjust":   req.AutoAdjustQuota,
		}).Error; err != nil {
			global.APP_LOG.Warn("保存实例同步配置失败", zap.Uint("providerId", provider.ID), zap.Error(err))
		}

		if provider.ConnectionType == "agent" {
			// Agent 模式：Agent 尚未连接，延迟到 Agent 上线后再执行发现与导入。
			// 将发现参数写入 Provider 记录，由 AgentHub.Register 在 Agent 连接后触发。
			if err := global.GetDB().Model(&provider).Updates(map[string]interface{}{
				"pending_discovery": true,
			}).Error; err != nil {
				global.APP_LOG.Warn("设置Agent模式延迟发现标记失败",
					zap.Uint("providerId", provider.ID),
					zap.Error(err))
			} else {
				global.APP_LOG.Info("Agent模式Provider创建成功，实例发现将在Agent连接后自动执行",
					zap.String("provider", req.Name),
					zap.Uint("providerId", provider.ID),
					zap.Uint("ownerUserID", ownerUserID))
			}
		} else {
			// SSH/local 模式：立即创建持久化后台任务，避免裸 goroutine 丢失状态。
			global.APP_LOG.Info("Provider创建成功，实例同步任务准备入队",
				zap.String("provider", req.Name),
				zap.Uint("providerId", provider.ID),
				zap.Bool("autoImport", req.AutoImport),
				zap.Uint("ownerUserID", ownerUserID))

			if _, err := s.CreateInstanceSyncTask(provider.ID, taskUserID, InstanceSyncTaskOptions{
				AutoImport:      req.AutoImport,
				AutoAdjustQuota: req.AutoAdjustQuota,
				AdminUserID:     ownerUserID,
			}); err != nil {
				global.APP_LOG.Warn("Provider已创建，但实例同步任务入队失败，可在操作菜单中重试",
					zap.Uint("providerId", provider.ID), zap.Error(err))
			}
		}
	}

	return &provider, nil
}
