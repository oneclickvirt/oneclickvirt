package resources

import (
	"context"
	"errors"
	"fmt"
	"oneclickvirt/constant"
	"oneclickvirt/global"
	"oneclickvirt/model/admin"
	"oneclickvirt/model/provider"
	"oneclickvirt/service/taskgate"
	"oneclickvirt/utils"
	"strings"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ControllerPortForwardFunc 是启动控制端端口转发的函数类型。
// 由 service/agent 包在初始化时注入，避免循环依赖。
var ControllerPortForwardFunc func(portID uint, providerID uint, listenPort int, targetHost string, targetPort int) error

// StopControllerPortForwardFunc 是停止控制端端口转发的函数类型。
// 由 service/agent 包在初始化时注入，避免循环依赖。
var StopControllerPortForwardFunc func(portID uint)

// 定义错误类型
var (
	// ErrPortRangeValidation 端口范围验证错误（用于区分业务验证错误和系统错误）
	ErrPortRangeValidation = errors.New("port range validation error")
)

type PortMappingService struct{}

func resolveManualIPv6Enabled(networkType, mappingType string, requested *bool) bool {
	// Provider settings may come from older installations or hand-edited
	// configuration files. Normalize them before applying the family contract;
	// otherwise a harmless space/case difference silently turns a requested
	// dual-stack mapping into IPv4-only.
	networkType = strings.ToLower(strings.TrimSpace(networkType))
	mappingType = strings.ToLower(strings.TrimSpace(mappingType))
	if mappingType == "" {
		mappingType = "node"
	}
	enabled := networkType == "nat_ipv4_ipv6"
	if requested != nil {
		enabled = *requested
	}
	if mappingType == "controller" || networkType != "nat_ipv4_ipv6" {
		return false
	}
	return enabled
}

func ensureInstanceReadyForPortMapping(instance provider.Instance) error {
	if constant.IsBusyStatus(instance.Status) {
		return fmt.Errorf("实例正在操作进行中（当前状态：%s），请等待当前任务完成", instance.Status)
	}
	if !constant.IsDetailAvailableStatus(instance.Status) {
		return fmt.Errorf("实例当前状态不允许操作端口映射: %s", instance.Status)
	}
	return nil
}

// GetPortMappingList 获取端口映射列表
func (s *PortMappingService) GetPortMappingList(req admin.PortMappingListRequest, ownerAdminID uint) ([]provider.Port, int64, error) {
	var ports []provider.Port
	var total int64

	query := global.GetDB().Model(&provider.Port{})

	// 普通管理员数据隔离：只能看到归属自己的Provider的端口映射
	if ownerAdminID > 0 {
		var providerIDs []uint
		if err := global.GetDB().Model(&provider.Provider{}).
			Where("owner_admin_id = ?", ownerAdminID).
			Pluck("id", &providerIDs).Error; err != nil {
			return nil, 0, err
		}
		if len(providerIDs) == 0 {
			return []provider.Port{}, 0, nil
		}
		query = query.Where("provider_id IN ?", providerIDs)
	}

	// 关键字搜索（实例名称）
	if req.Keyword != "" {
		// 子查询：查找名称匹配的实例ID列表
		var instanceIDs []uint
		if err := global.GetDB().Model(&provider.Instance{}).
			Where("name LIKE ?", "%"+req.Keyword+"%").
			Pluck("id", &instanceIDs).Error; err != nil {
			global.APP_LOG.Warn("搜索实例失败", zap.Error(err))
		} else if len(instanceIDs) > 0 {
			query = query.Where("instance_id IN ?", instanceIDs)
		} else {
			// 没有匹配的实例，返回空结果
			return []provider.Port{}, 0, nil
		}
	}

	// 其他查询条件
	if req.ProviderID > 0 {
		query = query.Where("provider_id = ?", req.ProviderID)
	}
	if req.InstanceID > 0 {
		query = query.Where("instance_id = ?", req.InstanceID)
	}
	if req.Protocol != "" {
		query = query.Where("protocol = ?", req.Protocol)
	}
	if req.Status != "" {
		query = query.Where("status = ?", req.Status)
	}

	// 获取总数
	if err := query.Count(&total).Error; err != nil {
		global.APP_LOG.Error("获取端口映射总数失败", zap.Error(err))
		return nil, 0, err
	}

	// 分页查询
	offset := (req.Page - 1) * req.PageSize
	if err := query.Offset(offset).Limit(req.PageSize).Order("created_at DESC").Find(&ports).Error; err != nil {
		global.APP_LOG.Error("获取端口映射列表失败", zap.Error(err))
		return nil, 0, err
	}

	return ports, total, nil
}

// CreatePortMappingWithTask 手动创建端口映射（通过任务系统异步执行，仅支持 LXD/Incus/PVE，不支持 Docker）
// 支持单个端口和端口段批量创建
// 返回端口ID和任务数据（由调用者创建和启动任务）
func (s *PortMappingService) CreatePortMappingWithTask(req admin.CreatePortMappingRequest) (uint, *admin.CreatePortMappingTaskRequest, error) {
	if err := taskgate.EnsureAccepting(); err != nil {
		return 0, nil, err
	}

	// 防御：检查数据库连接是否可用
	if global.GetDB() == nil {
		return 0, nil, fmt.Errorf("数据库连接不可用")
	}

	// 获取实例信息
	var instance provider.Instance
	if err := global.GetDB().Where("id = ?", req.InstanceID).First(&instance).Error; err != nil {
		return 0, nil, fmt.Errorf("实例不存在")
	}
	if err := ensureInstanceReadyForPortMapping(instance); err != nil {
		return 0, nil, err
	}

	// 获取Provider信息
	var providerInfo provider.Provider
	if err := global.GetDB().Where("id = ?", instance.ProviderID).First(&providerInfo).Error; err != nil {
		return 0, nil, fmt.Errorf("Provider不存在")
	}

	// 手动添加端口支持：
	// - LXD/Incus/Proxmox/QEMU/KubeVirt/VMware/VirtualBox/Multipass/Vagrant：支持节点侧映射（device_proxy/iptables）和控制端转发
	// - Docker/Podman/Containerd/Orbstack：仅支持控制端转发（内网穿透），不支持节点侧映射
	isContainerRuntime := utils.IsDockerFamilyProvider(providerInfo.Type)
	isNodeSupported := providerInfo.Type == "lxd" || providerInfo.Type == "incus" || providerInfo.Type == "proxmox" || providerInfo.Type == "proxmoxve" || providerInfo.Type == "kubevirt" || providerInfo.Type == "qemu" || utils.IsVMOnlyProvider(providerInfo.Type)

	if isContainerRuntime {
		// Docker/Podman/Containerd/Orbstack 仅支持控制端端口转发（内网穿透）
		if req.MappingType != "controller" {
			return 0, nil, fmt.Errorf("Docker/Podman/Containerd/Orbstack 实例仅支持控制端端口转发模式（内网穿透），不支持节点侧端口映射")
		}
	} else if !isNodeSupported {
		return 0, nil, fmt.Errorf("不支持的 Provider 类型，手动添加端口仅支持 LXD/Incus/Proxmox/QEMU/KubeVirt/VMware/VirtualBox/Multipass/Vagrant/Docker/Podman/Containerd/Orbstack")
	}

	// 检查是否为独立IPv4模式或纯IPv6模式或无端口映射模式
	if providerInfo.NetworkType == "dedicated_ipv4" || providerInfo.NetworkType == "dedicated_ipv4_ipv6" || providerInfo.NetworkType == "ipv6_only" {
		var reason string
		switch providerInfo.NetworkType {
		case "dedicated_ipv4":
			reason = "独立IPv4模式下不需要端口映射，实例已具有独立的IPv4地址"
		case "dedicated_ipv4_ipv6":
			reason = "独立IPv4+IPv6模式下不需要端口映射，实例已具有独立的IP地址"
		case "ipv6_only":
			reason = "纯IPv6模式下不允许IPv4端口映射，请使用IPv6直接访问"
		}
		return 0, nil, fmt.Errorf("%s", reason)
	}

	// 无端口映射模式：不允许节点侧映射，仅允许控制端转发模式
	if providerInfo.NetworkType == "no_port_mapping" && req.MappingType != "controller" {
		return 0, nil, fmt.Errorf("无端口映射模式下不支持节点侧端口映射，请使用控制端转发模式")
	}

	// 默认端口数量为1
	portCount := req.PortCount
	if portCount == 0 {
		portCount = 1
	}

	// 验证端口数量
	if portCount < 1 || portCount > 1500 {
		return 0, nil, fmt.Errorf("端口数量必须在1-1500之间")
	}
	// The guest listener is independent of the node's allocatable host-port
	// pool. SSH (22) and application ports such as 8080 are valid targets even
	// when the provider only allocates host ports in 20000-30000.
	if err := utils.ValidatePortRange(req.GuestPort, portCount); err != nil {
		return 0, nil, fmt.Errorf("%w: 内部端口段验证失败: %v", ErrPortRangeValidation, err)
	}

	// 确定映射类型
	mappingType := req.MappingType
	if mappingType == "" {
		mappingType = "node"
	}
	if mappingType == "controller" && portCount != 1 {
		return 0, nil, fmt.Errorf("控制端转发仅支持单端口映射，请将端口数量设为1")
	}
	if mappingType == "controller" && req.Protocol != "tcp" {
		return 0, nil, fmt.Errorf("控制端转发仅支持TCP协议")
	}

	// 分配主机端口（起始端口）
	hostPort := req.HostPort

	if mappingType == "controller" {
		controllerPortAllocateMu.Lock()
		defer controllerPortAllocateMu.Unlock()
		controllerRange, err := utils.ResolveControllerPortRange()
		if err != nil {
			return 0, nil, fmt.Errorf("控制端端口范围配置无效: %w", err)
		}

		// 控制端转发模式：使用控制端端口，不受节点端口范围限制
		if hostPort == 0 {
			// 自动分配控制端端口，容器部署时严格使用已发布的范围。
			allocatedPort, err := s.allocateControllerPort(providerInfo.ID, controllerRange.Start, controllerRange.End, portCount)
			if err != nil {
				return 0, nil, fmt.Errorf("控制端端口分配失败: %v", err)
			}
			hostPort = allocatedPort
		} else {
			// 检查端口有效范围
			if hostPort < 1 || hostPort > 65535 {
				return 0, nil, fmt.Errorf("控制端端口 %d 无效，必须在 1-65535 范围内", hostPort)
			}
			hostPortEnd := hostPort + portCount - 1
			if hostPortEnd > 65535 {
				return 0, nil, fmt.Errorf("控制端端口段 %d-%d 超出有效范围", hostPort, hostPortEnd)
			}
			if controllerRange.Configured && !controllerRange.Contains(hostPort, portCount) {
				return 0, nil, fmt.Errorf("控制端端口段 %d-%d 不在部署已发布的范围 %d-%d 内", hostPort, hostPortEnd, controllerRange.Start, controllerRange.End)
			}
			// 检查控制端端口是否已被占用。pending/deleting 期间监听器或恢复流程可能仍在运行，
			// 不能把这些端口重新分配给其他控制端转发。
			var occupiedRecords []provider.Port
			err := global.GetDB().
				Where("(mapping_type = 'controller' OR provider_id = ?) AND host_port <= ?", providerInfo.ID, hostPort+portCount-1).
				Select("host_port", "host_port_end", "port_count").
				Find(&occupiedRecords).Error
			if err != nil {
				return 0, nil, fmt.Errorf("检查控制端端口占用失败: %v", err)
			}
			if conflicts := hostPortRangeConflicts(occupiedRecords, hostPort, hostPort+portCount-1); len(conflicts) > 0 {
				return 0, nil, fmt.Errorf("控制端端口段中有端口已被占用: %v", conflicts)
			}
		}
	} else {
		// Node-side host ports must still stay inside the provider's pool.
		if hostPort == 0 {
			// 自动分配连续端口段
			allocatedPort, err := s.allocateConsecutivePorts(providerInfo.ID, providerInfo.PortRangeStart, providerInfo.PortRangeEnd, portCount)
			if err != nil {
				return 0, nil, fmt.Errorf("端口分配失败: %v", err)
			}
			hostPort = allocatedPort
		} else {
			// 检查主机端口是否在Provider允许的范围内
			if hostPort < providerInfo.PortRangeStart || hostPort > providerInfo.PortRangeEnd {
				return 0, nil, fmt.Errorf("%w: 主机端口 %d 不在节点允许的范围内 (%d-%d) / Host port %d is not within the node's allowed range (%d-%d)",
					ErrPortRangeValidation,
					hostPort, providerInfo.PortRangeStart, providerInfo.PortRangeEnd,
					hostPort, providerInfo.PortRangeStart, providerInfo.PortRangeEnd)
			}

			// 检查端口段是否超出范围
			hostPortEnd := hostPort + portCount - 1
			if hostPortEnd > providerInfo.PortRangeEnd {
				return 0, nil, fmt.Errorf("%w: 主机端口段 %d-%d 超出节点允许的范围 (最大端口: %d) / Host port range %d-%d exceeds the node's allowed range (maximum port: %d)",
					ErrPortRangeValidation,
					hostPort, hostPortEnd, providerInfo.PortRangeEnd,
					hostPort, hostPortEnd, providerInfo.PortRangeEnd)
			}

			availablePorts, _ := s.batchCheckPortsAvailability(&providerInfo, hostPort, hostPort+portCount-1)
			if len(availablePorts) != portCount {
				return 0, nil, fmt.Errorf("端口段 %d-%d 中存在已占用端口", hostPort, hostPort+portCount-1)
			}
		}
	}

	// 计算端口段的结束端口
	hostPortEnd := 0
	guestPortEnd := 0
	if portCount > 1 {
		hostPortEnd = hostPort + portCount - 1
		guestPortEnd = req.GuestPort + portCount - 1
	}

	internalHost := req.InternalHost
	// Controller forwarding currently owns one TCP listener on the control
	// plane; it is not a node-side dual-family proxy. Never persist an IPv6
	// flag that the controller path cannot apply.
	ipv6Enabled := resolveManualIPv6Enabled(providerInfo.NetworkType, mappingType, req.IPv6Enabled)
	mappingMethod := strings.TrimSpace(providerInfo.IPv4PortMappingMethod)
	if mappingMethod == "" {
		mappingMethod = "device_proxy"
	}

	// 创建数据库记录（状态为 pending）
	// 根据端口数量决定 PortType: 单端口为 manual，多端口段为 batch
	portTypeValue := "manual"
	if portCount > 1 {
		portTypeValue = "batch"
	}

	port := provider.Port{
		InstanceID:    req.InstanceID,
		ProviderID:    providerInfo.ID,
		HostPort:      hostPort,
		HostPortEnd:   hostPortEnd,
		GuestPort:     req.GuestPort,
		GuestPortEnd:  guestPortEnd,
		PortCount:     portCount,
		Protocol:      req.Protocol,
		Description:   req.Description,
		Status:        "pending",
		IsSSH:         req.GuestPort == 22,
		IsAutomatic:   false,
		PortType:      portTypeValue,
		IPv6Enabled:   ipv6Enabled,
		MappingMethod: mappingMethod,
		MappingType:   mappingType,
		InternalHost:  internalHost,
	}

	if err := global.GetDB().Transaction(func(tx *gorm.DB) error {
		var lockedProvider provider.Provider
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", providerInfo.ID).First(&lockedProvider).Error; err != nil {
			return fmt.Errorf("锁定Provider失败: %w", err)
		}

		var occupiedRecords []provider.Port
		query := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("host_port <= ?", hostPort+portCount-1)
		if mappingType == "controller" {
			// Controller listeners are global, while node mappings only conflict
			// with a controller row from the same Provider because the database
			// uniqueness contract is provider_id + host_port.
			query = query.Where("mapping_type = 'controller' OR provider_id = ?", providerInfo.ID)
		} else {
			if hostPort < lockedProvider.PortRangeStart || hostPort+portCount-1 > lockedProvider.PortRangeEnd {
				return fmt.Errorf("%w: Provider端口范围在创建期间发生变化，请重试", ErrPortRangeValidation)
			}
			query = query.Where("provider_id = ?", providerInfo.ID).
				Where("mapping_type IS NULL OR mapping_type = '' OR mapping_type <> 'controller'")
		}
		if err := query.Select("host_port", "host_port_end", "port_count").Find(&occupiedRecords).Error; err != nil {
			return fmt.Errorf("复核端口占用失败: %w", err)
		}
		if conflicts := hostPortRangeConflicts(occupiedRecords, hostPort, hostPort+portCount-1); len(conflicts) > 0 {
			return fmt.Errorf("端口段中有端口已被并发占用: %v", conflicts)
		}
		return tx.Create(&port).Error
	}); err != nil {
		global.APP_LOG.Error("创建端口映射数据库记录失败", zap.Error(err))
		return 0, nil, fmt.Errorf("创建端口映射失败: %v", err)
	}

	// 控制端转发模式：直接启动 TCP 监听，跳过节点侧任务
	if mappingType == "controller" {
		targetHost := internalHost
		if targetHost == "" {
			targetHost = instance.PrivateIP // 使用实例私有IP
		}
		if targetHost == "" {
			global.GetDB().Unscoped().Delete(&port)
			return 0, nil, fmt.Errorf("控制端转发模式需要指定目标地址（internalHost）或实例须有私有IP")
		}
		if ControllerPortForwardFunc == nil {
			global.GetDB().Unscoped().Delete(&port)
			return 0, nil, fmt.Errorf("控制端转发功能未初始化")
		}
		if err := ControllerPortForwardFunc(port.ID, providerInfo.ID, hostPort, targetHost, req.GuestPort); err != nil {
			// 回滚端口记录（硬删除，释放唯一索引槽位）
			global.GetDB().Unscoped().Delete(&port)
			return 0, nil, fmt.Errorf("启动控制端端口转发失败: %v", err)
		}
		// 标记为 active（控制端模式不需要任务）
		global.GetDB().Model(&port).Update("status", "active")
		global.APP_LOG.Info("控制端端口转发已启动",
			zap.Uint("port_id", port.ID), zap.Int("host_port", hostPort))
		return port.ID, nil, nil
	}

	// 创建任务数据
	taskData := &admin.CreatePortMappingTaskRequest{
		PortID:       port.ID,
		InstanceID:   req.InstanceID,
		ProviderID:   providerInfo.ID,
		HostPort:     hostPort,
		HostPortEnd:  hostPortEnd,
		GuestPort:    req.GuestPort,
		GuestPortEnd: guestPortEnd,
		PortCount:    portCount,
		Protocol:     req.Protocol,
		Description:  req.Description,
	}

	if portCount == 1 {
		global.APP_LOG.Info("端口映射记录已创建，准备创建任务",
			zap.Uint("port_id", port.ID),
			zap.Uint("instance_id", req.InstanceID),
			zap.Int("host_port", hostPort),
			zap.Int("guest_port", req.GuestPort))
	} else {
		global.APP_LOG.Info("端口段映射记录已创建，准备创建任务",
			zap.Uint("port_id", port.ID),
			zap.Uint("instance_id", req.InstanceID),
			zap.String("host_port_range", fmt.Sprintf("%d-%d", hostPort, hostPortEnd)),
			zap.String("guest_port_range", fmt.Sprintf("%d-%d", req.GuestPort, guestPortEnd)),
			zap.Int("port_count", portCount))
	}

	return port.ID, taskData, nil
}

