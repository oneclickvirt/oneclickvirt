package docker

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"oneclickvirt/global"
	"oneclickvirt/provider"
	"oneclickvirt/provider/health"
	"oneclickvirt/utils"

	"go.uber.org/zap"
)

// ContainerRuntimeConfig 容器运行时配置，用于参数化 docker/podman/containerd 之间的差异
type ContainerRuntimeConfig struct {
	ProviderType      string // "docker", "podman", "containerd", "orbstack"
	CLI               string // "docker", "podman", "nerdctl"
	IPv4Network       string // "" 表示使用默认 bridge, 否则为 "podman-net" / "containerd-net"
	IPv4Subnet        string // IPv4子网，用于配置iptables路由规则（podman/containerd: "172.20.0.0/16"，docker留空）
	IPv6Network       string // "ipv6_net", "podman-ipv6", "containerd-ipv6"
	ImageDir          string // 远程镜像下载目录
	IPv6CheckFile     string // IPv6 地址配置文件路径
	StorageDriverFile string // 存储驱动缓存文件路径
	ScriptRepo        string // SSH 脚本所在 GitHub 仓库 (org/repo)
	ServiceCheckName  string // 健康检查使用的 CLI 名称
}

// defaultDockerRuntime Docker 默认运行时配置
var defaultDockerRuntime = ContainerRuntimeConfig{
	ProviderType:      "docker",
	CLI:               "docker",
	IPv4Network:       "", // 使用默认 bridge
	IPv6Network:       "ipv6_net",
	ImageDir:          "/usr/local/bin/docker_ct_images",
	IPv6CheckFile:     "/usr/local/bin/docker_check_ipv6",
	StorageDriverFile: "/usr/local/bin/docker_storage_driver",
	ScriptRepo:        "oneclickvirt/docker",
	ServiceCheckName:  "docker",
}

var orbstackRuntime = ContainerRuntimeConfig{
	ProviderType:      "orbstack",
	CLI:               "docker",
	IPv4Network:       "",
	IPv6Network:       "ipv6_net",
	ImageDir:          "/usr/local/bin/orbstack_ct_images",
	IPv6CheckFile:     "/usr/local/bin/orbstack_check_ipv6",
	StorageDriverFile: "/usr/local/bin/orbstack_storage_driver",
	ScriptRepo:        "oneclickvirt/docker",
	ServiceCheckName:  "docker",
}

const (
	dockerIPv6NetworkModeFile   = "/usr/local/bin/docker_ipv6_network_mode"
	dockerIPv6NetworkModeNAT    = "nat"
	dockerIPv6NetworkModeManual = "manual"
	dockerIPv6NDPReadyFile      = "/usr/local/bin/docker_ipv6_ndp_ready"
	dockerIPv6NDPRequiredFile   = "/usr/local/bin/docker_ipv6_ndp_required"
)

func rejectNAT66PublicStaticIPv6(staticIPv6 string, nat66 bool) error {
	if !nat66 || strings.TrimSpace(staticIPv6) == "" {
		return nil
	}
	normalized, err := utils.NormalizeIPv6Address(staticIPv6)
	if err == nil && utils.IsPublicIPv6(normalized) {
		return fmt.Errorf("节点 Docker IPv6 当前仅提供 ULA NAT66 出站连接，不能分配公网静态 IPv6 %s", normalized)
	}
	return nil
}

type DockerProvider struct {
	config           provider.NodeConfig
	runtime          ContainerRuntimeConfig
	sshClient        *utils.SafeShellExecutor // 永不为nil，所有方法安全调用
	connected        bool
	healthChecker    health.HealthChecker
	version          string             // CLI 版本
	mu               sync.RWMutex       // 保护并发访问
	imageImportGroup singleflight.Group // 防止同一镜像并发下载/加载
}

func NewDockerProvider() provider.Provider {
	return NewContainerProvider(defaultDockerRuntime)
}

func NewOrbstackProvider() provider.Provider {
	return NewContainerProvider(orbstackRuntime)
}

