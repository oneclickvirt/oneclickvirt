package lxd

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"

	"oneclickvirt/global"
	providerModel "oneclickvirt/model/provider"
	"oneclickvirt/provider"
	"oneclickvirt/provider/health"
	"oneclickvirt/utils"

	"go.uber.org/zap"
)

type LXDProvider struct {
	config           provider.NodeConfig
	sshClient        *utils.SafeShellExecutor // 永不为nil，所有方法安全调用
	apiClient        *http.Client
	transport        *http.Transport
	providerID       uint // 存储providerID用于清理
	connected        bool
	apiHealthy       bool // API-only mode has no SSH executor to represent liveness.
	reverseAgent     atomic.Bool
	healthChecker    health.HealthChecker
	version          string             // LXD 版本
	mu               sync.RWMutex       // 保护并发访问
	imageImportGroup singleflight.Group // 防止同一镜像并发下载/导入
}

func NewLXDProvider() provider.Provider {
	// 创建独立的 Transport
	transport := &http.Transport{
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 10,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	provider.GetTransportCleanupManager().RegisterTransport(transport)
	return &LXDProvider{
		sshClient: utils.NewSafeShellExecutor(nil),
		transport: transport,
		apiClient: &http.Client{
			Timeout:   30 * time.Second,
			Transport: transport,
		},
	}
}

func (l *LXDProvider) GetType() string {
	return "lxd"
}

func (l *LXDProvider) IsReverseAgentConnection() bool {
	return l.reverseAgent.Load()
}

func (l *LXDProvider) GetName() string {
	return l.config.Name
}

func (l *LXDProvider) GetSupportedInstanceTypes() []string {
	return []string{"container", "vm"}
}

func (l *LXDProvider) Connect(ctx context.Context, config provider.NodeConfig) error {
	l.reverseAgent.Store(false)
	l.config = config
	l.providerID = config.ID // 存储providerID
	l.connected = false
	l.apiHealthy = false
	l.sshClient.ClearExecutor()
	if l.transport != nil {
		// A failed reconnect must not retain a certificate from a previous
		// configuration and accidentally keep API mode enabled.
		l.transport.TLSClientConfig = nil
	}

	// Transport 已在 NewLXDProvider 中创建，现在关联providerID
	if l.transport != nil && l.providerID > 0 {
		provider.GetTransportCleanupManager().RegisterTransportWithProvider(l.transport, l.providerID)
	}

	// 如果有证书配置，设置TLS配置
	if config.CertPath != "" && config.KeyPath != "" {
		global.APP_LOG.Debug("尝试配置LXD证书认证",
			zap.String("host", utils.TruncateString(config.Host, 50)),
			zap.String("certPath", utils.TruncateString(config.CertPath, 100)),
			zap.String("keyPath", utils.TruncateString(config.KeyPath, 100)))

		tlsConfig, err := l.createTLSConfig(config.CertPath, config.KeyPath)
		if err != nil {
			global.APP_LOG.Warn("创建TLS配置失败，将仅使用SSH",
				zap.Error(err),
				zap.String("certPath", utils.TruncateString(config.CertPath, 100)),
				zap.String("keyPath", utils.TruncateString(config.KeyPath, 100)))
		} else {
			l.transport.TLSClientConfig = tlsConfig
			global.APP_LOG.Debug("LXD provider证书认证配置成功",
				zap.String("host", utils.TruncateString(config.Host, 50)),
				zap.String("certPath", utils.TruncateString(config.CertPath, 100)))
		}
	} else {
		global.APP_LOG.Debug("未找到LXD证书配置，仅使用SSH",
			zap.String("host", utils.TruncateString(config.Host, 50)))
	}

	if strings.EqualFold(strings.TrimSpace(config.ExecutionRule), "api_only") {
		if !l.hasAPIAccess() {
			return fmt.Errorf("LXD执行规则为api_only，但未配置有效mTLS证书")
		}
		if err := l.probeAPIConnection(ctx); err != nil {
			return fmt.Errorf("LXD API连接失败: %w", err)
		}
		l.connected = true
		l.apiHealthy = true
		l.healthChecker = l.newAPIOnlyHealthChecker()
		global.APP_LOG.Info("LXD provider API-only连接成功", zap.String("host", utils.TruncateString(config.Host, 50)))
		return nil
	}

	// 设置SSH超时配置
	sshConnectTimeout := config.SSHConnectTimeout
	sshExecuteTimeout := config.SSHExecuteTimeout
	if sshConnectTimeout <= 0 {
		sshConnectTimeout = 30 // 默认30秒
	}
	if sshExecuteTimeout <= 0 {
		sshExecuteTimeout = 300 // 默认300秒
	}

	// 尝试 SSH 连接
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

	l.sshClient.SetExecutor(client)
	l.connected = true

	// 初始化健康检查器，使用Provider的SSH连接，避免创建独立连接导致节点混淆
	healthConfig := health.HealthConfig{
		Host:                 config.Host,
		Port:                 config.Port,
		Username:             config.Username,
		Password:             config.Password,
		PrivateKey:           config.PrivateKey,
		PrivateKeyPassphrase: config.PrivateKeyPassphrase,
		APIEnabled:           l.hasAPIAccess(),
		APIPort:              8443,
		APIScheme:            "https",
		SSHEnabled:           true,
		Timeout:              30 * time.Second,
		ServiceChecks:        []string{"lxd"},
		CertPath:             config.CertPath,
		KeyPath:              config.KeyPath,
	}

	zapLogger, _ := zap.NewProduction()
	// 使用Provider的SSH连接创建健康检查器，确保在正确的节点上执行命令
	l.healthChecker = health.NewLXDHealthCheckerWithSSH(healthConfig, zapLogger, client.GetUnderlyingClient())

	// 获取 LXD 版本
	if err := l.getLXDVersion(); err != nil {
		global.APP_LOG.Warn("LXD 版本获取失败",
			zap.Error(err))
	}

	global.APP_LOG.Info("LXD provider SSH连接成功",
		zap.String("host", utils.TruncateString(config.Host, 50)),
		zap.Int("port", config.Port),
		zap.String("version", l.version))

	return nil
}

func (l *LXDProvider) ConnectAgent(executor utils.ShellExecutor, config provider.NodeConfig) error {
	l.reverseAgent.Store(!strings.EqualFold(strings.TrimSpace(config.ExecutionRule), "api_only"))
	l.config = config
	l.providerID = config.ID
	l.connected = false
	l.apiHealthy = false
	if l.transport != nil {
		// Preserve mTLS for an API-only Agent provider; ordinary Agent mode does
		// not use the API transport and clears any stale TLS config.
		if !strings.EqualFold(strings.TrimSpace(config.ExecutionRule), "api_only") {
			l.transport.TLSClientConfig = nil
		}
	}
	if l.transport != nil && l.providerID > 0 {
		provider.GetTransportCleanupManager().RegisterTransportWithProvider(l.transport, l.providerID)
	}
	if strings.EqualFold(strings.TrimSpace(config.ExecutionRule), "api_only") {
		if !l.hasAPIAccess() {
			return fmt.Errorf("LXD Agent+api_only未配置有效mTLS证书")
		}
		if err := l.probeAPIConnection(context.Background()); err != nil {
			return fmt.Errorf("LXD Agent+api_only API连接失败: %w", err)
		}
		l.connected = true
		l.apiHealthy = true
		l.healthChecker = l.newAPIOnlyHealthChecker()
		return nil
	}
	l.sshClient.SetExecutor(executor)
	l.connected = true
	l.healthChecker = nil

	// Agent 模式下版本获取改为异步，避免因 Agent 尚未建立 WebSocket 连接而阻塞 Provider 加载
	go func() {
		if err := l.getLXDVersion(); err != nil {
			global.APP_LOG.Warn("Agent模式下LXD版本获取失败", zap.Error(err))
		}
	}()

	global.APP_LOG.Info("LXD provider (Agent模式) 加载完成",
		zap.String("name", config.Name),
		zap.String("type", config.Type))
	return nil
}

func (l *LXDProvider) GetVersion() string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.version
}

