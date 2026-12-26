package incus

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

type IncusProvider struct {
	config           provider.NodeConfig
	sshClient        *utils.SafeShellExecutor // 永不为nil，所有方法安全调用
	apiClient        *http.Client
	transport        *http.Transport // 保存transport以便清理
	providerID       uint            // 存储providerID用于清理
	connected        bool
	apiHealthy       bool // API-only mode has no SSH executor to represent liveness.
	reverseAgent     atomic.Bool
	healthChecker    health.HealthChecker
	version          string             // Incus 版本
	mu               sync.RWMutex       // 保护并发访问
	imageImportGroup singleflight.Group // 防止同一镜像并发下载/导入
}

func NewIncusProvider() provider.Provider {
	// 创建独立的 Transport
	transport := &http.Transport{
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 10,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	provider.GetTransportCleanupManager().RegisterTransport(transport)
	return &IncusProvider{
		sshClient: utils.NewSafeShellExecutor(nil),
		transport: transport,
		apiClient: &http.Client{
			Timeout:   30 * time.Second,
			Transport: transport,
		},
	}
}

func (i *IncusProvider) GetType() string {
	return "incus"
}

func (i *IncusProvider) IsReverseAgentConnection() bool {
	return i.reverseAgent.Load()
}

func (i *IncusProvider) GetName() string {
	return i.config.Name
}

func (i *IncusProvider) GetSupportedInstanceTypes() []string {
	return []string{"container", "vm"}
}

func (i *IncusProvider) Connect(ctx context.Context, config provider.NodeConfig) error {
	i.reverseAgent.Store(false)
	i.config = config
	i.providerID = config.ID // 存储providerID
	i.connected = false
	i.apiHealthy = false
	i.sshClient.ClearExecutor()
	if i.transport != nil {
		// A failed reconnect must not retain a certificate from a previous
		// configuration and accidentally keep API mode enabled.
		i.transport.TLSClientConfig = nil
	}

	// Transport 已在 NewIncusProvider 中创建，现在关联providerID
	if i.transport != nil && i.providerID > 0 {
		provider.GetTransportCleanupManager().RegisterTransportWithProvider(i.transport, i.providerID)
	}

	if config.CertPath != "" && config.KeyPath != "" {
		global.APP_LOG.Debug("尝试配置Incus证书认证",
			zap.String("host", utils.TruncateString(config.Host, 32)),
			zap.String("certPath", utils.TruncateString(config.CertPath, 64)),
			zap.String("keyPath", utils.TruncateString(config.KeyPath, 64)))

		tlsConfig, err := i.createTLSConfig(config.CertPath, config.KeyPath)
		if err != nil {
			global.APP_LOG.Warn("创建TLS配置失败，将仅使用SSH",
				zap.Error(err),
				zap.String("certPath", config.CertPath),
				zap.String("keyPath", config.KeyPath))
		} else {
			// 更新transport的TLS配置
			i.transport.TLSClientConfig = tlsConfig
			global.APP_LOG.Debug("Incus provider证书认证配置成功",
				zap.String("host", utils.TruncateString(config.Host, 32)),
				zap.String("certPath", utils.TruncateString(config.CertPath, 64)))
		}
	} else {
		global.APP_LOG.Debug("未找到Incus证书配置，仅使用SSH",
			zap.String("host", utils.TruncateString(config.Host, 32)))
	}

	if strings.EqualFold(strings.TrimSpace(config.ExecutionRule), "api_only") {
		if !i.hasAPIAccess() {
			return fmt.Errorf("Incus执行规则为api_only，但未配置有效mTLS证书")
		}
		if err := i.probeAPIConnection(ctx); err != nil {
			return fmt.Errorf("当前 Incus API 连接失败: %w", err)
		}
		i.connected = true
		i.apiHealthy = true
		i.healthChecker = i.newAPIOnlyHealthChecker()
		global.APP_LOG.Info("Incus provider API-only连接成功", zap.String("host", utils.TruncateString(config.Host, 32)))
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
	i.sshClient.SetExecutor(client)
	i.connected = true

	// 初始化健康检查器，使用Provider的SSH连接，避免创建独立连接导致节点混淆
	healthConfig := health.HealthConfig{
		Host:                 config.Host,
		Port:                 config.Port,
		Username:             config.Username,
		Password:             config.Password,
		PrivateKey:           config.PrivateKey,
		PrivateKeyPassphrase: config.PrivateKeyPassphrase,
		APIEnabled:           i.hasAPIAccess(),
		APIPort:              8443,
		APIScheme:            "https",
		SSHEnabled:           true,
		Timeout:              30 * time.Second,
		ServiceChecks:        []string{"incus"},
		CertPath:             config.CertPath,
		KeyPath:              config.KeyPath,
	}

	zapLogger, _ := zap.NewProduction()
	// 使用Provider的SSH连接创建健康检查器，确保在正确的节点上执行命令
	i.healthChecker = health.NewIncusHealthCheckerWithSSH(healthConfig, zapLogger, client.GetUnderlyingClient())

	// 获取 Incus 版本
	if err := i.getIncusVersion(); err != nil {
		global.APP_LOG.Warn("Incus 版本获取失败",
			zap.Error(err))
	}

	global.APP_LOG.Info("Incus provider SSH连接成功",
		zap.String("host", utils.TruncateString(config.Host, 32)),
		zap.Int("port", config.Port),
		zap.String("version", i.version))
	return nil
}

func (i *IncusProvider) ConnectAgent(executor utils.ShellExecutor, config provider.NodeConfig) error {
	i.reverseAgent.Store(!strings.EqualFold(strings.TrimSpace(config.ExecutionRule), "api_only"))
	i.config = config
	i.providerID = config.ID
	i.connected = false
	i.apiHealthy = false
	if i.transport != nil {
		if !strings.EqualFold(strings.TrimSpace(config.ExecutionRule), "api_only") {
			i.transport.TLSClientConfig = nil
		}
	}
	if i.transport != nil && i.providerID > 0 {
		provider.GetTransportCleanupManager().RegisterTransportWithProvider(i.transport, i.providerID)
	}
	if strings.EqualFold(strings.TrimSpace(config.ExecutionRule), "api_only") {
		if !i.hasAPIAccess() {
			return fmt.Errorf("当前 Incus Agent+api_only 未配置有效 mTLS 证书")
		}
		if err := i.probeAPIConnection(context.Background()); err != nil {
			return fmt.Errorf("当前 Incus Agent+api_only API 连接失败: %w", err)
		}
		i.connected = true
		i.apiHealthy = true
		i.healthChecker = i.newAPIOnlyHealthChecker()
		return nil
	}
	i.sshClient.SetExecutor(executor)
	i.connected = true
	i.healthChecker = nil

	// Agent 模式下版本获取改为异步，避免因 Agent 尚未建立 WebSocket 连接而阻塞 Provider 加载
	go func() {
		if err := i.getIncusVersion(); err != nil {
			global.APP_LOG.Warn("Agent模式下Incus版本获取失败", zap.Error(err))
		}
	}()

	global.APP_LOG.Info("Incus provider (Agent模式) 加载完成",
		zap.String("name", config.Name),
		zap.String("type", config.Type))
	return nil
}

func (i *IncusProvider) GetVersion() string {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.version
}

// getIncusVersion 获取 Incus 版本
// Uses incus --version (fast, local binary) with a short timeout to avoid
// blocking the agent's WebSocket read loop when incus isn't installed.
// Falls back to incus version only if incus binary is absent.
func (i *IncusProvider) getIncusVersion() error {
	if !i.sshClient.HasExecutor() {
		return fmt.Errorf("SSH client not connected")
	}

	// incus --version is fast and local; incus version may try to reach the
	// incus daemon socket and hang.  Use a short timeout (15 s).
	output, err := i.sshClient.ExecuteWithTimeout(
		"incus --version 2>/dev/null || incus version 2>/dev/null",
		15*time.Second,
	)
	if err != nil {
		global.APP_LOG.Warn("获取 Incus 版本失败",
			zap.Error(err))
		i.mu.Lock()
		i.version = "unknown"
		i.mu.Unlock()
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
		i.mu.Lock()
		i.version = line
		i.mu.Unlock()
		global.APP_LOG.Debug("获取 Incus 版本成功",
			zap.String("version", i.version))
		return nil
	}

	i.mu.Lock()
	i.version = "unknown"
	i.mu.Unlock()
	return fmt.Errorf("无法解析版本信息")
}

func (i *IncusProvider) Disconnect(ctx context.Context) error {
	i.mu.Lock()
	i.sshClient.Close() // SafeShellExecutor.Close 内部清理executor，无需置nil
	i.mu.Unlock()

	// 按providerID清理transport
	if i.providerID > 0 {
		provider.GetTransportCleanupManager().CleanupProvider(i.providerID)
	} else if i.transport != nil {
		// fallback: 如果providerID未设置，使用原来的方法
		i.transport.CloseIdleConnections()
		provider.GetTransportCleanupManager().UnregisterTransport(i.transport)
	}
	i.transport = nil

	i.connected = false
	i.apiHealthy = false
	return nil
}

func (i *IncusProvider) IsConnected() bool {
	if strings.EqualFold(strings.TrimSpace(i.config.ExecutionRule), "api_only") {
		return i.connected && i.apiHealthy
	}
	return i.connected && i.sshClient.HasExecutor() && i.sshClient.IsHealthy()
}

// EnsureConnection 确保SSH连接可用，如果连接不健康则尝试重连
func (i *IncusProvider) EnsureConnection() error {
	if strings.EqualFold(strings.TrimSpace(i.config.ExecutionRule), "api_only") {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := i.probeAPIConnection(ctx); err != nil {
			i.connected = false
			i.apiHealthy = false
			return fmt.Errorf("当前 Incus API 重连失败: %w", err)
		}
		i.connected = true
		i.apiHealthy = true
		return nil
	}
	if !i.sshClient.HasExecutor() {
		return fmt.Errorf("SSH client not initialized")
	}

	if !i.sshClient.IsHealthy() {
		global.APP_LOG.Warn("Incus Provider SSH连接不健康，尝试重连",
			zap.String("host", utils.TruncateString(i.config.Host, 32)),
			zap.Int("port", i.config.Port))

		if err := i.sshClient.Reconnect(); err != nil {
			i.connected = false
			return fmt.Errorf("failed to reconnect SSH: %w", err)
		}
		if !i.sshClient.IsHealthy() {
			i.connected = false
			return fmt.Errorf("connection remains unhealthy after reconnect")
		}

		global.APP_LOG.Info("Incus Provider SSH连接重建成功",
			zap.String("host", utils.TruncateString(i.config.Host, 32)),
			zap.Int("port", i.config.Port))
	}

	return nil
}

func (i *IncusProvider) HealthCheck(ctx context.Context) (*health.HealthResult, error) {
	if strings.EqualFold(strings.TrimSpace(i.config.ExecutionRule), "api_only") {
		if i.healthChecker == nil {
			return nil, fmt.Errorf("当前 Incus API-only 健康检查器未初始化")
		}
		result, err := i.healthChecker.CheckHealth(ctx)
		if err == nil {
			i.apiHealthy = result.APIStatus == "online"
			i.connected = i.apiHealthy
		} else {
			i.apiHealthy = false
		}
		return result, err
	}
	if i.healthChecker == nil {
		if !i.sshClient.HasExecutor() {
			return nil, fmt.Errorf("health checker not initialized")
		}
		status := health.HealthStatusUnhealthy
		sshStatus := "offline"
		if i.sshClient.IsHealthy() {
			status = health.HealthStatusHealthy
			sshStatus = "online"
		}
		return &health.HealthResult{
			Status:        status,
			Timestamp:     time.Now(),
			SSHStatus:     sshStatus,
			APIStatus:     "unknown",
			ServiceStatus: "unknown",
			HostName:      i.config.HostName,
		}, nil
	}
	return i.healthChecker.CheckHealth(ctx)
}

func (i *IncusProvider) GetHealthChecker() health.HealthChecker {
	return i.healthChecker
}

func (i *IncusProvider) ListInstances(ctx context.Context) ([]provider.Instance, error) {
	if !i.connected {
		return nil, fmt.Errorf("not connected")
	}

	// 根据执行规则判断使用哪种方式
	if i.shouldUseAPI() {
		instances, err := i.apiListInstances(ctx)
		if err == nil {
			global.APP_LOG.Debug("Incus API调用成功 - 列出实例")
			return instances, nil
		}
		global.APP_LOG.Warn("Incus API失败", zap.Error(err))

		if fallbackErr := i.ensureSSHBeforeFallback(err, "列出实例"); fallbackErr != nil {
			return nil, fallbackErr
		}
	}

	// 如果执行规则不允许使用SSH，则返回错误
	if !i.shouldUseSSH() {
		return nil, fmt.Errorf("执行规则不允许使用SSH")
	}

	// SSH 方式
	return i.sshListInstances()
}

func (i *IncusProvider) CreateInstance(ctx context.Context, config provider.InstanceConfig) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !i.connected {
		return fmt.Errorf("not connected")
	}
	forceSSHOptions, err := provider.ValidateContainerCreatePath(config, i.shouldUseSSH(), "Incus")
	if err != nil {
		return err
	}

	forceSSHIPv6 := requiresSSHIPv6Network(config, i.config.ID)
	if forceSSHIPv6 && !i.shouldUseSSH() {
		return fmt.Errorf("Incus控制面IPv6网络配置当前需要SSH路径，api_only无法安全配置IPv6地址和端口映射")
	}
	// 根据执行规则判断使用哪种方式
	forceSSHInstaller := i.shouldUseWindowsInstallerSSH(ctx, &config)
	if i.shouldUseAPI() && !forceSSHInstaller && !forceSSHIPv6 && !forceSSHOptions {
		if err := i.apiCreateInstance(ctx, config); err == nil {
			global.APP_LOG.Debug("Incus API调用成功 - 创建实例", zap.String("name", utils.TruncateString(config.Name, 50)))
			return nil
		} else {
			global.APP_LOG.Warn("Incus API失败", zap.Error(err))
			var committedErr *apiCreateCommittedError
			if errors.As(err, &committedErr) {
				return err
			}

			if fallbackErr := i.ensureSSHBeforeFallback(err, "创建实例"); fallbackErr != nil {
				return fallbackErr
			}
		}
	}

	// 如果执行规则不允许使用SSH，则返回错误
	if !i.shouldUseSSH() {
		return fmt.Errorf("执行规则不允许使用SSH")
	}

	// SSH 方式
	return i.sshCreateInstance(ctx, config)
}

func (i *IncusProvider) CreateInstanceWithProgress(ctx context.Context, config provider.InstanceConfig, progressCallback provider.ProgressCallback) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !i.connected {
		return fmt.Errorf("not connected")
	}
	forceSSHOptions, err := provider.ValidateContainerCreatePath(config, i.shouldUseSSH(), "Incus")
	if err != nil {
		return err
	}

	forceSSHIPv6 := requiresSSHIPv6Network(config, i.config.ID)
	if forceSSHIPv6 && !i.shouldUseSSH() {
		return fmt.Errorf("Incus控制面IPv6网络配置当前需要SSH路径，api_only无法安全配置IPv6地址和端口映射")
	}
	// 根据执行规则判断使用哪种方式
	forceSSHInstaller := i.shouldUseWindowsInstallerSSH(ctx, &config)
	if i.shouldUseAPI() && !forceSSHInstaller && !forceSSHIPv6 && !forceSSHOptions {
		if err := i.apiCreateInstanceWithProgress(ctx, config, progressCallback); err == nil {
			global.APP_LOG.Debug("Incus API调用成功 - 创建实例", zap.String("name", utils.TruncateString(config.Name, 50)))
			return nil
		} else {
			global.APP_LOG.Warn("Incus API失败", zap.Error(err))
			var committedErr *apiCreateCommittedError
			if errors.As(err, &committedErr) {
				return err
			}

			if fallbackErr := i.ensureSSHBeforeFallback(err, "创建实例"); fallbackErr != nil {
				return fallbackErr
			}
		}
	}

	// 使用SSH方式
	if !i.shouldUseSSH() {
		return fmt.Errorf("执行规则不允许使用SSH")
	}

	return i.sshCreateInstanceWithProgress(ctx, config, progressCallback)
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

func (i *IncusProvider) StartInstance(ctx context.Context, id string) error {
	if !i.connected {
		return fmt.Errorf("not connected")
	}

	// 根据执行规则判断使用哪种方式
	if i.shouldUseAPI() {
		if err := i.apiStartInstance(ctx, id); err == nil {
			global.APP_LOG.Debug("Incus API调用成功 - 启动实例", zap.String("id", utils.TruncateString(id, 50)))
			return nil
		} else {
			global.APP_LOG.Warn("Incus API失败", zap.Error(err))

			if fallbackErr := i.ensureSSHBeforeFallback(err, "启动实例"); fallbackErr != nil {
				return fallbackErr
			}
		}
	}

	// 使用SSH方式
	if !i.shouldUseSSH() {
		return fmt.Errorf("执行规则不允许使用SSH")
	}

	return i.sshStartInstance(ctx, id)
}

func (i *IncusProvider) StopInstance(ctx context.Context, id string) error {
	if !i.connected {
		return fmt.Errorf("not connected")
	}

	// 根据执行规则判断使用哪种方式
	if i.shouldUseAPI() {
		if err := i.apiStopInstance(ctx, id); err == nil {
			global.APP_LOG.Debug("Incus API调用成功 - 停止实例", zap.String("id", utils.TruncateString(id, 50)))
			return nil
		} else {
			global.APP_LOG.Warn("Incus API失败", zap.Error(err))

			if fallbackErr := i.ensureSSHBeforeFallback(err, "停止实例"); fallbackErr != nil {
				return fallbackErr
			}
		}
	}

	// 使用SSH方式
	if !i.shouldUseSSH() {
		return fmt.Errorf("执行规则不允许使用SSH")
	}

	return i.sshStopInstance(ctx, id)
}

func (i *IncusProvider) RestartInstance(ctx context.Context, id string) error {
	if !i.connected {
		return fmt.Errorf("not connected")
	}

	// 根据执行规则判断使用哪种方式
	if i.shouldUseAPI() {
		if err := i.apiRestartInstance(ctx, id); err == nil {
			global.APP_LOG.Debug("Incus API调用成功 - 重启实例", zap.String("id", utils.TruncateString(id, 50)))
			return nil
		} else {
			global.APP_LOG.Warn("Incus API失败", zap.Error(err))

			if fallbackErr := i.ensureSSHBeforeFallback(err, "重启实例"); fallbackErr != nil {
				return fallbackErr
			}
		}
	}

	// 使用SSH方式
	if !i.shouldUseSSH() {
		return fmt.Errorf("执行规则不允许使用SSH")
	}

	return i.sshRestartInstance(ctx, id)
}

func (i *IncusProvider) DeleteInstance(ctx context.Context, id string) error {
	if !i.connected {
		return fmt.Errorf("not connected")
	}

	// Host firewall rules outlive the Incus instance. Remove the rules while
	// the database still contains the instance IP/guest-port mapping, before
	// the API or SSH delete makes that information impossible to resolve.
	if err := i.cleanupInstancePortMappings(ctx, id); err != nil {
		return fmt.Errorf("删除Incus实例前清理端口映射失败: %w", err)
	}

	// 根据执行规则判断使用哪种方式
	if i.shouldUseAPI() {
		if err := i.apiDeleteInstance(ctx, id); err == nil {
			global.APP_LOG.Debug("Incus API调用成功 - 删除实例", zap.String("id", utils.TruncateString(id, 50)))
			return nil
		} else {
			global.APP_LOG.Warn("Incus API失败", zap.Error(err))

			if fallbackErr := i.ensureSSHBeforeFallback(err, "删除实例"); fallbackErr != nil {
				return fallbackErr
			}
		}
	}

	// 使用SSH方式
	if !i.shouldUseSSH() {
		return fmt.Errorf("执行规则不允许使用SSH")
	}

	return i.sshDeleteInstance(ctx, id)
}

func (i *IncusProvider) GetInstance(ctx context.Context, id string) (*provider.Instance, error) {
	instances, err := i.ListInstances(ctx)
	if err != nil {
		return nil, err
	}

	for _, instance := range instances {
		if instance.ID == id || instance.Name == id {
			return &instance, nil
		}
	}

	if i.shouldUseSSH() {
		sshInstances, sshErr := i.sshListInstances()
		if sshErr == nil {
			for _, instance := range sshInstances {
				if instance.ID == id || instance.Name == id {
					return &instance, nil
				}
			}
		} else {
			global.APP_LOG.Warn("Incus API列表未找到实例，SSH兜底查询失败",
				zap.String("instance", id),
				zap.Error(sshErr))
		}
	}

	return nil, fmt.Errorf("instance not found: %s", id)
}

// createTLSConfig 创建TLS配置用于API连接
func (i *IncusProvider) createTLSConfig(certPath, keyPath string) (*tls.Config, error) {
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
	global.APP_LOG.Info("Successfully loaded client certificate for Incus",
		zap.String("certPath", certPath),
		zap.String("keyPath", keyPath))

	// 创建TLS配置
	tlsConfig := &tls.Config{
		Certificates:       []tls.Certificate{cert},
		InsecureSkipVerify: true, // Incus通常使用自签名证书
		ClientAuth:         tls.RequireAndVerifyClientCert,
	}

	return tlsConfig, nil
}

// ExecuteSSHCommand 执行SSH命令
func (i *IncusProvider) ExecuteSSHCommand(ctx context.Context, command string) (string, error) {
	if !i.connected || !i.sshClient.HasExecutor() {
		return "", fmt.Errorf("not connected to the Incus provider")
	}

	global.APP_LOG.Debug("执行SSH命令",
		zap.String("command", utils.RedactSensitiveCommand(command, 200)))

	output, err := utils.ExecuteShellCommandContext(ctx, i.sshClient, command)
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
func (i *IncusProvider) hasAPIAccess() bool {
	return !i.reverseAgent.Load() && i.transport != nil && i.transport.TLSClientConfig != nil
}

// shouldUseAPI 根据执行规则判断是否应该使用API
func (i *IncusProvider) shouldUseAPI() bool {
	switch strings.ToLower(strings.TrimSpace(i.config.ExecutionRule)) {
	case "api_only":
		return i.hasAPIAccess()
	case "ssh_only":
		return false
	case "auto":
		fallthrough
	default:
		return i.hasAPIAccess()
	}
}

// shouldUseSSH 根据执行规则判断是否应该使用SSH
func (i *IncusProvider) shouldUseSSH() bool {
	hasClient := i.sshClient.HasExecutor() && i.connected
	switch strings.ToLower(strings.TrimSpace(i.config.ExecutionRule)) {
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
func (i *IncusProvider) shouldFallbackToSSH() bool {
	switch strings.ToLower(strings.TrimSpace(i.config.ExecutionRule)) {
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
func (i *IncusProvider) ensureSSHBeforeFallback(apiErr error, operation string) error {
	if !i.shouldFallbackToSSH() {
		return fmt.Errorf("API调用失败且不允许回退到SSH: %w", apiErr)
	}

	global.APP_LOG.Warn("Incus API失败，准备回退到SSH",
		zap.String("operation", operation),
		zap.Error(apiErr))

	if err := i.EnsureConnection(); err != nil {
		global.APP_LOG.Error("Incus回退SSH前连接检查失败",
			zap.String("operation", operation),
			zap.Error(err))
		return fmt.Errorf("API失败且SSH连接不可用: API错误=%v, SSH错误=%v", apiErr, err)
	}

	global.APP_LOG.Info(fmt.Sprintf("Incus回退到SSH方式 - %s", operation))
	return nil
}

// SetupPortMappingWithIP 公开的方法：在远程服务器上创建端口映射（用于手动添加端口）
func (i *IncusProvider) SetupPortMappingWithIP(ctx context.Context, instanceName string, hostPort, guestPort int, protocol, method, instanceIP string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.EqualFold(strings.TrimSpace(i.config.ExecutionRule), "api_only") {
		port := providerModel.Port{HostPort: hostPort, GuestPort: guestPort, Protocol: protocol, MappingMethod: method}
		if strings.Contains(instanceIP, ":") {
			port.IPv6Enabled, port.IPv6Address = true, instanceIP
		}
		return i.ConfigurePortMappingsAPI(ctx, instanceName, []providerModel.Port{port})
	}
	return i.setupPortMappingWithIP(instanceName, hostPort, guestPort, protocol, method, instanceIP)
}

// RemovePortMapping 公开的方法：从远程服务器上删除端口映射（用于手动删除端口）
func (i *IncusProvider) RemovePortMapping(instanceName string, hostPort int, protocol string, method string) error {
	return i.removePortMapping(instanceName, hostPort, protocol, method)
}

// RemovePortMappingWithDetails removes a mapping when the controller already
// has the guest and range information. This is used by cleanup tasks after a
// port row or its instance has been soft-deleted and therefore cannot be
// recovered by a normal database lookup.
func (i *IncusProvider) RemovePortMappingWithDetails(instanceName string, hostPort, guestPort, hostPortEnd, guestPortEnd, portCount int, protocol, method, instanceIP string) error {
	return i.removePortMappingWithRange(instanceName, hostPort, guestPort, hostPortEnd, guestPortEnd, portCount, protocol, method, instanceIP)
}

func init() {
	provider.RegisterProvider("incus", NewIncusProvider)
}