// UpdateProviderPortConfig 更新Provider端口配置
func (s *PortMappingService) UpdateProviderPortConfig(providerID uint, req admin.ProviderPortConfigRequest) error {
	var providerInfo provider.Provider
	if err := global.GetDB().Where("id = ?", providerID).First(&providerInfo).Error; err != nil {
		return fmt.Errorf("Provider不存在")
	}

	// This endpoint accepts partial updates even though it is exposed as PUT.
	// Valid values are positive, so zero values identify omitted JSON fields;
	// merge those fields with the persisted provider configuration before
	// validating and saving the complete result.
	if req.DefaultPortCount == 0 {
		req.DefaultPortCount = providerInfo.DefaultPortCount
	}
	if req.PortRangeStart == 0 {
		req.PortRangeStart = providerInfo.PortRangeStart
	}
	if req.PortRangeEnd == 0 {
		req.PortRangeEnd = providerInfo.PortRangeEnd
	}
	if req.FixedPorts == nil {
		req.FixedPorts = providerInfo.FixedPorts
	}

	// 验证端口范围
	if req.PortRangeStart >= req.PortRangeEnd {
		return fmt.Errorf("端口范围起始值必须小于结束值")
	}
	availablePortCount := req.PortRangeEnd - req.PortRangeStart + 1
	if req.DefaultPortCount > availablePortCount {
		return fmt.Errorf("默认端口数 %d 不能超过端口范围容量 %d", req.DefaultPortCount, availablePortCount)
	}
	fixedPorts, err := NormalizeProviderFixedPorts(req.FixedPorts, req.DefaultPortCount)
	if err != nil {
		return err
	}

	// 更新端口配置
	providerInfo.DefaultPortCount = req.DefaultPortCount
	providerInfo.PortRangeStart = req.PortRangeStart
	providerInfo.PortRangeEnd = req.PortRangeEnd
	providerInfo.FixedPorts = fixedPorts
	if req.NetworkType != "" {
		providerInfo.NetworkType = req.NetworkType
	}

	// 如果没有设置NextAvailablePort，则设置为范围起始值
	if providerInfo.NextAvailablePort < req.PortRangeStart {
		providerInfo.NextAvailablePort = req.PortRangeStart
	}

	if err := global.GetDB().Save(&providerInfo).Error; err != nil {
		global.APP_LOG.Error("更新Provider端口配置失败", zap.Error(err))
		return fmt.Errorf("更新Provider端口配置失败: %v", err)
	}

	global.APP_LOG.Info("更新Provider端口配置成功", zap.Uint("provider_id", providerID))
	return nil
}

