package utils

import (
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

var windows11Media = regexp.MustCompile(`(?i)(^|[^a-z0-9])windows[-_ ]?11([^0-9]|$)`)

func IsWindows11Installer(raw string) bool {
	return windows11Media.MatchString(strings.SplitN(strings.SplitN(raw, "?", 2)[0], "#", 2)[0])
}

const stockXPInstallerCD = "zh-hans_windows_xp_professional_with_service_pack_3_x86_cd_vl_x14-74070.iso"
const StockXPInstallerURL = "https://download.testip.xyz/windows/" + stockXPInstallerCD

// Only the stock x86 CD in the catalogue has been checked. Repacked media
// can include different mass storage drivers and an entirely different layout.
func IsStockXPInstaller(raw string) bool {
	return path.Base(InstallerMediaPath(raw)) == stockXPInstallerCD
}

// Ignore query parameters and fragments. Signed URLs often contain the
// original referrer or an unrelated OS name in their download token.
func InstallerMediaPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if u, err := url.Parse(raw); err == nil {
		raw = u.Path
	} else {
		raw = strings.SplitN(strings.SplitN(raw, "?", 2)[0], "#", 2)[0]
	}
	return strings.TrimSuffix(strings.ToLower(raw), "/download")
}

// PVEMajorVersion accepts either a pveversion line or the stored version.
// Zero means no version has been observed yet.
func PVEMajorVersion(version string) int {
	major, _, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(version), "pve-manager/"), ".")
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(major)
	if err != nil || n < 1 {
		return 0
	}
	return n
}

// Only exclude known-incompatible installation media, never qcow2 guests.
func InstallerUnavailableReason(kind, version, imageURL string) string {
	kind = NormalizeSystemImageProviderType(kind)
	if (kind == "lxd" || kind == "incus") && IsStockXPInstaller(imageURL) {
		return "这张 Windows XP SP3 光盘缺少 LXD 和 Incus 重打包所需的 WIM 安装文件，请使用 Proxmox 的 IDE 安装方式"
	}
	major := PVEMajorVersion(version)
	if kind != "proxmox" || (major != 5 && major != 6) {
		return ""
	}
	media := InstallerMediaPath(imageURL)
	if !strings.HasSuffix(media, ".iso") && !strings.HasSuffix(media, ".iso.7z") {
		return ""
	}
	switch {
	case strings.Contains(media, "macos"), strings.Contains(media, "mac-os"), strings.Contains(media, "osx"):
		return "PVE " + strconv.Itoa(major) + " 不支持 OpenCore 所需的 import-from，请使用已更新的 PVE 7.4 或更高版本"
	case IsWindows11Installer(media):
		return "PVE " + strconv.Itoa(major) + " 不支持 Windows 11 所需的虚拟 TPM 2.0，请使用已更新的 PVE 7.4 或更高版本"
	}
	return ""
}

// GuestProfile describes the host capabilities required by a guest image.
// Zero-valued host capabilities represent an older agent or an unknown probe.
type GuestProfile struct {
	CreateTimeoutSeconds  int      `json:"createTimeoutSeconds,omitempty"`
	UnavailableReason     string   `json:"unavailableReason,omitempty"`
	OSType                string   `json:"osType"`
	InstanceType          string   `json:"instanceType"`
	Variant               string   `json:"variant,omitempty"`
	GuestArchitectures    []string `json:"guestArchitectures"`
	NeedKVM               bool     `json:"needKvm"`
	NeedBinder            bool     `json:"needBinder"`
	NeedAshmemCompat      bool     `json:"needAshmemCompat,omitempty"`
	NeedPrivileged        bool     `json:"needPrivileged"`
	NeedSeccompUnconfined bool     `json:"needSeccompUnconfined"`
	MinCPU                int      `json:"minCpu"`
	MinHostCPU            int      `json:"minHostCpu,omitempty"`
	MinHostMemoryMB       int64    `json:"minHostMemoryMB,omitempty"`
	MinHostDiskMB         int64    `json:"minHostDiskMB,omitempty"`
	MinMemoryMB           int64    `json:"minMemoryMB"`
	MinDiskMB             int64    `json:"minDiskMB"`
	MinKernelVersion      string   `json:"minKernelVersion,omitempty"`
	RequiresKnownHost     bool     `json:"requiresKnownHost"`
	WebConsole            bool     `json:"webConsole"`
}