// NewContainerProvider 创建使用指定运行时配置的容器 Provider
func NewContainerProvider(runtime ContainerRuntimeConfig) provider.Provider {
	return &DockerProvider{
		runtime:   runtime,
		sshClient: utils.NewSafeShellExecutor(nil),
	}
}

func (d *DockerProvider) GetType() string {
	return d.runtime.ProviderType
}

func (d *DockerProvider) GetName() string {
	return d.config.Name
}

func (d *DockerProvider) GetSupportedInstanceTypes() []string {
	return []string{"container"}
}

func (d *DockerProvider) Connect(ctx context.Context, config provider.NodeConfig) error {
	d.config = config
	global.APP_LOG.Info("Container provider开始连接",
		zap.String("type", d.runtime.ProviderType),
		zap.String("host", utils.TruncateString(config.Host, 32)),
		zap.Int("port", config.Port))

	// 设置SSH超时配置
	sshConnectTimeout := config.SSHConnectTimeout
	sshExecuteTimeout := config.SSHExecuteTimeout
	if sshConnectTimeout <= 0 {
		sshConnectTimeout = 30 // 默认30秒
	}
	if sshExecuteTimeout <= 0 {
		sshExecuteTimeout = 300 // 默认300秒
	}

	sshConfig := utils.SSHConfig{
		Host:                 config.Host,
		Port:                 config.Port,
		Username:             config.Username,
		Password:             config.Password,
		PrivateKey:           config.PrivateKey,
		PrivateKeyPassphrase: config.PrivateKeyPassphrase,
		ConnectTimeout:       time.Duration(sshConnectTimeout) * time.Second,
		ExecuteTimeout:       time.Duration(sshExecuteTimeout) * time.Second,
	}
	client, err := utils.NewSSHClient(sshConfig)
	if err != nil {
		return fmt.Errorf("failed to connect via SSH: %w", err)
	}

	d.sshClient.SetExecutor(client)
	d.connected = true

	// 初始化健康检查器，使用Provider的SSH连接，避免创建独立连接导致节点混淆
	healthConfig := health.HealthConfig{
		Host:                 config.Host,
		Port:                 config.Port,
		Username:             config.Username,
		Password:             config.Password,
		PrivateKey:           config.PrivateKey,
		PrivateKeyPassphrase: config.PrivateKeyPassphrase,
		APIEnabled:           false, // Docker Provider 不使用 API
		SSHEnabled:           true,
		Timeout:              30 * time.Second,
		ServiceChecks:        []string{d.runtime.ServiceCheckName},
	}

	// 创建一个简单的zap logger实例给健康检查器使用
	zapLogger, _ := zap.NewProduction()
	// 使用Provider的SSH连接创建健康检查器，确保在正确的节点上执行命令
	d.healthChecker = health.NewDockerHealthCheckerWithSSH(healthConfig, zapLogger, client.GetUnderlyingClient())

	// 获取 CLI 版本
	if err := d.getDockerVersion(); err != nil {
		global.APP_LOG.Warn("容器运行时版本获取失败",
			zap.String("cli", d.runtime.CLI),
			zap.Error(err))
	}

	global.APP_LOG.Info("Container provider连接成功",
		zap.String("type", d.runtime.ProviderType),
		zap.String("host", utils.TruncateString(config.Host, 32)),
		zap.Int("port", config.Port),
		zap.String("version", d.version))

	return nil
}

func (d *DockerProvider) Disconnect(ctx context.Context) error {
	d.sshClient.Close() // SafeShellExecutor.Close 内部清理executor，无需置nil
	d.connected = false
	return nil
}

