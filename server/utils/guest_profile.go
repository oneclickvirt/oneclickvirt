package utils

import (
	"strconv"
	"strings"
)

// GuestProfile describes the host capabilities required by a guest image.
// Zero-valued host capabilities represent an older agent or an unknown probe.
type GuestProfile struct {
	OSType                string   `json:"osType"`
	InstanceType          string   `json:"instanceType"`
	Variant               string   `json:"variant,omitempty"`
	GuestArchitectures    []string `json:"guestArchitectures"`
	NeedKVM               bool     `json:"needKvm"`
	NeedBinder            bool     `json:"needBinder"`
	NeedPrivileged        bool     `json:"needPrivileged"`
	NeedSeccompUnconfined bool     `json:"needSeccompUnconfined"`
	MinCPU                int      `json:"minCpu"`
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
	KernelVersion        string `json:"kernelVersion,omitempty"`
	KVMReadableWritable  bool   `json:"kvmReadableWritable,omitempty"`
	BinderLinux          bool   `json:"binderLinux,omitempty"`
	AshmemLinux          bool   `json:"ashmemLinux,omitempty"`
	PrivilegedContainers bool   `json:"privilegedContainers,omitempty"`
	SeccompUnconfined    bool   `json:"seccompUnconfined,omitempty"`
	AvailableDiskMB      int64  `json:"availableDiskMB,omitempty"`
	Source               string `json:"source,omitempty"`
	ObservedAt           string `json:"observedAt,omitempty"`
}

// GuestProfiles is the single source of truth exposed to the UI and used by
// creation validation. Existing Linux and Windows profiles stay permissive.
func GuestProfiles() []GuestProfile {
	return []GuestProfile{
		{OSType: "linux", InstanceType: "container", GuestArchitectures: []string{"amd64", "arm64", "s390x"}},
		{OSType: "linux", InstanceType: "vm", GuestArchitectures: []string{"amd64", "arm64", "s390x"}, NeedKVM: true},
		{OSType: "windows", InstanceType: "container", GuestArchitectures: []string{"amd64", "arm64"}, NeedKVM: true, NeedPrivileged: true},
		{OSType: "windows", InstanceType: "vm", GuestArchitectures: []string{"amd64", "arm64"}, NeedKVM: true, MinCPU: 2, MinMemoryMB: 4096, MinDiskMB: 32768},
		{OSType: "android", InstanceType: "container", Variant: "redroid", GuestArchitectures: []string{"amd64", "arm64"}, NeedBinder: true, NeedPrivileged: true, WebConsole: true},
		{OSType: "android", InstanceType: "container", Variant: "kvm-emulator", GuestArchitectures: []string{"amd64"}, NeedKVM: true, MinCPU: 2, MinMemoryMB: 4096, MinDiskMB: 16384, WebConsole: true},
		{OSType: "android", InstanceType: "vm", GuestArchitectures: []string{"amd64", "arm64"}, NeedKVM: true, MinCPU: 2, MinMemoryMB: 4096, MinDiskMB: 16384, WebConsole: true},
		{OSType: "macos", InstanceType: "container", GuestArchitectures: []string{"amd64"}, NeedKVM: true, NeedPrivileged: true, MinCPU: 6, MinMemoryMB: 6144, MinDiskMB: 51200},
		{OSType: "macos", InstanceType: "vm", GuestArchitectures: []string{"amd64"}, NeedKVM: true, MinCPU: 6, MinMemoryMB: 6144, MinDiskMB: 51200},
		{OSType: "ios", InstanceType: "container", GuestArchitectures: []string{"arm64"}, NeedSeccompUnconfined: true, MinMemoryMB: 8192, MinDiskMB: 40960, MinKernelVersion: "5.13", RequiresKnownHost: true, WebConsole: true},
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
	identity := strings.ToLower(strings.TrimSpace(imageName + " " + imageURL))
	variant := ""
	if osType == "android" && instanceType == "container" {
		if strings.Contains(identity, "budtmo/docker-android") || strings.Contains(identity, "android-emulator-") {
			variant = "kvm-emulator"
		} else {
			variant = "redroid"
		}
	}
	for _, profile := range GuestProfiles() {
		if profile.OSType == osType && profile.InstanceType == instanceType && (variant == "" || profile.Variant == variant) {
			return profile, true
		}
	}
	return GuestProfile{}, false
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
		return "宿主未启用 binder_linux"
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