// CreateDefaultPortMappings 为实例创建默认端口映射
func (s *PortMappingService) CreateDefaultPortMappings(instanceID uint, providerID uint) error {
	var instance provider.Instance
	if err := global.GetDB().Select("id", "network_type").Where("id = ? AND provider_id = ?", instanceID, providerID).First(&instance).Error; err != nil {
		return fmt.Errorf("读取实例网络模式失败: %w", err)
	}
	return s.createDefaultPortMappings(context.Background(), instanceID, providerID, strings.TrimSpace(instance.NetworkType), "active")
}

// ReserveDefaultPortMappingsForCreate reserves controller-owned ports before a
// guest exists. The guest address is resolved and listeners are started only
// after the provider reports the created instance's private address.
func (s *PortMappingService) ReserveDefaultPortMappingsForCreate(ctx context.Context, instanceID, providerID uint, networkType string) error {
	return s.createDefaultPortMappings(ctx, instanceID, providerID, networkType, "pending")
}

// ReserveDefaultPortMappingsForReset records intent before remote creation;
// the restore task alone promotes these reservations after verifying rules.
func (s *PortMappingService) ReserveDefaultPortMappingsForReset(ctx context.Context, instanceID, providerID uint, networkType string) error {
	return s.createDefaultPortMappings(ctx, instanceID, providerID, networkType, "restoring")
}