// HostCapabilities is reported by the Rust agent and persisted by the
// controller. Fields were added as optional protocol data for old agents.
type HostCapabilities struct {
	Architecture         string `json:"architecture,omitempty"`
	TotalCPUCores        int    `json:"totalCpuCores,omitempty"`
	KernelVersion        string `json:"kernelVersion,omitempty"`
	KVMReadableWritable  bool   `json:"kvmReadableWritable,omitempty"`
	BinderLinux          bool   `json:"binderLinux,omitempty"`
	ARM32EL0             *bool  `json:"arm32EL0,omitempty"`
	AshmemLinux          bool   `json:"ashmemLinux,omitempty"`
	AshmemCompat         *bool  `json:"ashmemCompat,omitempty"`
	PrivilegedContainers bool   `json:"privilegedContainers,omitempty"`
	SeccompUnconfined    bool   `json:"seccompUnconfined,omitempty"`
	TotalMemoryMB        int64  `json:"totalMemoryMB,omitempty"`
	AvailableDiskMB      int64  `json:"availableDiskMB,omitempty"`
	Source               string `json:"source,omitempty"`
	ObservedAt           string `json:"observedAt,omitempty"`
}

// GuestProfiles is the single source of truth exposed to the UI and used by
// creation validation. Existing Linux and Windows profiles stay permissive.
func GuestProfiles() []GuestProfile {
	redroid := GuestProfile{OSType: "android", InstanceType: "container", CreateTimeoutSeconds: 2 * 3600, Variant: "redroid", MinMemoryMB: 2048, MinDiskMB: 15360, GuestArchitectures: []string{"amd64", "arm64"}, NeedBinder: true, NeedPrivileged: true, WebConsole: true}
	redroid64 := redroid
	redroid64.Variant = "redroid-64only"
	redroid16, redroid16Only := redroid, redroid64
	redroid16.Variant, redroid16Only.Variant = "redroid-16", "redroid-16-64only"
	redroid16.NeedAshmemCompat, redroid16Only.NeedAshmemCompat = true, true
	return []GuestProfile{
		{OSType: "linux", InstanceType: "container", GuestArchitectures: []string{"amd64", "arm64", "s390x"}},
		{OSType: "linux", InstanceType: "vm", GuestArchitectures: []string{"amd64", "arm64", "s390x"}, NeedKVM: true},
		{OSType: "windows", InstanceType: "container", CreateTimeoutSeconds: 4 * 3600, GuestArchitectures: []string{"amd64", "arm64"}, NeedKVM: true, NeedPrivileged: true},
		{OSType: "windows", InstanceType: "container", Variant: "dockurr-windows", CreateTimeoutSeconds: 4 * 3600, GuestArchitectures: []string{"amd64"}, NeedKVM: true, WebConsole: true},
		{OSType: "windows", InstanceType: "vm", CreateTimeoutSeconds: 8 * 3600, GuestArchitectures: []string{"amd64", "arm64"}, NeedKVM: true, MinCPU: 2, MinMemoryMB: 4096, MinDiskMB: 32768},
		redroid, redroid64, redroid16, redroid16Only,
		{OSType: "android", InstanceType: "container", CreateTimeoutSeconds: 2 * 3600, Variant: "kvm-emulator", GuestArchitectures: []string{"amd64"}, NeedKVM: true, MinCPU: 8, MinMemoryMB: 12288, MinDiskMB: 16384, MinHostCPU: 8, MinHostMemoryMB: 12288, WebConsole: true},
		{OSType: "android", InstanceType: "vm", CreateTimeoutSeconds: 4 * 3600, GuestArchitectures: []string{"amd64", "arm64"}, NeedKVM: true, MinCPU: 2, MinMemoryMB: 4096, MinDiskMB: 16384, WebConsole: true},
		{OSType: "macos", InstanceType: "container", CreateTimeoutSeconds: 4 * 3600, GuestArchitectures: []string{"amd64"}, NeedKVM: true, WebConsole: true, MinCPU: 6, MinMemoryMB: 6144, MinDiskMB: 51200, MinHostCPU: 6, MinHostMemoryMB: 6144, MinHostDiskMB: 51200},
		{OSType: "macos", InstanceType: "vm", CreateTimeoutSeconds: 8 * 3600, GuestArchitectures: []string{"amd64"}, NeedKVM: true, MinCPU: 6, MinMemoryMB: 6144, MinDiskMB: 51200, MinHostCPU: 6, MinHostMemoryMB: 6144, MinHostDiskMB: 51200},
		{OSType: "ios", InstanceType: "container", CreateTimeoutSeconds: 4 * 3600, GuestArchitectures: []string{"arm64"}, NeedSeccompUnconfined: true, MinMemoryMB: 8192, MinDiskMB: 40960, MinHostMemoryMB: 8192, MinHostDiskMB: 40960, MinKernelVersion: "5.13", RequiresKnownHost: true, WebConsole: true},
	}
}

