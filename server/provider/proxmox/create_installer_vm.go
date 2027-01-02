package proxmox

import (
	"context"
	"crypto/md5"
	_ "embed"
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
	cleanURL := installerMediaPath(imageURL)
	return strings.HasSuffix(cleanURL, ".iso") || strings.HasSuffix(cleanURL, ".iso.7z")
}

func isProxmoxMacOSInstallerImageURL(imageURL string) bool {
	cleanURL := installerMediaPath(imageURL)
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
	if err := p.queryAndSetSystemImage(ctx, config); err != nil {
		return false
	}
	return isProxmoxInstallerImageURL(config.ImageURL)
}

func (p *ProxmoxProvider) vmCreationVersion() string {
	version := p.GetVersion()
	if version == "" || version == "unknown" {
		// A reverse-agent connection can still be finishing its initial probe.
		// Retry on this transport before choosing version-specific qm options.
		if err := p.getProxmoxVersion(); err == nil {
			version = p.GetVersion()
		}
	}
	return version
}

// PVE 5 requires a boot device class (c = disk, d = optical drive).
// Cloud images already set bootdisk=scsi0. ISO guests use SATA or IDE.
func vmBootArgs(version, order string) string {
	if utils.PVEMajorVersion(version) == 5 {
		switch order {
		case "scsi0":
			return "--boot c"
		case "sata0;ide2":
			return "--boot cd --bootdisk sata0"
		case "ide0;ide2":
			return "--boot cd --bootdisk ide0"
		case "ide2;sata0":
			return "--boot dc --bootdisk sata0"
		}
	}
	return "--boot " + shellSingleQuote("order="+order)
}

