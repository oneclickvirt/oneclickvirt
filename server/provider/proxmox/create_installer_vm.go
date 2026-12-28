package proxmox

import (
	"context"
	"crypto/md5"
	"fmt"
	"strings"
	"time"

	providerModel "oneclickvirt/model/provider"
	"oneclickvirt/provider"
	"oneclickvirt/utils"

	"go.uber.org/zap"
	"oneclickvirt/global"
)

func isProxmoxInstallerImageURL(imageURL string) bool {
	cleanURL := strings.ToLower(strings.TrimSpace(strings.Split(imageURL, "?")[0]))
	cleanURL = strings.TrimSuffix(cleanURL, "/download")
	return strings.Contains(cleanURL, ".iso") && !strings.HasSuffix(cleanURL, ".qcow2")
}

func isProxmoxMacOSInstallerImageURL(imageURL string) bool {
	cleanURL := strings.ToLower(strings.TrimSpace(strings.Split(imageURL, "?")[0]))
	return strings.Contains(cleanURL, "macos") || strings.Contains(cleanURL, "mac-os") || strings.Contains(cleanURL, "osx")
}

func (p *ProxmoxProvider) shouldForceSSHForInstaller(ctx context.Context, config *provider.InstanceConfig) bool {
	if config == nil || config.InstanceType != "vm" || config.CopyMode {
		return false
	}
	if isProxmoxInstallerImageURL(config.ImageURL) {
		return true
	}
	if config.ImageURL != "" {
		return false
	}
	systemConfig := &provider.InstanceConfig{
		Image:                      config.Image,
		InstanceType:               config.InstanceType,
		ImageImportTimeoutSeconds:  config.ImageImportTimeoutSeconds,
		InstanceInitTimeoutSeconds: config.InstanceInitTimeoutSeconds,
		GuestBootTimeoutSeconds:    config.GuestBootTimeoutSeconds,
	}
	if err := p.queryAndSetSystemImage(ctx, systemConfig); err != nil {
		return false
	}
	config.ImageURL = systemConfig.ImageURL
	config.UseCDN = systemConfig.UseCDN
	config.ImageImportTimeoutSeconds = systemConfig.ImageImportTimeoutSeconds
	config.InstanceInitTimeoutSeconds = systemConfig.InstanceInitTimeoutSeconds
	config.GuestBootTimeoutSeconds = systemConfig.GuestBootTimeoutSeconds
	return isProxmoxInstallerImageURL(config.ImageURL)
}