// ConnectAgent 为 Agent 模式节点注入执行器，使所有操作通过 Agent WebSocket 执行。
// 由 service/provider.LoadProvider 在检测到 connection_type=agent 时调用。
func (d *DockerProvider) ConnectAgent(executor utils.ShellExecutor, config provider.NodeConfig) error {
	d.config = config
	d.sshClient.SetExecutor(executor)
	d.connected = true
	// Agent 模式不使用 SSH 健康检查器；健康状态由 AgentHub 管理。
	d.healthChecker = nil

	// Agent 模式下版本获取改为异步，避免因 Agent 尚未建立 WebSocket 连接而阻塞 Provider 加载
	go func() {
		if err := d.getDockerVersion(); err != nil {
			global.APP_LOG.Warn("Agent模式下容器运行时版本获取失败",
				zap.String("cli", d.runtime.CLI),
				zap.String("name", config.Name),
				zap.Error(err))
		}
	}()

	global.APP_LOG.Info("Container provider (Agent模式) 加载完成",
		zap.String("type", d.runtime.ProviderType),
		zap.String("name", config.Name))
	return nil
}

func (d *DockerProvider) IsConnected() bool {
	return d.connected && d.sshClient.HasExecutor() && d.sshClient.IsHealthy()
}

// EnsureConnection 确保执行器连接可用，如不健康则尝试重连（SSH 模式重建连接；Agent 模式为 no-op）
func (d *DockerProvider) EnsureConnection() error {
	if !d.sshClient.HasExecutor() {
		return fmt.Errorf("shell executor not initialized")
	}

	if !d.sshClient.IsHealthy() {
		global.APP_LOG.Warn("Container Provider 连接不健康，尝试重连",
			zap.String("name", d.config.Name),
			zap.String("type", d.runtime.ProviderType))

		if err := d.sshClient.Reconnect(); err != nil {
			d.connected = false
			return fmt.Errorf("failed to reconnect: %w", err)
		}

		global.APP_LOG.Info("Container Provider 连接重建成功",
			zap.String("name", d.config.Name),
			zap.String("type", d.runtime.ProviderType))
	}

	return nil
}

func (d *DockerProvider) HealthCheck(ctx context.Context) (*health.HealthResult, error) {
	if d.healthChecker == nil {
		return nil, fmt.Errorf("health checker not initialized")
	}
	return d.healthChecker.CheckHealth(ctx)
}

func (d *DockerProvider) GetHealthChecker() health.HealthChecker {
	return d.healthChecker
}

func (d *DockerProvider) GetVersion() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.version
}

// getDockerVersion 获取容器运行时版本
func (d *DockerProvider) getDockerVersion() error {
	if !d.sshClient.HasExecutor() {
		return fmt.Errorf("executor not initialized")
	}

	// 尝试结构化版本输出，失败则回退到 --version
	versionCmd := fmt.Sprintf("%s version --format '{{.Server.Version}}' 2>/dev/null || %s --version 2>/dev/null || echo unknown", d.runtime.CLI, d.runtime.CLI)
	output, err := d.sshClient.Execute(versionCmd)
	if err != nil {
		global.APP_LOG.Error("获取容器运行时版本失败",
			zap.String("cli", d.runtime.CLI),
			zap.Error(err))
		d.version = "unknown"
		return err
	}

	// 解析版本号
	lines := strings.Split(strings.TrimSpace(output), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// 处理 "<CLI> version X.Y.Z" / "Docker version X.Y.Z, build ..." 等格式
		if strings.Contains(line, " version ") {
			parts := strings.Fields(line)
			if len(parts) >= 3 {
				d.version = strings.TrimSuffix(parts[2], ",")
				return nil
			}
		} else {
			// 直接返回的版本号（来自 --format）
			d.version = line
			return nil
		}
	}

	d.version = "unknown"
	return fmt.Errorf("无法解析版本信息")
}

func (d *DockerProvider) ListInstances(ctx context.Context) ([]provider.Instance, error) {
	if !d.connected {
		return nil, fmt.Errorf("not connected")
	}

	return d.sshListInstances(ctx)
}

func (d *DockerProvider) CreateInstance(ctx context.Context, config provider.InstanceConfig) error {
	if !d.connected {
		return fmt.Errorf("not connected")
	}

	// Docker provider只支持SSH，检查执行规则
	if d.config.ExecutionRule == "api_only" {
		return fmt.Errorf("当前 Docker 节点不支持 API 调用，无法使用 api_only 执行规则")
	}

	return d.sshCreateInstance(ctx, config)
}

