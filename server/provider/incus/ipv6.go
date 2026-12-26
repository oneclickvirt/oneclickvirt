package incus

import (
	"context"
	"fmt"
	"strings"
	"time"

	"oneclickvirt/global"
	"oneclickvirt/utils"

	"go.uber.org/zap"
)

// IPv6Config IPv6配置结构
type IPv6Config struct {
	ContainerName         string
	ContainerIPv6         string
	HostIPv6Prefix        string
	IPv6Length            int
	Interface             string
	Gateway               string
	UseIptables           bool
	UseNetworkDevice      bool
	RoutedCIDR            string
	RoutedGateway         string
	RoutedBridge          string
	RoutedTunnelInterface string
	InstanceType          string
}

// isPrivateIPv6 检查是否为私有IPv6地址
func (i *IncusProvider) isPrivateIPv6(address string) bool {
	return !utils.IsPublicIPv6(address)
}

// selectHostIPv6InterfaceNetwork keeps the selected address pool paired with
// its owning interface. This matters on PVE-style hosts where vmbr0 owns an
// IPv6 /128 default route while vmbr2 carries the delegated allocation prefix.
func (i *IncusProvider) selectHostIPv6InterfaceNetwork(ctx context.Context, requireAssignable bool) (utils.IPv6InterfaceNetwork, error) {
	routeOutput, err := i.sshClient.Execute("LC_ALL=C NO_COLOR=1 ip -j -6 route show default")
	if err != nil {
		// A host can have a delegated prefix before its default route is ready.
		routeOutput = "[]"
	}
	addressOutput, err := i.sshClient.Execute("LC_ALL=C NO_COLOR=1 ip -j -6 addr show scope global")
	if err != nil {
		return utils.IPv6InterfaceNetwork{}, fmt.Errorf("获取本机IPv6接口地址失败: %w", err)
	}
	selected, err := utils.SelectPublicIPv6InterfaceNetworkJSON(addressOutput, routeOutput, requireAssignable)
	if err != nil {
		return utils.IPv6InterfaceNetwork{}, fmt.Errorf("%w: output=%s", err, utils.SanitizeUserInput(strings.TrimSpace(addressOutput)))
	}
	return selected, nil
}

// checkIPv6 检查并获取IPv6地址
func (i *IncusProvider) checkIPv6(ctx context.Context) (string, error) {
	// A routed container prefix must be present on this host. An egress API can
	// report an address owned by an upstream NAT or tunnel and is not valid input
	// for local IPv6 allocation.
	cmd := "LC_ALL=C NO_COLOR=1 ip -j -6 addr show scope global"
	output, err := i.sshClient.Execute(cmd)
	if err == nil {
		if selected, parseErr := utils.SelectPublicIPv6InterfaceNetworkJSON(output, "[]", false); parseErr == nil {
			ipv6 := selected.Network.Address.String()
			global.APP_LOG.Debug("从本地接口获取到IPv6地址", zap.String("ipv6", ipv6))
			return ipv6, nil
		}
	}
	return "", fmt.Errorf("未检测到本机绑定的有效公网IPv6地址")
}

// getContainerIPv6 获取容器内网IPv6地址
func (i *IncusProvider) getContainerIPv6(ctx context.Context, containerName string) (string, error) {
	// Native IPv6 is usually on eth0, whereas a static/routed allocation is
	// attached as eth1.  Reading only eth0 leaves the later port-mapping phase
	// without a target even though the IPv6 device was configured correctly.
	cmd := fmt.Sprintf("incus list %s --format=json | jq -r '.[0].state.network | to_entries[]?.value.addresses[]? | select(.family==\"inet6\" and .scope==\"global\") | .address'", shellSingleQuote(containerName))
	var lastOutput string
	var lastErr error
	// DHCPv6/SLAAC leases can appear well after the runtime reports RUNNING,
	// especially immediately after a rebuild. Keep the wait bounded while
	// allowing the guest network a realistic convergence window.
	for attempt := 1; attempt <= 10; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		output, err := i.sshClient.ExecuteContext(ctx, cmd)
		lastOutput, lastErr = output, err
		if err == nil {
			if ipv6, parseErr := utils.ParseFirstIPv6AddressOutput(output); parseErr == nil {
				global.APP_LOG.Debug("获取到容器IPv6地址",
					zap.String("container", containerName),
					zap.String("ipv6", ipv6),
					zap.Int("attempt", attempt))
				return ipv6, nil
			}
		}
		if attempt < 10 {
			if err := utils.SleepContext(ctx, 3*time.Second); err != nil {
				return "", err
			}
		}
	}
	if lastErr != nil {
		return "", fmt.Errorf("获取容器IPv6地址失败: %w", lastErr)
	}
	return "", fmt.Errorf("容器IPv6输出无效: %w: output=%s", fmt.Errorf("输出中未找到有效的IPv6地址"), summarizeIPv6ProbeOutput(lastOutput))
}