// getLXDVersion 获取 LXD 版本
// Uses lxd --version (fast, local binary) with a short timeout to avoid
// blocking the agent's WebSocket read loop when lxd isn't installed.
// Falls back to lxc version only if lxd binary is absent.
func (l *LXDProvider) getLXDVersion() error {
	if !l.sshClient.HasExecutor() {
		return fmt.Errorf("SSH client not connected")
	}

	// lxd --version is fast and local; lxc version may try to reach the
	// LXD daemon socket and hang.  Use a short timeout (15 s) which is
	// more than enough for a version query.
	output, err := l.sshClient.ExecuteWithTimeout(
		"lxd --version 2>/dev/null || lxc version 2>/dev/null",
		15*time.Second,
	)
	if err != nil {
		global.APP_LOG.Warn("获取 LXD 版本失败",
			zap.Error(err))
		l.mu.Lock()
		l.version = "unknown"
		l.mu.Unlock()
		return err
	}

	// 解析版本号
	lines := strings.Split(strings.TrimSpace(output), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "Client") || strings.HasPrefix(line, "Server") {
			continue
		}
		// 提取第一个非空行作为版本号
		l.mu.Lock()
		l.version = line
		l.mu.Unlock()
		global.APP_LOG.Debug("获取 LXD 版本成功",
			zap.String("version", l.version))
		return nil
	}

	l.mu.Lock()
	l.version = "unknown"
	l.mu.Unlock()
	return fmt.Errorf("无法解析版本信息")
}