func (p *ProxmoxProvider) createInstallerVM(ctx context.Context, vmid int, config provider.InstanceConfig, imageURL string, useCDN bool, updateProgress func(int, string)) error {
	version := p.vmCreationVersion()
	ostype, options, err := installerTarget(imageURL, version)
	if err != nil {
		return err
	}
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
	if ostype == "l26" && !kvmAvailableNow {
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
		cpuInfo, _ := utils.ExecuteShellCommandTimeoutContext(ctx, p.sshClient, `awk '/^$/ {exit} /^(flags|vendor_id)[[:space:]]*:/ {print}' /proc/cpuinfo`, 10*time.Second)
		macOSCPUArgs = macOSCPUOptions(cpuInfo)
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

	networkConfig := p.parseNetworkConfigFromInstanceConfig(config)
	ip, gateway, managed := p.installerNAT(vmid, networkConfig.NetworkType)
	pieNetwork := false
	// Old Android-x86 guests can repeatedly restart SurfaceFlinger with a
	// VirtIO GPU under nested KVM. Preserve the installer and all boot choices.
	if compat, ok := androidInstallerVideo(imageURL); ok {
		if result, probeErr := p.sshClient.ExecuteWithTimeout("if grep -qw hypervisor /proc/cpuinfo || systemd-detect-virt --quiet --vm 2>/dev/null; then echo nested; fi", 10*time.Second); probeErr == nil && strings.TrimSpace(result) == "nested" {
			options.legacyVGA = true
			remaining, err := proxmoxInstallerStepTimeout(imageImportDeadline, 5*time.Minute, false)
			if err != nil {
				return err
			}
			updateProgress(35, "准备 Android-x86 标准显卡兼容启动菜单...")
			ethernet := compat.mode == "0x343" && managed && normalizedArch == "amd64" && !config.CopyMode
			name := compat.menuName(ethernet)
			script := compat.prepareMenu(isoPath, "/var/lib/vz/template/iso/"+name, ethernet)
			output, menuErr := p.sshClient.ExecuteViaTempScript(script, nil, remaining)
			if menuErr == nil && strings.TrimSpace(output) == "ready" {
				isoFileName = name
				pieNetwork = ethernet
			} else {
				global.APP_LOG.Info("保留原始 Android-x86 ISO，可在高级菜单选择 VESA 模式", zap.Int("vmid", vmid), zap.Error(menuErr))
			}
		}
	}

	if digest := blissEFIDigest(imageURL); digest != "" {
		remaining, err := proxmoxInstallerStepTimeout(imageImportDeadline, 5*time.Minute, false)
		if err != nil {
			return err
		}
		updateProgress(35, "准备 Bliss OS UEFI 安装和系统盘引导...")
		name := "ocv-bliss-" + digest[:16] + "-v5.iso"
		script := prepareBlissEFI(isoPath, "/var/lib/vz/template/iso/"+name, digest)
		output, prepareErr := p.sshClient.ExecuteViaTempScript(script, nil, remaining)
		if prepareErr == nil && strings.TrimSpace(output) == "ready" {
			isoFileName = name
		} else {
			global.APP_LOG.Info("保留原始 Bliss OS ISO，请手动安装并选择 Grub2 EFI", zap.Int("vmid", vmid), zap.Error(prepareErr))
		}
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

	if err := p.preflightIPv6Create(ctx, config, networkConfig.NetworkType); err != nil {
		return err
	}
	options.virgl = !options.legacyEFI && ostype == "l26" && isBlissInstaller(installerMediaPath(imageURL)) && p.canUseBlissGL(ctx)
	hardware := selectInstallerHardware(imageURL, storage, macOSCPUArgs, options)
	net0Config := fmt.Sprintf("%s,bridge=%s,firewall=0", hardware.nic, p.getBridgeName("nat"))
	cpuOption := fmt.Sprintf("--cpu %s", shellSingleQuote(cpuType))
	if macOSInstaller {
		cpuOption = ""
	}
	createCmd := fmt.Sprintf("qm create %d --onboot 1 --agent 0 --cores %s --sockets 1 %s --memory %s --net0 %s --ostype %s --name %s %s", vmid, cpuFormatted, cpuOption, memoryFormatted, shellSingleQuote(net0Config), shellSingleQuote(ostype), shellSingleQuote(config.Name), kvmFlag)
	createCmd += hardware.flags
	if managed {
		createCmd += " --ipconfig0 " + shellSingleQuote("ip="+ip+"/24,gw="+gateway)
	}
	instanceInitTimeout := proxmoxInstanceInitTimeout(config)
	if _, err := p.sshClient.ExecuteWithTimeout(createCmd, instanceInitTimeout); err != nil {
		return fmt.Errorf("创建安装型虚拟机失败: %v", err)
	}

	updateProgress(55, "配置安装盘和空白磁盘...")
	diskArg := fmt.Sprintf("%s:%s", storage, diskFormatted)
	if _, err := p.sshClient.Execute(fmt.Sprintf("qm set %d --%s %s", vmid, hardware.disk, shellSingleQuote(diskArg))); err != nil {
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
	if pieNetwork {
		updateProgress(65, "为 Android-x86 准备以太网配置盘...")
		cmd := pieNetworkMediaCommand(vmid, ip, gateway)
		if _, err := utils.ExecuteShellCommandTimeoutContext(ctx, p.sshClient, cmd, 30*time.Second); err != nil {
			global.APP_LOG.Warn("Android-x86 网络配置盘不可用，请检查 DHCP 租约或手动配置地址", zap.Int("vmid", vmid), zap.Error(err))
		}
	}
	if managed && normalizedArch == "amd64" && !config.CopyMode && supportsWindowsNetworkMedia(imageURL) {
		updateProgress(65, "为 Windows 安装程序准备当前网卡的静态 IPv4 配置...")
		p.attachWindowsNetwork(ctx, vmid, ip, gateway)
	}
	if _, err := p.sshClient.Execute(fmt.Sprintf("qm set %d %s", vmid, vmBootArgs(version, hardware.bootOrder))); err != nil {
		return fmt.Errorf("设置安装盘启动失败: %w", err)
	}

	updateProgress(80, "启动安装型虚拟机...")
	maxWaitTime := p.installerGuestBootTimeout(config.GuestBootTimeoutSeconds)
	guestBootDeadline := time.Now().Add(maxWaitTime)
	if _, err := utils.ExecuteShellCommandWithLifecycleDeadline(ctx, p.sshClient, fmt.Sprintf("qm start %d", vmid), guestBootDeadline, "启动安装型虚拟机"); err != nil {
		return fmt.Errorf("启动安装型虚拟机失败: %v", err)
	}

	updateProgress(90, "检查虚拟机与 QEMU 的运行状态...")
	// Interactive installers may have neither SSH nor a guest agent. Require
	// two consecutive running samples and never report an installed guest.
	running := false
	checkInterval := min(p.waitScale(3*time.Second), maxWaitTime/4)
	lastStatus := "unknown"
	var lastStatusErr error
	for {
		remaining := time.Until(guestBootDeadline)
		if remaining <= 0 {
			break
		}
		pollTimeout := min(remaining, 10*time.Second)
		statusOutput, err := utils.ExecuteShellCommandTimeoutContext(ctx, p.sshClient, fmt.Sprintf("qm status %d --verbose", vmid), pollTimeout)
		lastStatus = utils.TruncateString(strings.TrimSpace(statusOutput), 500)
		lastStatusErr = err
		healthy := err == nil && installerVMRunning(statusOutput)
		if healthy && running {
			config.ReportSetup(providerModel.SetupInstaller)
			updateProgress(100, "虚拟机已运行，请打开控制台确认引导并完成系统安装")
			global.APP_LOG.Info("Proxmox安装型虚拟机创建成功",
				zap.Int("vmid", vmid),
				zap.String("imageURL", utils.TruncateString(imageURL, 100)),
				zap.String("isoPath", "/var/lib/vz/template/iso/"+isoFileName))
			return nil
		}
		running = healthy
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

type androidVideoMode struct {
	digest string
	mode   string
}

func androidInstallerVideo(imageURL string) (androidVideoMode, bool) {
	const upstream = "https://sourceforge.net/projects/android-x86/files/Release%20"
	switch strings.TrimSuffix(strings.SplitN(imageURL, "?", 2)[0], "/download") {
	case upstream + "8.1/android-x86_64-8.1-r6.iso":
		return androidVideoMode{"f9f374d3c09fa3f28d9f7902df21a9226839fbc7acf2b099c58059cb63d129d6", "788"}, true
	case upstream + "9.0/android-x86_64-9.0-r2.iso":
		// 16-bit VESA on Pie produces a cropped, discolored framebuffer.
		return androidVideoMode{"f7eb8fc56f29ad5432335dc054183acf086c539f3990f0b6e9ff58bd6df4604e", "0x343"}, true
	}
	return androidVideoMode{}, false
}

//go:embed android_pie_network.py
var pieNetworkInit string

func (v androidVideoMode) menuName(ethernet bool) string {
	suffix := "-v2.iso"
	if ethernet && v.mode == "0x343" {
		suffix = "-v4-nat.iso"
	}
	return "ocv-live-" + v.digest[:16] + suffix
}

// Keep Live first. The optional disk installer still requires the upstream
// final confirmation before partitioning. Passing vga=... to that installer
// directly produces a GRUB path like /android-9.0-r2/kernel0x343.
// xorriso is optional. Never install host packages or modify the original ISO.
func (v androidVideoMode) prepareMenu(source, dest string, ethernet bool) string {
	// Pie renames eth0 to wifi_eth before Android's EthernetTracker can
	// configure it. Keep the legacy menu for unmanaged networks and Oreo.
	network := "net_args=''"
	if ethernet && v.mode == "0x343" {
		network = `net_args=' nr_cpus=1 VIRT_WIFI=0 OCV_NET=1'
xorriso -osirrox on -indev "$src" -extract /initrd.img "$work/init.gz" >"$work/log" 2>&1
python3 -IS - "$work/init.gz" "$work/initrd.img" <<'PY'
` + pieNetworkInit + `
PY
set -- "$@" -map "$work/initrd.img" /initrd.img`
	}
	return prepareAndroidISO(source, dest, v.digest, "mode="+shellSingleQuote(v.mode)+`
xorriso -osirrox on -indev "$src" -extract /isolinux/isolinux.cfg "$work/in" >"$work/log" 2>&1
grep -qx 'label livem' "$work/in"
grep -qx 'label auto_install' "$work/in"
set --
if [ "$mode" = 0x343 ]; then
  # Pie hardcodes 16-bit colour for VESA=1. Change only that assignment in
  # the pinned newc archive, without unpacking its device nodes or executing
  # guest code on the host. Preserve file sizes and alignment.
  xorriso -osirrox on -indev "$src" -extract /install.img "$work/stock.gz" >"$work/log" 2>&1
  python3 -IS - "$work/stock.gz" "$work/install.img" <<'PY'
import gzip, sys
with gzip.open(sys.argv[1], "rb") as src:
    data = src.read()
old = b'[ -n "$VESA" ] && vga=" vga=788 modeset=0"'
new = b'[ -n "$VESA" ] && vga=" vga=0x343"'
if not data.startswith(b"070701") or data.count(old) != 1:
    raise SystemExit("unexpected Android-x86 installer layout")
with gzip.GzipFile(sys.argv[2], "wb", mtime=0) as dest:
    dest.write(data.replace(old, new.ljust(len(old))))
PY
  set -- -map "$work/install.img" /install.img
fi
`+network+`
awk -v mode="$mode" -v net="$net_args" '/^label livem$/ {
  print "label ocvvesa"
  print "    menu label Live CD - Compatibility graphics (VESA)"
  print "    kernel /kernel"
  print "    append initrd=/initrd.img root=/dev/ram0 quiet SRC= DATA= nomodeset vga=" mode " xforcevesa HWACCEL=0 maxcpus=1" net
  print ""
  print "label ocvinstall"
  print "    menu label Install (VESA) - Erase disk after confirmation"
  print "    kernel /kernel"
  print "    append initrd=/initrd.img root=/dev/ram0 AUTO_INSTALL=0 VESA=1 nomodeset xforcevesa HWACCEL=0 maxcpus=1" net
  print ""
} { print }' "$work/in" >"$work/new"
xorriso -indev "$src" -outdev "$work/live.iso" -map "$work/new" /isolinux/isolinux.cfg "$@" -boot_image any replay >"$work/log" 2>&1
`)
}

// These builds share the installer layout and /android-2024-10-11 path.
// Pin the entire ISO per edition so two variants never share a cached DVD.
func blissEFIDigest(raw string) string {
	const base = "https://sourceforge.net/projects/blissos-x86/files/Official/BlissOS16/"
	media, _, _ := strings.Cut(raw, "?")
	switch strings.TrimSuffix(media, "/download") {
	case base + "FOSS/Generic/Bliss-v16.9.7-x86_64-OFFICIAL-foss-20241011.iso":
		return "735cb962ec6bd92b62eb82a812831a38d79a0dfdf12b7973d2d0f7ab001ba68e"
	case base + "Gapps/Generic/Bliss-v16.9.7-x86_64-OFFICIAL-gapps-20241011.iso":
		return "17137711fb42236640ac6fe4421fcb3bd15710065fcf75c20807c018f42e3751"
	case base + "FOSS/Go/Bliss-Go-v16.9.7-x86_64-OFFICIAL-foss-20241011.iso":
		return "1074f02c4c171d11a6f820a95ec3fccf939412ff1b6528f58e4a560e30923cca"
	}
	return ""
}

// This release's auto installer supplies "1" to the EFI menu, which only
// handles named choices. Accept its affirmative answer for Grub2 without
// changing explicit Skip or rEFInd. The quick entry keeps both disk
// confirmations and uses the stock label and a single system slot.
// Never mount a guest filesystem or run its installer on the host.
func prepareBlissEFI(source, dest, digest string) string {
	return prepareAndroidISO(source, dest, digest, `
command -v python3 >/dev/null 2>&1 || exit 0
xorriso -osirrox on -indev "$src" -extract /install.img "$work/stock.gz" -extract /efi/boot/android.cfg "$work/menu" -extract /initrd.img "$work/init.gz" >"$work/log" 2>&1
python3 -IS - "$work" <<'PY'
import gzip, pathlib, sys
work = pathlib.Path(sys.argv[1])
def patch(src, dst, *changes):
    with gzip.open(work / src, "rb") as f:
        data = f.read()
    if not data.startswith(b"070701"):
        raise SystemExit("unexpected Bliss EFI installer layout")
    for old, new in changes:
        if len(new) > len(old) or data.count(old) != 1:
            raise SystemExit("unexpected Bliss EFI installer layout")
        data = data.replace(old, new.ljust(len(old)))
    with gzip.GzipFile(work / dst, "wb", mtime=0) as f:
        f.write(data)
patch("stock.gz", "install.img", (b'\t\t\t*Grub2*)\n\t\t\t\tinstall_grub_efi $1',
      b'\t1|*Grub2*)\n\t\t\t\tinstall_grub_efi $1'),
      # EFI runtime services can reset this kernel when it mounts efivarfs.
      # Without NVRAM, use the standalone GRUB image, not the shim which
      # requires a second file. Leave existing EFI fallback loaders alone.
      (b'''	# Create boot entry for shim in nvram
	# Check if the entry has been created, if not, it may due to the efivar got full
	# Remove all /sys/firmware/efi/efivars/dump-* and run the command again''',
       b'''	if [ "$efi" = 64 ] && [ ! -e /efi/EFI/BOOT/BOOTX64.EFI ]; then
		mkdir -p /efi/EFI/BOOT && cp "efi$efidir/$grubefi" /efi/EFI/BOOT/BOOTX64.EFI
	fi'''),
      (br'''		dialog --backtitle "$BACK_TITLE" --title " Question " --nook --nocancel --inputbox \
			"\nWould you like to customize the formatted drive name ?''' + b' \n' +
       br'''\n\nYou can change it here or press Enter to skip:" 10 63 "$INSTALL_LABEL" 2> /tmp/install_drive_name''',
       b'''		if [ "$AUTO_INSTALL" = ocv ]; then
			echo "$INSTALL_LABEL" > /tmp/install_drive_name
		else
			dialog --nook --nocancel --inputbox "Drive label:" 10 63 "$INSTALL_LABEL" 2> /tmp/install_drive_name
		fi'''),
      (b'''	## Ask if user want to prepare for delta update
	## If NTFS is chosen, automatically choose no
	if [ "$(blkid /dev/$1 | grep "ntfs")" ]; then''',
       b'''	if [ "$AUTO_INSTALL" = ocv ] || [ "$(blkid /dev/$1 | grep "ntfs")" ]; then'''),
      (br'''	[ -n "$VESA" ] || runit="Run $OS_TITLE"
	dialog --backtitle "$BACK_TITLE" --clear --title ' Congratulations! ' ''',
       br'''	[ "$AUTO_INSTALL" = ocv ] && rebooting
	[ -n "$VESA" ] || runit="Run $OS_TITLE"
	dialog --clear '''),
      # BusyBox wc scans both OTA slots, including sparse extents.
      # Keep the original byte count fallback and the exact cpio offsets.
      (b'''	# Get the current size of the file
	final_size=$(wc -c < "$reference_file")
	current_size=$(wc -c < "$existing_file")

	# Calculate the remaining size to reach the final size''', b'''	final_size=$(stat -c %s "$reference_file" || wc -c < "$reference_file") || return 1
	current_size=$(stat -c %s "$existing_file" || wc -c < "$existing_file") || return 1'''))
# init re-execs under a controlling terminal. Ask once, export the
# decision and never pre-fill the installer's separate "answer" field.
patch("init.gz", "initrd.img", (b'''if [ -n "$AUTO_INSTALL" ]; then
	echo -n "This will replace all operating-systems on this device with a read-only version of this OS. Are you sure you want to continue (y/n)? "
	read answer
	if [ "$answer" != "${answer#[Yy]}" ] ;then
		echo "Booting in Live Mode instead"
	else
		echo "Starting Installer"
		INSTALL=1
	fi
fi''', b'''if [ -n "$AUTO_INSTALL" ] && [ "$HAS_CTTY" != Yes ]; then
echo -n "Erase the target disk and install BlissOS? (y/n) "
if IFS= read -r ocv_reply && { [ "$ocv_reply" = y ] || [ "$ocv_reply" = Y ]; }; then
 export INSTALL=1
 echo "Starting Installer"
else
 unset AUTO_INSTALL INSTALL
 echo "Booting Live"
fi
fi'''),
      # /apex belongs to the initramfs. Recreate the link relative to
      # the installed root before switch_root drops the original one.
      (b'''if [ -d system/apex/com.android.runtime.debug ]; then
	ln -s ../android/system/apex/com.android.runtime.debug /apex/com.android.runtime
elif [ -d system/apex/com.android.runtime.release ]; then
	ln -s ../android/system/apex/com.android.runtime.release /apex/com.android.runtime
elif [ -d system/apex/com.android.runtime ]; then
	ln -s ../android/system/apex/com.android.runtime /apex/com.android.runtime
fi''', b'''for rt in com.android.runtime.debug com.android.runtime.release com.android.runtime; do
	[ -d "system/apex/$rt" ] || continue
	ln -s "../android/system/apex/$rt" /apex/com.android.runtime
	if [ -z "$INSTALL" ] && [ ! -e /android/apex/com.android.runtime ]; then
		ln -s "../system/apex/$rt" /android/apex/com.android.runtime
	fi
	break
done'''))
menu = (work / "menu").read_text()
anchor = 'add_entry "$live" quiet\n'
if menu.count(anchor) != 1:
    raise SystemExit("unexpected Bliss EFI menu")
boot = """if [ -f (hd0,gpt2)/android-2024-10-11/system.img -a -f (hd0,gpt2)/android-2024-10-11/kernel -a -f (hd0,gpt2)/android-2024-10-11/initrd.img ]; then
    add_boot_entry "/android-2024-10-11" "Boot installed BlissOS 16.9.7" quiet efi=noruntime SRC=/android-2024-10-11
fi
"""
quick = 'add_entry "Quick Install (erase disk, no OTA)" AUTO_INSTALL=ocv efi=noruntime\n'
for opt in ("INSTALL=1", "AUTO_INSTALL=0", "AUTO_INSTALL=update"):
    suffix = " " + opt + "\n"
    if menu.count(suffix) != 1:
        raise SystemExit("unexpected Bliss EFI install options")
    menu = menu.replace(suffix, " " + opt + " efi=noruntime\n")
(work / "new").write_text(menu.replace(anchor, boot + anchor + quick))
PY
xorriso -indev "$src" -outdev "$work/live.iso" -map "$work/install.img" /install.img -map "$work/new" /efi/boot/android.cfg -map "$work/initrd.img" /initrd.img -boot_image any replay >"$work/log" 2>&1
`)
}

// Build only from byte-for-byte known media. Publish the derived ISO after
// a successful build and recheck both input and output on cache hits.
func prepareAndroidISO(source, dest, digest, transform string) string {
	return "set -eu\nsrc=" + shellSingleQuote(source) + "\ndst=" + shellSingleQuote(dest) + "\nexpected=" + shellSingleQuote(digest) + `
command -v xorriso >/dev/null 2>&1 || exit 0
actual=$(sha256sum < "$src")
[ "${actual%% *}" = "$expected" ] || exit 0
if [ -s "$dst" ] && [ -s "$dst.sha256" ]; then
  cached=$(sha256sum < "$dst")
  if [ "$cached" = "$(cat "$dst.sha256")" ]; then echo ready; exit 0; fi
fi
work=$(mktemp -d "${dst}.build.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
` + transform + `test -s "$work/live.iso"
sha256sum < "$work/live.iso" > "$work/digest"
mv -f -- "$work/live.iso" "$dst"
mv -f -- "$work/digest" "$dst.sha256"
echo ready
`
}

func (p *ProxmoxProvider) installerGuestBootTimeout(override int) time.Duration {
	defaults := utils.DefaultImageLifecycleTimeouts("proxmox", "vm")
	return utils.ResolveImageLifecycleTimeout(override, p.waitScale(defaults.GuestBoot))
}

func installerVMRunning(output string) bool {
	running := false
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "status":
			running = strings.TrimSpace(value) == "running"
		case "qmpstatus":
			if strings.TrimSpace(value) != "running" {
				return false
			}
		}
	}
	return running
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
sevenzip="$(command -v 7z || command -v 7za || command -v 7zz || true)"
if [ -z "$sevenzip" ]; then
  echo "7z/7za/7zz not found; install 7zip or p7zip-full on the Proxmox node" >&2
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
	cleanURL := installerMediaPath(imageURL)
	switch {
	case utils.IsStockXPInstaller(imageURL):
		return "wxp"
	case strings.Contains(cleanURL, "windows"):
		if provider.IsWindows11Installer(cleanURL) || strings.Contains(cleanURL, "windows_server_2022") {
			return "win11"
		}
		return "win10"
	case strings.Contains(cleanURL, "android"), isBlissInstaller(cleanURL):
		return "l26"
	default:
		return "other"
	}
}
