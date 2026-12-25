package lxd

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"oneclickvirt/global"
	providerModel "oneclickvirt/model/provider"
	"oneclickvirt/provider"
	"oneclickvirt/service/userquota"
	"oneclickvirt/utils"

	"go.uber.org/zap"
)

// stopInstanceForConfig stops an instance idempotently before changing
// network devices.  Agent transports can return a non-zero exit code when a
// guest is already stopped or does not respond to a graceful shutdown, so the
// state is checked before and after a bounded force-stop fallback.
func (l *LXDProvider) stopInstanceForConfig(ctx context.Context, instanceName string) error {
	global.APP_LOG.Debug("安全停止实例进行配置", zap.String("instanceName", instanceName))

	if ctx == nil {
		ctx = context.Background()
	}
	statusCmd := lxdInstanceStatusCommand(instanceName)
	statusOutput, statusErr := utils.ExecuteShellCommandContext(ctx, l.sshClient, statusCmd)
	if statusErr == nil && strings.EqualFold(strings.TrimSpace(statusOutput), "stopped") {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	stopCmd := fmt.Sprintf("lxc stop %s --timeout=30", shellSingleQuote(instanceName))
	// Some LXD/QEMU combinations ignore the CLI timeout while the guest agent
	// is unresponsive. Bound the controller-side SSH channel as well so the
	// force-stop fallback can actually run.
	stopCtx, stopCancel := context.WithTimeout(ctx, 45*time.Second)
	output, stopErr := utils.ExecuteShellCommandContext(stopCtx, l.sshClient, stopCmd)
	stopCancel()
	if stopErr != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		// A graceful stop may fail for a copied guest whose init process does
		// not handle the shutdown signal.  Confirm that it is still running,
		// then use the bounded force variant instead of reporting a false task
		// failure for an already-stopped guest.
		statusOutput, statusErr = utils.ExecuteShellCommandContext(ctx, l.sshClient, statusCmd)
		if statusErr == nil && strings.EqualFold(strings.TrimSpace(statusOutput), "stopped") {
			return nil
		}
		forceCmd := fmt.Sprintf("lxc stop %s --force --timeout=30", shellSingleQuote(instanceName))
		forceCtx, forceCancel := context.WithTimeout(ctx, 45*time.Second)
		forceOutput, forceErr := utils.ExecuteShellCommandContext(forceCtx, l.sshClient, forceCmd)
		forceCancel()
		if forceErr != nil {
			statusAfter, statusAfterErr := utils.ExecuteShellCommandContext(ctx, l.sshClient, statusCmd)
			if statusAfterErr == nil && strings.EqualFold(strings.TrimSpace(statusAfter), "stopped") {
				return nil
			}
			return fmt.Errorf("停止实例失败: graceful=%v output=%q; force=%v output=%q; status=%v output=%q", stopErr, utils.TruncateString(strings.TrimSpace(output), 1200), forceErr, utils.TruncateString(strings.TrimSpace(forceOutput), 1200), statusAfterErr, utils.TruncateString(strings.TrimSpace(statusAfter), 500))
		}
		global.APP_LOG.Debug("实例已通过强制停止完成", zap.String("instanceName", instanceName))
		return nil
	}
	global.APP_LOG.Debug("实例已安全停止", zap.String("instanceName", instanceName))
	return nil
}