func (l *LXDProvider) Disconnect(ctx context.Context) error {
	l.mu.Lock()
	l.sshClient.Close() // SafeShellExecutor.Close 内部清理executor，无需置nil
	l.mu.Unlock()

	// 按providerID清理transport
	if l.providerID > 0 {
		provider.GetTransportCleanupManager().CleanupProvider(l.providerID)
	} else if l.transport != nil {
		// fallback: 如果providerID未设置，使用原来的方法
		l.transport.CloseIdleConnections()
		provider.GetTransportCleanupManager().UnregisterTransport(l.transport)
	}
	l.transport = nil

	l.connected = false
	l.apiHealthy = false
	return nil
}

func (l *LXDProvider) IsConnected() bool {
	if strings.EqualFold(strings.TrimSpace(l.config.ExecutionRule), "api_only") {
		return l.connected && l.apiHealthy
	}
	return l.connected && l.sshClient.HasExecutor() && l.sshClient.IsHealthy()
}

// EnsureConnection 确保SSH连接可用，如果连接不健康则尝试重连
func (l *LXDProvider) EnsureConnection() error {
	if strings.EqualFold(strings.TrimSpace(l.config.ExecutionRule), "api_only") {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := l.probeAPIConnection(ctx); err != nil {
			l.connected = false
			l.apiHealthy = false
			return fmt.Errorf("LXD API重连失败: %w", err)
		}
		l.connected = true
		l.apiHealthy = true
		return nil
	}
	if !l.sshClient.HasExecutor() {
		return fmt.Errorf("SSH client not initialized")
	}

	if !l.sshClient.IsHealthy() {
		global.APP_LOG.Warn("LXD Provider SSH连接不健康，尝试重连",
			zap.String("host", utils.TruncateString(l.config.Host, 50)),
			zap.Int("port", l.config.Port))

		if err := l.sshClient.Reconnect(); err != nil {
			l.connected = false
			return fmt.Errorf("failed to reconnect SSH: %w", err)
		}
		if !l.sshClient.IsHealthy() {
			l.connected = false
			return fmt.Errorf("connection remains unhealthy after reconnect")
		}

		global.APP_LOG.Info("LXD Provider SSH连接重建成功",
			zap.String("host", utils.TruncateString(l.config.Host, 50)),
			zap.Int("port", l.config.Port))
	}

	return nil
}

func (l *LXDProvider) HealthCheck(ctx context.Context) (*health.HealthResult, error) {
	if strings.EqualFold(strings.TrimSpace(l.config.ExecutionRule), "api_only") {
		if l.healthChecker == nil {
			return nil, fmt.Errorf("LXD API-only健康检查器未初始化")
		}
		result, err := l.healthChecker.CheckHealth(ctx)
		if err == nil {
			l.apiHealthy = result.APIStatus == "online"
			l.connected = l.apiHealthy
		} else {
			l.apiHealthy = false
		}
		return result, err
	}
	if l.healthChecker == nil {
		if !l.sshClient.HasExecutor() {
			return nil, fmt.Errorf("health checker not initialized")
		}
		status := health.HealthStatusUnhealthy
		sshStatus := "offline"
		if l.sshClient.IsHealthy() {
			status = health.HealthStatusHealthy
			sshStatus = "online"
		}
		return &health.HealthResult{
			Status:        status,
			Timestamp:     time.Now(),
			SSHStatus:     sshStatus,
			APIStatus:     "unknown",
			ServiceStatus: "unknown",
			HostName:      l.config.HostName,
		}, nil
	}
	return l.healthChecker.CheckHealth(ctx)
}