// GetInstanceIPv6 获取实例的内网IPv6地址 (公开方法)
func (i *IncusProvider) GetInstanceIPv6(ctx context.Context, instanceName string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.EqualFold(strings.TrimSpace(i.config.ExecutionRule), "api_only") {
		if i.apiClient == nil {
			return "", fmt.Errorf("API客户端不可用")
		}
		state, err := i.apiGetInstanceResource(ctx, instanceName, "/state")
		if err != nil {
			return "", err
		}
		if address := i.apiInstanceIPv6(state); address != "" {
			return address, nil
		}
		return "", fmt.Errorf("实例未分配IPv6地址")
	}
	// The controller-owned allocation survives a stop and is the most reliable
	// source while a proxy device is being added.
	if output, err := i.sshClient.ExecuteContext(ctx, fmt.Sprintf("cat %s 2>/dev/null", shellSingleQuote(instanceName+"_v6"))); err == nil {
		if ipv6, parseErr := utils.ParseFirstIPv6AddressOutput(output); parseErr == nil {
			return ipv6, nil
		}
	}
	return i.getContainerIPv6(ctx, instanceName)
}

// GetInstanceIPv4 获取实例的内网IPv4地址 (公开方法)
func (i *IncusProvider) GetInstanceIPv4(ctx context.Context, instanceName string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.EqualFold(strings.TrimSpace(i.config.ExecutionRule), "api_only") {
		if i.apiClient == nil {
			return "", fmt.Errorf("API客户端不可用")
		}
		state, err := i.apiGetInstanceResource(ctx, instanceName, "/state")
		ip := ""
		if err == nil {
			ip = i.apiInstanceIPv4(state)
		}
		if ip == "" {
			leaseIP, _, leaseErr := i.apiIPv4FromNetworkLeases(ctx, instanceName)
			if leaseErr != nil {
				return "", leaseErr
			}
			if leaseIP == "" {
				if err != nil {
					return "", err
				}
				return "", fmt.Errorf("实例尚未获得IPv4地址")
			}
			ip = leaseIP
		}
		return ip, nil
	}
	// 复用已有的getInstanceIP方法来获取内网IPv4地址
	return i.getInstanceIP(instanceName)
}

