package qemu

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"oneclickvirt/global"
	"oneclickvirt/provider"
	"oneclickvirt/provider/firewall"
	"oneclickvirt/utils"

	"go.uber.org/zap"
)

func (p *QEMUProvider) sshCreateLXCContainer(ctx context.Context, config provider.InstanceConfig, progressCallback provider.ProgressCallback) error {
	updateProgress := func(percent int, message string) {
		if progressCallback != nil {
			progressCallback(percent, message)
		}
	}

	if strings.TrimSpace(config.ImageURL) == "" {
		return fmt.Errorf("QEMU/LXC container requires a rootfs image URL")
	}
	ipv6Plan, err := p.preflightQEMUIPv6(config)
	if err != nil {
		return err
	}

	name := qemuSafeFileComponent(config.Name)
	rootfs := fmt.Sprintf("%s/%s/rootfs", LXCBaseDir, name)
	imageDir := fmt.Sprintf("%s/images", LXCBaseDir)
	systemName := config.Image
	if strings.TrimSpace(systemName) == "" {
		systemName = "container-rootfs"
	}
	arch := p.config.Architecture
	if strings.TrimSpace(arch) == "" {
		arch = "amd64"
	}
	imageFile := fmt.Sprintf("%s/%s-%s.tar", imageDir, qemuSafeFileComponent(systemName), qemuSafeFileComponent(arch))
	password := "password"
	if pw, ok := config.Metadata["password"]; ok && pw != "" {
		password = pw
	}

	cpu, _ := strconv.Atoi(config.CPU)
	if cpu <= 0 {
		cpu = 1
	}
	memoryMB := parseConfigMB(config.Memory)
	if memoryMB <= 0 {
		memoryMB = 512
	}

	sshPort := 0
	startPort := 0
	endPort := 0
	if len(config.Ports) >= 1 {
		sshPort, _ = strconv.Atoi(config.Ports[0])
	}
	if len(config.Ports) >= 2 {
		startPort, _ = strconv.Atoi(config.Ports[1])
	}
	if len(config.Ports) >= 3 {
		endPort, _ = strconv.Atoi(config.Ports[2])
	}

	updateProgress(5, "检查 libvirt-lxc 环境")
	preflightCmd := "command -v virsh >/dev/null 2>&1 && virsh -c lxc:/// uri >/dev/null 2>&1 && (command -v curl >/dev/null 2>&1 || command -v wget >/dev/null 2>&1)"
	if output, err := p.sshClient.Execute(preflightCmd + " 2>&1"); err != nil {
		return fmt.Errorf("libvirt-lxc is not available or curl/wget is missing: %s, %w", utils.TruncateString(output, 300), err)
	}

	updateProgress(10, "准备 default 网络和容器目录")
	p.sshClient.Execute("virsh -c qemu:///system net-start default 2>/dev/null || true")
	p.sshClient.Execute("virsh -c qemu:///system net-autostart default 2>/dev/null || true")
	if output, err := p.sshClient.Execute(fmt.Sprintf("mkdir -p %s %s 2>&1", shellSingleQuote(rootfs), shellSingleQuote(imageDir))); err != nil {
		return fmt.Errorf("failed to prepare LXC directories: %s, %w", utils.TruncateString(strings.TrimSpace(output), 300), err)
	}

	updateProgress(15, "获取 LXC 根文件系统镜像")
	checkOutput, _ := p.sshClient.Execute(fmt.Sprintf("test -s %s && echo exists", shellSingleQuote(imageFile)))
	imageImportTimeout := utils.ResolveImageLifecycleTimeout(
		config.ImageImportTimeoutSeconds,
		utils.DefaultImageLifecycleTimeouts("qemu", "container").ImageImport,
	)
	imageImportDeadline := time.Now().Add(imageImportTimeout)
	if strings.TrimSpace(checkOutput) != "exists" {
		tmpPath := imageFile + ".download"
		downloadURL := config.ImageURL
		if config.UseCDN && qemuIsGitHubURL(downloadURL) {
			downloadURL = utils.GetBaseCDNEndpoint() + downloadURL
		}
		runDownload := func(rawURL string) (string, error) {
			downloadScript := utils.BuildRemoteDownloadScriptWithFallback(utils.ImageDownloadCandidates(rawURL), tmpPath, imageFile)
			downloadTimeout := time.Until(imageImportDeadline)
			if downloadTimeout <= 0 {
				return "", context.DeadlineExceeded
			}
			return p.sshClient.ExecuteViaTempScript(downloadScript, nil, downloadTimeout)
		}
		output, err := runDownload(downloadURL)
		if err != nil && config.UseCDN && downloadURL != config.ImageURL {
			p.sshClient.Execute(fmt.Sprintf("rm -f %s", shellSingleQuote(tmpPath)))
			output, err = runDownload(config.ImageURL)
		}
		if err != nil {
			p.sshClient.Execute(fmt.Sprintf("rm -f %s", shellSingleQuote(tmpPath)))
			return fmt.Errorf("failed to download LXC rootfs: %s, %w", utils.TruncateString(output, 300), err)
		}
	}

	updateProgress(30, "解包 LXC 根文件系统")
	p.sshClient.Execute(fmt.Sprintf("rm -rf %s && mkdir -p %s", shellSingleQuote(rootfs), shellSingleQuote(rootfs)))
	extractCmd := fmt.Sprintf("tar -xf %s -C %s --numeric-owner 2>&1", shellSingleQuote(imageFile), shellSingleQuote(rootfs))
	extractTimeout := 20 * time.Minute
	remainingImportTime := time.Until(imageImportDeadline)
	if remainingImportTime <= 0 {
		return fmt.Errorf("QEMU LXC镜像导入阶段等待时间已耗尽")
	}
	if utils.ValidImageLifecycleTimeout(config.ImageImportTimeoutSeconds) || remainingImportTime < extractTimeout {
		extractTimeout = remainingImportTime
	}
	if output, err := p.sshClient.ExecuteWithTimeout(extractCmd, extractTimeout); err != nil {
		p.sshClient.Execute(fmt.Sprintf("rm -rf %s", shellSingleQuote(fmt.Sprintf("%s/%s", LXCBaseDir, name))))
		return fmt.Errorf("failed to extract LXC rootfs: %s, %w", utils.TruncateString(output, 300), err)
	}

	updateProgress(45, "配置容器账户和网络")
	if password != "" {
		// Password configuration is part of the connection contract.  Do not
		// report a usable container when chpasswd failed (and never interpolate
		// the password as shell syntax).
		passwordCmd := qemuLXCPasswordCommand(rootfs, password)
		if output, passwordErr := p.sshClient.Execute(passwordCmd); passwordErr != nil {
			_, _ = p.sshClient.Execute(fmt.Sprintf("rm -rf %s", shellSingleQuote(fmt.Sprintf("%s/%s", LXCBaseDir, name))))
			return fmt.Errorf("failed to set LXC root password: %s, %w", utils.TruncateString(strings.TrimSpace(output), 500), passwordErr)
		}
	}
	macOutput, err := p.sshClient.Execute("printf '52:54:%02x:%02x:%02x:%02x\n' $((RANDOM%256)) $((RANDOM%256)) $((RANDOM%256)) $((RANDOM%256))")
	if err != nil {
		return fmt.Errorf("failed to generate MAC address: %w", err)
	}
	containerMAC := strings.TrimSpace(macOutput)
	routedMAC := ""
	if ipv6Plan.Routed != nil {
		routedMACOutput, macErr := p.sshClient.Execute("printf '52:54:%02x:%02x:%02x:%02x\n' $((RANDOM%256)) $((RANDOM%256)) $((RANDOM%256)) $((RANDOM%256))")
		if macErr != nil {
			return fmt.Errorf("生成隧道IPv6网卡MAC地址失败: %w", macErr)
		}
		routedMAC = strings.TrimSpace(routedMACOutput)
	}
	containerIP := ""
	if !ipv6Plan.IPv6Only {
		p.ipMu.Lock()
		containerIP, err = p.allocateIP()
		if err != nil {
			p.ipMu.Unlock()
			return fmt.Errorf("failed to allocate LXC IP: %w", err)
		}
		if err := p.setupDHCPReservation(config.Name, containerMAC, containerIP); err != nil {
			p.ipMu.Unlock()
			return fmt.Errorf("failed to reserve LXC IP %s: %w", containerIP, err)
		}
		p.ipMu.Unlock()
	}
	if err := p.configureLXCRootfs(rootfs, ipv6Plan, containerIP, containerMAC, routedMAC); err != nil {
		return err
	}

	updateProgress(55, "配置端口转发")
	if !ipv6Plan.IPv6Only {
		fwMgr := firewall.NewManager(p.sshClient, NFTTableName, InternalSubnet)
		if err := p.ensureLibvirtDNATForwarding(); err != nil {
			return err
		}
		if _, err := fwMgr.DetectBackend(FWBackendFile); err != nil {
			return fmt.Errorf("防火墙后端检测失败: %w", err)
		}
		if err := fwMgr.InitTable(); err != nil {
			return fmt.Errorf("防火墙初始化失败: %w", err)
		}
		if sshPort > 0 {
			if err := fwMgr.AddDNAT(config.Name, containerIP, sshPort, startPort, endPort); err != nil {
				return fmt.Errorf("端口转发规则添加失败: %w", err)
			}
		}
		if err := fwMgr.SaveRules(); err != nil {
			return fmt.Errorf("保存端口转发规则失败: %w", err)
		}
	}

	updateProgress(70, "定义 libvirt-lxc 容器")
	xmlPath := fmt.Sprintf("/tmp/oneclickvirt-lxc-%s.xml", name)
	emulatorCmd := "command -v libvirt_lxc 2>/dev/null || find /usr/lib /usr/lib64 /usr/libexec -name libvirt_lxc 2>/dev/null | head -1 || echo /usr/libexec/libvirt_lxc"
	emulatorOutput, _ := p.sshClient.Execute(emulatorCmd)
	emulator := strings.TrimSpace(emulatorOutput)
	if emulator == "" {
		emulator = "/usr/libexec/libvirt_lxc"
	}
	routedInterface := ""
	if ipv6Plan.Routed != nil {
		routedInterface = fmt.Sprintf(`
	    <interface type='bridge'>
	      <mac address='%s'/>
	      <source bridge='%s'/>
	      <model type='virtio'/>
	    </interface>`, xmlEscape(routedMAC), xmlEscape(ipv6Plan.Routed.Bridge))
	}
	primaryInterface := fmt.Sprintf(`
	    <interface type='network'>
	      <mac address='%s'/>
	      <source network='default'/>
	    </interface>`, xmlEscape(containerMAC))
	if ipv6Plan.IPv6Only {
		primaryInterface = ""
	}
	xml := fmt.Sprintf(`<domain type='lxc'>
  <name>%s</name>
  <memory unit='MiB'>%d</memory>
  <currentMemory unit='MiB'>%d</currentMemory>
  <vcpu placement='static'>%d</vcpu>
  <os>
    <type arch='x86_64'>exe</type>
    <init>/sbin/init</init>
  </os>
  <features>
    <privnet/>
  </features>
  <devices>
    <emulator>%s</emulator>
    <filesystem type='mount' accessmode='passthrough'>
      <source dir='%s'/>
      <target dir='/'/>
    </filesystem>
	%s%s
	    <console type='pty'/>
	  </devices>
</domain>
`, xmlEscape(config.Name), memoryMB, memoryMB, cpu, xmlEscape(emulator), xmlEscape(rootfs), primaryInterface, routedInterface)
	if err := p.sshClient.UploadContent(xml, xmlPath, 0600); err != nil {
		return fmt.Errorf("failed to upload LXC XML: %w", err)
	}
	defineCmd := fmt.Sprintf("virsh -c lxc:/// define %s 2>&1", shellSingleQuote(xmlPath))
	defaults := utils.DefaultImageLifecycleTimeouts("qemu", "container")
	initTimeout := utils.ResolveImageLifecycleTimeout(config.InstanceInitTimeoutSeconds, defaults.InstanceInit)
	if output, err := utils.ExecuteShellCommandTimeoutContext(ctx, p.sshClient, defineCmd, initTimeout); err != nil {
		p.sshClient.Execute(fmt.Sprintf("rm -f %s", shellSingleQuote(xmlPath)))
		return fmt.Errorf("failed to define LXC container: %s, %w", utils.TruncateString(output, 500), err)
	}
	p.sshClient.Execute(fmt.Sprintf("rm -f %s", shellSingleQuote(xmlPath)))

	updateProgress(85, "启动 libvirt-lxc 容器")
	startTimeout := utils.ResolveImageLifecycleTimeout(config.GuestBootTimeoutSeconds, 5*time.Minute)
	if output, err := utils.ExecuteShellCommandTimeoutContext(ctx, p.sshClient, fmt.Sprintf("virsh -c lxc:/// start %s 2>&1", shellSingleQuote(config.Name)), startTimeout); err != nil {
		p.sshDeleteLXCContainer(context.Background(), config.Name)
		return fmt.Errorf("failed to start LXC container: %s, %w", utils.TruncateString(output, 500), err)
	}
	p.applyLibvirtIOLimits(ctx, "lxc:///", config.Name, "", config)
	p.sshClient.Execute(fmt.Sprintf("virsh -c lxc:/// autostart %s 2>/dev/null || true", shellSingleQuote(config.Name)))

	logLine := fmt.Sprintf("%s %d *** %d %d 0 %d %d %s %s", config.Name, sshPort, cpu, memoryMB, startPort, endPort, systemName, containerIP)
	if output, err := p.sshClient.Execute(qemuAppendVMLogCommand(VMLogDir, logLine)); err != nil {
		global.APP_LOG.Warn("写入QEMU/LXC实例日志失败", zap.Error(err), zap.String("output", utils.TruncateString(output, 1000)))
	}

	updateProgress(100, "QEMU/LXC容器创建完成")
	global.APP_LOG.Info("QEMU/LXC容器创建成功", zap.String("name", config.Name), zap.String("ip", containerIP))
	return nil
}

