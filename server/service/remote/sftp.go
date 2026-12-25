package remote

import (
	"context"
	"fmt"
	"net"
	"path"
	"strings"
	"time"

	"oneclickvirt/global"
	providerModel "oneclickvirt/model/provider"
	agentService "oneclickvirt/service/agent"
	"oneclickvirt/utils"

	"github.com/pkg/sftp"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
)

type SSHAccessTarget struct {
	ProviderID           uint
	Host                 string
	Port                 int
	Username             string
	Password             string
	PrivateKey           string
	PrivateKeyPassphrase string
	UseAgentTunnel       bool

	// FallbackAgentTunnelHost/Port are used for agent-mode instances whose
	// public SSH port mapping is stale or temporarily refused. The web terminal
	// can still be reachable through the agent tunnel, so SFTP/SSH should try the
	// same tunnel path before reporting unavailable.
	FallbackAgentTunnelHost string
	FallbackAgentTunnelPort int
}

func providerPortHost(provider *providerModel.Provider) string {
	if provider == nil {
		return ""
	}
	if strings.TrimSpace(provider.PortIP) != "" {
		return utils.ExtractHost(provider.PortIP)
	}
	return utils.ExtractHost(provider.Endpoint)
}

func NormalizeRemotePath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "/"
	}
	if !strings.HasPrefix(trimmed, "/") {
		trimmed = "/" + trimmed
	}
	normalized := path.Clean(trimmed)
	if normalized == "" {
		return "/"
	}
	return normalized
}

func ResolveControllerTargetHost(port *providerModel.Port, instance *providerModel.Instance) string {
	if port == nil || instance == nil {
		return ""
	}

	targetHost, shouldUpdate := agentService.ResolveControllerPortTarget(port.InternalHost, instance.PrivateIP)
	if shouldUpdate {
		global.GetDB().Model(&providerModel.Port{}).
			Where("id = ?", port.ID).
			Update("internal_host", targetHost)
	}

	return targetHost
}

func ResolveInstanceSSHTarget(instance *providerModel.Instance) (*SSHAccessTarget, error) {
	if instance == nil {
		return nil, fmt.Errorf("instance is nil")
	}
	if strings.TrimSpace(instance.Username) == "" {
		return nil, fmt.Errorf("实例缺少 SSH 用户名")
	}
	if strings.TrimSpace(instance.Password) == "" && strings.TrimSpace(instance.SSHKey) == "" {
		return nil, fmt.Errorf("实例缺少 SSH 凭据（密码或私钥），无法建立远程连接")
	}

	target := &SSHAccessTarget{
		ProviderID: instance.ProviderID,
		Username:   instance.Username,
		Password:   instance.Password,
		PrivateKey: instance.SSHKey,
	}
	manualHost := strings.TrimSpace(instance.SSHHost)

	var provider providerModel.Provider
	hasProvider := false
	if global.GetDB() != nil {
		if err := global.GetDB().Select("id", "connection_type", "endpoint", "port_ip").
			Where("id = ?", instance.ProviderID).
			First(&provider).Error; err == nil {
			hasProvider = true
		}
	}

	// An administrator-supplied SSH host/port is an explicit access override.
	// It must win over stale discovery data and existing port mappings; otherwise
	// editing an imported instance appears to succeed but Web SSH/SFTP continue
	// connecting to the old mapped endpoint. The normal mapping/IP resolution
	// below remains unchanged when no override was supplied.
	if manualHost != "" {
		target.Host = manualHost
		target.Port = instance.SSHPort
		if target.Port <= 0 {
			target.Port = 22
		}
		if hasProvider && provider.ConnectionType == "agent" {
			// Manual imported-instance access data may not match the discovered
			// private IP. Use the administrator's explicit host for the agent
			// fallback rather than silently routing to stale discovery data.
			target.FallbackAgentTunnelHost = manualHost
			target.FallbackAgentTunnelPort = target.Port
		}
		return target, nil
	}

	var sshPortMapping providerModel.Port
	if err := global.GetDB().Where("instance_id = ? AND is_ssh = true AND status = 'active'", instance.ID).First(&sshPortMapping).Error; err == nil {
		if sshPortMapping.MappingType == "controller" {
			target.UseAgentTunnel = true
			target.Host = ResolveControllerTargetHost(&sshPortMapping, instance)
			target.Port = sshPortMapping.GuestPort
			if target.Port == 0 {
				target.Port = 22
			}
		} else {
			if manualHost != "" {
				target.Host = manualHost
			} else if hasProvider {
				target.Host = providerPortHost(&provider)
			}
			if strings.TrimSpace(target.Host) == "" {
				if instance.PublicIP != "" {
					target.Host = instance.PublicIP
				} else {
					target.Host = instance.PrivateIP
					if strings.TrimSpace(target.Host) == "" {
						target.Host = instance.IPv6Address
					}
				}
			}
			target.Port = sshPortMapping.HostPort
			if hasProvider && provider.ConnectionType == "agent" && strings.TrimSpace(instance.PrivateIP) != "" {
				target.FallbackAgentTunnelHost = instance.PrivateIP
				target.FallbackAgentTunnelPort = sshPortMapping.GuestPort
				if target.FallbackAgentTunnelPort == 0 {
					target.FallbackAgentTunnelPort = instance.SSHPort
				}
				if target.FallbackAgentTunnelPort == 0 {
					target.FallbackAgentTunnelPort = 22
				}
			}
		}
	} else {
		if manualHost != "" {
			target.Host = manualHost
		} else if instance.PublicIP != "" {
			target.Host = instance.PublicIP
		} else if instance.PrivateIP != "" {
			target.Host = instance.PrivateIP
			if hasProvider && provider.ConnectionType == "agent" {
				target.UseAgentTunnel = true
			}
		} else if instance.IPv6Address != "" {
			target.Host = instance.IPv6Address
		}
		target.Port = instance.SSHPort
		if target.Port == 0 {
			target.Port = 22
		}
		if hasProvider && provider.ConnectionType == "agent" && strings.TrimSpace(instance.PrivateIP) != "" && !target.UseAgentTunnel {
			target.FallbackAgentTunnelHost = instance.PrivateIP
			target.FallbackAgentTunnelPort = target.Port
		}
	}

	if strings.TrimSpace(target.Host) == "" {
		return nil, fmt.Errorf("实例没有可用的 SSH 主机地址")
	}
	if target.Port <= 0 {
		target.Port = 22
	}

	return target, nil
}