func (s *PortMappingService) createDefaultPortMappings(ctx context.Context, instanceID, providerID uint, networkType, initialStatus string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	db := global.GetDB().WithContext(ctx)
	// 获取Provider配置
	var providerInfo provider.Provider
	if err := db.Where("id = ?", providerID).First(&providerInfo).Error; err != nil {
		return fmt.Errorf("Provider不存在")
	}

	configuredNetworkType := providerInfo.NetworkType
	if networkType != "" {
		providerInfo.NetworkType = networkType
	}

	useControllerMapping := providerInfo.ConnectionType == "agent" && providerInfo.PortIP == ""
	controllerRange := utils.ControllerPortRange{
		Start: utils.DefaultControllerPortRangeStart,
		End:   utils.DefaultControllerPortRangeEnd,
	}
	if useControllerMapping {
		var rangeErr error
		controllerRange, rangeErr = utils.ResolveControllerPortRange()
		if rangeErr != nil {
			return fmt.Errorf("控制端端口范围配置无效: %w", rangeErr)
		}
	}

	// 检查是否为独立IPv4模式、纯IPv6模式或无端口映射模式，如果是则跳过默认端口映射创建。
	// "无端口映射"语义上表示不自动创建任何端口映射，无论 SSH 还是 Agent 模式均不例外。
	// Agent 模式下若需要控制端转发，应使用 nat_ipv4 / nat_ipv4_ipv6 等 NAT 网络类型。
	if providerInfo.NetworkType == "dedicated_ipv4" || providerInfo.NetworkType == "dedicated_ipv4_ipv6" || providerInfo.NetworkType == "ipv6_only" || providerInfo.NetworkType == "no_port_mapping" {
		global.APP_LOG.Debug("独立IP模式或纯IPv6模式或无端口映射模式，跳过默认端口映射创建",
			zap.Uint("instanceID", instanceID),
			zap.Uint("providerID", providerID),
			zap.String("networkType", providerInfo.NetworkType))
		return nil
	}

	defaultPortCount := providerInfo.DefaultPortCount
	if defaultPortCount <= 0 {
		defaultPortCount = 10 // 默认值
	}

	// 计算实际可用的端口范围
	availablePortCount := providerInfo.PortRangeEnd - providerInfo.PortRangeStart + 1
	if availablePortCount <= 0 {
		return fmt.Errorf("无效的端口范围配置")
	}

	if defaultPortCount > availablePortCount {
		return fmt.Errorf("端口范围可用数量不足，默认端口数 %d 大于范围容量 %d", defaultPortCount, availablePortCount)
	}

	fixedPorts, err := NormalizeProviderFixedPorts(providerInfo.FixedPorts, defaultPortCount)
	if err != nil {
		return err
	}
	ordinaryPortCount := defaultPortCount - len(fixedPorts)

	if useControllerMapping {
		controllerPortAllocateMu.Lock()
		defer controllerPortAllocateMu.Unlock()
	}

	// 节点实际端口探测可能包含 SSH 建连和系统命令，必须在数据库事务外完成。
	var scannedAvailablePorts []int
	if !useControllerMapping {
		scannedAvailablePorts, _ = s.batchCheckPortsAvailability(
			&providerInfo,
			providerInfo.PortRangeStart,
			providerInfo.PortRangeEnd,
		)
		if len(scannedAvailablePorts) < defaultPortCount {
			return fmt.Errorf("节点可用端口不足: 需要%d个端口, 当前探测到%d个", defaultPortCount, len(scannedAvailablePorts))
		}
	}

	// A direct post-create controller allocation is also persisted as pending
	// first. Listener I/O is performed only after the short transaction commits.
	recordStatus := initialStatus
	if useControllerMapping && initialStatus == "active" {
		recordStatus = "pending"
	}

	// 短事务仅负责锁定、二次数据库校验和批量写入，不执行远程操作。
	reserve := func(tx *gorm.DB) error {
		var createdPorts []provider.Port
		var lockedProvider provider.Provider
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", providerID).First(&lockedProvider).Error; err != nil {
			return fmt.Errorf("锁定Provider失败: %w", err)
		}
		if lockedProvider.ConnectionType != providerInfo.ConnectionType ||
			lockedProvider.PortIP != providerInfo.PortIP ||
			lockedProvider.NetworkType != configuredNetworkType ||
			lockedProvider.PortRangeStart != providerInfo.PortRangeStart ||
			lockedProvider.PortRangeEnd != providerInfo.PortRangeEnd {
			return fmt.Errorf("Provider端口配置在分配期间发生变化，请重试")
		}
		if networkType != "" {
			lockedProvider.NetworkType = networkType
		}
		providerInfo := lockedProvider

		var startPort int
		var allocatedPorts []int
		var err error
		if useControllerMapping {
			startPort, err = s.allocateControllerPortInTx(tx, providerInfo.ID, controllerRange.Start, controllerRange.End, defaultPortCount)
			if err != nil {
				return fmt.Errorf("分配控制端连续端口区间失败: %w", err)
			}
			allocatedPorts = make([]int, defaultPortCount)
			for i := 0; i < defaultPortCount; i++ {
				allocatedPorts[i] = startPort + i
			}
		} else {
			startPort, allocatedPorts, err = s.allocateConsecutivePortsInTx(tx, &providerInfo, defaultPortCount, scannedAvailablePorts)
			if err != nil {
				return fmt.Errorf("分配连续端口区间失败: %w", err)
			}
		}

		// 确定映射类型：agent模式且无PortIP/no_port_mapping时使用控制端转发
		mappingType := "node"
		internalHost := ""
		mappingProtocol := "both"
		if useControllerMapping {
			// Agent模式且无PortIP -> 控制端隧道内穿映射
			mappingType = "controller"
			// 获取实例的私有IP作为隧道目标
			var instance provider.Instance
			if err := tx.Where("id = ?", instanceID).Select("private_ip").First(&instance).Error; err != nil {
				return fmt.Errorf("查询控制端转发目标实例失败: %w", err)
			}
			internalHost = strings.TrimSpace(instance.PrivateIP)
			if internalHost == "" && initialStatus != "pending" {
				return fmt.Errorf("控制端转发目标实例缺少内网IP")
			}
			mappingProtocol = "tcp"
		}

		sshHostPort := 0
		usedGuestPorts := make(map[int]struct{}, defaultPortCount)
		var portRecords []provider.Port
		for i, guestPort := range fixedPorts {
			usedGuestPorts[guestPort] = struct{}{}
			hostPort := allocatedPorts[i]
			if guestPort == requiredFixedSSHPort {
				sshHostPort = hostPort
			}
			description := fmt.Sprintf("固定端口%d", guestPort)
			if guestPort == requiredFixedSSHPort {
				description = "SSH"
			}
			portRecords = append(portRecords, provider.Port{
				InstanceID:    instanceID,
				ProviderID:    providerID,
				HostPort:      hostPort,
				GuestPort:     guestPort,
				Protocol:      mappingProtocol,
				Description:   description,
				Status:        recordStatus,
				IsSSH:         guestPort == requiredFixedSSHPort,
				IsAutomatic:   true,
				PortType:      "range_mapped",
				IPv6Enabled:   providerInfo.NetworkType == "nat_ipv4_ipv6" || providerInfo.NetworkType == "dedicated_ipv4_ipv6" || providerInfo.NetworkType == "ipv6_only",
				MappingMethod: providerInfo.IPv4PortMappingMethod,
				MappingType:   mappingType,
				InternalHost:  internalHost,
			})
		}
		if sshHostPort == 0 {
			return fmt.Errorf("固定端口配置缺少SSH端口22")
		}

		// 更新实例的SSH端口
		if initialStatus == "active" && !useControllerMapping {
			if err := tx.Model(&provider.Instance{}).Where("id = ?", instanceID).Update("ssh_port", sshHostPort).Error; err != nil {
				return fmt.Errorf("更新实例SSH端口失败: %w", err)
			}
		}

		// 批量创建剩余普通映射。默认使用 host port 作为 guest port；
		// 若与固定 guest port 冲突，则顺延到下一个未占用 guest port。
		for i := len(fixedPorts); i < len(allocatedPorts); i++ {
			port := allocatedPorts[i]
			guestPort := port
			for attempts := 0; attempts < 65535; attempts++ {
				if _, exists := usedGuestPorts[guestPort]; !exists {
					break
				}
				guestPort++
				if guestPort > 65535 {
					guestPort = 1
				}
			}
			if _, exists := usedGuestPorts[guestPort]; exists {
				return fmt.Errorf("无法为普通端口映射分配未冲突的实例内端口")
			}
			usedGuestPorts[guestPort] = struct{}{}
			portRecords = append(portRecords, provider.Port{
				InstanceID:    instanceID,
				ProviderID:    providerID,
				HostPort:      port,
				GuestPort:     guestPort,
				Protocol:      mappingProtocol,
				Description:   fmt.Sprintf("端口%d", guestPort),
				Status:        recordStatus,
				IsSSH:         false,
				IsAutomatic:   true,
				PortType:      "range_mapped",
				IPv6Enabled:   providerInfo.NetworkType == "nat_ipv4_ipv6" || providerInfo.NetworkType == "dedicated_ipv4_ipv6" || providerInfo.NetworkType == "ipv6_only",
				MappingMethod: providerInfo.IPv4PortMappingMethod,
				MappingType:   mappingType,
				InternalHost:  internalHost,
			})
		}

		// 批量插入端口映射
		if err := tx.CreateInBatches(portRecords, 100).Error; err != nil {
			return fmt.Errorf("批量创建端口映射失败: %w", err)
		}
		createdPorts = append(createdPorts, portRecords...)

		if !useControllerMapping {
			// 更新NextAvailablePort到下一个端口；控制端端口不占用节点端口池。
			nextPort := startPort + defaultPortCount
			if nextPort > providerInfo.PortRangeEnd {
				nextPort = providerInfo.PortRangeStart
			}
			if err := tx.Model(&provider.Provider{}).Where("id = ?", providerID).Update("next_available_port", nextPort).Error; err != nil {
				return fmt.Errorf("更新NextAvailablePort失败: %w", err)
			}
		}

		global.APP_LOG.Info("创建默认端口映射成功",
			zap.Uint("instance_id", instanceID),
			zap.Int("total_ports", len(createdPorts)),
			zap.Int("fixed_ports", len(fixedPorts)),
			zap.Int("ordinary_ports", ordinaryPortCount),
			zap.Int("ssh_port", sshHostPort),
			zap.Int("start_port", startPort),
			zap.Int("end_port", allocatedPorts[len(allocatedPorts)-1]),
			zap.String("mapping_type", mappingType))

		return nil
	}
	// Distinct providers can contend on the active-ports index. Retry the short
	// transaction only for errors which roll it back, never an ambiguous
	// connection failure after commit. The remote port scan stays outside.
	for attempt := 0; ; attempt++ {
		err = db.Transaction(reserve)
		var sqlErr *mysqlDriver.MySQLError
		if attempt == 3 || !errors.As(err, &sqlErr) || sqlErr.Number != 1213 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 50 * time.Millisecond):
		}
	}
	if err != nil {
		return err
	}
	if useControllerMapping && initialStatus == "active" {
		return s.ActivatePendingControllerPortMappings(ctx, instanceID, providerID)
	}
	return nil
}

