package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"oneclickvirt/constant"
	"oneclickvirt/global"
	adminModel "oneclickvirt/model/admin"
	providerModel "oneclickvirt/model/provider"
	systemModel "oneclickvirt/model/system"
	userModel "oneclickvirt/model/user"
	"oneclickvirt/provider"
	ipv6PoolService "oneclickvirt/service/ipv6pool"
	providerService "oneclickvirt/service/provider"
	"oneclickvirt/service/resources"
	"oneclickvirt/utils"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// validateProviderIPv6Network rejects configurations that the selected
// provider cannot materialize inside a guest. This runs before any provider
// connection or remote mutation, so an unsupported backend can never report a
// successful IPv6 instance while silently creating an IPv4-only guest.
func validateProviderIPv6Network(providerType, networkType string) error {
	if !utils.NetworkTypeHasIPv6(networkType) || ipv6PoolService.SupportsStaticIPv6(providerType) {
		return nil
	}
	return fmt.Errorf("Provider类型 %s 当前不支持实例IPv6网络配置；请选择支持静态IPv6分配的节点类型或改用IPv4网络类型", providerType)
}

func usesControllerIPv6Pool(providerType, networkType, ipv6PortMappingMethod string) bool {
	networkType = strings.ToLower(strings.TrimSpace(networkType))
	if networkType != "nat_ipv4_ipv6" && networkType != "dedicated_ipv4_ipv6" && networkType != "ipv6_only" {
		return false
	}
	// Incus/LXD keep the historical device_proxy/iptables modes as managed
	// host-public-IPv6 -> guest-ULA mappings. Selecting native is an explicit
	// request for a controller-owned public /128 attached through a routed NIC.
	return !utils.UsesManagedIPv6NAT(providerType, networkType, ipv6PortMappingMethod)
}

func requiresConfiguredIPv6Pool(providerType, networkType, ipv6PortMappingMethod string) bool {
	providerType = strings.ToLower(strings.TrimSpace(providerType))
	return (providerType == "incus" || providerType == "lxd") &&
		strings.EqualFold(strings.TrimSpace(networkType), "nat_ipv4_ipv6") &&
		strings.EqualFold(strings.TrimSpace(ipv6PortMappingMethod), "native")
}

