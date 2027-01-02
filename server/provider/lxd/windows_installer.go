package lxd

import (
	"context"
	"fmt"
	"strings"
	"time"

	"oneclickvirt/global"
	providerModel "oneclickvirt/model/provider"
	"oneclickvirt/provider"
	"oneclickvirt/utils"

	"go.uber.org/zap"
)

func isLXDWindowsInstallerURL(imageURL string) bool {
	cleanURL := strings.ToLower(strings.TrimSpace(strings.Split(imageURL, "?")[0]))
	cleanURL = strings.TrimSuffix(cleanURL, "/download")
	return strings.Contains(cleanURL, ".iso") && strings.Contains(cleanURL, "windows") && !strings.Contains(cleanURL, "windows-virtio")
}

func (l *LXDProvider) shouldUseWindowsInstallerSSH(ctx context.Context, config *provider.InstanceConfig) bool {
	if config == nil || config.InstanceType != "vm" || config.CopyMode {
		return false
	}
	if isLXDWindowsInstallerURL(config.ImageURL) {
		return true
	}
	if config.ImageURL != "" {
		return false
	}
	if err := l.queryAndSetSystemImage(ctx, config); err != nil {
		return false
	}
	return isLXDWindowsInstallerURL(config.ImageURL)
}

func (l *LXDProvider) createWindowsInstallerVM(ctx context.Context, config provider.InstanceConfig, progressCallback provider.ProgressCallback) error {
	if reason := utils.InstallerUnavailableReason("lxd", "", config.ImageURL); reason != "" {
		return fmt.Errorf("%s", reason)
	}
	updateProgress := func(percentage int, message string) {
		if progressCallback != nil {
			progressCallback(percentage, message)
		}
		global.APP_LOG.Debug("LXD Windows安装型VM创建进度",
			zap.String("instance", config.Name),
			zap.Int("percentage", percentage),
			zap.String("message", message))
	}

	if exists, err := l.instanceExists(config.Name); err != nil {
		return fmt.Errorf("检查实例是否存在失败: %w", err)
	} else if exists {
		return fmt.Errorf("实例 %s 已存在", config.Name)
	}

	updateProgress(18, "下载Windows安装镜像...")
	imageImportTimeout := utils.ResolveImageLifecycleTimeout(config.ImageImportTimeoutSeconds, utils.DefaultImageLifecycleTimeouts("lxd", config.InstanceType).ImageImport)
	imageImportDeadline := time.Now().Add(imageImportTimeout)
	downloadTimeout := 30 * time.Minute
	if utils.ValidImageLifecycleTimeout(config.ImageImportTimeoutSeconds) {
		downloadTimeout = time.Until(imageImportDeadline)
	}
	if remaining := time.Until(imageImportDeadline); remaining < downloadTimeout {
		downloadTimeout = remaining
	}
	if downloadTimeout <= 0 {
		return fmt.Errorf("导入 Windows ISO 镜像等待时间已耗尽")
	}
	isoPath, err := l.downloadImageToRemote(config.ImageURL, config.Image, l.config.Country, l.getCurrentArchitecture(), config.InstanceType, config.UseCDN, downloadTimeout)
	if err != nil {
		return fmt.Errorf("下载Windows ISO失败: %w", err)
	}

	updateProgress(28, "修补Windows安装镜像...")
	repackTimeout := time.Until(imageImportDeadline)
	if repackTimeout <= 0 {
		return fmt.Errorf("导入 Windows ISO 镜像等待时间已耗尽")
	}
	repackedISO, err := l.repackWindowsInstallerISO(ctx, isoPath, repackTimeout)
	if err != nil {
		return err
	}

	updateProgress(42, "创建空白Windows虚拟机...")
	configParams := []string{"security.secureboot=false"}
	if config.CPU != "" {
		configParams = append(configParams, fmt.Sprintf("limits.cpu=%s", config.CPU))
	}
	if config.Memory != "" {
		configParams = append(configParams, fmt.Sprintf("limits.memory=%s", convertMemoryFormat(config.Memory)))
	}
	cmd := fmt.Sprintf("lxc init %s --empty --vm -s %s", shellSingleQuote(config.Name), shellSingleQuote(lxdStoragePoolArg(l.resolveStoragePoolForInstance())))
	for _, param := range configParams {
		cmd += fmt.Sprintf(" -c %s", shellSingleQuote(param))
	}
	if output, err := l.executeCreateCommand(ctx, cmd, config); err != nil {
		return fmt.Errorf("创建Windows空白虚拟机失败: %s: %w", utils.TruncateString(output, 500), err)
	}

	if config.Disk != "" {
		updateProgress(50, "配置Windows虚拟机磁盘...")
		resize := provider.WindowsInstallerDiskCommand("lxc", config.Name, convertDiskFormat(config.Disk))
		if _, err := utils.ExecuteShellCommandContext(ctx, l.sshClient, resize); err != nil {
			return fmt.Errorf("配置 Windows VM 系统盘容量失败: %w", err)
		}
	}

	if provider.IsWindows11Installer(config.ImageURL) {
		updateProgress(54, "为 Windows 11 配置虚拟 TPM...")
		if _, err := utils.ExecuteShellCommandContext(ctx, l.sshClient, fmt.Sprintf("lxc config device add %s vtpm tpm", shellSingleQuote(config.Name))); err != nil {
			return fmt.Errorf("为 Windows 11 添加虚拟 TPM 失败，请检查节点的 swtpm 支持: %w", err)
		}
	}

	if _, err := utils.ExecuteShellCommandContext(ctx, l.sshClient, provider.WindowsInstallerBootCommand("lxc", config.Name)); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		global.APP_LOG.Warn("无法优先引导 Windows 系统盘，保留原有 ISO 启动顺序", zap.Error(err))
	}
	updateProgress(58, "挂载Windows安装盘...")
	addISOCommand := fmt.Sprintf("lxc config device add %s install disk source=%s boot.priority=10", shellSingleQuote(config.Name), shellSingleQuote(repackedISO))
	if _, err := utils.ExecuteShellCommandContext(ctx, l.sshClient, addISOCommand); err != nil {
		return fmt.Errorf("挂载Windows安装盘失败: %w", err)
	}

	updateProgress(68, "启动Windows安装型虚拟机...")
	guestBootTimeout := time.Duration(lxdExecReadyTimeout(config.InstanceType, config.GuestBootTimeoutSeconds)) * time.Second
	bootCtx, cancelBoot := context.WithTimeout(ctx, guestBootTimeout)
	defer cancelBoot()
	if err := l.sshStartInstanceWithBudget(bootCtx, config.Name, int(guestBootTimeout.Seconds())); err != nil {
		return fmt.Errorf("启动Windows安装型虚拟机失败: %w", err)
	}
	updateProgress(85, "等待 Windows 安装型虚拟机稳定运行...")
	if err := utils.WaitForInstallerRunning(bootCtx, l.sshClient, lxdInstanceStatusCommand(config.Name), guestBootTimeout); err != nil {
		return fmt.Errorf("等待 Windows 安装型虚拟机 %s 稳定运行失败: %w", config.Name, err)
	}
	config.ReportSetup(providerModel.SetupInstaller)
	updateProgress(100, "虚拟机已运行，请打开控制台确认引导并完成 Windows 安装")
	return nil
}

func (l *LXDProvider) repackWindowsInstallerISO(ctx context.Context, isoPath string, timeout time.Duration) (string, error) {
	repackedPath := strings.TrimSuffix(isoPath, ".iso") + ".lxd.iso"
	if l.isRemoteFileValid(repackedPath) {
		return repackedPath, nil
	}
	script := provider.WindowsRepackScript("lxd", isoPath, repackedPath, l.getCurrentArchitecture())
	output, err := utils.ExecuteViaTempScriptContext(ctx, l.sshClient, script, nil, timeout)
	if err != nil {
		return "", fmt.Errorf("修补Windows安装镜像失败: %s: %w", utils.TruncateString(output, 500), err)
	}
	return repackedPath, nil
}