func (d *DockerProvider) CreateInstanceWithProgress(ctx context.Context, config provider.InstanceConfig, progressCallback provider.ProgressCallback) error {
	global.APP_LOG.Debug("Docker.CreateInstanceWithProgress被调用",
		zap.String("instanceName", config.Name),
		zap.Bool("connected", d.connected))

	if !d.connected {
		global.APP_LOG.Error("Docker provider未连接", zap.String("instanceName", config.Name))
		return fmt.Errorf("not connected")
	}

	// Docker provider只支持SSH，检查执行规则
	if d.config.ExecutionRule == "api_only" {
		return fmt.Errorf("当前 Docker 节点不支持 API 调用，无法使用 api_only 执行规则")
	}

	global.APP_LOG.Debug("准备调用sshCreateInstanceWithProgress",
		zap.String("instanceName", config.Name),
		zap.String("providerHost", d.config.Host))

	return d.sshCreateInstanceWithProgress(ctx, config, progressCallback)
}

func (d *DockerProvider) StartInstance(ctx context.Context, id string) error {
	if !d.connected {
		return fmt.Errorf("not connected")
	}

	// Docker provider只支持SSH，检查执行规则
	if d.config.ExecutionRule == "api_only" {
		return fmt.Errorf("当前 Docker 节点不支持 API 调用，无法使用 api_only 执行规则")
	}

	return d.sshStartInstance(ctx, id)
}

func (d *DockerProvider) StopInstance(ctx context.Context, id string) error {
	if !d.connected {
		return fmt.Errorf("not connected")
	}

	// Docker provider只支持SSH，检查执行规则
	if d.config.ExecutionRule == "api_only" {
		return fmt.Errorf("当前 Docker 节点不支持 API 调用，无法使用 api_only 执行规则")
	}

	return d.sshStopInstance(ctx, id)
}

func (d *DockerProvider) RestartInstance(ctx context.Context, id string) error {
	if !d.connected {
		return fmt.Errorf("not connected")
	}

	// Docker provider只支持SSH，检查执行规则
	if d.config.ExecutionRule == "api_only" {
		return fmt.Errorf("当前 Docker 节点不支持 API 调用，无法使用 api_only 执行规则")
	}

	return d.sshRestartInstance(ctx, id)
}

func (d *DockerProvider) DeleteInstance(ctx context.Context, id string) error {
	// Docker provider只支持SSH，检查执行规则
	if d.config.ExecutionRule == "api_only" {
		return fmt.Errorf("当前 Docker 节点不支持 API 调用，无法使用 api_only 执行规则")
	}

	// 增强版删除实例，带重连机制
	maxReconnectAttempts := 3
	for attempt := 1; attempt <= maxReconnectAttempts; attempt++ {
		// 检查连接状态
		if !d.connected {
			global.APP_LOG.Warn("Docker Provider未连接，尝试重连",
				zap.String("id", utils.TruncateString(id, 32)),
				zap.Int("attempt", attempt))

			// 使用 EnsureConnection 重连（SSH 模式重建连接，Agent 模式复用执行器重连）
			if err := d.EnsureConnection(); err != nil {
				global.APP_LOG.Warn("Docker Provider重连失败",
					zap.String("id", utils.TruncateString(id, 32)),
					zap.Int("attempt", attempt),
					zap.Error(err))

				if attempt == maxReconnectAttempts {
					return fmt.Errorf("重连失败，已达最大重试次数: %w", err)
				}
				time.Sleep(time.Duration(attempt) * time.Second)
				continue
			}
		}

		// 尝试删除实例
		err := d.sshDeleteInstance(ctx, id)
		if err != nil {
			// 如果是连接相关错误，标记为未连接并重试
			if d.isConnectionError(err) {
				global.APP_LOG.Warn("检测到连接错误，标记为未连接",
					zap.String("id", utils.TruncateString(id, 32)),
					zap.Int("attempt", attempt),
					zap.Error(err))
				d.connected = false

				if attempt < maxReconnectAttempts {
					time.Sleep(time.Duration(attempt) * time.Second)
					continue
				}
			}
			return err
		}

		// 删除成功
		return nil
	}

	return fmt.Errorf("删除实例失败，已达最大重连尝试次数")
}

