package podman

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"oneclickvirt/global"
	providerModel "oneclickvirt/model/provider"
	"oneclickvirt/provider"
	"oneclickvirt/service/pmacct"
	"oneclickvirt/service/traffic"
	"oneclickvirt/utils"

	"go.uber.org/zap"
)

// checkStorageDriver 检查Podman存储驱动并判断是否支持硬盘大小限制
func (p *PodmanProvider) checkStorageDriver() (bool, string, error) {
	cacheCmd := fmt.Sprintf("cat %s 2>/dev/null || echo ''", storageDriverFile)
	cacheOutput, _ := p.sshClient.Execute(cacheCmd)
	driver := strings.TrimSpace(cacheOutput)

	if driver == "" {
		// Podman 使用 .Store.GraphDriverName 而非 Docker 的 .Driver
		infoCmd := fmt.Sprintf("%s info --format '{{.Store.GraphDriverName}}' 2>/dev/null || %s info | grep -i 'graphDriverName' | awk -F: '{gsub(/^ +| +$/, \"\", $2); print $2}'", cliName, cliName)
		output, err := p.sshClient.Execute(infoCmd)
		if err != nil {
			return false, "", fmt.Errorf("failed to get storage driver: %w", err)
		}
		driver = strings.TrimSpace(output)
	}

	if driver == "" {
		driver = "overlay"
	}

	// Podman 仅在 btrfs 下支持 --storage-opt size
	supportsDiskLimit := driver == "btrfs"
	return supportsDiskLimit, driver, nil
}

// checkLXCFS 检查LXCFS服务是否可用并返回可用的挂载路径
func (p *PodmanProvider) checkLXCFS() (bool, []string, string, error) {
	statusCmd := "systemctl is-active lxcfs 2>/dev/null"
	statusOutput, err := p.sshClient.Execute(statusCmd)
	if err != nil || strings.TrimSpace(statusOutput) != "active" {
		return false, nil, "LXCFS服务未运行", nil
	}

	procDirCmd := "[ -d '/var/lib/lxcfs/proc' ] && echo 'exists' || echo 'not_exists'"
	procDirOutput, err := p.sshClient.Execute(procDirCmd)
	if err != nil || strings.TrimSpace(procDirOutput) != "exists" {
		return false, nil, "LXCFS proc目录不存在", nil
	}

	potentialMounts := map[string]string{
		"/var/lib/lxcfs/proc/cpuinfo":   "/proc/cpuinfo",
		"/var/lib/lxcfs/proc/diskstats": "/proc/diskstats",
		"/var/lib/lxcfs/proc/meminfo":   "/proc/meminfo",
		"/var/lib/lxcfs/proc/stat":      "/proc/stat",
		"/var/lib/lxcfs/proc/swaps":     "/proc/swaps",
		"/var/lib/lxcfs/proc/uptime":    "/proc/uptime",
	}

	var availableVolumes []string
	for hostPath, containerPath := range potentialMounts {
		checkCmd := fmt.Sprintf("[ -f '%s' ] && echo 'exists' || echo 'not_exists'", hostPath)
		output, err := p.sshClient.Execute(checkCmd)
		if err == nil && strings.TrimSpace(output) == "exists" {
			availableVolumes = append(availableVolumes, fmt.Sprintf("--volume %s:%s:rw", hostPath, containerPath))
		}
	}

	if len(availableVolumes) == 0 {
		return false, nil, "没有可用的LXCFS挂载文件", nil
	}

	reason := fmt.Sprintf("LXCFS可用，找到%d个可挂载文件", len(availableVolumes))
	return true, availableVolumes, reason, nil
}

// ensureContainerRunning 确保容器处于运行状态
func (p *PodmanProvider) ensureContainerRunning(ctx context.Context, containerName string, timeoutSeconds ...int) error {
	timeout := 30 * time.Second
	if len(timeoutSeconds) > 0 {
		timeout = utils.ResolveImageLifecycleTimeout(timeoutSeconds[0], timeout)
	}
	return p.sshStartInstanceWithTimeout(ctx, containerName, timeout)
}