func (p *ProxmoxProvider) createInstallerVM(ctx context.Context, vmid int, config provider.InstanceConfig, imageURL string, useCDN bool, updateProgress func(int, string)) error {
	macOSInstaller := isProxmoxMacOSInstallerImageURL(imageURL)
	updateProgress(20, "获取系统架构和KVM支持...")
	systemArchOutput, err := p.sshClient.Execute("uname -m")
	if err != nil {
		return fmt.Errorf("获取系统架构失败: %v", err)
	}
	systemArch := strings.TrimSpace(systemArchOutput)
	normalizedArch := utils.NormalizeArchitecture(systemArch)
	kvmFlag := "--kvm 1"
	cpuType := "host"
	kvmOutput, _ := p.sshClient.Execute("[ -e /dev/kvm ] && [ -r /dev/kvm ] && [ -w /dev/kvm ] && echo 'kvm_available' || echo 'kvm_unavailable'")
	kvmAvailableNow := strings.TrimSpace(kvmOutput) == "kvm_available"
	if macOSInstaller && normalizedArch != "amd64" {
		return fmt.Errorf("在 Proxmox 上安装 macOS 仅支持 amd64/x86_64 宿主，当前架构为 %s", systemArch)
	}
	if macOSInstaller && !kvmAvailableNow {
		return fmt.Errorf("在 Proxmox 上安装 macOS 需要可读写的 /dev/kvm，当前宿主不支持硬件虚拟化")
	}
	if proxmoxInstallerOSType(imageURL) == "l26" && !kvmAvailableNow {
		return fmt.Errorf("Android-x86 / Bliss OS 安装需要可读写的 /dev/kvm")
	}
	p.kvmUnavailable = !kvmAvailableNow
	if !kvmAvailableNow {
		kvmFlag = "--kvm 0"
		switch systemArch {
		case "aarch64", "armv7l", "armv8", "armv8l":
			cpuType = "max"
		case "i386", "i686", "x86":
			cpuType = "qemu32"
		default:
			cpuType = "qemu64"
		}
	}
	macOSCPUArgs := ""
	imageImportTimeout := proxmoxImageImportTimeout(config, imageURL)
	imageImportDeadline := time.Now().Add(imageImportTimeout)
	hasImageImportOverride := config.ImageImportTimeoutSeconds > 0 && config.ImageImportTimeoutSeconds <= utils.MaxImageLifecycleTimeoutSeconds
	if macOSInstaller {
		vendor, _ := p.sshClient.Execute("grep -m1 -E 'vendor_id[[:space:]]*:[[:space:]]*AuthenticAMD' /proc/cpuinfo || true")
		if strings.TrimSpace(vendor) != "" {
			macOSCPUArgs = "-cpu Penryn,kvm=on,vendor=GenuineIntel,+kvm_pv_unhalt,+kvm_pv_eoi,+hypervisor,+invtsc,+ssse3,+sse4.2,+popcnt,+avx,+avx2,+aes,+fma,+bmi1,+bmi2,+xsave,+xsaveopt,check"
		} else {
			macOSCPUArgs = "-cpu host,kvm=on,vendor=GenuineIntel,+kvm_pv_unhalt,+kvm_pv_eoi,+hypervisor,+invtsc"
		}
		openCoreTimeout, err := proxmoxInstallerStepTimeout(imageImportDeadline, 15*time.Minute, hasImageImportOverride)
		if err != nil {
			return err
		}
		if err := p.prepareOpenCore(vmid, useCDN, openCoreTimeout); err != nil {
			return err
		}
	}

	updateProgress(30, "准备安装镜像...")
	isoPath, isoFileName, err := p.prepareInstallerISO(imageURL, config.Image, useCDN, imageImportDeadline, hasImageImportOverride)
	if err != nil {
		return err
	}

	kvmAvailable := !p.kvmUnavailable
	if err := global.GetDB().Model(&providerModel.Provider{}).Where("id = ?", p.config.ID).Update("pve_kvm_available", &kvmAvailable).Error; err != nil {
		global.APP_LOG.Warn("更新KVM可用性状态失败", zap.Error(err))
	}

	updateProgress(45, "创建安装型虚拟机...")
	cpuFormatted := convertCPUFormat(config.CPU)
	if cpuFormatted == "" {
		cpuFormatted = "1"
	}
	memoryFormatted := convertMemoryFormat(config.Memory)
	if memoryFormatted == "" {
		memoryFormatted = "4096"
	}
	diskFormatted := convertDiskFormat(config.Disk)
	if diskFormatted == "" {
		diskFormatted = "40"
	}

	var providerRecord providerModel.Provider
	if err := global.GetDB().Where("id = ?", p.config.ID).First(&providerRecord).Error; err != nil {
		global.APP_LOG.Warn("获取Provider记录失败，使用默认存储", zap.Error(err))
	}
	storage := providerRecord.StoragePool
	if storage == "" {
		storage = "local"
	}

	ostype := proxmoxInstallerOSType(imageURL)
	networkConfig := p.parseNetworkConfigFromInstanceConfig(config)
	if err := p.preflightIPv6Create(ctx, config, networkConfig.NetworkType); err != nil {
		return err
	}
	net0Config := fmt.Sprintf("e1000,bridge=%s,firewall=0", p.getBridgeName("nat"))
	if macOSInstaller {
		net0Config = fmt.Sprintf("vmxnet3,bridge=%s,firewall=0", p.getBridgeName("nat"))
	}
	cpuOption := fmt.Sprintf("--cpu %s", shellSingleQuote(cpuType))
	if macOSInstaller {
		cpuOption = ""
	}
	createCmd := fmt.Sprintf("qm create %d --onboot 1 --agent 0 --cores %s --sockets 1 %s --memory %s --net0 %s --ostype %s --name %s %s", vmid, cpuFormatted, cpuOption, memoryFormatted, shellSingleQuote(net0Config), shellSingleQuote(ostype), shellSingleQuote(config.Name), kvmFlag)
	if macOSInstaller {
		createCmd += macOSMachineFlags(storage, macOSCPUArgs)
	} else if ostype == "l26" {
		// Android-x86 and Bliss OS use the VirtIO GPU on KVM guests.
		createCmd += " --vga virtio"
	}
	instanceInitTimeout := proxmoxInstanceInitTimeout(config)
	if _, err := p.sshClient.ExecuteWithTimeout(createCmd, instanceInitTimeout); err != nil {
		return fmt.Errorf("创建安装型虚拟机失败: %v", err)
	}

	updateProgress(55, "配置安装盘和空白磁盘...")
	diskArg := fmt.Sprintf("%s:%s", storage, diskFormatted)
	if _, err := p.sshClient.Execute(fmt.Sprintf("qm set %d --sata0 %s", vmid, shellSingleQuote(diskArg))); err != nil {
		return fmt.Errorf("创建空白系统盘失败: %v", err)
	}
	if macOSInstaller {
		cmd, err := macOSInstallerMediaCommand(vmid, storage, isoPath)
		if err != nil {
			return err
		}
		mediaImportTimeout, timeoutErr := proxmoxInstallerStepTimeout(imageImportDeadline, 2*time.Hour, hasImageImportOverride)
		if timeoutErr != nil {
			return timeoutErr
		}
		if output, err := p.sshClient.ExecuteWithTimeout(cmd, mediaImportTimeout); err != nil {
			return fmt.Errorf("导入 OpenCore 引导盘和 macOS 安装介质失败，请检查存储空间和 qm import-from 支持: %w (%s)", err, utils.TruncateString(output, 500))
		}
	} else {
		cdromArg := fmt.Sprintf("local:iso/%s,media=cdrom", isoFileName)
		if _, err := p.sshClient.Execute(fmt.Sprintf("qm set %d --ide2 %s", vmid, shellSingleQuote(cdromArg))); err != nil {
			return fmt.Errorf("挂载安装ISO失败: %w", err)
		}
	}
	if _, err := p.sshClient.Execute(installerBootCommand(vmid, macOSInstaller)); err != nil {
		return fmt.Errorf("设置安装盘启动失败: %w", err)
	}

	updateProgress(80, "启动安装型虚拟机...")
	maxWaitTime := utils.ResolveImageLifecycleTimeout(config.GuestBootTimeoutSeconds, p.waitScale(90*time.Second))
	guestBootDeadline := time.Now().Add(maxWaitTime)
	if _, err := utils.ExecuteShellCommandWithLifecycleDeadline(ctx, p.sshClient, fmt.Sprintf("qm start %d", vmid), guestBootDeadline, "启动安装型虚拟机"); err != nil {
		return fmt.Errorf("启动安装型虚拟机失败: %v", err)
	}

	updateProgress(90, "等待安装器启动...")
	checkInterval := p.waitScale(3 * time.Second)
	lastStatus := "unknown"
	var lastStatusErr error
	for {
		remaining := time.Until(guestBootDeadline)
		if remaining <= 0 {
			break
		}
		pollTimeout := min(remaining, 10*time.Second)
		statusOutput, err := p.sshClient.ExecuteWithTimeout(fmt.Sprintf("qm status %d", vmid), pollTimeout)
		lastStatus = strings.TrimSpace(statusOutput)
		lastStatusErr = err
		if err == nil && strings.Contains(statusOutput, "status: running") {
			updateProgress(100, "安装型虚拟机创建完成")
			global.APP_LOG.Info("Proxmox安装型虚拟机创建成功",
				zap.Int("vmid", vmid),
				zap.String("imageURL", utils.TruncateString(imageURL, 100)),
				zap.String("isoPath", "/var/lib/vz/template/iso/"+isoFileName))
			return nil
		}
		waitFor := min(time.Until(guestBootDeadline), checkInterval)
		if waitFor <= 0 {
			break
		}
		timer := time.NewTimer(waitFor)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("等待安装型虚拟机启动被取消: %w", ctx.Err())
		case <-timer.C:
		}
	}

	if lastStatusErr != nil {
		return fmt.Errorf("等待安装型虚拟机 %d 启动超时（最后状态查询失败: %v）", vmid, lastStatusErr)
	}
	return fmt.Errorf("等待安装型虚拟机 %d 启动超时（最后状态: %s）", vmid, lastStatus)
}