// isConnectionError 判断是否是连接相关的错误
func (d *DockerProvider) isConnectionError(err error) bool {
	if err == nil {
		return false
	}

	errorStr := strings.ToLower(err.Error())
	connectionErrors := []string{
		"connection refused",
		"connection lost",
		"connection reset",
		"network is unreachable",
		"no route to host",
		"connection timed out",
		"broken pipe",
		"eof",
		"ssh: connection lost",
		"ssh: handshake failed",
		"ssh: unable to authenticate",
	}

	for _, connErr := range connectionErrors {
		if strings.Contains(errorStr, connErr) {
			return true
		}
	}

	return false
}

func (d *DockerProvider) ListImages(ctx context.Context) ([]provider.Image, error) {
	if !d.connected {
		return nil, fmt.Errorf("not connected")
	}

	return d.sshListImages(ctx)
}

func (d *DockerProvider) PullImage(ctx context.Context, image string) error {
	if !d.connected {
		return fmt.Errorf("not connected")
	}

	return d.sshPullImage(ctx, image)
}

func (d *DockerProvider) DeleteImage(ctx context.Context, id string) error {
	if !d.connected {
		return fmt.Errorf("not connected")
	}

	return d.sshDeleteImage(ctx, id)
}

func (d *DockerProvider) GetInstance(ctx context.Context, id string) (*provider.Instance, error) {
	if !d.connected {
		return nil, fmt.Errorf("not connected")
	}

	// 使用简单的分隔符格式获取信息，避免table格式的解析问题
	output, err := d.sshClient.ExecuteWithLogging(fmt.Sprintf("%s inspect %s --format '{{.Name}}|{{.State.Status}}|{{.Config.Image}}|{{.Id}}'", d.runtime.CLI, shellSingleQuote(id)), "DOCKER_INSPECT")
	if err != nil {
		global.APP_LOG.Debug("Docker inspect命令执行失败",
			zap.String("id", utils.TruncateString(id, 32)),
			zap.Error(err))
		return nil, fmt.Errorf("failed to get instance: %w", err)
	}

	record, parseErr := utils.ParseContainerInspectOutput(output)
	if parseErr != nil {
		global.APP_LOG.Debug("Docker inspect返回空输出",
			zap.String("id", utils.TruncateString(id, 32)))
		return nil, fmt.Errorf("invalid Docker inspect output: %w", parseErr)
	}

	status := "unknown"
	statusField := strings.ToLower(strings.TrimSpace(record.Status))
	if statusField == "running" {
		status = "running"
	} else if statusField == "exited" || statusField == "stopped" {
		status = "stopped"
	} else if statusField == "paused" {
		status = "paused"
	}

	instance := &provider.Instance{
		ID:     record.ID,
		Name:   strings.TrimPrefix(record.Name, "/"),
		Status: status,
		Image:  record.Image,
	}

	// 补充网络信息（IP地址和IPv6）
	if status == "running" {
		d.enrichInstanceWithNetworkInfo(instance)
	}

	global.APP_LOG.Debug("Docker实例信息获取成功",
		zap.String("id", utils.TruncateString(id, 32)),
		zap.String("name", instance.Name),
		zap.String("status", instance.Status))

	return instance, nil
}