// setContainerPasswordWithRetry 使用多种 shell 回退方式设置容器 root 密码
func (p *PodmanProvider) setContainerPasswordWithRetry(ctx context.Context, containerName, password, preferShell string) error {
	shells := []string{preferShell}
	if preferShell != "sh" {
		shells = append(shells, "sh")
	}

	maxRetries := 3
	for attempt := 1; attempt <= maxRetries; attempt++ {
		for _, shell := range shells {
			primaryInnerCmd := fmt.Sprintf("printf 'root:%%s\\n' %s | chpasswd", shellSingleQuote(password))
			fallbackInnerCmd := "chpasswd"
			// 使用临时脚本方式执行 podman exec 进入容器设置密码，
			// 以避免 agent 模式下 WebSocket 连接超时或中断
			script := utils.BuildTempScript(utils.TempScriptConfig{
				PrimaryCmd: fmt.Sprintf("%s exec %s %s -c %s",
					cliName, shellSingleQuote(containerName), shellSingleQuote(shell), shellSingleQuote(primaryInnerCmd)),
				FallbackCmd: fmt.Sprintf("printf 'root:%%s\\n' %s | %s exec -i %s %s -c %s",
					shellSingleQuote(password), cliName, shellSingleQuote(containerName), shellSingleQuote(shell), shellSingleQuote(fallbackInnerCmd)),
				TimeoutSeconds: 60,
			})
			_, err := utils.ExecuteViaTempScriptContext(ctx, p.sshClient, script, nil, 120*time.Second)
			if err == nil {
				return nil
			}
			global.APP_LOG.Warn("使用 chpasswd 设置密码失败，尝试备用方式",
				zap.String("containerName", containerName),
				zap.String("shell", shell),
				zap.Int("attempt", attempt),
				zap.Error(err))
		}
		if attempt < maxRetries {
			if err := utils.SleepContext(ctx, 5*time.Second); err != nil {
				return err
			}
			_ = p.ensureContainerRunning(ctx, containerName)
		}
	}
	return fmt.Errorf("所有 shell 方式均无法设置容器密码: %s", containerName)
}

// configureInstanceSSHPassword 设置Podman容器的SSH密码
func (p *PodmanProvider) configureInstanceSSHPassword(ctx context.Context, config provider.InstanceConfig) error {
	password := p.generateRandomPassword()

	shellType := "bash"
	scriptName := "ssh_bash.sh"
	output, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf("%s exec %s cat /etc/os-release 2>/dev/null | grep ^ID= | cut -d= -f2 | tr -d '\"'", cliName, shellSingleQuote(config.Name)))
	if err == nil {
		osType := utils.CleanCommandOutput(strings.ToLower(output))
		if osType == "alpine" || osType == "openwrt" {
			shellType = "sh"
			scriptName = "ssh_sh.sh"
		}
	}

	scriptPath := filepath.Join("/usr/local/bin", scriptName)
	if p.isRemoteFileValid(scriptPath) {
		if err := utils.SleepContext(ctx, 3*time.Second); err != nil {
			return err
		}
		copyCmd := fmt.Sprintf("%s cp %s %s", cliName, shellSingleQuote(scriptPath), shellSingleQuote(config.Name+":/root/"))
		_, copyErr := utils.ExecuteShellCommandContext(ctx, p.sshClient, copyCmd)
		if copyErr == nil {
			_, _ = utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf("%s exec %s %s -c %s", cliName, shellSingleQuote(config.Name), shellSingleQuote(shellType), shellSingleQuote("chmod +x /root/"+scriptName)))
			// 使用临时脚本方式执行 SSH 配置脚本，避免 agent 模式下 WebSocket 超时
			sshInnerCmd := fmt.Sprintf("interactionless=true %s /root/%s %s", shellType, scriptName, shellSingleQuote(password))
			sshExecScript := utils.BuildTempScript(utils.TempScriptConfig{
				PrimaryCmd: fmt.Sprintf("%s exec %s %s -c %s",
					cliName, shellSingleQuote(config.Name), shellSingleQuote(shellType), shellSingleQuote(sshInnerCmd)),
				TimeoutSeconds: 60,
			})
			_, execErr := utils.ExecuteViaTempScriptContext(ctx, p.sshClient, sshExecScript, nil, 180*time.Second)
			if execErr != nil {
				global.APP_LOG.Warn("执行SSH配置脚本失败，将使用直接设置密码",
					zap.String("instanceName", config.Name),
					zap.Error(execErr))
			}
			if err := utils.SleepContext(ctx, 5*time.Second); err != nil {
				return err
			}
		}
	}

	if ensureErr := p.ensureContainerRunning(ctx, config.Name); ensureErr != nil {
		return fmt.Errorf("配置SSH密码前确认容器运行状态失败: %w", ensureErr)
	}

	if err := p.setContainerPasswordWithRetry(ctx, config.Name, password, shellType); err != nil {
		return fmt.Errorf("设置容器密码失败: %w", err)
	}

	global.APP_LOG.Info("Podman容器SSH密码配置成功",
		zap.String("instanceName", config.Name))

	if dbErr := global.GetDB().Model(&providerModel.Instance{}).
		Where("name = ? AND provider_id = ?", config.Name, p.config.ID).
		Update("password", password).Error; dbErr != nil {
		global.APP_LOG.Warn("更新实例密码到数据库失败",
			zap.String("instanceName", config.Name),
			zap.Error(dbErr))
	}

	return nil
}