const (
	openCoreURL    = "https://raw.githubusercontent.com/oneclickvirt/macos/de24a5c4735d5d83c217041060059f926209997c/EFI/opencore.iso"
	openCoreDigest = "9577a0ec7d74259896b08ada858c462a13000017fb05c69542d33fe05a042f65"
	openCorePath   = "/var/lib/vz/template/iso/ocv-opencore-9577a0ec.iso"
)

const macOSAppleSMCOSK = "ourhardworkbythesewordsguardedpleasedontsteal(c)AppleComputerInc"

// The pinned OpenCore file is a partitioned raw disk despite its .iso name.
// Its FAT partition starts at LBA 1 (512-byte sectors). OVMF cannot read it
// through a 2048-byte CD-ROM. Import a private copy into the VM storage.
func macOSInstallerMediaCommand(vmid int, storage, installerPath string) (string, error) {
	const dir = "/var/lib/vz/template/iso/"
	name, ok := strings.CutPrefix(installerPath, dir)
	if !ok || name == "" || strings.ContainsAny(name, "/,\r\n") || strings.ContainsAny(storage, ",\r\n:") || storage == "" {
		return "", fmt.Errorf("无效的安装介质路径或存储池")
	}
	// Some macOS installers are also disk images. Keep real optical
	// media read-only and never make a shared source image writable.
	boot := shellSingleQuote(storage + ":0,import-from=" + openCorePath)
	disk := shellSingleQuote(storage + ":0,import-from=" + installerPath)
	cd := shellSingleQuote("local:iso/" + name + ",media=cdrom")
	return fmt.Sprintf(`case "$(blkid -p -s TYPE -o value -- %s 2>/dev/null)" in
  iso9660|udf) installer=%s ;;
  *) installer=%s ;;
esac
qm set %d --sata1 %s --sata2 "$installer"`, shellSingleQuote(installerPath), cd, disk, vmid, boot), nil
}