func (l *LXDProvider) GetHealthChecker() health.HealthChecker {
	return l.healthChecker
}

func (l *LXDProvider) ListInstances(ctx context.Context) ([]provider.Instance, error) {
	if !l.connected {
		return nil, fmt.Errorf("not connected")
	}

	// 根据执行规则判断使用哪种方式
	if l.shouldUseAPI() {
		instances, err := l.apiListInstances(ctx)
		if err == nil {
			global.APP_LOG.Debug("LXD API调用成功 - 列出实例")
			return instances, nil
		}
		global.APP_LOG.Warn("LXD API失败", zap.Error(err))

		if fallbackErr := l.ensureSSHBeforeFallback(err, "列出实例"); fallbackErr != nil {
			return nil, fallbackErr
		}
	}

	// 如果执行规则不允许使用SSH，则返回错误
	if !l.shouldUseSSH() {
		return nil, fmt.Errorf("执行规则不允许使用SSH")
	}

	// SSH 方式
	return l.sshListInstances(ctx)
}

func (l *LXDProvider) CreateInstance(ctx context.Context, config provider.InstanceConfig) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !l.connected {
		return fmt.Errorf("not connected")
	}
	forceSSHOptions, err := provider.ValidateContainerCreatePath(config, l.shouldUseSSH(), "LXD")
	if err != nil {
		return err
	}

	forceSSHIPv6 := requiresSSHIPv6Network(config, l.config.ID)
	if forceSSHIPv6 && !l.shouldUseSSH() {
		return fmt.Errorf("LXD控制面IPv6网络配置当前需要SSH路径，api_only无法安全配置IPv6地址和端口映射")
	}
	// 根据执行规则判断使用哪种方式
	forceSSHInstaller := l.shouldUseWindowsInstallerSSH(ctx, &config)
	if l.shouldUseAPI() && !forceSSHInstaller && !forceSSHIPv6 && !forceSSHOptions {
		if err := l.apiCreateInstance(ctx, config); err == nil {
			global.APP_LOG.Debug("LXD API调用成功 - 创建实例", zap.String("name", utils.TruncateString(config.Name, 50)))
			return nil
		} else {
			global.APP_LOG.Warn("LXD API失败", zap.Error(err))
			var committedErr *apiCreateCommittedError
			if errors.As(err, &committedErr) {
				return err
			}

			if fallbackErr := l.ensureSSHBeforeFallback(err, "创建实例"); fallbackErr != nil {
				return fallbackErr
			}
		}
	}

	// 如果执行规则不允许使用SSH，则返回错误
	if !l.shouldUseSSH() {
		return fmt.Errorf("执行规则不允许使用SSH")
	}

	// SSH 方式
	return l.sshCreateInstance(ctx, config)
}

func (l *LXDProvider) CreateInstanceWithProgress(ctx context.Context, config provider.InstanceConfig, progressCallback provider.ProgressCallback) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !l.connected {
		return fmt.Errorf("not connected")
	}
	forceSSHOptions, err := provider.ValidateContainerCreatePath(config, l.shouldUseSSH(), "LXD")
	if err != nil {
		return err
	}

	forceSSHIPv6 := requiresSSHIPv6Network(config, l.config.ID)
	if forceSSHIPv6 && !l.shouldUseSSH() {
		return fmt.Errorf("LXD控制面IPv6网络配置当前需要SSH路径，api_only无法安全配置IPv6地址和端口映射")
	}
	// 根据执行规则判断使用哪种方式
	forceSSHInstaller := l.shouldUseWindowsInstallerSSH(ctx, &config)
	if l.shouldUseAPI() && !forceSSHInstaller && !forceSSHIPv6 && !forceSSHOptions {
		if err := l.apiCreateInstanceWithProgress(ctx, config, progressCallback); err == nil {
			global.APP_LOG.Debug("LXD API调用成功 - 创建实例", zap.String("name", utils.TruncateString(config.Name, 50)))
			return nil
		} else {
			global.APP_LOG.Warn("LXD API失败", zap.Error(err))
			var committedErr *apiCreateCommittedError
			if errors.As(err, &committedErr) {
				return err
			}

			if fallbackErr := l.ensureSSHBeforeFallback(err, "创建实例"); fallbackErr != nil {
				return fallbackErr
			}
		}
	}

	// 如果执行规则不允许使用SSH，则返回错误
	if !l.shouldUseSSH() {
		return fmt.Errorf("执行规则不允许使用SSH")
	}

	// SSH 方式
	return l.sshCreateInstanceWithProgress(ctx, config, progressCallback)
}