// ActivatePendingControllerPortMappings binds previously reserved controller
// ports to the newly created guest. Database writes are batched and listener
// startup stays outside transactions so a slow or unavailable Agent cannot
// hold database locks.
func (s *PortMappingService) ActivatePendingControllerPortMappings(ctx context.Context, instanceID, providerID uint) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if global.GetDB() == nil {
		return gorm.ErrInvalidDB
	}
	db := global.GetDB().WithContext(ctx)

	var pending []provider.Port
	if err := db.Where(
		"instance_id = ? AND provider_id = ? AND mapping_type = ? AND status = ? AND is_automatic = ?",
		instanceID, providerID, "controller", "pending", true,
	).Order("id ASC").Find(&pending).Error; err != nil {
		return fmt.Errorf("读取待激活控制端端口映射失败: %w", err)
	}
	if len(pending) == 0 {
		return nil
	}

	var instance provider.Instance
	if err := db.Select("id", "provider_id", "private_ip").
		Where("id = ? AND provider_id = ?", instanceID, providerID).
		First(&instance).Error; err != nil {
		return fmt.Errorf("查询控制端转发目标实例失败: %w", err)
	}
	var providerInfo provider.Provider
	if err := db.Select("id", "connection_type", "port_ip").Where("id = ?", providerID).First(&providerInfo).Error; err != nil {
		return fmt.Errorf("查询控制端转发Provider失败: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(providerInfo.ConnectionType), "agent") || strings.TrimSpace(providerInfo.PortIP) != "" {
		return fmt.Errorf("Provider %d 已不再使用控制端转发，拒绝激活预留端口", providerID)
	}

	ids := make([]uint, 0, len(pending))
	for _, port := range pending {
		if port.ID == 0 || port.HostPort <= 0 || port.GuestPort <= 0 || port.Protocol != "tcp" || port.PortCount > 1 {
			return fmt.Errorf("控制端端口映射 %d 元数据无效", port.ID)
		}
		ids = append(ids, port.ID)
	}
	targetHost := strings.TrimSpace(instance.PrivateIP)
	if targetHost == "" {
		_ = db.Model(&provider.Port{}).
			Where("id IN ? AND instance_id = ? AND provider_id = ? AND status = ?", ids, instanceID, providerID, "pending").
			Update("status", "failed").Error
		return fmt.Errorf("控制端转发目标实例缺少内网IP")
	}

	prepared := db.Model(&provider.Port{}).
		Where("id IN ? AND instance_id = ? AND provider_id = ? AND mapping_type = ? AND status = ?", ids, instanceID, providerID, "controller", "pending").
		Updates(map[string]interface{}{"internal_host": targetHost, "mapping_method": "controller"})
	if prepared.Error != nil {
		return fmt.Errorf("写入控制端转发目标地址失败: %w", prepared.Error)
	}
	if prepared.RowsAffected != int64(len(pending)) {
		return fmt.Errorf("控制端端口映射在激活期间发生变化")
	}

	succeeded := make([]uint, 0, len(pending))
	failed := make([]uint, 0)
	activationErrors := make([]error, 0)
	for i := range pending {
		port := pending[i]
		port.InternalHost = targetHost
		port.MappingMethod = "controller"
		if err := ctx.Err(); err != nil {
			failed = append(failed, port.ID)
			activationErrors = append(activationErrors, fmt.Errorf("控制端端口 %d 激活取消: %w", port.ID, err))
			continue
		}
		if ControllerPortForwardFunc == nil {
			failed = append(failed, port.ID)
			activationErrors = append(activationErrors, fmt.Errorf("控制端端口 %d 转发服务未初始化", port.ID))
			continue
		}
		if err := ControllerPortForwardFunc(port.ID, providerID, port.HostPort, targetHost, port.GuestPort); err != nil {
			failed = append(failed, port.ID)
			activationErrors = append(activationErrors, fmt.Errorf("激活控制端端口 %d 失败: %w", port.ID, err))
			continue
		}
		succeeded = append(succeeded, port.ID)
	}

	finalizeErr := db.Transaction(func(tx *gorm.DB) error {
		if len(succeeded) > 0 {
			result := tx.Model(&provider.Port{}).
				Where("id IN ? AND instance_id = ? AND provider_id = ? AND mapping_type = ? AND status IN ?", succeeded, instanceID, providerID, "controller", []string{"pending", "active"}).
				Updates(map[string]interface{}{"status": "active", "internal_host": targetHost, "mapping_method": "controller"})
			if result.Error != nil {
				return result.Error
			}
			var sshPort int
			if err := tx.Model(&provider.Port{}).
				Where("id IN ? AND instance_id = ? AND provider_id = ? AND is_ssh = ? AND status = ?", succeeded, instanceID, providerID, true, "active").
				Pluck("host_port", &sshPort).Error; err != nil {
				return err
			}
			if sshPort > 0 {
				if err := tx.Model(&provider.Instance{}).
					Where("id = ? AND provider_id = ?", instanceID, providerID).
					Update("ssh_port", sshPort).Error; err != nil {
					return err
				}
			}
		}
		if len(failed) > 0 {
			if err := tx.Model(&provider.Port{}).
				Where("id IN ? AND instance_id = ? AND provider_id = ? AND mapping_type = ?", failed, instanceID, providerID, "controller").
				Update("status", "failed").Error; err != nil {
				return err
			}
		}
		return nil
	})
	if finalizeErr != nil {
		for _, portID := range succeeded {
			if StopControllerPortForwardFunc != nil {
				StopControllerPortForwardFunc(portID)
			}
		}
		_ = db.Model(&provider.Port{}).
			Where("id IN ? AND instance_id = ? AND provider_id = ?", ids, instanceID, providerID).
			Update("status", "failed").Error
		return fmt.Errorf("提交控制端端口激活状态失败: %w", finalizeErr)
	}
	for _, portID := range failed {
		if StopControllerPortForwardFunc != nil {
			StopControllerPortForwardFunc(portID)
		}
	}
	if len(activationErrors) > 0 {
		return errors.Join(activationErrors...)
	}
	return nil
}