// GetInstancePublicIPv6 获取实例的公网IPv6地址
func (i *IncusProvider) GetInstancePublicIPv6(ctx context.Context, instanceName string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.EqualFold(strings.TrimSpace(i.config.ExecutionRule), "api_only") {
		if i.apiClient == nil {
			return "", fmt.Errorf("API客户端不可用")
		}
		state, err := i.apiGetInstanceResource(ctx, instanceName, "/state")
		if err != nil {
			return "", err
		}
		if address := i.apiInstanceIPv6(state); utils.IsPublicIPv6(address) {
			return address, nil
		}
		return "", fmt.Errorf("实例未分配公网IPv6地址")
	}
	// 尝试从保存的IPv6文件中读取公网IPv6地址
	publicIPv6Cmd := fmt.Sprintf("cat %s 2>/dev/null | tail -1", shellSingleQuote(instanceName+"_v6"))
	publicIPv6Output, err := i.sshClient.ExecuteContext(ctx, publicIPv6Cmd)
	if err == nil {
		publicIPv6, parseErr := utils.ParseFirstIPv6AddressOutput(publicIPv6Output)
		if parseErr == nil && !i.isPrivateIPv6(publicIPv6) {
			global.APP_LOG.Debug("从文件获取到公网IPv6地址",
				zap.String("instanceName", instanceName),
				zap.String("publicIPv6", publicIPv6))
			return publicIPv6, nil
		}
	}

	// 如果文件中没有，尝试从eth1网络设备获取
	eth1Cmd := fmt.Sprintf("incus list %s --format json | jq -r '.[0].state.network.eth1.addresses[]? | select(.family==\"inet6\" and .scope==\"global\") | .address' 2>/dev/null", shellSingleQuote(instanceName))
	eth1Output, err := i.sshClient.ExecuteContext(ctx, eth1Cmd)
	if err == nil {
		eth1IPv6, parseErr := utils.ParseFirstIPv6AddressOutput(eth1Output)
		if parseErr == nil && !i.isPrivateIPv6(eth1IPv6) {
			global.APP_LOG.Debug("从eth1获取到公网IPv6地址",
				zap.String("instanceName", instanceName),
				zap.String("publicIPv6", eth1IPv6))
			return eth1IPv6, nil
		}
	}

	// 如果都没有获取到，返回空（表示没有公网IPv6）
	return "", fmt.Errorf("实例未分配公网IPv6地址")
}

// GetVethInterfaceName 获取容器对应的宿主机veth接口名称（IPv4）
// 通过 incus config show 获取 volatile.eth0.host_name
func (i *IncusProvider) GetVethInterfaceName(ctx context.Context, instanceName string) (string, error) {
	cmd := fmt.Sprintf("incus config show %s | grep 'volatile.eth0.host_name:' | awk '{print $2}'", shellSingleQuote(instanceName))
	output, err := i.sshClient.Execute(cmd)
	if err != nil {
		return "", fmt.Errorf("获取veth接口名称失败: %w", err)
	}

	vethName, parseErr := utils.ParseFirstNetworkInterfaceOutput(output)
	if parseErr != nil {
		return "", fmt.Errorf("veth接口名称输出无效: %w", parseErr)
	}

	global.APP_LOG.Debug("获取到veth接口名称",
		zap.String("instanceName", instanceName),
		zap.String("vethInterface", vethName))

	return vethName, nil
}

// GetVethInterfaceNameV6 获取容器对应的宿主机veth接口名称（IPv6）
// 通过 incus config show 获取 volatile.eth1.host_name（如果存在）
func (i *IncusProvider) GetVethInterfaceNameV6(ctx context.Context, instanceName string) (string, error) {
	cmd := fmt.Sprintf("incus config show %s | grep 'volatile.eth1.host_name:' | awk '{print $2}'", shellSingleQuote(instanceName))
	output, err := i.sshClient.Execute(cmd)
	if err != nil {
		return "", fmt.Errorf("获取veth接口名称(IPv6)失败: %w", err)
	}

	if strings.TrimSpace(output) == "" {
		// 如果没有eth1，可能使用eth0，返回eth0的veth接口
		return i.GetVethInterfaceName(ctx, instanceName)
	}
	vethName, parseErr := utils.ParseFirstNetworkInterfaceOutput(output)
	if parseErr != nil {
		return "", fmt.Errorf("IPv6 veth接口名称输出无效: %w", parseErr)
	}

	global.APP_LOG.Debug("获取到veth接口名称(IPv6)",
		zap.String("instanceName", instanceName),
		zap.String("vethInterface", vethName))

	return vethName, nil
}

// getIPv6GatewayInfo 获取IPv6网关信息
func (i *IncusProvider) getIPv6GatewayInfo(ctx context.Context) (string, error) {
	output, err := i.sshClient.Execute("LC_ALL=C NO_COLOR=1 ip -j -6 route show default")
	if err != nil {
		return "N", fmt.Errorf("获取IPv6网关信息失败: %w", err)
	}
	linkLocal, err := utils.IPv6DefaultGatewayIsLinkLocalJSON(output)
	if err != nil {
		return "N", fmt.Errorf("解析IPv6网关信息失败: %w", err)
	}
	if linkLocal {
		return "Y", nil
	}
	return "N", nil
}

// setupNetworkDeviceIPv6 配置网络设备方式的IPv6