func hasRequestedStaticIPv6(config provider.InstanceConfig) bool {
	return config.Metadata != nil && strings.TrimSpace(config.Metadata["static_ipv6"]) != ""
}

func requiresSSHIPv6Network(config provider.InstanceConfig, providerID uint) bool {
	networkType := ""
	if config.Metadata != nil {
		networkType = strings.TrimSpace(config.Metadata["network_type"])
	}
	if networkType == "" && global.GetDB() != nil && providerID > 0 {
		var providerConfig providerModel.Provider
		if err := global.GetDB().Select("network_type").First(&providerConfig, providerID).Error; err == nil {
			networkType = strings.TrimSpace(providerConfig.NetworkType)
		}
	}
	switch networkType {
	case "nat_ipv4_ipv6", "dedicated_ipv4_ipv6", "ipv6_only":
		return true
	default:
		return hasRequestedStaticIPv6(config)
	}
}

func (l *LXDProvider) StartInstance(ctx context.Context, id string) error {
	if !l.connected {
		return fmt.Errorf("not connected")
	}

	// 根据执行规则判断使用哪种方式
	if l.shouldUseAPI() {
		if err := l.apiStartInstance(ctx, id); err == nil {
			global.APP_LOG.Debug("LXD API调用成功 - 启动实例", zap.String("id", utils.TruncateString(id, 50)))
			return nil
		} else {
			global.APP_LOG.Warn("LXD API失败", zap.Error(err))

			if fallbackErr := l.ensureSSHBeforeFallback(err, "启动实例"); fallbackErr != nil {
				return fallbackErr
			}
		}
	}

	// 如果执行规则不允许使用SSH，则返回错误
	if !l.shouldUseSSH() {
		return fmt.Errorf("执行规则不允许使用SSH")
	}

	// SSH 方式
	return l.sshStartInstance(ctx, id)
}

func (l *LXDProvider) StopInstance(ctx context.Context, id string) error {
	if !l.connected {
		return fmt.Errorf("not connected")
	}

	// 根据执行规则判断使用哪种方式
	if l.shouldUseAPI() {
		if err := l.apiStopInstance(ctx, id); err == nil {
			global.APP_LOG.Debug("LXD API调用成功 - 停止实例", zap.String("id", utils.TruncateString(id, 50)))
			return nil
		} else {
			global.APP_LOG.Warn("LXD API失败", zap.Error(err))

			if fallbackErr := l.ensureSSHBeforeFallback(err, "停止实例"); fallbackErr != nil {
				return fallbackErr
			}
		}
	}

	// 如果执行规则不允许使用SSH，则返回错误
	if !l.shouldUseSSH() {
		return fmt.Errorf("执行规则不允许使用SSH")
	}

	// SSH 方式
	return l.sshStopInstance(ctx, id)
}

func (l *LXDProvider) RestartInstance(ctx context.Context, id string) error {
	if !l.connected {
		return fmt.Errorf("not connected")
	}

	// 根据执行规则判断使用哪种方式
	if l.shouldUseAPI() {
		if err := l.apiRestartInstance(ctx, id); err == nil {
			global.APP_LOG.Debug("LXD API调用成功 - 重启实例", zap.String("id", utils.TruncateString(id, 50)))
			return nil
		} else {
			global.APP_LOG.Warn("LXD API失败", zap.Error(err))

			if fallbackErr := l.ensureSSHBeforeFallback(err, "重启实例"); fallbackErr != nil {
				return fallbackErr
			}
		}
	}

	// 如果执行规则不允许使用SSH，则返回错误
	if !l.shouldUseSSH() {
		return fmt.Errorf("执行规则不允许使用SSH")
	}

	// SSH 方式
	return l.sshRestartInstance(ctx, id)
}