// GetInstancePortMappings 获取实例的端口映射
func (s *PortMappingService) GetInstancePortMappings(instanceID uint) ([]provider.Port, error) {
	var ports []provider.Port
	var instance provider.Instance
	if err := global.GetDB().Select("id", "status").Where("id = ?", instanceID).First(&instance).Error; err != nil {
		return nil, fmt.Errorf("实例不存在")
	}
	if err := ensureInstanceReadyForPortMapping(instance); err != nil {
		return nil, err
	}

	if err := global.GetDB().Where("instance_id = ?", instanceID).Find(&ports).Error; err != nil {
		global.APP_LOG.Error("获取实例端口映射失败", zap.Error(err), zap.Uint("instanceID", instanceID))
		return nil, err
	}

	return ports, nil
}

// GetActivePortMappingsForInstance returns already allocated active mappings without
// checking the instance lifecycle state. It is intended for internal create/reset
// flows that need the ports while the instance is still in a busy status.
func (s *PortMappingService) GetActivePortMappingsForInstance(instanceID uint) ([]provider.Port, error) {
	var ports []provider.Port
	if err := global.GetDB().
		Where("instance_id = ? AND status = 'active'", instanceID).
		Order("is_ssh DESC, host_port ASC").
		Find(&ports).Error; err != nil {
		global.APP_LOG.Error("获取实例已分配端口映射失败", zap.Error(err), zap.Uint("instanceID", instanceID))
		return nil, err
	}
	return ports, nil
}