func GuestProfileFor(osType, instanceType string) (GuestProfile, bool) {
	return GuestProfileForImage(osType, instanceType, "", "")
}

// GuestProfileForImage selects a runtime-specific profile when one OS and
// instance type can be backed by different engines with distinct host needs.
func GuestProfileForImage(osType, instanceType, imageName, imageURL string) (GuestProfile, bool) {
	osType = NormalizeOSType(osType)
	instanceType = strings.ToLower(strings.TrimSpace(instanceType))
	identity := strings.ToLower(strings.TrimSpace(strings.SplitN(imageURL, "?", 2)[0]))
	if !strings.HasPrefix(identity, "docker://") {
		identity = strings.ToLower(strings.TrimSpace(imageName)) + " " + identity
	}
	variant := ""
	// WDS uses --privileged. Dockurr uses explicit devices and NET_ADMIN.
	// A Docker URL identifies the runtime even if the image was renamed.
	if osType == "windows" && instanceType == "container" {
		ref, _, _ := strings.Cut(strings.TrimPrefix(identity, "docker://"), ":")
		if ref == "dockurr/windows" || strings.HasPrefix(identity, "windows-dockurr-") {
			variant = "dockurr-windows"
		}
	}
	if osType == "android" && instanceType == "container" {
		if strings.Contains(identity, "budtmo/docker-android") || strings.Contains(identity, "android-emulator-") {
			variant = "kvm-emulator"
		} else if strings.Contains(identity, "_64only") {
			variant = "redroid-64only"
		} else {
			variant = "redroid"
		}
		// Only the upstream 16.0.0 builds require Android's ashmem ioctl
		// on memfd. An explicit image URL takes precedence over a label.
		tag := strings.TrimPrefix(strings.TrimSpace(identity), "docker://redroid/redroid:")
		if imageURL == "" {
			tag = strings.TrimPrefix(tag, "android-")
		}
		switch tag {
		case "16.0.0-latest":
			variant = "redroid-16"
		case "16.0.0_64only-latest":
			variant = "redroid-16-64only"
		}
	}
	for _, profile := range GuestProfiles() {
		if profile.OSType == osType && profile.InstanceType == instanceType && (variant == "" || profile.Variant == variant) {
			return profile, true
		}
	}
	return GuestProfile{}, false
}

// ResourceMinimums returns the stricter of the image and profile limits in MB.
// Keep catalog consumers and creation validation on the same limits.
func (p GuestProfile) ResourceMinimums(memoryMB, diskMB int) (int, int) {
	return max(memoryMB, int(p.MinMemoryMB)), max(diskMB, int(p.MinDiskMB))
}