// enrichInstanceWithNetworkInfo 补充单个实例的网络信息
func (d *DockerProvider) enrichInstanceWithNetworkInfo(instance *provider.Instance) {
	// 1. 获取容器的内网IP地址
	cmd := fmt.Sprintf("%s inspect %s --format '{{range $net, $config := .NetworkSettings.Networks}}{{$config.IPAddress}}{{end}}'", d.runtime.CLI, shellSingleQuote(instance.Name))
	output, err := d.sshClient.Execute(cmd)
	if err == nil {
		ipAddress, parseErr := utils.ParseFirstIPv4AddressOutput(output)
		if parseErr == nil {
			instance.PrivateIP = ipAddress
			instance.IP = ipAddress // 保持向后兼容
			global.APP_LOG.Debug("获取到容器内网IP地址",
				zap.String("instance", instance.Name),
				zap.String("privateIP", ipAddress))
		}
	}

	// 2. 获取容器对应的宿主机veth接口
	vethCmd := fmt.Sprintf(`
CONTAINER_NAME=%s
CONTAINER_PID=$(%s inspect -f '{{.State.Pid}}' "$CONTAINER_NAME" 2>/dev/null)
if [ -z "$CONTAINER_PID" ] || [ "$CONTAINER_PID" = "0" ]; then
    exit 1
fi
HOST_VETH_IFINDEX=$(nsenter -t $CONTAINER_PID -n ip link show eth0 2>/dev/null | head -n1 | sed -n 's/.*@if\([0-9]\+\).*/\1/p')
if [ -z "$HOST_VETH_IFINDEX" ]; then
    exit 1
fi
VETH_NAME=$(ip -o link show 2>/dev/null | awk -v idx="$HOST_VETH_IFINDEX" -F': ' '$1 == idx {print $2}' | cut -d'@' -f1)
if [ -n "$VETH_NAME" ]; then
    echo "$VETH_NAME"
fi
`, shellSingleQuote(instance.Name), d.runtime.CLI)

	vethOutput, err := d.sshClient.Execute(vethCmd)
	if err == nil {
		vethInterface, parseErr := utils.ParseFirstNetworkInterfaceOutput(vethOutput)
		if parseErr == nil {
			if instance.Metadata == nil {
				instance.Metadata = make(map[string]string)
			}
			instance.Metadata["network_interface"] = vethInterface
			global.APP_LOG.Debug("获取到容器veth接口",
				zap.String("instance", instance.Name),
				zap.String("veth", vethInterface))
		}
	}

	// 如果没有获取到PrivateIP，尝试使用旧方法获取
	if instance.PrivateIP == "" {
		cmd := fmt.Sprintf("%s inspect %s --format '{{.NetworkSettings.IPAddress}}'", d.runtime.CLI, shellSingleQuote(instance.Name))
		output, err := d.sshClient.Execute(cmd)
		if err == nil {
			ipAddress, parseErr := utils.ParseFirstIPv4AddressOutput(output)
			if parseErr == nil {
				instance.PrivateIP = ipAddress
				instance.IP = ipAddress
				global.APP_LOG.Debug("通过默认网络获取到容器IP地址",
					zap.String("instance", instance.Name),
					zap.String("privateIP", ipAddress))
			}
		}
	}

	// 3. 检查容器是否连接到 IPv6 网络，如果是则获取IPv6地址
	checkIPv6Cmd := fmt.Sprintf("%s inspect %s --format %s", d.runtime.CLI, shellSingleQuote(instance.Name), shellSingleQuote(`{{range $net, $config := .NetworkSettings.Networks}}{{$net}}{{println}}{{end}}{{if eq (index .Config.Labels "oneclickvirt.network.ipv6-no-ipv4") "true"}}__OCV_IPV6_ONLY__{{end}}`))
	networksOutput, err := d.sshClient.Execute(checkIPv6Cmd)
	if err == nil && strings.Contains(networksOutput, d.runtime.IPv6Network) {
		// 容器连接到了 IPv6 网络，获取IPv6地址
		cmd = fmt.Sprintf("%s inspect %s --format '{{range $net, $config := .NetworkSettings.Networks}}{{if $config.GlobalIPv6Address}}{{$config.GlobalIPv6Address}}{{end}}{{end}}'", d.runtime.CLI, shellSingleQuote(instance.Name))
		output, err = d.sshClient.Execute(cmd)
		if err == nil {
			ipv6Address, parseErr := utils.ParseFirstIPv6AddressOutput(output)
			if parseErr == nil {
				instance.IPv6Address = ipv6Address
				global.APP_LOG.Debug("获取到容器IPv6地址",
					zap.String("instance", instance.Name),
					zap.String("ipv6", ipv6Address))
			}
		}
	}
	if address := d.dockerInstallerIPv6Allocations()[instance.Name]; address != "" {
		instance.IPv6Address = address
	}
	if strings.Contains(networksOutput, "__OCV_IPV6_ONLY__") {
		instance.PrivateIP, instance.IP = "", ""
	}
}