func ResolveProviderSSHTarget(provider *providerModel.Provider) (*SSHAccessTarget, error) {
	if provider == nil {
		return nil, fmt.Errorf("provider is nil")
	}
	if strings.TrimSpace(provider.Username) == "" {
		return nil, fmt.Errorf("节点缺少 SSH 用户名")
	}
	if strings.TrimSpace(provider.Password) == "" && strings.TrimSpace(provider.SSHKey) == "" {
		return nil, fmt.Errorf("节点缺少 SSH 凭据（密码或密钥）")
	}

	target := &SSHAccessTarget{
		ProviderID:           provider.ID,
		Username:             provider.Username,
		Password:             provider.Password,
		PrivateKey:           provider.SSHKey,
		PrivateKeyPassphrase: provider.SSHKeyPassphrase,
	}

	if provider.ConnectionType == "agent" {
		target.UseAgentTunnel = true
		target.Host = "127.0.0.1"
		target.Port = provider.SSHPort
		if target.Port == 0 {
			target.Port = 22
		}
	} else {
		target.Host = providerPortHost(provider)
		target.Port = provider.SSHPort
		if target.Port == 0 {
			target.Port = 22
		}
	}

	if strings.TrimSpace(target.Host) == "" {
		return nil, fmt.Errorf("节点缺少可用的 SSH 主机地址")
	}

	return target, nil
}

func buildSSHClientConfig(target *SSHAccessTarget, timeout time.Duration) (*ssh.ClientConfig, error) {
	if target == nil {
		return nil, fmt.Errorf("target is nil")
	}

	authMethods := make([]ssh.AuthMethod, 0, 2)
	if strings.TrimSpace(target.PrivateKey) != "" {
		signer, err := utils.ParseSSHPrivateKey(target.PrivateKey, target.PrivateKeyPassphrase)
		if err != nil {
			return nil, fmt.Errorf("解析 SSH 私钥失败: %w", err)
		}
		authMethods = append(authMethods, ssh.PublicKeys(signer))
	}
	if strings.TrimSpace(target.Password) != "" {
		authMethods = append(authMethods, ssh.Password(target.Password))
	}
	if len(authMethods) == 0 {
		return nil, fmt.Errorf("缺少可用的 SSH 凭据")
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}

	return &ssh.ClientConfig{
		User:            target.Username,
		Auth:            authMethods,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         timeout,
	}, nil
}