// GuestUnavailableReason is shared by provider discovery and creation.
// A qcow2 VM is distinct from a blank machine with an installer ISO.
func GuestUnavailableReason(profile GuestProfile, providerType string, caps HostCapabilities, hostMemoryMB int64, hostCPUCores int) string {
	providerType = NormalizeSystemImageProviderType(providerType)
	switch profile.OSType {
	case "android", "ios", "macos", "windows":
		if profile.InstanceType == "container" && providerType != "docker" && providerType != "orbstack" {
			return "该容器运行时需要 Docker 或 OrbStack 节点"
		}
		if profile.InstanceType == "vm" {
			switch providerType {
			case "proxmox", "lxd", "incus", "qemu", "kubevirt":
			default:
				return "当前节点不支持此系统的虚拟机"
			}
		}
		if profile.InstanceType == "vm" && (profile.OSType == "macos" || profile.OSType == "android") && providerType != "proxmox" {
			return "该系统安装镜像需要 Proxmox VE 节点"
		}
	}
	if caps.TotalMemoryMB > 0 {
		hostMemoryMB = caps.TotalMemoryMB
	}
	if caps.TotalCPUCores > 0 {
		hostCPUCores = caps.TotalCPUCores
	}
	if profile.MinHostCPU > 0 && hostCPUCores > 0 && hostCPUCores < profile.MinHostCPU {
		return "宿主 CPU 核数低于该系统运行要求"
	}
	if profile.MinHostMemoryMB > 0 && hostMemoryMB > 0 && hostMemoryMB < profile.MinHostMemoryMB {
		return "宿主内存低于该系统运行要求"
	}
	if profile.InstanceType == "container" && profile.MinHostDiskMB > 0 && caps.AvailableDiskMB > 0 && caps.AvailableDiskMB < profile.MinHostDiskMB {
		return "宿主可用磁盘空间低于该系统运行要求"
	}
	if profile.RequiresKnownHost && hostMemoryMB <= 0 {
		return "未能确认宿主内存，请等待节点重新上报"
	}
	if profile.RequiresKnownHost && hostMemoryMB < profile.MinMemoryMB {
		return "宿主内存低于该系统最低要求"
	}
	return ValidateGuestProfile(profile, caps, 0, 0)
}

func NormalizeArchitecture(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "x86_64", "x86-64", "amd64":
		return "amd64"
	case "aarch64", "arm64", "arm64-v8a":
		return "arm64"
	case "s390x":
		return "s390x"
	default:
		return strings.ToLower(strings.TrimSpace(value))
	}
}

// ValidateGuestProfile returns a user-facing reason. Unknown capabilities are
// kept compatible for legacy nodes except for iOS, whose native arm64 gate is
// intentionally strict.
func ValidateGuestProfile(profile GuestProfile, caps HostCapabilities, memoryMB, diskMB int64) string {
	if profile.RequiresKnownHost && caps.Architecture == "" {
		return "宿主能力尚未上报，iOS/iDroid 需要已确认的 arm64 宿主"
	}
	arch := NormalizeArchitecture(caps.Architecture)
	if arch != "" && len(profile.GuestArchitectures) > 0 {
		matched := false
		for _, candidate := range profile.GuestArchitectures {
			if NormalizeArchitecture(candidate) == arch {
				matched = true
				break
			}
		}
		if !matched {
			return "宿主架构 " + arch + " 不满足该系统要求"
		}
	}
	if profile.NeedKVM && caps.Architecture != "" && !caps.KVMReadableWritable {
		return "宿主未提供可读写的 /dev/kvm"
	}
	if profile.NeedBinder && caps.Architecture != "" && !caps.BinderLinux {
		return "宿主缺少可用的 binder_linux 或 binderfs，无法隔离 Android 实例设备"
	}
	if (profile.Variant == "redroid" || profile.Variant == "redroid-16") && arch == "arm64" && caps.ARM32EL0 != nil && !*caps.ARM32EL0 {
		return "此 arm64 节点无法执行 32 位 ARM 服务，请选择带 _64only 的 ReDroid 镜像"
	}
	if profile.NeedAshmemCompat {
		if caps.AshmemCompat == nil {
			return "尚未确认 ReDroid 16 所需的 ashmem 兼容能力，请等待节点重新探测或选择 ReDroid 15"
		}
		if !*caps.AshmemCompat {
			return "ReDroid 16 需要 /dev/ashmem 或支持 ASHMEM_GET_SIZE 的 memfd，请选择兼容节点或 ReDroid 15"
		}
	}
	if profile.NeedPrivileged && caps.Architecture != "" && !caps.PrivilegedContainers {
		return "宿主不允许特权容器"
	}
	if profile.NeedSeccompUnconfined && caps.Architecture != "" && !caps.SeccompUnconfined {
		return "宿主不允许 seccomp=unconfined"
	}
	if profile.MinKernelVersion != "" {
		if strings.TrimSpace(caps.KernelVersion) == "" {
			return "未能确认宿主内核版本，无法验证该系统的最低内核要求"
		}
		if !kernelVersionAtLeast(caps.KernelVersion, profile.MinKernelVersion) {
			return "宿主内核版本低于该系统最低要求 " + profile.MinKernelVersion
		}
	}
	if profile.MinMemoryMB > 0 && memoryMB > 0 && memoryMB < profile.MinMemoryMB {
		return "内存低于该系统最低要求"
	}
	if profile.MinDiskMB > 0 && diskMB > 0 && diskMB < profile.MinDiskMB {
		return "磁盘低于该系统最低要求"
	}
	// The current host probe measures free space on the host root filesystem.
	// Use it as a creation guard for container guests, whose runtime data is
	// stored on that filesystem. VM storage pools can live on a different mount
	// and are checked by the Provider resource accounting instead.
	if profile.InstanceType == "container" && profile.RequiresKnownHost && caps.AvailableDiskMB <= 0 {
		return "未能确认宿主可用磁盘空间，无法验证该系统的磁盘要求"
	}
	if diskMB < profile.MinDiskMB {
		diskMB = profile.MinDiskMB
	}
	if profile.InstanceType == "container" && diskMB > 0 && caps.AvailableDiskMB > 0 && diskMB > caps.AvailableDiskMB {
		return "宿主可用磁盘空间不足：需要 " + strconv.FormatInt(diskMB, 10) + " MB，可用 " + strconv.FormatInt(caps.AvailableDiskMB, 10) + " MB"
	}
	return ""
}