func macOSMachineFlags(storage, cpuArgs string) string {
	args := fmt.Sprintf("-device isa-applesmc,osk=%q -smbios type=2 -device usb-kbd,bus=ehci.0,port=2 -device usb-mouse,bus=ehci.0,port=3 -global ICH9-LPC.acpi-pci-hotplug-with-bridge-support=off %s", macOSAppleSMCOSK, cpuArgs)
	return fmt.Sprintf(" --machine q35 --bios ovmf --scsihw virtio-scsi-pci --vga vmware --balloon 0 --tablet 1 --efidisk0 %s --args %s", shellSingleQuote(storage+":1,efitype=4m,pre-enrolled-keys=0"), shellSingleQuote(args))
}

func installerBootCommand(vmid int, mac bool) string {
	order := "ide2;sata0"
	if mac {
		order = "sata1;sata2;sata0"
	}
	return fmt.Sprintf("qm set %d --boot %s", vmid, shellSingleQuote("order="+order))
}

func (p *ProxmoxProvider) prepareOpenCore(vmid int, useCDN bool, timeout time.Duration) error {
	check := func(file string) string {
		return fmt.Sprintf("printf '%%s  %%s\n' %s %s | sha256sum -c -", shellSingleQuote(openCoreDigest), shellSingleQuote(file))
	}
	if _, err := p.sshClient.Execute("mkdir -p /var/lib/vz/template/iso && " + check(openCorePath)); err == nil {
		return nil
	}
	staged := fmt.Sprintf("%s.%d.part", openCorePath, vmid)
	defer p.sshClient.Execute("rm -f -- " + shellSingleQuote(staged) + " " + shellSingleQuote(staged+".tmp"))
	if _, err := p.downloadRemoteFileWithFallback(p.getDownloadURL(openCoreURL, useCDN), openCoreURL, staged+".tmp", staged, timeout); err != nil {
		return fmt.Errorf("下载 OpenCore 启动盘失败: %w", err)
	}
	if _, err := p.sshClient.Execute(check(staged) + " && mv -- " + shellSingleQuote(staged) + " " + shellSingleQuote(openCorePath)); err != nil {
		return fmt.Errorf("校验或安装 OpenCore 启动盘失败: %w", err)
	}
	return nil
}