// configureNetworkLimits 配置网络限速
func (l *LXDProvider) configureNetworkLimits(instanceName string, networkConfig NetworkConfig) error {
	global.APP_LOG.Debug("配置网络限速",
		zap.String("instanceName", instanceName),
		zap.Int("inSpeed", networkConfig.InSpeed),
		zap.Int("outSpeed", networkConfig.OutSpeed))

	var speedLimit int
	if networkConfig.InSpeed == networkConfig.OutSpeed {
		speedLimit = networkConfig.InSpeed
	} else {
		if networkConfig.InSpeed > networkConfig.OutSpeed {
			speedLimit = networkConfig.InSpeed
		} else {
			speedLimit = networkConfig.OutSpeed
		}
	}

	// 获取实例的网络接口列表
	interfaceListCmd := fmt.Sprintf("lxc config device list %s", shellSingleQuote(instanceName))
	output, err := l.sshClient.Execute(interfaceListCmd)

	var targetInterface string
	if err == nil {
		// 从输出中找到网络接口
		lines := strings.Split(output, "\n")
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line == "eth0" || line == "eth0:" || strings.HasPrefix(line, "eth0 ") {
				targetInterface = "eth0"
				break
			} else if line == "enp5s0" || line == "enp5s0:" || strings.HasPrefix(line, "enp5s0 ") {
				targetInterface = "enp5s0"
				break
			}
		}
	}

	// 如果没有找到网络接口，默认尝试eth0
	if targetInterface == "" {
		targetInterface = "eth0"
		global.APP_LOG.Warn("未找到网络接口，默认使用eth0", zap.String("instanceName", instanceName))
	}

	// 配置网络限速
	egressCmd := fmt.Sprintf("lxc config device override %s %s limits.egress=%dMbit limits.ingress=%dMbit limits.max=%dMbit",
		shellSingleQuote(instanceName), shellSingleQuote(targetInterface), networkConfig.OutSpeed, networkConfig.InSpeed, speedLimit)

	_, err = l.sshClient.Execute(egressCmd)
	if err != nil {
		// 如果失败且不是eth0，再试一次eth0
		if targetInterface != "eth0" {
			global.APP_LOG.Debug("配置主接口失败，尝试eth0",
				zap.String("interface", targetInterface),
				zap.Error(err))

			ethCmd := fmt.Sprintf("lxc config device override %s eth0 limits.egress=%dMbit limits.ingress=%dMbit limits.max=%dMbit",
				shellSingleQuote(instanceName), networkConfig.OutSpeed, networkConfig.InSpeed, speedLimit)

			_, err = l.sshClient.Execute(ethCmd)
			if err != nil {
				return fmt.Errorf("配置网络限速失败: %w", err)
			}
			targetInterface = "eth0"
		} else {
			return fmt.Errorf("配置网络限速失败: %w", err)
		}
	}

	global.APP_LOG.Debug("网络限速配置成功",
		zap.String("instanceName", instanceName),
		zap.String("interface", targetInterface),
		zap.Int("speedLimit", speedLimit))

	return nil
}

// setIPAddressBinding 设置IP地址绑定
func (l *LXDProvider) setIPAddressBinding(instanceName, instanceIP string) error {
	if l.sshClient == nil {
		return fmt.Errorf("SSH client不可用，无法固定实例IP地址")
	}
	return utils.SetLXCIPv4Binding(l.sshClient, "lxc", instanceName, instanceIP)
}

// getBandwidthFromProvider 从Provider配置获取带宽设置，并结合用户等级限制
func (l *LXDProvider) getBandwidthFromProvider(userLevel int) (inSpeed, outSpeed int, err error) {
	// 获取Provider信息
	var providerInfo providerModel.Provider
	if global.GetDB() == nil {
		return 300, 300, nil
	}
	if err := global.GetDB().Where("id = ?", l.config.ID).First(&providerInfo).Error; err != nil {
		// 如果获取Provider失败，使用默认值
		global.APP_LOG.Warn("无法获取Provider配置，使用默认带宽",
			zap.Uint("provider_id", l.config.ID),
			zap.String("provider", l.config.Name),
			zap.Error(err))
		return 300, 300, nil // 默认300Mbps
	}

	// 基础带宽配置（来自Provider）
	providerInSpeed := providerInfo.DefaultInboundBandwidth
	providerOutSpeed := providerInfo.DefaultOutboundBandwidth

	// 获取用户等级对应的带宽限制
	userBandwidthLimit := l.getUserLevelBandwidth(userLevel)

	// 选择更小的值作为实际带宽限制（用户等级限制 vs Provider默认值）
	inSpeed = providerInSpeed
	if userBandwidthLimit > 0 && userBandwidthLimit < providerInSpeed {
		inSpeed = userBandwidthLimit
	}

	outSpeed = providerOutSpeed
	if userBandwidthLimit > 0 && userBandwidthLimit < providerOutSpeed {
		outSpeed = userBandwidthLimit
	}

	// 设置默认值（如果配置为0）
	if inSpeed <= 0 {
		inSpeed = 100 // 默认100Mbps
	}
	if outSpeed <= 0 {
		outSpeed = 100 // 默认100Mbps
	}

	// 确保不超过Provider的最大限制
	if providerInfo.MaxInboundBandwidth > 0 && inSpeed > providerInfo.MaxInboundBandwidth {
		inSpeed = providerInfo.MaxInboundBandwidth
	}
	if providerInfo.MaxOutboundBandwidth > 0 && outSpeed > providerInfo.MaxOutboundBandwidth {
		outSpeed = providerInfo.MaxOutboundBandwidth
	}

	global.APP_LOG.Debug("从Provider配置和用户等级获取带宽设置",
		zap.String("provider", l.config.Name),
		zap.Int("inSpeed", inSpeed),
		zap.Int("outSpeed", outSpeed),
		zap.Int("userLevel", userLevel),
		zap.Int("userBandwidthLimit", userBandwidthLimit),
		zap.Int("providerDefault", providerInSpeed))

	return inSpeed, outSpeed, nil
}