// GetPortMappingsByInstanceID 获取指定实例的端口映射（别名方法）
func (s *PortMappingService) GetPortMappingsByInstanceID(instanceID uint) ([]provider.Port, error) {
	return s.GetInstancePortMappings(instanceID)
}

// GetUserPortMappings 获取用户的端口映射列表 - 简化显示格式
func (s *PortMappingService) GetUserPortMappings(userID uint, page, limit int, keyword, controllerHost string) ([]map[string]interface{}, int64, error) {
	// 首先获取用户的所有实例
	var instances []provider.Instance
	instanceQuery := global.GetDB().Where("user_id = ?", userID)

	if keyword != "" {
		instanceQuery = instanceQuery.Where("name LIKE ?", "%"+keyword+"%")
	}

	if err := instanceQuery.Find(&instances).Error; err != nil {
		global.APP_LOG.Error("获取用户实例失败", zap.Error(err))
		return nil, 0, err
	}

	if len(instances) == 0 {
		return []map[string]interface{}{}, 0, nil
	}

	// 获取实例ID列表和Provider ID列表
	instanceIDs := make([]uint, len(instances))
	instanceMap := make(map[uint]provider.Instance)
	providerIDsSet := make(map[uint]bool)

	for i, instance := range instances {
		instanceIDs[i] = instance.ID
		instanceMap[instance.ID] = instance
		if instance.ProviderID > 0 {
			providerIDsSet[instance.ProviderID] = true
		}
	}

	// 批量查询Provider信息
	providerMap := make(map[uint]provider.Provider)
	if len(providerIDsSet) > 0 {
		providerIDs := make([]uint, 0, len(providerIDsSet))
		for id := range providerIDsSet {
			providerIDs = append(providerIDs, id)
		}

		var providers []provider.Provider
		if err := global.GetDB().Where("id IN ?", providerIDs).Find(&providers).Error; err == nil {
			for _, prov := range providers {
				providerMap[prov.ID] = prov
			}
		}
	}

	// 查询这些实例的端口映射
	var allPorts []provider.Port
	if err := global.GetDB().Where("instance_id IN (?)", instanceIDs).
		Order("instance_id ASC, is_ssh DESC, created_at ASC").
		Find(&allPorts).Error; err != nil {
		global.APP_LOG.Error("获取端口映射失败", zap.Error(err))
		return nil, 0, err
	}

	// 按实例分组端口映射
	portsByInstance := make(map[uint][]provider.Port)
	for _, port := range allPorts {
		portsByInstance[port.InstanceID] = append(portsByInstance[port.InstanceID], port)
	}

	// 构建简化的返回结构
	var result []map[string]interface{}
	for _, instance := range instances {
		ports, exists := portsByInstance[instance.ID]
		if !exists || len(ports) == 0 {
			continue // 跳过没有端口映射的实例
		}

		// 分离SSH端口和其他端口
		var sshPort *provider.Port
		var samePortMappings []string   // 内外端口相同的映射
		var mappedPortDisplays []string // 内外端口不同的映射
		formatPortRange := func(start, end int) string {
			if end > start && end > 0 {
				return fmt.Sprintf("%d-%d", start, end)
			}
			return fmt.Sprintf("%d", start)
		}

		for _, port := range ports {
			if port.IsSSH {
				sshPort = &port
			} else {
				hostDisplay := formatPortRange(port.HostPort, port.HostPortEnd)
				guestDisplay := formatPortRange(port.GuestPort, port.GuestPortEnd)
				if port.HostPort == port.GuestPort && port.HostPortEnd == port.GuestPortEnd {
					samePortMappings = append(samePortMappings, hostDisplay)
				} else {
					// Keep the host-to-guest direction explicit. Previously these
					// mappings were appended to an unused slice and disappeared from
					// the response entirely.
					mappedPortDisplays = append(mappedPortDisplays, hostDisplay+":"+guestDisplay)
				}
			}
		}

		// 构建端口显示字符串
		var portDisplay string
		if sshPort != nil {
			portDisplay = fmt.Sprintf("SSH: %d", sshPort.HostPort)
		}

		// 如果有其他内外端口相同的映射，用逗号分隔显示
		displays := append(samePortMappings, mappedPortDisplays...)
		if len(displays) > 0 {
			if portDisplay != "" {
				portDisplay += ", " + strings.Join(displays, ", ")
			} else {
				portDisplay = strings.Join(displays, ", ")
			}
		}

		instanceData := map[string]interface{}{
			"instanceId":   instance.ID,
			"instanceName": instance.Name,
			"instanceType": instance.InstanceType,
			"status":       instance.Status,
			"sshPort":      nil,
			"portDisplay":  portDisplay,
			"totalPorts":   len(ports),
			"createdAt":    instance.CreatedAt,
		}

		if sshPort != nil {
			instanceData["sshPort"] = sshPort.HostPort
		}

		// 从预加载的map中获取Provider信息
		if instance.ProviderID > 0 {
			if providerInfo, ok := providerMap[instance.ProviderID]; ok {
				// agent+no_port_mapping模式：显示控制端访问地址，保持与前端访问路径一致。
				if providerInfo.ConnectionType == "agent" && providerInfo.NetworkType == "no_port_mapping" {
					if controllerHost != "" {
						instanceData["publicIP"] = controllerHost
					}
				} else {
					// 优先使用PortIP，如果为空则使用Endpoint
					endpoint := providerInfo.PortIP
					if endpoint == "" {
						endpoint = providerInfo.Endpoint
					}
					if endpoint != "" {
						// 如果Endpoint包含端口（如 "192.168.1.1:22"），只取IP部分
						if colonIndex := strings.LastIndex(endpoint, ":"); colonIndex > 0 {
							// 检查是否是IPv6地址
							if strings.Count(endpoint, ":") > 1 && !strings.HasPrefix(endpoint, "[") {
								// IPv6地址处理
								instanceData["publicIP"] = endpoint
							} else {
								// IPv4地址，移除端口部分
								instanceData["publicIP"] = endpoint[:colonIndex]
							}
						} else {
							instanceData["publicIP"] = endpoint
						}
					}
				}
				instanceData["providerName"] = providerInfo.Name
			}
		}

		result = append(result, instanceData)
	}

	// 分页处理
	total := int64(len(result))
	start := (page - 1) * limit
	end := start + limit

	if start >= len(result) {
		return []map[string]interface{}{}, total, nil
	}

	if end > len(result) {
		end = len(result)
	}

	return result[start:end], total, nil
}