// executeProviderCreation 阶段2: Provider创建实例 (30% -> 60%)，根据ExecutionRule自动选择API或SSH
func (s *Service) executeProviderCreation(ctx context.Context, task *adminModel.Task, instance *providerModel.Instance) error {
	global.APP_LOG.Debug("开始Provider创建实例阶段", zap.Uint("taskId", task.ID))

	// 检查上下文状态
	if ctx.Err() != nil {
		global.APP_LOG.Warn("Provider创建实例开始时上下文已取消", zap.Uint("taskId", task.ID), zap.Error(ctx.Err()))
		return ctx.Err()
	}

	// 解析任务数据获取创建实例所需的参数
	var taskReq adminModel.CreateInstanceTaskRequest

	if err := json.Unmarshal([]byte(task.TaskData), &taskReq); err != nil {
		err := fmt.Errorf("解析任务数据失败: %v", err)
		global.APP_LOG.Error("解析任务数据失败", zap.Uint("taskId", task.ID), zap.Error(err))
		return err
	}
	var redemptionTaskReq adminModel.CreateRedemptionInstanceTaskRequest
	redemptionTaskJSONErr := json.Unmarshal([]byte(task.TaskData), &redemptionTaskReq)
	isCopyMode := redemptionTaskJSONErr == nil && redemptionTaskReq.CreationMode == "copy" && redemptionTaskReq.SourceContainer != ""
	directCreate := taskReq.AdminDirect

	// 直接从数据库获取Provider配置（使用ProviderID而不是Name）
	// 可用性口径：标准节点看 active/partial，agent 节点仅看在线状态
	var dbProvider providerModel.Provider
	if err := global.GetDB().Where("id = ?", instance.ProviderID).First(&dbProvider).Error; err != nil {
		err := fmt.Errorf("Provider ID %d 不存在或不可用", instance.ProviderID)
		global.APP_LOG.Error("Provider不存在", zap.Uint("taskId", task.ID), zap.Uint("providerId", instance.ProviderID), zap.Error(err))
		return err
	}
	providerAvailable := (dbProvider.ConnectionType == "agent" && dbProvider.AgentStatus == "online") ||
		(dbProvider.ConnectionType != "agent" && (dbProvider.Status == "active" || dbProvider.Status == "partial"))
	if !providerAvailable {
		err := fmt.Errorf("Provider ID %d 不存在或不可用", instance.ProviderID)
		global.APP_LOG.Error("Provider不可用", zap.Uint("taskId", task.ID), zap.Uint("providerId", instance.ProviderID), zap.Error(err))
		return err
	}
	if !directCreate && taskReq.NetworkType != "" {
		if _, err := dbProvider.ResolveUserNetworkType(taskReq.NetworkType); err != nil {
			return err
		}
	}
	if taskReq.GpuEnabled && !dbProvider.GpuEnabled {
		return fmt.Errorf("请先在节点设置中启用GPU直通")
	}
	if (isCopyMode || taskReq.GpuEnabled) && utils.SupportsLXDContainerOptions(dbProvider.Type, instance.InstanceType) &&
		strings.EqualFold(strings.TrimSpace(dbProvider.ExecutionRule), "api_only") {
		return fmt.Errorf("容器复制和GPU直通需要 Agent 或 SSH 连接，请将节点执行方式改为自动或仅 SSH")
	}

	// 复制副本避免共享状态，立即创建Provider字段的本地副本
	localProviderID := dbProvider.ID
	localProviderName := dbProvider.Name
	localProviderType := dbProvider.Type
	localProviderIsFrozen := dbProvider.IsFrozen
	localProviderExpiresAt := dbProvider.ExpiresAt
	localProviderIPv4PortMappingMethod := dbProvider.IPv4PortMappingMethod
	localProviderIPv6PortMappingMethod := dbProvider.IPv6PortMappingMethod
	// Direct admin creation may explicitly override the provider default for
	// this instance (for example, request nat_ipv4_ipv6 on a provider whose
	// default is nat_ipv4).  The preparation phase stores that override on the
	// instance so resets and finalization can use the same effective network.
	// Keep the provider default only when the instance has no explicit value.
	localProviderNetworkType := effectiveInstanceNetworkType(instance.NetworkType, dbProvider.NetworkType)
	localProviderIPv4PortMappingMethod, localProviderIPv6PortMappingMethod = utils.NormalizeProviderPortMappingMethods(
		localProviderType, localProviderNetworkType, localProviderIPv4PortMappingMethod, localProviderIPv6PortMappingMethod)
	if err := validateProviderIPv6Network(localProviderType, localProviderNetworkType); err != nil {
		return err
	}

	// 检查Provider是否过期或冻结
	if localProviderIsFrozen {
		err := fmt.Errorf("Provider ID %d 已被冻结", localProviderID)
		global.APP_LOG.Error("Provider已冻结", zap.Uint("taskId", task.ID), zap.Uint("providerId", localProviderID))
		return err
	}

	if localProviderExpiresAt != nil && localProviderExpiresAt.Before(time.Now()) {
		err := fmt.Errorf("Provider ID %d 已过期", localProviderID)
		global.APP_LOG.Error("Provider已过期", zap.Uint("taskId", task.ID), zap.Uint("providerId", localProviderID), zap.Time("expiresAt", *localProviderExpiresAt))
		return err
	}

	// 实现实际的Provider操作逻辑（根据ExecutionRule使用API或SSH）
	// 首先尝试从ProviderService获取已连接的Provider实例（使用ID）
	providerSvc := providerService.GetProviderService()
	providerInstance, exists := providerSvc.GetProviderByID(instance.ProviderID)

	if !exists || !providerService.ProviderConnectionModeMatches(providerInstance, dbProvider) || !providerInstance.IsConnected() {
		// 缓存中不存在或连接已失效时，强制重载，避免命中 stale provider 导致 "not connected"
		global.APP_LOG.Debug("Provider未连接或连接失效，尝试重载",
			zap.Uint("providerId", localProviderID),
			zap.String("name", localProviderName),
			zap.Bool("exists", exists))

		if err := providerSvc.ReloadProvider(localProviderID); err != nil {
			global.APP_LOG.Warn("Provider重载失败，回退到动态加载",
				zap.Uint("providerId", localProviderID),
				zap.String("name", localProviderName),
				zap.Error(err))
			if loadErr := providerSvc.LoadProvider(dbProvider); loadErr != nil {
				global.APP_LOG.Error("动态加载Provider失败",
					zap.Uint("providerId", localProviderID),
					zap.String("name", localProviderName),
					zap.Error(loadErr))
				return fmt.Errorf("Provider ID %d 连接失败: %v", localProviderID, loadErr)
			}
		}

		// 重新获取Provider实例并确认连接状态
		providerInstance, exists = providerSvc.GetProviderByID(instance.ProviderID)
		if dbProvider.ConnectionType == "agent" && (!exists || !providerInstance.IsConnected()) {
			// Agent 连接可能在重载后短时间内重连，等待 Agent 重新建立 WebSocket 连接。
			// 30s 足够 agent 完成重连（WebSocket reconnect 通常是亚秒级）。
			agentWaitDeadline := time.Now().Add(30 * time.Second)
			for i := 0; ; i++ {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				providerInstance, exists = providerSvc.GetProviderByID(instance.ProviderID)
				if exists && providerInstance.IsConnected() {
					global.APP_LOG.Debug("Agent 连接已恢复",
						zap.Uint("providerId", localProviderID),
						zap.Int("waitIterations", i+1))
					break
				}
				if time.Now().After(agentWaitDeadline) {
					break
				}
				// 前 10 秒每 500ms 检查一次，之后每 2 秒检查一次
				delay := 500 * time.Millisecond
				if i >= 20 {
					delay = 2 * time.Second
				}
				select {
				case <-time.After(delay):
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
		if !exists || !providerService.ProviderConnectionModeMatches(providerInstance, dbProvider) || !providerInstance.IsConnected() {
			err := fmt.Errorf("Provider ID %d 连接后仍然不可用", localProviderID)
			global.APP_LOG.Error("Provider连接后仍然不可用",
				zap.Uint("taskId", task.ID),
				zap.Uint("providerId", localProviderID),
				zap.Bool("exists", exists))
			return err
		}
	}

	imageName := ""
	imageURL := ""
	useCDN := false
	cpuValue := ""
	memoryValue := ""
	diskValue := ""
	bandwidthSpeedMbps := 0
	userLevel := 0

	if isCopyMode {
		if !utils.SupportsContainerCopyProvider(localProviderType) {
			return fmt.Errorf("复制模式仅支持 LXD/Incus/Docker/Podman/Containerd/Orbstack 类型的节点")
		}
		if instance.InstanceType != "container" {
			return fmt.Errorf("复制模式仅支持容器实例")
		}
		if utils.UsesContainerRuntimePorts(localProviderType, instance.InstanceType) {
			if !utils.IsValidContainerRuntimeName(redemptionTaskReq.SourceContainer) {
				return fmt.Errorf("源容器名称格式无效")
			}
		} else if !utils.IsValidLXDInstanceName(redemptionTaskReq.SourceContainer) {
			return fmt.Errorf("源容器名称格式无效")
		}
		imageName = "copy:" + redemptionTaskReq.SourceContainer
		copyCPU, copyMemory, copyDisk, err := s.detectCopySourceResources(ctx, providerInstance, localProviderType, redemptionTaskReq.SourceContainer)
		if err != nil {
			return fmt.Errorf("复制模式获取源容器资源失败: %w", err)
		}
		resourceUsageUpdates := buildCopyResourceUsageUpdates(instance, copyCPU, copyMemory, copyDisk)
		instanceUpdates := buildCopyInstanceResourceUpdates(copyCPU, copyMemory, copyDisk)
		resourceService := &resources.ResourceService{}
		if err := global.GetDB().Transaction(func(tx *gorm.DB) error {
			if err := resourceService.RecordExistingInstanceResourceUsageInTx(tx, localProviderID, "container",
				resourceUsageUpdates.cpuDelta, resourceUsageUpdates.memoryDelta, resourceUsageUpdates.diskDelta); err != nil {
				return err
			}
			if len(instanceUpdates) == 0 {
				return nil
			}
			return tx.Model(instance).Updates(instanceUpdates).Error
		}); err != nil {
			return fmt.Errorf("复制模式记录源容器资源限制失败: %w", err)
		}
		if copyCPU > 0 {
			instance.CPU = copyCPU
		}
		if copyMemory > 0 {
			instance.Memory = copyMemory
		}
		if copyDisk > 0 {
			instance.Disk = copyDisk
		}
	} else if directCreate {
		imageName = taskReq.Image
		cpuValue = fmt.Sprintf("%d", taskReq.CPU)
		memoryValue = fmt.Sprintf("%dm", taskReq.Memory)
		if taskReq.DiskMB > 0 {
			if taskReq.DiskMB%1024 == 0 {
				diskValue = fmt.Sprintf("%dG", taskReq.DiskMB/1024)
			} else {
				diskValue = fmt.Sprintf("%dM", taskReq.DiskMB)
			}
		} else {
			diskValue = fmt.Sprintf("%dG", taskReq.Disk)
		}
		bandwidthSpeedMbps = taskReq.Bandwidth
		if task.UserID > 0 {
			var user userModel.User
			if err := global.GetDB().First(&user, task.UserID).Error; err != nil {
				err := fmt.Errorf("获取用户信息失败: %v", err)
				global.APP_LOG.Error("获取用户信息失败", zap.Uint("taskId", task.ID), zap.Uint("userID", task.UserID), zap.Error(err))
				return err
			}
			userLevel = user.Level
		}
		// 尝试从系统镜像表查匹配记录填充 imageURL/useCDN（管理端直连创建可能未传URL）
		// 传入架构以精确匹配，避免选中 arm64 镜像用于 amd64 Provider
		s.populateImageURLFromSystemImage(&imageURL, &useCDN, imageName, localProviderType, instance.InstanceType, dbProvider.Architecture, task.ID)
	} else {
		// 获取镜像名称
		var systemImage systemModel.SystemImage
		if err := global.GetDB().Where("id = ?", taskReq.ImageId).First(&systemImage).Error; err != nil {
			err := fmt.Errorf("获取镜像信息失败: %v", err)
			global.APP_LOG.Error("获取镜像信息失败", zap.Uint("taskId", task.ID), zap.Uint("imageId", taskReq.ImageId), zap.Error(err))
			return err
		}

		// 将规格ID转换为实际数值
		cpuSpec, err := constant.GetCPUSpecByID(taskReq.CPUId)
		if err != nil {
			err := fmt.Errorf("获取CPU规格失败: %v", err)
			global.APP_LOG.Error("获取CPU规格失败", zap.Uint("taskId", task.ID), zap.String("cpuId", taskReq.CPUId), zap.Error(err))
			return err
		}

		memorySpec, err := constant.GetMemorySpecByID(taskReq.MemoryId)
		if err != nil {
			err := fmt.Errorf("获取内存规格失败: %v", err)
			global.APP_LOG.Error("获取内存规格失败", zap.Uint("taskId", task.ID), zap.String("memoryId", taskReq.MemoryId), zap.Error(err))
			return err
		}

		diskSpec, err := constant.GetDiskSpecByID(taskReq.DiskId)
		if err != nil {
			err := fmt.Errorf("获取磁盘规格失败: %v", err)
			global.APP_LOG.Error("获取磁盘规格失败", zap.Uint("taskId", task.ID), zap.String("diskId", taskReq.DiskId), zap.Error(err))
			return err
		}

		bandwidthSpec, err := constant.GetBandwidthSpecByID(taskReq.BandwidthId)
		if err != nil {
			err := fmt.Errorf("获取带宽规格失败: %v", err)
			global.APP_LOG.Error("获取带宽规格失败", zap.Uint("taskId", task.ID), zap.String("bandwidthId", taskReq.BandwidthId), zap.Error(err))
			return err
		}

		// 获取用户等级信息，用于带宽限制配置
		var user userModel.User
		if err := global.GetDB().First(&user, task.UserID).Error; err != nil {
			err := fmt.Errorf("获取用户信息失败: %v", err)
			global.APP_LOG.Error("获取用户信息失败", zap.Uint("taskId", task.ID), zap.Uint("userID", task.UserID), zap.Error(err))
			return err
		}

		imageName = systemImage.Name
		imageURL = systemImage.URL
		useCDN = systemImage.UseCDN
		cpuValue = fmt.Sprintf("%d", cpuSpec.Cores)
		memoryValue = fmt.Sprintf("%dm", memorySpec.SizeMB)
		diskValue = fmt.Sprintf("%dm", diskSpec.SizeMB)
		bandwidthSpeedMbps = bandwidthSpec.SpeedMbps
		userLevel = user.Level

		global.APP_LOG.Debug("规格ID转换为实际数值",
			zap.Uint("taskId", task.ID),
			zap.String("cpuId", taskReq.CPUId), zap.Int("cpuCores", cpuSpec.Cores),
			zap.String("memoryId", taskReq.MemoryId), zap.Int("memorySizeMB", memorySpec.SizeMB),
			zap.String("diskId", taskReq.DiskId), zap.Int("diskSizeMB", diskSpec.SizeMB),
			zap.String("bandwidthId", taskReq.BandwidthId), zap.Int("bandwidthSpeedMbps", bandwidthSpec.SpeedMbps),
			zap.Int("userLevel", user.Level))
	}

	// 构建实例配置，使用实际数值而非ID
	instanceConfig := provider.InstanceConfig{
		Name:                 instance.Name,
		ContainerCreateToken: instance.ContainerCreateToken,
		Image:                imageName,
		CPU:                  cpuValue,
		Memory:               memoryValue,
		Disk:                 diskValue,
		InstanceType:         instance.InstanceType,
		ImageURL:             imageURL, // 镜像URL用于下载
		UseCDN:               useCDN,   // 传递CDN加速配置（仅GitHub链接启用）
		Metadata: map[string]string{
			"user_level":               fmt.Sprintf("%d", userLevel),          // 用户等级，用于带宽限制配置
			"bandwidth_spec":           fmt.Sprintf("%d", bandwidthSpeedMbps), // 用户选择的带宽规格
			"connection_type":          dbProvider.ConnectionType,             // Web Console/Agent 隧道选择实际控制连接
			"ipv4_port_mapping_method": localProviderIPv4PortMappingMethod,    // IPv4端口映射方式（从Provider配置获取）
			"ipv6_port_mapping_method": localProviderIPv6PortMappingMethod,    // IPv6端口映射方式（从Provider配置获取）
			"network_type":             localProviderNetworkType,              // 网络配置类型：nat_ipv4, nat_ipv4_ipv6, dedicated_ipv4, dedicated_ipv4_ipv6, ipv6_only
			"instance_id":              fmt.Sprintf("%d", instance.ID),        // 实例ID，用于端口分配
			"provider_id":              fmt.Sprintf("%d", localProviderID),    // Provider ID，用于端口区间分配
			"password":                 instance.Password,                     // 供cloud-init或Provider脚本设置初始密码
		},
	}

	// LXD/Incus 的容器实例支持高级容器参数；Docker 家族 GPU 采用 best-effort 运行参数。
	supportsLXDContainerOptions := utils.SupportsLXDContainerOptions(localProviderType, instance.InstanceType)
	supportsContainerGPU := utils.SupportsContainerGPUProvider(localProviderType, instance.InstanceType)
	if supportsLXDContainerOptions {
		instanceConfig.Privileged = boolPtr(dbProvider.ContainerPrivileged)
		instanceConfig.AllowNesting = boolPtr(dbProvider.ContainerAllowNesting)
		instanceConfig.EnableLXCFS = boolPtr(dbProvider.ContainerEnableLXCFS)
		instanceConfig.CPUAllowance = stringPtr(dbProvider.ContainerCPUAllowance)
		instanceConfig.MemorySwap = boolPtr(dbProvider.ContainerMemorySwap)
		instanceConfig.MaxProcesses = intPtr(dbProvider.ContainerMaxProcesses)
		instanceConfig.DiskIOLimit = stringPtr(dbProvider.ContainerDiskIOLimit)
	}
	if strings.EqualFold(instance.InstanceType, "vm") {
		instanceConfig.ReadIOLimit = stringPtr(dbProvider.VMReadIOLimit)
		instanceConfig.WriteIOLimit = stringPtr(dbProvider.VMWriteIOLimit)
	} else {
		instanceConfig.ReadIOLimit = stringPtr(dbProvider.ContainerReadIOLimit)
		instanceConfig.WriteIOLimit = stringPtr(dbProvider.ContainerWriteIOLimit)
	}
	if supportsContainerGPU && dbProvider.GpuEnabled {
		instanceConfig.GpuEnabled = instance.GpuEnabled
		instanceConfig.GpuDeviceIds = instance.GpuDeviceIds
	}

	// 复制模式处理（CreateRedemptionInstanceTaskRequest 传入）
	if isCopyMode {
		instanceConfig.CopyMode = true
		instanceConfig.CopySourceName = redemptionTaskReq.SourceContainer
		// 复制模式下，GPU配置也从任务请求中获取（覆盖Provider默认值）
		if supportsContainerGPU && dbProvider.GpuEnabled {
			instanceConfig.GpuEnabled = redemptionTaskReq.GpuEnabled
			instanceConfig.GpuDeviceIds = redemptionTaskReq.GpuDeviceIds
		}
	} else if redemptionTaskJSONErr == nil && redemptionTaskReq.GpuEnabled {
		// 标准模式下，如果兑换码任务请求中指定了GPU配置，覆盖Provider默认值
		if supportsContainerGPU && dbProvider.GpuEnabled {
			instanceConfig.GpuEnabled = redemptionTaskReq.GpuEnabled
			instanceConfig.GpuDeviceIds = redemptionTaskReq.GpuDeviceIds
		}
	} else if taskReq.GpuEnabled {
		// 标准模式下（普通用户创建），如果任务请求中指定了GPU配置，覆盖Provider默认值
		if supportsContainerGPU && dbProvider.GpuEnabled {
			instanceConfig.GpuEnabled = taskReq.GpuEnabled
			instanceConfig.GpuDeviceIds = taskReq.GpuDeviceIds
		}
	}

	// 预分配端口映射（所有Provider类型都需要）
	portMappingService := &resources.PortMappingService{}

	// 对于 dedicated_ipv4/dedicated_ipv4_ipv6 类型，尝试从IP池分配地址
	// 如果池中有可用地址，则预设给实例并通过metadata传递给创建逻辑
	if localProviderNetworkType == "dedicated_ipv4" || localProviderNetworkType == "dedicated_ipv4_ipv6" {
		var allocatedIP string
		allocErr := global.GetDB().Transaction(func(tx *gorm.DB) error {
			var entry struct {
				ID      uint
				Address string
			}
			rawSQL := `SELECT id, address FROM provider_ipv4_pools
			           WHERE provider_id = ? AND is_allocated = 0 AND deleted_at IS NULL
			           ORDER BY id ASC LIMIT 1 FOR UPDATE`
			if err := tx.Raw(rawSQL, localProviderID).Scan(&entry).Error; err != nil {
				return fmt.Errorf("查询可用IPv4地址失败: %w", err)
			}
			if entry.ID == 0 {
				return fmt.Errorf("地址池已耗尽，没有可用的IPv4地址")
			}
			if err := tx.Exec(
				`UPDATE provider_ipv4_pools SET is_allocated = 1, instance_id = ?, updated_at = NOW() WHERE id = ? AND is_allocated = 0`,
				instance.ID, entry.ID,
			).Error; err != nil {
				return fmt.Errorf("分配IPv4地址失败: %w", err)
			}
			allocatedIP = entry.Address
			return nil
		})
		if allocErr == nil && allocatedIP != "" {
			instanceConfig.Metadata["static_ipv4"] = allocatedIP
			// 预先写入公网IP（方便未启动实例时展示，finalize阶段会校验更新）
			if dbErr := global.GetDB().Model(instance).Update("public_ip", allocatedIP).Error; dbErr != nil {
				global.APP_LOG.Warn("预设实例public_ip失败",
					zap.Uint("taskId", task.ID),
					zap.Uint("instanceId", instance.ID),
					zap.Error(dbErr))
			}
			global.APP_LOG.Debug("从 IPv4 池分配地址成功",
				zap.Uint("taskId", task.ID),
				zap.Uint("instanceId", instance.ID),
				zap.String("allocatedIP", allocatedIP))
		} else if allocErr != nil {
			// Dedicated IPv4 modes cannot silently fall back to the managed
			// bridge/DHCP address. Doing so advertises an independent endpoint while
			// creating a private guest (and may leave a long-running half-configured
			// task). Fail before any remote provider mutation; NAT modes retain the
			// normal bridge fallback.
			if localProviderNetworkType == "dedicated_ipv4" || localProviderNetworkType == "dedicated_ipv4_ipv6" {
				return fmt.Errorf("独立IPv4网络需要已配置且可用的IPv4地址池: %w", allocErr)
			}
			global.APP_LOG.Warn("未能从 IPv4 池分配地址（池未配置或已耗尽），继续创建",
				zap.Uint("taskId", task.ID),
				zap.Uint("instanceId", instance.ID),
				zap.Error(allocErr))
		}
	}

	// Allocate a configured IPv6 address before any remote provider call. The
	// selected address is passed through metadata; no SSH/API work is held in a
	// database transaction. Incus/LXD dual-stack device_proxy/iptables modes
	// deliberately keep the guest on a ULA bridge and expose the node's public
	// IPv6. Their native mode instead consumes a public controller allocation.
	if usesControllerIPv6Pool(localProviderType, localProviderNetworkType, localProviderIPv6PortMappingMethod) {
		poolService := ipv6PoolService.NewService()
		nodeFileConfigured := strings.TrimSpace(dbProvider.IPv6AddressFilePath) != ""
		// When a node-side file is configured, synchronize it exactly once before
		// allocation. A configured file is an explicit source of truth; stale
		// controller entries must not silently be used when it cannot be read.
		if nodeFileConfigured {
			if _, syncErr := poolService.SyncProviderFile(ctx, localProviderID); syncErr != nil {
				return fmt.Errorf("同步节点IPv6地址文件失败: %w", syncErr)
			}
		}
		hasConfiguredPool, poolErr := poolService.HasConfiguredPool(localProviderID)
		if poolErr != nil {
			return fmt.Errorf("检查IPv6地址池失败: %w", poolErr)
		}
		// An empty configured node file is an explicit empty pool, not permission
		// to fall back to an unmanaged provider-selected address.
		hasConfiguredPool = hasConfiguredPool || nodeFileConfigured
		if requiresConfiguredIPv6Pool(localProviderType, localProviderNetworkType, localProviderIPv6PortMappingMethod) && !hasConfiguredPool {
			return fmt.Errorf("Incus/LXD NAT IPv4 + 独立IPv6的native模式需要已配置且可用的IPv6地址池或节点地址文件")
		}
		if ipv6PoolService.RequiresRoutedStaticIPv6(localProviderType) && !hasConfiguredPool {
			return fmt.Errorf("Provider类型 %s 的IPv6网络必须使用已启用的IPv6隧道路由地址池；请先在节点IPv6隧道面板创建并启用路由前缀", localProviderType)
		}
		if hasConfiguredPool && !ipv6PoolService.SupportsStaticIPv6(localProviderType) {
			return fmt.Errorf("Provider类型 %s 当前网络后端不支持控制面静态IPv6分配；QEMU/KubeVirt等环境需要可声明静态地址的CNI或网桥", localProviderType)
		}
		allocatedIPv6 := ""
		var allocErr error
		if hasConfiguredPool {
			allocatedIPv6, allocErr = poolService.AllocateIPv6AddressContext(ctx, localProviderID, instance.ID)
		}
		if allocErr == nil && allocatedIPv6 != "" {
			instanceConfig.Metadata["static_ipv6"] = allocatedIPv6
			releaseAllocatedIPv6 := func(cause error) error {
				if releaseErr := poolService.ReleaseIPv6(instance.ID); releaseErr != nil {
					global.APP_LOG.Error("创建前校验失败后释放IPv6地址失败", zap.Uint("instanceId", instance.ID), zap.Error(releaseErr))
				}
				return cause
			}
			// This is a single bounded join after allocation, not a per-provider
			// probe. Native pools intentionally leave the routed fields empty.
			allocationMetadata, metadataErr := poolService.GetAllocationMetadata(localProviderID, instance.ID)
			if metadataErr != nil {
				return releaseAllocatedIPv6(fmt.Errorf("读取已分配IPv6路由信息失败: %w", metadataErr))
			}
			if allocationMetadata.Address != "" && allocationMetadata.Address != allocatedIPv6 {
				return releaseAllocatedIPv6(fmt.Errorf("已分配IPv6地址与路由元数据不一致"))
			}
			if ipv6PoolService.RequiresRoutedStaticIPv6(localProviderType) && strings.TrimSpace(allocationMetadata.CIDR) == "" {
				return releaseAllocatedIPv6(fmt.Errorf("Provider类型 %s 需要隧道路由IPv6前缀、网关和网桥，当前IPv6地址池不是隧道地址池", localProviderType))
			}
			if allocationMetadata.CIDR != "" {
				instanceConfig.Metadata["static_ipv6_cidr"] = allocationMetadata.CIDR
				instanceConfig.Metadata["static_ipv6_gateway"] = allocationMetadata.Gateway
				instanceConfig.Metadata["static_ipv6_bridge"] = allocationMetadata.Bridge
				instanceConfig.Metadata["static_ipv6_tunnel_id"] = strconv.FormatUint(uint64(allocationMetadata.TunnelID), 10)
				instanceConfig.Metadata["static_ipv6_tunnel_interface"] = allocationMetadata.TunnelInterface
				instanceConfig.Metadata["static_ipv6_network"] = allocationMetadata.CIDR
			}
			if dbErr := global.GetDB().Model(instance).Update("public_ipv6", allocatedIPv6).Error; dbErr != nil {
				global.APP_LOG.Warn("预设实例public_ipv6失败", zap.Uint("taskId", task.ID), zap.Uint("instanceId", instance.ID), zap.Error(dbErr))
			}
			global.APP_LOG.Debug("从 IPv6 池分配地址成功", zap.Uint("taskId", task.ID), zap.Uint("instanceId", instance.ID), zap.String("allocatedIPv6", allocatedIPv6))
		} else if allocErr != nil {
			// Explicit pools fail closed. Falling back here would leak a different
			// node-assigned address and desynchronize controller state.
			return fmt.Errorf("IPv6地址池已配置但无法分配地址: %w", allocErr)
		}
	}

	// Agent controller mappings reserve only the controller listen ports here.
	// The runtime does not exist yet, so its private target address can only be
	// resolved and activated in the post-create phase.
	deferControllerMappings := dbProvider.ConnectionType == "agent" && strings.TrimSpace(dbProvider.PortIP) == ""
	var portAllocationErr error
	if deferControllerMappings {
		portAllocationErr = portMappingService.ReserveDefaultPortMappingsForCreate(ctx, instance.ID, localProviderID, localProviderNetworkType)
	} else {
		portAllocationErr = portMappingService.CreateDefaultPortMappings(instance.ID, localProviderID)
	}
	if portAllocationErr != nil {
		global.APP_LOG.Warn("预分配端口映射失败",
			zap.Uint("taskId", task.ID),
			zap.Uint("instanceId", instance.ID),
			zap.Error(portAllocationErr))
		// 对于容器类Provider（docker/podman/containerd/orbstack），端口映射通过 -p 标志在容器创建时建立，
		// 预分配失败意味着容器将无任何端口映射，继续创建会产生无法访问的僵尸实例，必须立即终止任务。
		if utils.UsesContainerRuntimePorts(localProviderType, instance.InstanceType) {
			return fmt.Errorf("容器类Provider端口映射预分配失败，无法继续创建实例: %v", portAllocationErr)
		}
	} else {
		// 获取已分配的端口映射。创建阶段实例仍是 creating，不能使用面向用户操作的
		// GetInstancePortMappings，否则 busy-state 校验会拒绝读取刚预分配的端口。
		portMappings, err := portMappingService.GetActivePortMappingsForInstance(instance.ID)
		if err != nil {
			global.APP_LOG.Warn("获取端口映射失败",
				zap.Uint("taskId", task.ID),
				zap.Uint("instanceId", instance.ID),
				zap.Error(err))
		} else {
			// 对于容器类Provider（docker/podman/containerd/orbstack/kubevirt container），
			// 将端口映射信息写入实例配置，作为运行时端口参数。QEMU/KubeVirt VM 则消费
			// ssh/start/end 三个位置参数。LXD/Incus/Proxmox 通过其他机制管理端口，无需此步骤。
			if applyPreallocatedPortMappingsToConfig(&instanceConfig, localProviderType, instance.InstanceType, portMappings) == "container_runtime" {

				global.APP_LOG.Debug("容器端口映射预分配成功",
					zap.Uint("taskId", task.ID),
					zap.Uint("instanceId", instance.ID),
					zap.String("providerType", localProviderType),
					zap.Int("portCount", len(instanceConfig.Ports)),
					zap.Strings("ports", instanceConfig.Ports))
			} else if len(instanceConfig.Ports) == 3 && utils.UsesVMPositionalPorts(localProviderType, instance.InstanceType) {
				global.APP_LOG.Debug("QEMU/KubeVirt端口映射预分配成功",
					zap.Uint("taskId", task.ID),
					zap.Uint("instanceId", instance.ID),
					zap.String("providerType", localProviderType),
					zap.Strings("ports", instanceConfig.Ports))
			} else {
				// 对于LXD等其他Provider，端口映射信息已保存在数据库中，将在实例创建时读取
				global.APP_LOG.Debug("端口映射预分配成功",
					zap.Uint("taskId", task.ID),
					zap.Uint("instanceId", instance.ID),
					zap.String("providerType", localProviderType),
					zap.Int("portCount", len(portMappings)))
			}
		}
	}

	// 调用Provider创建实例（API或SSH，取决于Provider的ExecutionRule配置）
	// 创建进度回调函数，与任务系统集成
	progressCallback := func(percentage int, message string) {
		if percentage < 0 {
			percentage = 0
		} else if percentage > 100 {
			percentage = 100
		}

		// 将Provider内部进度（0-100）映射到任务进度（30-70）
		// Provider进度占用40%的总进度空间
		adjustedPercentage := 30 + (percentage * 40 / 100)

		progressMessage := strings.TrimSpace(message)
		if progressMessage == "" || !strings.HasPrefix(progressMessage, "step.") {
			if progressMessage != "" {
				global.APP_LOG.Debug("Provider创建进度消息已标准化",
					zap.Uint("taskId", task.ID),
					zap.Uint("providerId", localProviderID),
					zap.String("providerType", localProviderType),
					zap.Int("providerProgress", percentage),
					zap.String("rawMessage", progressMessage))
			}
			progressMessage = fmt.Sprintf("step.providerCreateProgress:%d", percentage)
		}

		s.updateTaskProgress(task.ID, adjustedPercentage, progressMessage)
	}

	global.APP_LOG.Debug("准备调用Provider创建实例方法",
		zap.Uint("taskId", task.ID),
		zap.String("instanceName", instance.Name),
		zap.String("providerName", localProviderName),
		zap.String("providerType", localProviderType))

	// 使用带进度的创建方法
	global.APP_LOG.Debug("开始调用CreateInstanceWithProgress",
		zap.Uint("taskId", task.ID),
		zap.String("instanceName", instance.Name))

	if err := providerInstance.CreateInstanceWithProgress(ctx, instanceConfig, progressCallback); err != nil {
		err := fmt.Errorf("Provider创建实例失败: %v", err)
		utils.AppendTaskError(task.ID, 70, "step.providerCreateFailed", err)
		global.APP_LOG.Error("Provider创建实例失败", zap.Uint("taskId", task.ID), zap.Error(err))
		return err
	}

	if err := provider.ConfigureDedicatedIPv4(ctx, providerInstance, instanceConfig); err != nil {
		return err
	}

	global.APP_LOG.Info("Provider创建实例成功", zap.Uint("taskId", task.ID), zap.String("instanceName", instance.Name))

	if strings.TrimSpace(instance.ProviderVMID) == "" {
		// A provider with a native runtime identifier (notably PVE VMID/CTID)
		// may have persisted it during creation. Keep the generic name fallback
		// conditional so it cannot overwrite that authoritative value.
		result := global.GetDB().Model(instance).
			Where("provider_vm_id IS NULL OR provider_vm_id = ''").
			Update("provider_vm_id", instance.Name)
		if result.Error != nil {
			global.APP_LOG.Warn("写入实例远端ID失败",
				zap.Uint("taskId", task.ID),
				zap.Uint("instanceId", instance.ID),
				zap.String("providerInstanceId", instance.Name),
				zap.Error(result.Error))
		} else if result.RowsAffected > 0 {
			instance.ProviderVMID = instance.Name
		}
	}

	// 更新进度到70%
	s.updateTaskProgress(task.ID, 70, "step.providerCreateSuccess")

	return nil
}

func (s *Service) detectCopySourceResources(ctx context.Context, providerInstance provider.Provider, providerType, sourceName string) (int, int64, int64, error) {
	if utils.IsDockerFamilyProvider(providerType) {
		cli := "docker"
		switch providerType {
		case "podman":
			cli = "podman"
		case "containerd":
			cli = "nerdctl"
		case "orbstack":
			cli = "docker"
		}
		quotedSourceName := shellSingleQuote(sourceName)
		cmd := fmt.Sprintf(`nano="$(%s inspect %s --format '{{.HostConfig.NanoCpus}}' 2>/dev/null || true)"; cpuset="$(%s inspect %s --format '{{.HostConfig.CpusetCpus}}' 2>/dev/null || true)"; memory_bytes="$(%s inspect %s --format '{{.HostConfig.Memory}}' 2>/dev/null || true)"; disk="$(%s inspect %s --format '{{index .HostConfig.StorageOpt "size"}}' 2>/dev/null || true)"; cpu=""; if [ -n "$nano" ] && [ "$nano" != "<no value>" ] && [ "$nano" -gt 0 ] 2>/dev/null; then cpu=$(( (nano + 999999999) / 1000000000 )); else cpu="$cpuset"; fi; memory=""; if [ -n "$memory_bytes" ] && [ "$memory_bytes" != "<no value>" ] && [ "$memory_bytes" -gt 0 ] 2>/dev/null; then memory=$(( (memory_bytes + 1048575) / 1048576 ))m; fi; printf 'cpu=%%s\nmemory=%%s\ndisk=%%s\n' "$cpu" "$memory" "$disk"`,
			cli, quotedSourceName, cli, quotedSourceName, cli, quotedSourceName, cli, quotedSourceName)
		output, err := providerInstance.ExecuteSSHCommand(ctx, cmd)
		if err != nil {
			return 0, 0, 0, err
		}
		var cpu int
		var memory, disk int64
		for _, line := range strings.Split(output, "\n") {
			key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
			if !ok {
				continue
			}
			switch key {
			case "cpu":
				cpu = parseCopyCPUValue(value)
			case "memory":
				memory = parseCopySizeToMB(value)
			case "disk":
				disk = parseCopySizeToMB(value)
			}
		}
		return cpu, memory, disk, nil
	}

	cli := "lxc"
	if providerType == "incus" {
		cli = "incus"
	}
	quotedSourceName := shellSingleQuote(sourceName)
	cmd := fmt.Sprintf(`cpu="$(%s config get %s limits.cpu 2>/dev/null || true)"; memory="$(%s config get %s limits.memory 2>/dev/null || true)"; disk="$(%s config device get %s root size 2>/dev/null || true)"; if [ -z "$disk" ]; then disk="$(%s config device get %s root limits.max 2>/dev/null || true)"; fi; printf 'cpu=%%s\nmemory=%%s\ndisk=%%s\n' "$cpu" "$memory" "$disk"`,
		cli, quotedSourceName, cli, quotedSourceName, cli, quotedSourceName, cli, quotedSourceName)
	output, err := providerInstance.ExecuteSSHCommand(ctx, cmd)
	if err != nil {
		return 0, 0, 0, err
	}
	var cpu int
	var memory, disk int64
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch key {
		case "cpu":
			cpu = parseCopyCPUValue(value)
		case "memory":
			memory = parseCopySizeToMB(value)
		case "disk":
			disk = parseCopySizeToMB(value)
		}
	}
	return cpu, memory, disk, nil
}

func applyPreallocatedPortMappingsToConfig(instanceConfig *provider.InstanceConfig, providerType, instanceType string, portMappings []providerModel.Port) string {
	if instanceConfig == nil || len(portMappings) == 0 {
		return ""
	}
	if utils.UsesContainerRuntimePorts(providerType, instanceType) {
		instanceConfig.Ports = buildContainerRuntimePorts(portMappings)
		return "container_runtime"
	}
	if utils.UsesVMPositionalPorts(providerType, instanceType) {
		instanceConfig.Ports = buildVMPositionalPorts(portMappings)
		return "vm_positional"
	}
	return ""
}

func buildContainerRuntimePorts(portMappings []providerModel.Port) []string {
	ports := make([]string, 0, len(portMappings))
	for _, port := range portMappings {
		if port.MappingType == "controller" || port.HostPort <= 0 || port.GuestPort <= 0 {
			continue
		}
		protocol := strings.ToLower(strings.TrimSpace(port.Protocol))
		switch protocol {
		case "both", "":
			ports = append(ports,
				fmt.Sprintf("0.0.0.0:%d:%d/tcp", port.HostPort, port.GuestPort),
				fmt.Sprintf("0.0.0.0:%d:%d/udp", port.HostPort, port.GuestPort))
		default:
			ports = append(ports, fmt.Sprintf("0.0.0.0:%d:%d/%s", port.HostPort, port.GuestPort, protocol))
		}
	}
	return ports
}

func buildVMPositionalPorts(portMappings []providerModel.Port) []string {
	var sshPort, startPort, endPort int
	for _, port := range portMappings {
		if port.MappingType == "controller" || port.HostPort <= 0 {
			continue
		}
		if port.IsSSH {
			sshPort = port.HostPort
			continue
		}
		if startPort == 0 || port.HostPort < startPort {
			startPort = port.HostPort
		}
		if port.HostPort > endPort {
			endPort = port.HostPort
		}
	}
	if sshPort <= 0 {
		return nil
	}
	if startPort == 0 {
		startPort = sshPort
	}
	if endPort == 0 {
		endPort = startPort
	}
	return []string{
		fmt.Sprintf("%d", sshPort),
		fmt.Sprintf("%d", startPort),
		fmt.Sprintf("%d", endPort),
	}
}

type copyResourceUsageUpdates struct {
	cpuDelta    int
	memoryDelta int64
	diskDelta   int64
}

func buildCopyResourceUsageUpdates(instance *providerModel.Instance, cpu int, memory, disk int64) copyResourceUsageUpdates {
	return copyResourceUsageUpdates{
		cpuDelta:    positiveIntResourceDelta(cpu, instance.CPU),
		memoryDelta: positiveInt64ResourceDelta(memory, instance.Memory),
		diskDelta:   positiveInt64ResourceDelta(disk, instance.Disk),
	}
}

func buildCopyInstanceResourceUpdates(cpu int, memory, disk int64) map[string]interface{} {
	updates := make(map[string]interface{}, 3)
	if cpu > 0 {
		updates["cpu"] = cpu
	}
	if memory > 0 {
		updates["memory"] = memory
	}
	if disk > 0 {
		updates["disk"] = disk
	}
	return updates
}

func positiveIntResourceDelta(newValue, oldValue int) int {
	if newValue <= 0 || newValue <= oldValue {
		return 0
	}
	return newValue - oldValue
}

func positiveInt64ResourceDelta(newValue, oldValue int64) int64 {
	if newValue <= 0 || newValue <= oldValue {
		return 0
	}
	return newValue - oldValue
}

func parseCopyCPUValue(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if n, err := strconv.Atoi(raw); err == nil && n > 0 {
		return n
	}
	total := 0
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if start, end, ok := strings.Cut(part, "-"); ok {
			a, aErr := strconv.Atoi(strings.TrimSpace(start))
			b, bErr := strconv.Atoi(strings.TrimSpace(end))
			if aErr == nil && bErr == nil && b >= a {
				total += b - a + 1
			}
			continue
		}
		if _, err := strconv.Atoi(part); err == nil {
			total++
		}
	}
	return total
}

func parseCopySizeToMB(raw string) int64 {
	value := strings.TrimSpace(strings.ToLower(raw))
	if value == "" {
		return 0
	}
	value = strings.TrimSuffix(value, "bytes")
	value = strings.TrimSuffix(value, "byte")
	multiplier := float64(1)
	suffixes := []struct {
		suffix string
		mul    float64
	}{
		{"tib", 1024 * 1024},
		{"tb", 1000 * 1000},
		{"gib", 1024},
		{"gb", 1000},
		{"mib", 1},
		{"mb", 1},
		{"kib", 1.0 / 1024},
		{"kb", 1.0 / 1000},
		{"ti", 1024 * 1024},
		{"t", 1024 * 1024},
		{"gi", 1024},
		{"g", 1024},
		{"mi", 1},
		{"m", 1},
	}
	for _, item := range suffixes {
		if strings.HasSuffix(value, item.suffix) {
			value = strings.TrimSpace(strings.TrimSuffix(value, item.suffix))
			multiplier = item.mul
			break
		}
	}
	number, err := strconv.ParseFloat(value, 64)
	if err != nil || number <= 0 {
		return 0
	}
	return int64(math.Ceil(number * multiplier))
}

// populateImageURLFromSystemImage 从系统镜像表查找匹配记录，填充 ImageURL/UseCDN。
// 用于 admin 直连创建（directCreate）场景：此时 ImageURL 未由用户传入，
// 尝试按镜像名+provider类型+实例类型+架构匹配系统镜像，若匹配成功则自动填充下载信息。
// 匹配策略（按优先级依次回退）：
//  1. 精确匹配 name
//  2. osType 精确 + osVersion 前缀 + architecture 匹配
//  3. osType 精确 + osVersion 前缀（忽略架构）
//  4. osType 精确 + architecture 匹配
//  5. osType 精确（忽略架构和版本）
//  6. 模糊匹配（name 或 osType 包含镜像名片段）
func (s *Service) populateImageURLFromSystemImage(imageURL *string, useCDN *bool, imageName, providerType, instanceType, architecture string, taskID uint) {
	// 如果已有 imageURL，不覆盖
	if *imageURL != "" {
		return
	}
	if imageName == "" {
		return
	}

	imageLower := strings.ToLower(imageName)

	// 从镜像名中提取 OS 名称和版本（如 "debian:12" → osName="debian", osVer="12"）
	osName := imageLower
	osVer := ""
	if idx := strings.IndexAny(imageLower, ":/"); idx > 0 {
		osName = imageLower[:idx]
		osVer = strings.TrimLeft(imageLower[idx+1:], "vV") // trim "v" prefix from version
	}

	var sysImg systemModel.SystemImage
	imageProviderTypes := utils.SystemImageProviderTypeCandidates(providerType)
	if len(imageProviderTypes) == 0 {
		return
	}
	newImageQuery := func(withArch bool) *gorm.DB {
		query := global.GetDB().Model(&systemModel.SystemImage{}).
			Where("provider_type IN ? AND instance_type = ? AND status = ?", imageProviderTypes, instanceType, "active")
		if withArch && architecture != "" {
			query = query.Where("architecture = ?", architecture)
		}
		return query.Order(clause.Expr{SQL: "CASE WHEN provider_type = ? THEN 0 ELSE 1 END", Vars: []interface{}{imageProviderTypes[0]}})
	}

	// 策略 1: 按 name 精确匹配，优先约束架构，避免多架构同名镜像串用。
	err := gorm.ErrRecordNotFound
	if architecture != "" {
		err = newImageQuery(true).Where("LOWER(name) = ?", imageLower).Order("created_at DESC").First(&sysImg).Error
	}
	if err != nil {
		err = newImageQuery(false).Where("LOWER(name) = ?", imageLower).Order("created_at DESC").First(&sysImg).Error
	}
	if err != nil {
		// 策略 2: 按 osType 精确 + osVersion 前缀 + architecture 匹配
		if osVer != "" && architecture != "" {
			err = newImageQuery(true).
				Where("LOWER(os_type) = ? AND LOWER(os_version) LIKE ?", osName, osVer+"%").
				Order("created_at DESC").
				First(&sysImg).Error
		}
		// 策略 2b: 按 osType 精确 + osVersion 前缀（忽略架构）
		if err != nil && osVer != "" {
			err = newImageQuery(false).
				Where("LOWER(os_type) = ? AND LOWER(os_version) LIKE ?", osName, osVer+"%").
				Order("created_at DESC").
				First(&sysImg).Error
		}
		// 策略 3: 按 osType 精确 + architecture 匹配
		if err != nil && architecture != "" {
			err = newImageQuery(true).
				Where("LOWER(os_type) = ?", osName).
				Order("created_at DESC").
				First(&sysImg).Error
		}
		// 策略 3b: 按 osType 精确（忽略架构和版本）
		if err != nil {
			err = newImageQuery(false).
				Where("LOWER(os_type) = ?", osName).
				Order("created_at DESC").
				First(&sysImg).Error
		}
		// 策略 4: 模糊匹配（name 或 osType 包含镜像名片段）+ architecture
		if err != nil && architecture != "" {
			err = newImageQuery(true).
				Where("LOWER(name) LIKE ? OR LOWER(os_type) LIKE ?", "%"+osName+"%", "%"+osName+"%").
				Order("created_at DESC").
				First(&sysImg).Error
		}
		// 策略 4b: 模糊匹配（忽略架构）
		if err != nil {
			err = newImageQuery(false).
				Where("LOWER(name) LIKE ? OR LOWER(os_type) LIKE ?", "%"+osName+"%", "%"+osName+"%").
				Order("created_at DESC").
				First(&sysImg).Error
		}
	}
	if err != nil {
		global.APP_LOG.Debug("未找到匹配的系统镜像用于填充 URL，将依赖 Provider 侧回退",
			zap.Uint("taskId", taskID),
			zap.String("imageName", imageName),
			zap.String("osName", osName),
			zap.String("osVer", osVer),
			zap.String("providerType", providerType),
			zap.String("instanceType", instanceType),
			zap.String("architecture", architecture))
		return
	}

	if sysImg.URL != "" {
		*imageURL = sysImg.URL
		*useCDN = sysImg.UseCDN
		global.APP_LOG.Debug("从系统镜像表填充 ImageURL",
			zap.Uint("taskId", taskID),
			zap.String("imageName", sysImg.Name),
			zap.String("osType", sysImg.OSType),
			zap.String("imageURL", utils.TruncateString(sysImg.URL, 100)),
			zap.Bool("useCDN", sysImg.UseCDN))
	}
}