// checkIPv6NetworkAvailable 检查IPv6网络是否可用
func (d *DockerProvider) checkIPv6NetworkAvailable() bool {
	if !d.connected || !d.sshClient.HasExecutor() {
		return false
	}

	// 检查 IPv6 网络是否存在
	_, err := d.sshClient.Execute(fmt.Sprintf("%s network inspect %s", d.runtime.CLI, shellSingleQuote(d.runtime.IPv6Network)))
	if err != nil {
		global.APP_LOG.Debug("IPv6网络检查失败: 网络不存在",
			zap.String("provider", d.config.Name),
			zap.String("network", d.runtime.IPv6Network),
			zap.Error(err))
		return false
	}

	networkMode := d.dockerIPv6NetworkMode()
	if d.dockerIPv6NetworkUsesNAT66ForMode(networkMode) {
		global.APP_LOG.Debug("Docker IPv6网络使用 ULA NAT66，跳过公网 NDP responder 检查",
			zap.String("provider", d.config.Name))
		return true
	}

	ndpRequired := d.dockerIPv6NDPRequired()
	if ndpRequired {
		// 检查 ndpresponder 容器是否存在且正在运行
		ndpresponderCmd := fmt.Sprintf("%s inspect -f '{{.State.Status}}' ndpresponder 2>/dev/null", d.runtime.CLI)
		ndpresponderOutput, err := d.sshClient.Execute(ndpresponderCmd)
		if err != nil {
			global.APP_LOG.Debug("IPv6网络检查: ndpresponder容器不存在",
				zap.String("provider", d.config.Name))
			return false
		}

		ndpresponderStatus := strings.TrimSpace(ndpresponderOutput)
		if ndpresponderStatus != "running" {
			global.APP_LOG.Debug("IPv6网络检查: ndpresponder容器未运行",
				zap.String("provider", d.config.Name),
				zap.String("status", ndpresponderStatus))
			return false
		}
	}

	// 检查IPv6地址配置文件是否存在且非空
	ipv6Cfg := d.runtime.IPv6CheckFile
	ipv6ConfigCmd := fmt.Sprintf("[ -f %s ] && [ -s %s ] && [ \"$(sed -e '/^[[:space:]]*$/d' %s)\" != \"\" ] && echo 'valid' || echo 'invalid'", ipv6Cfg, ipv6Cfg, ipv6Cfg)
	ipv6ConfigOutput, err := d.sshClient.Execute(ipv6ConfigCmd)
	if err != nil || strings.TrimSpace(ipv6ConfigOutput) != "valid" {
		global.APP_LOG.Debug("IPv6网络检查: IPv6地址配置文件无效或不存在",
			zap.String("provider", d.config.Name))
		return false
	}
	if networkMode == dockerIPv6NetworkModeManual && ndpRequired {
		readyCmd := fmt.Sprintf("test -s %s", shellSingleQuote(dockerIPv6NDPReadyFile))
		if _, err := d.sshClient.Execute(readyCmd); err != nil {
			global.APP_LOG.Debug("Docker IPv6网络检查: 路由 IPv6 NDP responder 尚未就绪",
				zap.String("provider", d.config.Name),
				zap.Error(err))
			return false
		}
	}

	global.APP_LOG.Debug("IPv6网络检查成功: 所有组件都可用",
		zap.String("provider", d.config.Name))
	return true
}

func (d *DockerProvider) dockerIPv6NDPRequired() bool {
	command := fmt.Sprintf("if [ -s %s ]; then tr -d '[:space:]' < %s; else printf true; fi", shellSingleQuote(dockerIPv6NDPRequiredFile), shellSingleQuote(dockerIPv6NDPRequiredFile))
	output, err := d.sshClient.Execute(command)
	if err != nil {
		return true
	}
	return !strings.EqualFold(strings.TrimSpace(output), "false")
}