// getUserLevelBandwidth 根据用户等级获取带宽限制
// getUserLevelBandwidth 根据用户等级获取带宽限制
func (i *LXDProvider) getUserLevelBandwidth(userLevel int) int {
	levelLimit, err := userquota.ResolveLevelLimit(userLevel)
	if err != nil {
		global.APP_LOG.Warn("获取用户等级带宽限制失败，使用等级1默认值",
			zap.Int("userLevel", userLevel),
			zap.Error(err))
		levelLimit, _ = userquota.ResolveLevelLimit(1)
	}
	bandwidth := userquota.ResourceInt(levelLimit.MaxResources, "bandwidth")
	if bandwidth <= 0 {
		return 100
	}
	return bandwidth
}

// tryUseExistingNetworkConfig 尝试使用现有的网络配置继续
func (l *LXDProvider) tryUseExistingNetworkConfig(ctx context.Context, config provider.InstanceConfig, networkConfig NetworkConfig) error {
	global.APP_LOG.Debug("尝试使用现有网络配置",
		zap.String("instanceName", config.Name))

	// 检查实例是否仍在运行
	statusCmd := lxdInstanceStatusCommand(config.Name)
	output, err := l.sshClient.Execute(statusCmd)
	if err != nil {
		return fmt.Errorf("检查实例状态失败: %w", err)
	}

	status := utils.CleanCommandOutput(output)
	if status != "RUNNING" {
		global.APP_LOG.Warn("实例未运行，尝试启动",
			zap.String("instanceName", config.Name),
			zap.String("status", status))

		// 尝试启动实例
		startCmd := fmt.Sprintf("lxc start %s", shellSingleQuote(config.Name))
		_, err := l.sshClient.Execute(startCmd)
		if err != nil {
			return fmt.Errorf("启动实例失败: %w", err)
		}

		// 等待实例网络就绪（根据实例类型选择合适的等待方法）
		global.APP_LOG.Debug("等待实例网络就绪后再配置端口映射",
			zap.String("instanceName", config.Name))

		// 判断实例类型
		typeCmd := fmt.Sprintf("lxc info %s | grep \"Type:\" | awk '{print $2}'", shellSingleQuote(config.Name))
		typeOutput, err := l.sshClient.Execute(typeCmd)
		instanceType := strings.TrimSpace(typeOutput)

		if err == nil && (instanceType == "virtual-machine" || instanceType == "vm") {
			// 虚拟机需要更长的等待时间
			if err := l.waitForVMNetworkReady(config.Name); err != nil {
				global.APP_LOG.Warn("等待虚拟机网络就绪超时，继续尝试配置",
					zap.String("instanceName", config.Name),
					zap.Error(err))
			}
		} else {
			// 容器使用较短的等待时间
			if err := l.waitForContainerNetworkReady(config.Name); err != nil {
				global.APP_LOG.Warn("等待容器网络就绪超时，继续尝试配置",
					zap.String("instanceName", config.Name),
					zap.Error(err))
			}
		}
	}

	// IPv6-only instances may not expose an IPv4 lease at all. Let the port
	// mapping path resolve their IPv6 address instead of treating that as a
	// failed network configuration.
	instanceIP := ""
	if networkConfig.NetworkType != "ipv6_only" {
		var err error
		instanceIP, err = l.getInstanceIP(config.Name)
		if err != nil {
			global.APP_LOG.Warn("无法获取实例IPv4地址，跳过网络配置",
				zap.String("instanceName", config.Name), zap.Error(err))
			return fmt.Errorf("无法获取实例IPv4地址: %w", err)
		}
	}

	global.APP_LOG.Debug("成功获取现有实例IP地址",
		zap.String("instanceName", config.Name),
		zap.String("instanceIP", instanceIP))

	hostIP := ""
	if networkConfig.NetworkType != "ipv6_only" {
		var err error
		hostIP, err = l.getHostIP()
		if err != nil {
			global.APP_LOG.Warn("无法获取主机IPv4地址，使用默认配置", zap.Error(err))
			hostIP = "0.0.0.0"
		}
	}

	global.APP_LOG.Debug("使用现有网络配置继续配置",
		zap.String("instanceName", config.Name),
		zap.String("instanceIP", instanceIP),
		zap.String("hostIP", hostIP))

	// 为了确保 proxy 设备正确初始化，停止容器后添加设备再启动
	// 这是 LXD 的最佳实践，特别是在 Ubuntu 24 上
	global.APP_LOG.Debug("停止实例以配置端口映射",
		zap.String("instanceName", config.Name))

	if instanceIP != "" {
		if err := l.setIPAddressBinding(config.Name, instanceIP); err != nil {
			global.APP_LOG.Warn("设置IP地址绑定失败", zap.Error(err))
		}
	}
	if err := l.stopInstanceForConfig(ctx, config.Name); err != nil {
		return fmt.Errorf("停止实例以配置端口映射失败: %w", err)
	} else {
		// IPv6-only 的目标地址要在 configureIPv6Network 创建 eth1 后才
		// 可用。正常路径会在该阶段之后重新停止实例并配置 proxy；这里
		// 也必须保持相同顺序，否则重启失败时会永久漏掉 IPv6 映射。
		if networkConfig.NetworkType != "ipv6_only" {
			if err := l.configureInitialPortMappingsWithIP(config.Name, networkConfig, instanceIP); err != nil {
				return fmt.Errorf("配置端口映射失败: %w", err)
			}
		}

		// 重新启动实例
		if err := l.StartInstance(ctx, config.Name); err != nil {
			return fmt.Errorf("重新启动实例失败: %w", err)
		}
	}

	// 尝试配置防火墙端口（如果失败只记录警告）
	if err := l.configureFirewallPorts(config.Name); err != nil {
		global.APP_LOG.Warn("配置防火墙端口失败，但继续",
			zap.String("instanceName", config.Name),
			zap.Error(err))
	}

	return nil
}