func (p *ProxmoxProvider) prepareInstallerISO(imageURL, imageName string, useCDN bool, deadline time.Time, hasTimeoutOverride bool) (string, string, error) {
	isoDir := "/var/lib/vz/template/iso"
	if _, err := p.sshClient.Execute(fmt.Sprintf("mkdir -p %s", shellSingleQuote(isoDir))); err != nil {
		return "", "", fmt.Errorf("创建PVE ISO目录失败: %v", err)
	}

	archiveFileName, finalISOFileName := proxmoxInstallerFileNames(imageName, imageURL, p.config.Architecture)
	archivePath := isoDir + "/" + archiveFileName
	finalISOPath := isoDir + "/" + finalISOFileName

	digest := utils.MacOSInstallerSHA256(imageURL)
	if p.validInstallerCache(finalISOPath, digest, false) {
		return finalISOPath, finalISOFileName, nil
	}
	if archivePath == finalISOPath || !p.validInstallerCache(archivePath, digest, true) {
		downloadURL := p.getDownloadURL(imageURL, useCDN)
		tmpPath := archivePath + ".tmp"
		script := utils.BuildRemoteDownloadScriptWithFallback(utils.ImageDownloadCandidates(imageURL, downloadURL), tmpPath, archivePath)
		downloadTimeout, timeoutErr := proxmoxInstallerStepTimeout(deadline, 4*time.Hour, hasTimeoutOverride)
		if timeoutErr != nil {
			return "", "", timeoutErr
		}
		output, err := p.sshClient.ExecuteViaTempScript(script, nil, downloadTimeout)
		if err != nil {
			p.sshClient.Execute(fmt.Sprintf("rm -f %s", shellSingleQuote(tmpPath)))
			return "", "", fmt.Errorf("下载安装镜像失败: %s: %w", utils.TruncateString(output, 300), err)
		}
	}

	if archivePath == finalISOPath {
		return finalISOPath, finalISOFileName, nil
	}

	extractScript := fmt.Sprintf(`set -e
archive=%s
dst=%s
work="$(mktemp -d "${archive}.extract.XXXXXX")"
trap 'rm -rf -- "$work"' EXIT
sevenzip="$(command -v 7z || command -v 7za || true)"
if [ -z "$sevenzip" ]; then
  echo "7z/7za not found; install p7zip-full on the Proxmox node" >&2
  exit 127
fi
"$sevenzip" x -y "$archive" "-o$work"
iso="$(find "$work" -type f -iname '*.iso' | sort | head -n 1)"
if [ -z "$iso" ]; then
  echo "no ISO file found after extracting $archive" >&2
  exit 1
fi
test -s "$iso"
if [ -n %s ]; then
  sha256sum < "$iso" > "$work/digest"
  mv -f "$work/digest" "$dst.sha256"
fi
mv -f "$iso" "$dst"
`, shellSingleQuote(archivePath), shellSingleQuote(finalISOPath), shellSingleQuote(digest))
	extractTimeout, timeoutErr := proxmoxInstallerStepTimeout(deadline, 2*time.Hour, hasTimeoutOverride)
	if timeoutErr != nil {
		return "", "", timeoutErr
	}
	output, err := p.sshClient.ExecuteViaTempScript(extractScript, nil, extractTimeout)
	if err != nil {
		return "", "", fmt.Errorf("解压安装镜像失败: %s: %w", utils.TruncateString(output, 300), err)
	}
	return finalISOPath, finalISOFileName, nil
}