func kernelVersionAtLeast(actual, minimum string) bool {
	parse := func(value string) ([]int, bool) {
		parts := strings.Split(strings.TrimSpace(value), ".")
		if len(parts) < 2 {
			return nil, false
		}
		versions := make([]int, 0, len(parts))
		for _, part := range parts {
			digits := strings.Builder{}
			for _, r := range part {
				if r < '0' || r > '9' {
					break
				}
				digits.WriteRune(r)
			}
			if digits.Len() == 0 {
				break
			}
			version, err := strconv.Atoi(digits.String())
			if err != nil {
				return nil, false
			}
			versions = append(versions, version)
		}
		return versions, len(versions) >= 2
	}

	actualParts, actualOK := parse(actual)
	minimumParts, minimumOK := parse(minimum)
	if !actualOK || !minimumOK {
		return false
	}
	count := len(actualParts)
	if len(minimumParts) > count {
		count = len(minimumParts)
	}
	for index := 0; index < count; index++ {
		actualValue, minimumValue := 0, 0
		if index < len(actualParts) {
			actualValue = actualParts[index]
		}
		if index < len(minimumParts) {
			minimumValue = minimumParts[index]
		}
		if actualValue > minimumValue {
			return true
		}
		if actualValue < minimumValue {
			return false
		}
	}
	return true
}

// These builds share the installer layout and /android-2024-10-11 path.
// Pin the entire ISO per edition so two variants never share a cached DVD.
func BlissEFIDigest(raw string) string {
	const base = "https://sourceforge.net/projects/blissos-x86/files/Official/BlissOS16/"
	switch InstallerSource(raw) {
	case base + "FOSS/Generic/Bliss-v16.9.7-x86_64-OFFICIAL-foss-20241011.iso":
		return "735cb962ec6bd92b62eb82a812831a38d79a0dfdf12b7973d2d0f7ab001ba68e"
	case base + "Gapps/Generic/Bliss-v16.9.7-x86_64-OFFICIAL-gapps-20241011.iso":
		return "17137711fb42236640ac6fe4421fcb3bd15710065fcf75c20807c018f42e3751"
	case base + "FOSS/Go/Bliss-Go-v16.9.7-x86_64-OFFICIAL-foss-20241011.iso":
		return "1074f02c4c171d11a6f820a95ec3fccf939412ff1b6528f58e4a560e30923cca"
	}
	return ""
}

// DockurrUnattendedVersion is shared by the launcher and image selector.
func DockurrUnattendedVersion(version string) bool {
	switch strings.ToLower(version) {
	case "10", "10l", "10e", "11", "11l", "11e", "latest":
		return true
	}
	return false
}

// Android-x86 compatibility entries must match the pinned upstream media.
// A filename alone is not enough to identify an installer.
const (
	AndroidOreoK49ISO = "https://sourceforge.net/projects/android-x86/files/Release%208.1/android-x86_64-8.1-r6-k49.iso"
	AndroidPieR2ISO   = "https://sourceforge.net/projects/android-x86/files/Release%209.0/android-x86_64-9.0-r2.iso"
)

func InstallerSource(raw string) string {
	media, _, _ := strings.Cut(strings.TrimSpace(raw), "?")
	return strings.TrimSuffix(media, "/download")
}