func (d *DockerProvider) dockerIPv6NetworkMode() string {
	modeOutput, modeErr := d.sshClient.Execute(fmt.Sprintf("cat %s 2>/dev/null || true", shellSingleQuote(dockerIPv6NetworkModeFile)))
	if modeErr != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(modeOutput))
}

func (d *DockerProvider) dockerIPv6NetworkUsesNAT66ForMode(networkMode string) bool {
	if d.runtime.ProviderType != "docker" && d.runtime.ProviderType != "orbstack" {
		return false
	}
	if networkMode != dockerIPv6NetworkModeNAT {
		return false
	}
	command := fmt.Sprintf("%s network inspect %s --format '{{range .IPAM.Config}}{{println .Subnet}}{{end}}'", d.runtime.CLI, shellSingleQuote(d.runtime.IPv6Network))
	output, err := d.sshClient.Execute(command)
	if err != nil {
		return false
	}
	for _, network := range utils.ExtractIPv6Networks(output, 128) {
		prefix, parseErr := netip.ParsePrefix(network.CIDR())
		if parseErr == nil && prefix.Bits() == 64 && prefix.Addr().IsPrivate() {
			return true
		}
	}
	return false
}

func (d *DockerProvider) dockerIPv6NetworkUsesNAT66() bool {
	return d.dockerIPv6NetworkUsesNAT66ForMode(d.dockerIPv6NetworkMode())
}

func (d *DockerProvider) resolveDockerContainerNetwork(networkType, staticIPv6 string) (utils.ContainerNetworkSelection, error) {
	hasIPv6 := utils.NetworkTypeHasIPv6(networkType)
	available := hasIPv6 && d.checkIPv6NetworkAvailable()
	if err := rejectNAT66PublicStaticIPv6(staticIPv6, available && d.dockerIPv6NetworkUsesNAT66()); err != nil {
		return utils.ContainerNetworkSelection{}, err
	}
	selection, err := utils.ResolveContainerNetwork(networkType, staticIPv6, d.runtime.IPv4Network, d.runtime.IPv6Network, available)
	if err != nil || !selection.IPv6 {
		return selection, err
	}
	selection.IPv6Only = strings.EqualFold(strings.TrimSpace(networkType), "ipv6_only")
	selection.ManualIPv6 = d.runtime.ProviderType == "docker" && d.dockerIPv6NetworkMode() == dockerIPv6NetworkModeManual
	if selection.ManualIPv6 {
		if _, err := d.sshClient.Execute("test -x " + shellSingleQuote(dockerManualIPv6Helper)); err != nil {
			return utils.ContainerNetworkSelection{}, fmt.Errorf("Docker路由IPv6附加工具不可用: %w", err)
		}
	}
	return selection, nil
}

// ExecuteSSHCommand 执行SSH命令
func (d *DockerProvider) ExecuteSSHCommand(ctx context.Context, command string) (string, error) {
	if !d.connected || !d.sshClient.HasExecutor() {
		return "", fmt.Errorf("not connected to the Docker provider")
	}

	global.APP_LOG.Debug("执行SSH命令",
		zap.String("command", utils.RedactSensitiveCommand(command, 200)))

	output, err := utils.ExecuteShellCommandContext(ctx, d.sshClient, command)
	if err != nil {
		global.APP_LOG.Error("SSH命令执行失败",
			zap.String("command", utils.RedactSensitiveCommand(command, 200)),
			zap.String("output", utils.TruncateString(output, 500)),
			zap.Error(err))
		return output, fmt.Errorf("SSH command execution failed: %w; output: %s", err, utils.TruncateString(output, 2000))
	}

	return output, nil
}

// SSH 实现方法

func init() {
	provider.RegisterProvider("docker", NewDockerProvider)
	provider.RegisterProvider("orbstack", NewOrbstackProvider)
}