func openSSHClientViaAgentTunnel(ctx context.Context, target *SSHAccessTarget, host string, port int, sshConfig *ssh.ClientConfig) (*ssh.Client, error) {
	if strings.TrimSpace(host) == "" {
		return nil, fmt.Errorf("agent 隧道目标为空")
	}
	if port <= 0 {
		port = 22
	}

	tunnelConn, err := agentService.OpenTunnelConn(target.ProviderID, host, port)
	if err != nil {
		return nil, fmt.Errorf("agent 隧道建立失败: %w", err)
	}

	stopCancel := context.AfterFunc(ctx, func() { _ = tunnelConn.Close() })
	defer stopCancel()
	handshakeTimeout := sshConfig.Timeout
	if handshakeTimeout <= 0 {
		handshakeTimeout = 20 * time.Second
	}
	_ = tunnelConn.SetDeadline(time.Now().Add(handshakeTimeout))
	sshConn, chans, reqs, err := ssh.NewClientConn(tunnelConn, net.JoinHostPort(strings.Trim(host, "[]"), fmt.Sprintf("%d", port)), sshConfig)
	if err != nil {
		tunnelConn.Close()
		return nil, fmt.Errorf("通过 agent 隧道建立 SSH 连接失败: %w", err)
	}
	_ = tunnelConn.SetDeadline(time.Time{})
	return ssh.NewClient(sshConn, chans, reqs), nil
}

func OpenSSHClient(target *SSHAccessTarget) (*ssh.Client, error) {
	return OpenSSHClientContext(context.Background(), target)
}

func OpenSSHClientContext(ctx context.Context, target *SSHAccessTarget) (*ssh.Client, error) {
	if target == nil {
		return nil, fmt.Errorf("target is nil")
	}

	sshConfig, err := buildSSHClientConfig(target, 20*time.Second)
	if err != nil {
		return nil, err
	}

	if target.UseAgentTunnel {
		return openSSHClientViaAgentTunnel(ctx, target, target.Host, target.Port, sshConfig)
	}

	address := net.JoinHostPort(target.Host, fmt.Sprintf("%d", target.Port))
	client, err := dialSSHContext(ctx, address, sshConfig)
	if err == nil {
		return client, nil
	}

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if target.ProviderID > 0 && strings.TrimSpace(target.FallbackAgentTunnelHost) != "" {
		client, tunnelErr := openSSHClientViaAgentTunnel(ctx, target, target.FallbackAgentTunnelHost, target.FallbackAgentTunnelPort, sshConfig)
		if tunnelErr == nil {
			if global.APP_LOG != nil {
				global.APP_LOG.Info("直连SSH失败，已通过Agent隧道回退成功",
					zap.Uint("providerID", target.ProviderID),
					zap.String("directHost", target.Host),
					zap.Int("directPort", target.Port),
					zap.String("tunnelHost", target.FallbackAgentTunnelHost),
					zap.Int("tunnelPort", target.FallbackAgentTunnelPort))
			}
			return client, nil
		}
		return nil, fmt.Errorf("建立 SSH 连接失败: %w；Agent隧道回退也失败: %v", err, tunnelErr)
	}

	return nil, fmt.Errorf("建立 SSH 连接失败: %w", err)
}

func dialSSHContext(ctx context.Context, address string, config *ssh.ClientConfig) (*ssh.Client, error) {
	dialer := net.Dialer{Timeout: config.Timeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCancel()
	// ssh.ClientConfig.Timeout only limits TCP dial; set a deadline for the
	// banner/key exchange too, including peers that accept TCP then go silent.
	_ = conn.SetDeadline(time.Now().Add(config.Timeout))
	sshConn, channels, requests, err := ssh.NewClientConn(conn, address, config)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(sshConn, channels, requests), nil
}

func OpenSFTPClient(target *SSHAccessTarget) (*sftp.Client, func(), error) {
	return OpenSFTPClientContext(context.Background(), target)
}

func OpenSFTPClientContext(ctx context.Context, target *SSHAccessTarget) (*sftp.Client, func(), error) {
	operationCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	sshClient, err := OpenSSHClientContext(operationCtx, target)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	stopOperation := context.AfterFunc(operationCtx, func() { _ = sshClient.Close() })
	negotiationCtx, negotiationCancel := context.WithTimeout(operationCtx, 20*time.Second)
	stopNegotiation := context.AfterFunc(negotiationCtx, func() { _ = sshClient.Close() })
	sftpClient, err := sftp.NewClient(sshClient)
	stopNegotiation()
	if err == nil {
		err = negotiationCtx.Err()
	}
	negotiationCancel()
	cleanup := func() {
		stopOperation()
		cancel()
		// Closing SSH first also unblocks in-flight SFTP requests/Close.
		_ = sshClient.Close()
		if sftpClient != nil {
			_ = sftpClient.Close()
		}
	}
	if err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("创建 SFTP 客户端失败: %w", err)
	}
	return sftpClient, cleanup, nil
}