// qemuLXCPasswordCommand keeps the credential in stdin rather than shell
// syntax.  This also handles passwords containing quotes, whitespace, or
// command-substitution characters without changing the command being run.
func qemuLXCPasswordCommand(rootfs, password string) string {
	return fmt.Sprintf("printf '%%s\\n' %s | chroot %s /bin/sh -c %s 2>&1",
		shellSingleQuote("root:"+password), shellSingleQuote(rootfs), shellSingleQuote("chpasswd"))
}

func (p *QEMUProvider) isLXCInstance(ctx context.Context, id string) bool {
	_, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf("virsh -c lxc:/// dominfo %s >/dev/null 2>&1", shellSingleQuote(id)))
	return err == nil
}

func (p *QEMUProvider) sshDeleteLXCContainer(ctx context.Context, id string) error {
	global.APP_LOG.Info("开始删除QEMU/LXC容器", zap.String("id", utils.TruncateString(id, 32)))
	if output, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf("virsh -c lxc:/// destroy %s 2>&1", shellSingleQuote(id))); err != nil && !qemuDomainAlreadyGone(output, err) && !qemuDomainNotRunning(output, err) {
		return fmt.Errorf("停止QEMU/LXC容器失败: %w (output: %s)", err, utils.TruncateString(strings.TrimSpace(output), 1000))
	}
	containerIP := p.getVMIPAddress(ctx, id)
	fwMgr := firewall.NewManager(p.sshClient, NFTTableName, InternalSubnet)
	if _, err := fwMgr.DetectBackend(FWBackendFile); err != nil {
		return fmt.Errorf("删除实例前检测防火墙失败: %w", err)
	}
	if err := fwMgr.DeleteRulesByComment(fmt.Sprintf("vm:%s", id)); err != nil {
		return fmt.Errorf("删除实例前清理所属防火墙规则失败: %w", err)
	}
	if containerIP != "" {
		if err := fwMgr.DeleteRulesByIP(containerIP); err != nil {
			return fmt.Errorf("删除实例前清理旧版防火墙规则失败: %w", err)
		}
	}
	if err := fwMgr.SaveRules(); err != nil {
		return fmt.Errorf("删除实例前保存防火墙规则失败: %w", err)
	}
	if err := p.removeDHCPReservation(ctx, id, containerIP); err != nil {
		return err
	}
	if output, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf("virsh -c lxc:/// undefine %s 2>&1", shellSingleQuote(id))); err != nil && !qemuDomainAlreadyGone(output, err) {
		return fmt.Errorf("删除QEMU/LXC容器定义失败: %w (output: %s)", err, utils.TruncateString(strings.TrimSpace(output), 1000))
	}
	if output, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf("rm -rf %s 2>&1", shellSingleQuote(fmt.Sprintf("%s/%s", LXCBaseDir, qemuSafeFileComponent(id))))); err != nil {
		return fmt.Errorf("清理QEMU/LXC容器文件失败: %w (output: %s)", err, utils.TruncateString(strings.TrimSpace(output), 1000))
	}
	if output, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, qemuRemoveVMLogCommand(VMLogDir, id)); err != nil {
		return fmt.Errorf("清理QEMU/LXC实例日志失败: %w (output: %s)", err, utils.TruncateString(strings.TrimSpace(output), 1000))
	}
	output, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf("virsh -c lxc:/// dominfo %s 2>&1", shellSingleQuote(id)))
	if qemuDomainAlreadyGone(output, err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("验证QEMU/LXC容器删除状态失败: %w (output: %s)", err, utils.TruncateString(strings.TrimSpace(output), 1000))
	}
	return fmt.Errorf("QEMU/LXC容器 %s still exists after deletion", id)
}

func qemuIsGitHubURL(rawURL string) bool {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	return strings.Contains(lower, "github.com") || strings.Contains(lower, "githubusercontent.com")
}

func xmlEscape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "'", "&apos;")
	s = strings.ReplaceAll(s, "\"", "&quot;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}