func (l *LXDProvider) DeleteInstance(ctx context.Context, id string) error {
	if !l.connected {
		return fmt.Errorf("not connected")
	}

	// Host firewall rules survive removal of the LXD instance. Clean them while
	// the controller still has the instance IP and guest-port mapping.
	if err := l.cleanupInstancePortMappings(ctx, id); err != nil {
		return fmt.Errorf("删除LXD实例前清理端口映射失败: %w", err)
	}

	// 根据执行规则判断使用哪种方式
	if l.shouldUseAPI() {
		if err := l.apiDeleteInstance(ctx, id); err == nil {
			global.APP_LOG.Debug("LXD API调用成功 - 删除实例", zap.String("id", utils.TruncateString(id, 50)))
			return nil
		} else {
			global.APP_LOG.Warn("LXD API失败", zap.Error(err))

			if fallbackErr := l.ensureSSHBeforeFallback(err, "删除实例"); fallbackErr != nil {
				return fallbackErr
			}
		}
	}

	// 如果执行规则不允许使用SSH，则返回错误
	if !l.shouldUseSSH() {
		return fmt.Errorf("执行规则不允许使用SSH")
	}

	// SSH 方式
	return l.sshDeleteInstance(ctx, id)
}

func (l *LXDProvider) GetInstance(ctx context.Context, id string) (*provider.Instance, error) {
	instances, err := l.ListInstances(ctx)
	if err != nil {
		return nil, err
	}

	for _, instance := range instances {
		if instance.ID == id || instance.Name == id {
			return &instance, nil
		}
	}

	if l.shouldUseSSH() {
		sshInstances, sshErr := l.sshListInstances(ctx)
		if sshErr == nil {
			for _, instance := range sshInstances {
				if instance.ID == id || instance.Name == id {
					return &instance, nil
				}
			}
		} else {
			global.APP_LOG.Warn("LXD API列表未找到实例，SSH兜底查询失败",
				zap.String("instance", id),
				zap.Error(sshErr))
		}
	}

	return nil, fmt.Errorf("instance not found: %s", id)
}

// createTLSConfig 创建TLS配置用于API连接
func (l *LXDProvider) createTLSConfig(certPath, keyPath string) (*tls.Config, error) {
	// 验证证书文件是否存在
	if _, err := os.Stat(certPath); os.IsNotExist(err) {
		return nil, fmt.Errorf("certificate file not found: %s", certPath)
	}
	if _, err := os.Stat(keyPath); os.IsNotExist(err) {
		return nil, fmt.Errorf("private key file not found: %s", keyPath)
	}

	// 加载客户端证书和私钥
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load client certificate (ensure files are in PEM format): %w", err)
	}

	// 验证证书和私钥是否匹配
	global.APP_LOG.Debug("LXD客户端证书加载成功",
		zap.String("certPath", certPath),
		zap.String("keyPath", keyPath))

	// 创建TLS配置
	tlsConfig := &tls.Config{
		Certificates:       []tls.Certificate{cert},
		InsecureSkipVerify: true, // LXD通常使用自签名证书
		ClientAuth:         tls.RequireAndVerifyClientCert,
	}

	return tlsConfig, nil
}

// ExecuteSSHCommand 执行SSH命令
func (l *LXDProvider) ExecuteSSHCommand(ctx context.Context, command string) (string, error) {
	if !l.connected || !l.sshClient.HasExecutor() {
		return "", fmt.Errorf("LXD provider not connected")
	}

	global.APP_LOG.Debug("执行SSH命令",
		zap.String("command", utils.RedactSensitiveCommand(command, 200)))

	output, err := utils.ExecuteShellCommandContext(ctx, l.sshClient, command)
	if err != nil {
		global.APP_LOG.Error("SSH命令执行失败",
			zap.String("command", utils.RedactSensitiveCommand(command, 200)),
			zap.String("output", utils.TruncateString(output, 500)),
			zap.Error(err))
		return output, fmt.Errorf("SSH command execution failed: %w; output: %s", err, utils.TruncateString(output, 2000))
	}

	return output, nil
}

