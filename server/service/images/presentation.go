package images

import (
	"path"
	"strings"
	"unicode"

	"oneclickvirt/model/system"
	"oneclickvirt/utils"
)

// Presentation separates the expected next step from a confirmed boot
// warning. Never infer unattended installation from an OS name alone.
func Presentation(i system.SystemImage) system.ImagePresentation {
	mode, zh, en := setup(i)
	// Old rows have a single description. Preserve custom notes in their own
	// language without leaking English catalogue boilerplate into Chinese UI.
	if note := strings.TrimSpace(i.Description); note != "" {
		if strings.IndexFunc(note, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0 {
			zh = note
		} else if i.CreatedBy != nil || !generatedDescription(note) {
			en = note
		}
	}
	if s := strings.TrimSpace(i.DescriptionZh); s != "" {
		zh = s
	}
	if s := strings.TrimSpace(i.DescriptionEn); s != "" {
		en = s
	}
	return system.ImagePresentation{SetupMode: mode, DescriptionZh: zh, DescriptionEn: en}
}

func generatedDescription(note string) bool {
	if strings.HasPrefix(note, "Browser-accessible iOS runtime powered by iDroid.") {
		return true
	}
	prefix, _, _ := strings.Cut(note, " ")
	switch strings.ToLower(prefix) {
	case "docker", "orbstack", "podman", "containerd", "kubevirt", "qemu", "qemu/lxc", "kvm", "incus", "lxd", "proxmox", "pve":
		return strings.HasSuffix(note, " image") || strings.Contains(note, " installer ") || strings.Contains(note, " runtime image") || strings.HasSuffix(note, " KVM emulator with browser console")
	}
	return false
}

func setup(i system.SystemImage) (string, string, string) {
	switch i.BootWarning() {
	case "requires_cgroup_v1":
		return "host_required", "请先确认宿主机使用 cgroup v1，此归档在纯 cgroup v2 环境下无法启动。", "Use a cgroup v1 host. This archive cannot boot on a cgroup v2-only host."
	case "idroid_display_unavailable":
		return "limited", "该版本实测未显示画面，请选择较新的 iDroid 版本。", "This build produced no display in testing. Choose a newer iDroid release."
	case "android_emulator_nested_anr":
		return "limited", "嵌套 KVM 下系统界面可能无响应，建议使用物理 KVM 宿主或 ReDroid。", "The system UI can freeze under nested KVM. Use a bare-metal KVM host or ReDroid."
	}
	key := ChoiceOf(i)
	key.Provider = utils.NormalizeSystemImageProviderType(key.Provider)
	osType := utils.NormalizeOSType(i.OSType)
	raw := strings.TrimSpace(i.URL)
	media := utils.InstallerMediaPath(raw)
	if key.Kind == "vm" && (strings.HasSuffix(media, ".iso") || strings.HasSuffix(media, ".iso.7z")) {
		switch {
		case utils.InstallerUnavailableReason(key.Provider, "", raw) != "":
			return "limited", "此 XP 光盘缺少重打包所需的 WIM 文件，请改用 Proxmox。", "This XP disc lacks the WIM files needed for repacking. Use Proxmox."
		case path.Base(media) == "opencore.iso":
			return "limited", "OpenCore 只用于引导。请另选包含 macOS 安装程序的镜像。", "OpenCore is a bootloader. Choose a macOS installer image instead."
		case strings.HasPrefix(raw, "https://mirrors.tuna.tsinghua.edu.cn/osdn/android-x86/71931/"):
			return "limited", "此历史镜像已停止分发。请使用当前目录中的 Android-x86 64 位安装盘。", "This legacy image has been retired. Choose a current 64-bit Android-x86 installer."
		case osType == "macos":
			return macSetup()
		case key.Provider == "proxmox" && osType == "android" && utils.BlissEFIDigest(raw) != "":
			return "environment", "选择 Quick Install，核对空盘并确认两次。首次启动后选择桌面或完成设置向导。", "Choose Quick Install, verify the empty disk and confirm twice. Select a launcher or finish first-run setup after reboot."
		case key.Provider == "proxmox" && osType == "android" && utils.InstallerSource(raw) == utils.AndroidOreoK49ISO:
			return "environment", "嵌套宿主提供 VESA 菜单时，可用 Live 体验或选 Install 确认清空目标盘。兼容模式跳过向导，首次启动选择 Launcher3 或 Taskbar。", "When the VESA menu is available on a nested host, try Live or choose Install and confirm disk erasure. Compatibility mode skips the wizard. Select Launcher3 or Taskbar on first boot."
		case key.Provider == "proxmox" && osType == "android" && utils.InstallerSource(raw) == utils.AndroidPieR2ISO:
			return "network", "嵌套宿主使用托管 NAT 时，选 Install (VESA) 并确认清空目标盘可跳过向导。保留 OCV_NET 配置盘至首次启动，选择 Quickstep 或 Taskbar 并核对 eth0 地址。纯软件模拟下系统界面可能无响应，建议使用 KVM。", "On a nested host with managed NAT, choose Install (VESA) and confirm disk erasure to skip the wizard. Keep the OCV_NET disc through first boot, choose Quickstep or Taskbar and check the eth0 address. Use KVM if possible. The system UI can freeze under software emulation."
		case osType == "android" && strings.HasPrefix(path.Base(media), "android-x86"):
			return "network", "在控制台选择安装方式和目标盘，完成首次设置。若没有 DHCP，请按节点分配的地址配置网络。", "Select the installation method and disk in the console. Finish first-run setup and enter the assigned network settings if DHCP is unavailable."
		case osType == "android":
			return "installer", "在控制台选择安装方式和目标盘，安装后完成首次设置。", "Choose the installation method and target disk in the console, then finish first-run setup."
		case osType == "windows":
			return "installer", "在控制台选择 Windows 版本和系统盘，完成安装及首次登录设置。", "Select the Windows edition and system disk in the console, then complete installation and first sign-in."
		default:
			return "installer", "通过控制台从安装介质完成安装。", "Complete installation from the attached media using the console."
		}
	}

	if key.Kind == "container" && (key.Provider == "docker" || key.Provider == "orbstack") {
		ref, tag, ok := strings.Cut(strings.TrimPrefix(raw, "docker://"), ":")
		if strings.HasPrefix(raw, "docker://") && ok && tag != "" {
			switch ref {
			case "dockurr/macos":
				return macSetup()
			case "dockurr/windows":
				if key.Arch == "amd64" && osType == "windows" && utils.DockurrUnattendedVersion(tag) {
					return "auto_install", "新建空盘时自动安装 Windows 并设置登录账户。网页控制台可提前打开，首次进入桌面仍需等待。", "On a new empty disk, Windows and the login account are set up automatically. The web console can open before the desktop is ready."
				}
				return "installer", "打开网页控制台，完成 Windows 安装和账户设置。", "Open the web console to finish Windows installation and account setup."
			case "ghcr.io/tiann/idroid":
				if key.Arch == "arm64" && osType == "ios" {
					if key.Provider == "docker" && (tag == "v0.15.1" || tag == "v0.15.2") {
						return "auto_init", "已验证保留数据卷升级。空卷首次启动仍需下载固件，完成后请确认画面及触控。", "Upgrades with an existing data volume were verified. A new volume requires a firmware download. Check the display and touch controls afterward."
					}
					mode := "auto_init"
					if key.Provider == "docker" && (tag == "v0.14.0" || tag == "v0.14.1" || tag == "v0.15.0") {
						mode = "unattended"
					}
					return mode, "iDroid 首次启动会下载固件并初始化，画面就绪后可在浏览器操作。", "iDroid downloads firmware and initializes on first boot. Use the web viewer once the display is ready."
				}
			case "redroid/redroid":
				mode := "auto_init"
				if key.Provider == "docker" && osType == "android" && verifiedRedroid(tag, key.Arch) {
					mode = "unattended"
				}
				return mode, "ReDroid 自动启动 Android 和网页控制台，宿主机需支持 Binder。", "ReDroid starts Android and the web console automatically. The host must support Binder."
			case "budtmo/docker-android":
				return "check_desktop", "通过 noVNC 检查模拟器桌面。首次启动可能需要处理无响应提示。", "Check the emulator desktop in noVNC. First boot may require attention to an unresponsive app dialog."
			}
		}
	}
	if i.CreatedBy == nil && linuxArchive(key, releaseRepository(raw), media, osType) {
		if key.Kind == "container" {
			return "unattended", "平台自动导入容器、配置网络和登录凭据，完成后可用网页终端连接。", "The platform imports the container and sets up networking and credentials. Connect using the web terminal when ready."
		}
		return "unattended", "平台自动部署系统盘、配置网络和登录凭据，完成后可用网页终端连接。", "The platform provisions the system disk, networking and credentials. Connect using the web terminal when ready."
	}
	return "unverified", "此镜像的自动安装流程尚未确认，首次启动请检查控制台。", "Automated setup is unverified for this image. Check the console on first boot."
}

func macSetup() (string, string, string) {
	return "boot", "在 OpenCore 中选择启动卷，进入恢复环境后选择目标盘并安装 macOS。", "Select a boot volume in OpenCore, then choose the target disk in Recovery and install macOS."
}

func verifiedRedroid(tag, arch string) bool {
	switch tag {
	case "8.1.0-latest", "9.0.0-latest", "10.0.0-latest", "11.0.0-latest", "12.0.0-latest", "13.0.0-latest", "14.0.0-latest", "15.0.0-latest", "16.0.0-latest":
		return arch == "amd64"
	case "12.0.0_64only-latest", "16.0.0_64only-latest":
		return arch == "amd64" || arch == "arm64"
	case "13.0.0_64only-latest", "14.0.0_64only-latest", "15.0.0_64only-latest":
		return arch == "arm64"
	}
	return false
}

func linuxArchive(k ChoiceKey, repo, media, osType string) bool {
	file := path.Base(media)
	// Older imports of compact qcow2 names can have an unknown os_type.
	// Require an identifiable Linux asset from a matching release repository.
	kind := utils.DetectOSTypeFromText(file)
	if strings.HasPrefix(file, "devuan-") {
		kind = "devuan"
	}
	switch kind {
	case "alpine", "almalinux", "archlinux", "centos", "debian", "devuan", "fedora", "gentoo", "kali", "openeuler", "opensuse", "openwrt", "oracle", "rockylinux", "ubuntu":
	default:
		return false
	}
	if osType != "unknown" && osType != kind && !(kind == "devuan" && strings.HasPrefix(osType, "devuan-")) {
		return false
	}
	if (strings.Contains(file, "arm64") || strings.Contains(file, "aarch64")) && k.Arch != "arm64" ||
		(strings.Contains(file, "amd64") || strings.Contains(file, "x86_64")) && k.Arch != "amd64" {
		return false
	}
	if k.Arch != "amd64" && k.Arch != "arm64" {
		return false
	}
	switch repo {
	case "lxd_images", "incus_images":
		return (k.Kind == "vm" && strings.HasSuffix(file, "_kvm.zip") || k.Kind == "container" && !strings.HasSuffix(file, "_kvm.zip")) && repo == k.Provider+"_images" && strings.HasSuffix(media, ".zip")
	case "pve_kvm_images", "kvm_images":
		return k.Arch == "amd64" && k.Kind == "vm" && (k.Provider == "proxmox" || k.Provider == "qemu" || k.Provider == "kubevirt") && strings.HasSuffix(media, ".qcow2")
	case "lxc_arm_images", "lxc_amd64_images", "pve_lxc_images":
		if (repo == "lxc_arm_images") != (k.Arch == "arm64") {
			return false
		}
		return k.Kind == "container" && (k.Provider == "proxmox" || k.Provider == "qemu") &&
			(strings.HasSuffix(media, ".tar.xz") || strings.HasSuffix(media, ".tar.zst") ||
				repo == "pve_lxc_images" && k.Provider == "proxmox" && strings.HasSuffix(media, ".tar.gz"))
	case "docker", "podman", "containerd", "orbstack":
		return k.Kind == "container" && (k.Provider == "docker" || k.Provider == "orbstack" || k.Provider == "podman" || k.Provider == "containerd" || k.Provider == "kubevirt") && strings.HasPrefix(path.Base(media), "spiritlhl_") && strings.HasSuffix(media, ".tar.gz")
	}
	return false
}