// ensureIPv4OnHostInterface 确保独立 IPv4 地址已绑定到宿主机网络接口。
// 若尚未绑定，则自动将其以 /32 路由模式添加到宿主机主出口接口。
// 这是使用独立 IPv4（dedicated_ipv4 / dedicated_ipv4_ipv6）创建实例的前置条件检查。
func (l *LXDProvider) ensureIPv4OnHostInterface(ipv4 string) error {
	if ipv4 == "" {
		return nil
	}

	// 清理 IP 地址格式（去除 CIDR 前缀、多余空格等）
	cleanIP := strings.TrimSpace(ipv4)
	if idx := strings.IndexByte(cleanIP, '/'); idx != -1 {
		cleanIP = cleanIP[:idx]
	}
	if parsed := net.ParseIP(cleanIP); parsed == nil || parsed.To4() == nil {
		return fmt.Errorf("无效的独立IPv4地址: %s", cleanIP)
	}

	global.APP_LOG.Debug("检查独立IPv4是否已绑定到宿主机网络接口",
		zap.String("ip", cleanIP))

	// 检查该 IP 是否已绑定到宿主机的任意网络接口
	checkCmd := fmt.Sprintf("ip addr show | grep -w %s", shellSingleQuote(cleanIP))
	output, err := l.sshClient.Execute(checkCmd)
	if err == nil && strings.Contains(output, cleanIP) {
		global.APP_LOG.Debug("独立IPv4已绑定到宿主机接口，无需添加",
			zap.String("ip", cleanIP))
		return nil
	}

	global.APP_LOG.Debug("独立IPv4未绑定到宿主机接口，正在自动添加",
		zap.String("ip", cleanIP))

	// 获取宿主机出口网络接口（具有默认路由的接口）
	getPrimaryIfaceCmd := `ip route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<=NF;i++){if($i=="dev"){print $(i+1);exit}}}'`
	ifaceOutput, ifaceErr := l.sshClient.Execute(getPrimaryIfaceCmd)
	primaryIface := strings.TrimSpace(ifaceOutput)
	if ifaceErr != nil || primaryIface == "" {
		// 回退方案：取第一个全局 IPv4 地址所在接口（排除 loopback 与链路本地地址）
		fallbackCmd := `ip -o -4 addr show up | awk '$4!~/^127\./ && $4!~/^169\.254\./ {print $2; exit}'`
		fallbackOutput, fallbackErr := l.sshClient.Execute(fallbackCmd)
		if fallbackErr != nil || strings.TrimSpace(fallbackOutput) == "" {
			return fmt.Errorf("无法确定宿主机主网络接口，请手动将 %s/32 绑定到对应接口", cleanIP)
		}
		primaryIface = strings.TrimSpace(fallbackOutput)
	}

	// 以 /32 方式将独立 IPv4 添加到宿主机接口（路由模式，适合绝大多数云服务器场景）
	addCmd := fmt.Sprintf("ip addr add %s/32 dev %s", shellSingleQuote(cleanIP), shellSingleQuote(primaryIface))
	if _, addErr := l.sshClient.Execute(addCmd); addErr != nil {
		// 并发场景下可能已被其他操作添加，再次确认
		output2, checkErr2 := l.sshClient.Execute(checkCmd)
		if checkErr2 == nil && strings.Contains(output2, cleanIP) {
			global.APP_LOG.Debug("独立IPv4已由并发操作绑定，跳过",
				zap.String("ip", cleanIP))
			return nil
		}
		return fmt.Errorf("自动绑定独立IPv4 %s 到宿主机接口 %s 失败: %w", cleanIP, primaryIface, addErr)
	}

	global.APP_LOG.Debug("成功将独立IPv4绑定到宿主机接口",
		zap.String("ip", cleanIP),
		zap.String("interface", primaryIface))
	return nil
}