func proxmoxInstallerStepTimeout(deadline time.Time, defaultTimeout time.Duration, useRemainingBudget bool) (time.Duration, error) {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return 0, fmt.Errorf("Proxmox安装镜像阶段超时")
	}
	if useRemainingBudget || defaultTimeout <= 0 || remaining < defaultTimeout {
		return remaining, nil
	}
	return defaultTimeout, nil
}

// Built-in macOS installers are large partitioned images. Only trust a
// cached extraction with a matching hash from a verified archive.
func (p *ProxmoxProvider) validInstallerCache(file, digest string, archive bool) bool {
	if digest == "" && !archive {
		return p.isRemoteFileValid(file)
	}
	cmd := "f=" + shellSingleQuote(file) + `; test -s "$f" || exit 1; `
	if archive {
		cmd += `test "$(od -An -N6 -tx1 "$f" | tr -d '[:space:]')" = 377abcaf271c || exit 1; `
	}
	if digest != "" {
		if archive {
			cmd += "expected=" + shellSingleQuote(digest) + "; "
		} else {
			cmd += `read -r expected unused < "$f.sha256" || exit 1; `
		}
		cmd += `actual=$(sha256sum < "$f") && test "${actual%% *}" = "$expected"`
	}
	_, err := p.sshClient.ExecuteWithTimeout(cmd, 30*time.Minute)
	return err == nil
}

func proxmoxInstallerFileNames(imageName, imageURL, architecture string) (string, string) {
	cleanURL := strings.TrimSpace(strings.Split(imageURL, "?")[0])
	cleanURL = strings.TrimSuffix(cleanURL, "/download")
	lowerURL := strings.ToLower(cleanURL)
	extension := ".iso"
	if strings.HasSuffix(lowerURL, ".iso.7z") {
		extension = ".iso.7z"
	}

	combined := fmt.Sprintf("%s_%s_%s", imageName, imageURL, architecture)
	hash := fmt.Sprintf("%x", md5.Sum([]byte(combined)))[:8]
	safeName := strings.NewReplacer("/", "_", ":", "_", " ", "_").Replace(imageName)
	if safeName == "" {
		safeName = "installer"
	}

	archiveName := fmt.Sprintf("%s_%s%s", safeName, hash, extension)
	finalName := strings.TrimSuffix(archiveName, ".7z")
	return archiveName, finalName
}

func proxmoxInstallerOSType(imageURL string) string {
	cleanURL := strings.ToLower(imageURL)
	switch {
	case strings.Contains(cleanURL, "windows"):
		if strings.Contains(cleanURL, "windows_11") || strings.Contains(cleanURL, "windows-11") {
			return "win11"
		}
		return "win10"
	case strings.Contains(cleanURL, "android"), strings.Contains(cleanURL, "blissos"):
		return "l26"
	default:
		return "other"
	}
}