// getContainerPrivateIP 获取容器的内网IP地址
func (p *PodmanProvider) getContainerPrivateIP(containerName string) (string, error) {
	disabledOutput, disabledErr := p.sshClient.Execute(fmt.Sprintf("%s inspect %s --format %s", cliName, shellSingleQuote(containerName), shellSingleQuote("{{index .Config.Labels \""+ipv6NoIPv4Label+"\"}}")))
	secondaryIPv4Disabled := disabledErr == nil && strings.EqualFold(strings.TrimSpace(disabledOutput), "true")
	formats := []string{
		fmt.Sprintf("{{with index .NetworkSettings.Networks %q}}{{.IPAddress}}{{end}}", ipv4Network),
		fmt.Sprintf("{{range $net, $config := .NetworkSettings.Networks}}{{if and (ne $net %q) $config.IPAddress}}{{$config.IPAddress}}{{println}}{{end}}{{end}}", ipv6Network),
		"{{.NetworkSettings.IPAddress}}",
	}
	var lastErr error
	for index, format := range formats {
		cmd := fmt.Sprintf("%s inspect %s --format %s", cliName, shellSingleQuote(containerName), shellSingleQuote(format))
		output, err := p.sshClient.Execute(cmd)
		if err != nil {
			lastErr = err
			if index == 0 && secondaryIPv4Disabled {
				return "", fmt.Errorf("failed to inspect primary IPv4 network: %w", err)
			}
			continue
		}
		if ipAddress, parseErr := utils.ParseFirstIPv4AddressOutput(output); parseErr == nil {
			return ipAddress, nil
		}
		// This label isolates only the IPv6 attachment. A separate primary
		// IPv4 network remains valid on dual-stack guests.
		if index == 0 && secondaryIPv4Disabled {
			return "", fmt.Errorf("IPv6-only attachment has no primary IPv4 network")
		}
	}

	hostCmd := fmt.Sprintf("%s exec %s hostname -I 2>/dev/null", cliName, shellSingleQuote(containerName))
	if hostOutput, err := p.sshClient.Execute(hostCmd); err == nil {
		if ipAddress, parseErr := utils.ParseFirstIPv4AddressOutput(hostOutput); parseErr == nil {
			return ipAddress, nil
		}
	} else {
		lastErr = err
	}
	if lastErr != nil {
		return "", fmt.Errorf("failed to get container IP: %w", lastErr)
	}
	return "", fmt.Errorf("container IP is empty")
}

// initializePmacctMonitoring 初始化流量监控
func (p *PodmanProvider) initializePmacctMonitoring(ctx context.Context, config provider.InstanceConfig) error {
	var providerRecord providerModel.Provider
	if err := global.GetDB().Where("id = ?", p.config.ID).First(&providerRecord).Error; err != nil {
		return fmt.Errorf("查找provider记录失败: %w", err)
	}

	var instance providerModel.Instance
	if err := global.GetDB().Where("name = ? AND provider_id = ?", config.Name, p.config.ID).First(&instance).Error; err != nil {
		return fmt.Errorf("查找实例记录失败: %w", err)
	}

	if !providerRecord.EnableTrafficControl {
		return nil
	}

	pmacctService := pmacct.NewService()
	if pmacctErr := pmacctService.InitializePmacctForInstance(instance.ID); pmacctErr != nil {
		return fmt.Errorf("初始化 pmacct 监控失败: %w", pmacctErr)
	}

	syncTrigger := traffic.NewSyncTriggerService()
	syncTrigger.TriggerInstanceTrafficSync(instance.ID, "Podman容器创建完成后初始化")

	return nil
}