// 检查是否有 API 访问权限
func (l *LXDProvider) hasAPIAccess() bool {
	return !l.reverseAgent.Load() && l.transport != nil && l.transport.TLSClientConfig != nil
}

// shouldUseAPI 根据执行规则判断是否应该使用API
func (l *LXDProvider) shouldUseAPI() bool {
	switch strings.ToLower(strings.TrimSpace(l.config.ExecutionRule)) {
	case "api_only":
		return l.hasAPIAccess()
	case "ssh_only":
		return false
	case "auto":
		fallthrough
	default:
		return l.hasAPIAccess()
	}
}

// shouldUseSSH 根据执行规则判断是否应该使用SSH
func (l *LXDProvider) shouldUseSSH() bool {
	hasClient := l.sshClient.HasExecutor() && l.connected
	switch strings.ToLower(strings.TrimSpace(l.config.ExecutionRule)) {
	case "api_only":
		return false
	case "ssh_only":
		return hasClient
	case "auto":
		fallthrough
	default:
		return hasClient
	}
}

// shouldFallbackToSSH 根据执行规则判断API失败时是否可以回退到SSH
func (l *LXDProvider) shouldFallbackToSSH() bool {
	switch strings.ToLower(strings.TrimSpace(l.config.ExecutionRule)) {
	case "api_only":
		return false
	case "ssh_only":
		return false
	case "auto":
		fallthrough
	default:
		return true
	}
}

// ensureSSHBeforeFallback 在回退到SSH前检查SSH连接健康状态
func (l *LXDProvider) ensureSSHBeforeFallback(apiErr error, operation string) error {
	if !l.shouldFallbackToSSH() {
		return fmt.Errorf("API调用失败且不允许回退到SSH: %w", apiErr)
	}

	global.APP_LOG.Warn("LXD API失败，准备回退到SSH",
		zap.String("operation", operation),
		zap.Error(apiErr))

	if err := l.EnsureConnection(); err != nil {
		global.APP_LOG.Error("LXD回退SSH前连接检查失败",
			zap.String("operation", operation),
			zap.Error(err))
		return fmt.Errorf("API失败且SSH连接不可用: API错误=%v, SSH错误=%v", apiErr, err)
	}

	global.APP_LOG.Info(fmt.Sprintf("LXD回退到SSH方式 - %s", operation))
	return nil
}

// SetupPortMappingWithIP 公开的方法：在远程服务器上创建端口映射（用于手动添加端口）
func (l *LXDProvider) SetupPortMappingWithIP(ctx context.Context, instanceName string, hostPort, guestPort int, protocol, method, instanceIP string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.EqualFold(strings.TrimSpace(l.config.ExecutionRule), "api_only") {
		port := providerModel.Port{HostPort: hostPort, GuestPort: guestPort, Protocol: protocol, MappingMethod: method}
		if strings.Contains(instanceIP, ":") {
			port.IPv6Enabled, port.IPv6Address = true, instanceIP
		}
		return l.ConfigurePortMappingsAPI(ctx, instanceName, []providerModel.Port{port})
	}
	return l.setupPortMappingWithIP(instanceName, hostPort, guestPort, protocol, method, instanceIP)
}

// RemovePortMapping 公开的方法：从远程服务器上删除端口映射（用于手动删除端口）
func (l *LXDProvider) RemovePortMapping(instanceName string, hostPort int, protocol string, method string) error {
	return l.removePortMapping(instanceName, hostPort, protocol, method)
}

// RemovePortMappingWithDetails removes a mapping when the controller already
// has the guest and range information. This is used by cleanup tasks after a
// port row or its instance has been soft-deleted and therefore cannot be
// recovered by a normal database lookup.
func (l *LXDProvider) RemovePortMappingWithDetails(instanceName string, hostPort, guestPort, hostPortEnd, guestPortEnd, portCount int, protocol, method, instanceIP string) error {
	return l.removePortMappingWithRange(instanceName, hostPort, guestPort, hostPortEnd, guestPortEnd, portCount, protocol, method, instanceIP)
}

func init() {
	provider.RegisterProvider("lxd", NewLXDProvider)
}