// GetProviderPortUsage 获取Provider端口使用情况
func (s *PortMappingService) GetProviderPortUsage(providerID uint) (map[string]interface{}, error) {
	var providerInfo provider.Provider
	if err := global.GetDB().Where("id = ?", providerID).First(&providerInfo).Error; err != nil {
		return nil, fmt.Errorf("Provider不存在")
	}

	// 统计端口使用情况
	var totalPorts, usedPorts int64
	totalPorts = int64(providerInfo.PortRangeEnd - providerInfo.PortRangeStart + 1)

	global.GetDB().Model(&provider.Port{}).
		Where("provider_id = ? AND status = 'active'", providerID).
		Count(&usedPorts)

	return map[string]interface{}{
		"providerID":        providerID,
		"portRangeStart":    providerInfo.PortRangeStart,
		"portRangeEnd":      providerInfo.PortRangeEnd,
		"nextAvailablePort": providerInfo.NextAvailablePort,
		"totalPorts":        totalPorts,
		"usedPorts":         usedPorts,
		"availablePorts":    totalPorts - usedPorts,
		"usageRate":         float64(usedPorts) / float64(totalPorts) * 100,
		"defaultPortCount":  providerInfo.DefaultPortCount,
		"enableIPv6":        providerInfo.NetworkType == "nat_ipv4_ipv6" || providerInfo.NetworkType == "dedicated_ipv4_ipv6" || providerInfo.NetworkType == "ipv6_only",
	}, nil
}
