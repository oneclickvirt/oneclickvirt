package utils

import (
	"strings"
	"testing"
)

func TestGuestProfileIOSRequiresConfirmedArm64Host(t *testing.T) {
	profile, ok := GuestProfileFor("idroid", "container")
	if !ok {
		t.Fatal("iDroid profile is missing")
	}
	if reason := ValidateGuestProfile(profile, HostCapabilities{}, 0, 0); reason == "" {
		t.Fatal("iDroid must remain hidden when host capabilities are unknown")
	}
	if reason := ValidateGuestProfile(profile, HostCapabilities{
		Architecture:         "amd64",
		PrivilegedContainers: true,
		SeccompUnconfined:    true,
		KernelVersion:        "6.8.0",
	}, 8192, 40960); reason == "" {
		t.Fatal("amd64 must not satisfy the iDroid profile")
	}
	if reason := ValidateGuestProfile(profile, HostCapabilities{
		Architecture:      "aarch64",
		SeccompUnconfined: true,
		KernelVersion:     "6.8.0-1014-azure",
		AvailableDiskMB:   51200,
		TotalCPUCores:     8,
	}, 8192, 40960); reason != "" {
		t.Fatalf("arm64 host should satisfy iDroid profile: %s", reason)
	}
}

func TestGuestProfileLegacyHostRemainsCompatible(t *testing.T) {
	profile, ok := GuestProfileFor("android", "container")
	if !ok {
		t.Fatal("Android container profile is missing")
	}
	if reason := ValidateGuestProfile(profile, HostCapabilities{}, 0, 0); reason != "" {
		t.Fatalf("unknown capabilities should preserve legacy Android compatibility: %s", reason)
	}
}

func TestWindowsContainerRuntimeRequirements(t *testing.T) {
	host := HostCapabilities{Architecture: "amd64", KVMReadableWritable: true}
	for _, tc := range []struct {
		name, url string
		dockurr   bool
	}{
		{"custom", "docker://dockurr/windows:11l?source=mirror", true},
		{"windows-10", "docker://dockurr/windows", true},
		{"windows-dockurr-10l", "", true},
		{"windows-dockurr-11", "docker://spiritlhl/wds:2022", false},
		{"windows-2019", "", false},
		{"custom", "docker://dockurr/windows-helper:11", false},
	} {
		p, ok := GuestProfileForImage("windows", "container", tc.name, tc.url)
		if !ok || p.WebConsole != tc.dockurr || p.NeedPrivileged == tc.dockurr || !p.NeedKVM {
			t.Errorf("%+v: unexpected Windows runtime profile %+v", tc, p)
		}
		for _, node := range []string{"docker", "orbstack"} {
			reason := GuestUnavailableReason(p, node, host, 0, 0)
			if (reason == "") != tc.dockurr {
				t.Errorf("%s %+v: %q", node, tc, reason)
			}
		}
		if reason := ValidateGuestProfile(p, HostCapabilities{Architecture: "amd64", PrivilegedContainers: true}, 0, 0); !strings.Contains(reason, "kvm") {
			t.Errorf("%+v: missing KVM check: %q", tc, reason)
		}
	}
}

func TestGuestProfileAndroidContainerVariants(t *testing.T) {
	redroid, ok := GuestProfileForImage("android", "container", "android-12.0.0-latest", "docker://redroid/redroid:12.0.0-latest")
	if !ok || redroid.Variant != "redroid" || !redroid.NeedBinder || !redroid.NeedPrivileged || redroid.NeedKVM {
		t.Fatalf("unexpected Redroid requirements: %+v, found=%v", redroid, ok)
	}
	redroid64, ok := GuestProfileForImage("android", "container", "android-12.0.0_64only-latest", "docker://redroid/redroid:12.0.0_64only-latest")
	if !ok || redroid64.Variant != "redroid-64only" || redroid64.NeedBinder != redroid.NeedBinder {
		t.Fatalf("unexpected 64-bit-only Redroid requirements: %+v, found=%v", redroid64, ok)
	}
	noARM32 := false
	armHost := HostCapabilities{Architecture: "arm64", BinderLinux: true, PrivilegedContainers: true, ARM32EL0: &noARM32, AvailableDiskMB: 65536}
	if reason := GuestUnavailableReason(redroid, "docker", armHost, 4096, 4); !strings.Contains(reason, "32 位 ARM") {
		t.Fatalf("mixed-ABI ReDroid should explain the missing AArch32 support, got %q", reason)
	}
	if reason := GuestUnavailableReason(redroid64, "docker", armHost, 4096, 4); reason != "" {
		t.Fatalf("64-bit-only ReDroid should work without AArch32, got %q", reason)
	}

	emulator, ok := GuestProfileForImage("android", "container", "android-emulator-emulator_14.0", "docker://budtmo/docker-android:emulator_14.0")
	if !ok || emulator.Variant != "kvm-emulator" || !emulator.NeedKVM || emulator.NeedBinder || emulator.MinCPU != 8 || emulator.MinMemoryMB != 12288 || emulator.MinHostCPU != 8 || emulator.MinHostMemoryMB != 12288 || emulator.MinDiskMB != 16384 {
		t.Fatalf("unexpected Android emulator requirements: %+v, found=%v", emulator, ok)
	}

	if reason := ValidateGuestProfile(emulator, HostCapabilities{
		Architecture:        "amd64",
		KVMReadableWritable: true,
		AvailableDiskMB:     32768,
	}, 12288, 16384); reason != "" {
		t.Fatalf("host satisfying Android emulator requirements was rejected: %s", reason)
	}
}

func TestGuestProfileResourceRequirements(t *testing.T) {
	profile, ok := GuestProfileFor("ios", "container")
	if !ok {
		t.Fatal("iOS profile is missing")
	}
	if profile.MinCPU != 0 || profile.MinMemoryMB != 8192 || profile.MinDiskMB != 40960 || profile.MinKernelVersion != "5.13" {
		t.Fatalf("unexpected iDroid resource requirements: %+v", profile)
	}
	if profile, ok := GuestProfileFor("idroid", "container"); !ok || profile.OSType != "ios" {
		t.Fatalf("idroid alias must resolve to ios profile: %+v, %v", profile, ok)
	}
}

func TestGuestProfileIOSKernelVersionGate(t *testing.T) {
	profile, _ := GuestProfileFor("ios", "container")
	base := HostCapabilities{
		Architecture:      "arm64",
		SeccompUnconfined: true,
		AvailableDiskMB:   51200,
		TotalCPUCores:     8,
	}
	for _, tc := range []struct {
		name        string
		kernel      string
		wantAllowed bool
	}{
		{name: "minimum exact", kernel: "5.13", wantAllowed: true},
		{name: "vendor suffix", kernel: "5.13.0-android12", wantAllowed: true},
		{name: "newer kernel", kernel: "6.8.0-1014-azure", wantAllowed: true},
		{name: "older kernel", kernel: "5.12.19", wantAllowed: false},
		{name: "unknown kernel", kernel: "", wantAllowed: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caps := base
			caps.KernelVersion = tc.kernel
			allowed := ValidateGuestProfile(profile, caps, 8192, 40960) == ""
			if allowed != tc.wantAllowed {
				t.Fatalf("kernel %q allowed = %v, want %v", tc.kernel, allowed, tc.wantAllowed)
			}
		})
	}
}

func TestGuestProfileIOSResourceThresholds(t *testing.T) {
	profile, _ := GuestProfileFor("ios", "container")
	caps := HostCapabilities{Architecture: "arm64", KernelVersion: "6.8.0", SeccompUnconfined: true, AvailableDiskMB: 51200}
	if reason := ValidateGuestProfile(profile, caps, 8191, 40960); reason == "" {
		t.Fatal("iDroid must reject memory below its profile minimum")
	}
	if reason := ValidateGuestProfile(profile, caps, 8192, 40959); reason == "" {
		t.Fatal("iDroid must reject disk below its profile minimum")
	}
	if reason := ValidateGuestProfile(profile, caps, 8192, 40960); reason != "" {
		t.Fatalf("minimum valid resource values should pass: %s", reason)
	}
}

func TestGuestProfileContainerChecksAvailableHostDisk(t *testing.T) {
	profile, ok := GuestProfileFor("ios", "container")
	if !ok {
		t.Fatal("iDroid profile is missing")
	}
	caps := HostCapabilities{
		Architecture:      "arm64",
		KernelVersion:     "6.8.0",
		SeccompUnconfined: true,
		AvailableDiskMB:   45000,
	}
	if reason := ValidateGuestProfile(profile, caps, 8192, 40960); reason != "" {
		t.Fatalf("available host disk above the request should pass: %s", reason)
	}
	if reason := ValidateGuestProfile(profile, caps, 8192, 46000); reason == "" {
		t.Fatal("container request larger than the probed free disk must fail")
	}
	caps.AvailableDiskMB = 0
	if reason := ValidateGuestProfile(profile, caps, 8192, 40960); reason == "" {
		t.Fatal("iDroid must fail closed when host free disk is unknown")
	}
}

func TestGuestProfileMacOSContainerRequiresDockerHostCapabilities(t *testing.T) {
	profile, ok := GuestProfileFor("macos", "container")
	if !ok {
		t.Fatal("Docker macOS profile is missing")
	}
	if !profile.NeedKVM || profile.NeedPrivileged || !profile.WebConsole || profile.MinCPU != 6 || profile.MinMemoryMB != 6144 || profile.MinDiskMB != 51200 {
		t.Fatalf("unexpected Docker macOS requirements: %+v", profile)
	}

	validHost := HostCapabilities{
		Architecture:         "amd64",
		KVMReadableWritable:  true,
		PrivilegedContainers: true,
		AvailableDiskMB:      65536,
	}
	if reason := ValidateGuestProfile(profile, validHost, 6144, 51200); reason != "" {
		t.Fatalf("host satisfying Docker macOS requirements was rejected: %s", reason)
	}

	noKVM := validHost
	noKVM.KVMReadableWritable = false
	if reason := ValidateGuestProfile(profile, noKVM, 6144, 51200); reason == "" {
		t.Fatal("Docker macOS must reject a host without readable and writable /dev/kvm")
	}

	noPrivileged := validHost
	noPrivileged.PrivilegedContainers = false
	if reason := ValidateGuestProfile(profile, noPrivileged, 6144, 51200); reason != "" {
		t.Fatalf("Dockurr only requires named devices and NET_ADMIN, got %s", reason)
	}

	if reason := ValidateGuestProfile(profile, validHost, 6143, 51200); reason == "" {
		t.Fatal("Docker macOS must reject memory below 6 GB")
	}
	if reason := ValidateGuestProfile(profile, validHost, 6144, 51199); reason == "" {
		t.Fatal("Docker macOS must reject disk below 50 GB")
	}
}

func TestRedroid16SharedMemory(t *testing.T) {
	yes, no := true, false
	host := HostCapabilities{Architecture: "arm64", BinderLinux: true, PrivilegedContainers: true, ARM32EL0: &no, AshmemLinux: true}
	for _, tag := range []string{"16.0.0-latest", "16.0.0_64only-latest"} {
		image, ok := GuestProfileForImage("android", "container", "custom", "docker://redroid/redroid:"+tag+"?local=1")
		byName, _ := GuestProfileForImage("android", "container", "android-"+tag, "")
		if !ok || !image.NeedAshmemCompat || image.Variant != byName.Variant {
			t.Fatalf("wrong profile for %s", tag)
		}
		host.ARM32EL0 = &yes
		for _, value := range []*bool{nil, &no, &yes} {
			host.AshmemCompat = value
			reason := ValidateGuestProfile(image, host, 4096, 16384)
			if (reason == "") != (value == &yes) || (reason != "" && !strings.Contains(reason, "ashmem")) {
				t.Errorf("ashmem %v: %s", value, reason)
			}
		}
		host.ARM32EL0 = &no
		if (ValidateGuestProfile(image, host, 4096, 16384) == "") != strings.Contains(tag, "_64only") {
			t.Fatal("AArch32 requirement lost")
		}
	}
	for _, url := range []string{"docker://redroid/redroid:15.0.0_64only-latest", "docker://another/redroid:16.0.0-latest"} {
		p, _ := GuestProfileForImage("android", "container", "android-16.0.0-latest", url)
		if p.NeedAshmemCompat {
			t.Fatal("incorrect gate for " + url)
		}
	}
}

func TestGuestProviderMatrixAndTimeouts(t *testing.T) {
	x86 := HostCapabilities{Architecture: "amd64", KernelVersion: "6.1", BinderLinux: true, PrivilegedContainers: true, KVMReadableWritable: true, SeccompUnconfined: true, TotalMemoryMB: 16384, AvailableDiskMB: 65536}
	yes := true
	x86.AshmemCompat = &yes
	arm := x86
	arm.Architecture = "aarch64"
	for _, node := range []string{"pve", "proxmox", "qemu", "kubevirt", "docker", "orbstack", "podman", "containerd", "lxd", "incus"} {
		for _, p := range GuestProfiles() {
			if p.OSType == "linux" {
				continue
			}
			caps := x86
			if p.OSType == "ios" {
				caps = arm
			}
			want := node == "docker" || node == "orbstack"
			if p.InstanceType == "vm" {
				want = node == "proxmox" || node == "pve" || (p.OSType == "windows" && (node == "lxd" || node == "incus" || node == "qemu" || node == "kubevirt"))
			}
			reason := GuestUnavailableReason(p, node, caps, 8192, 8)
			if (reason == "") != want {
				t.Errorf("%s %s %s: %q", node, p.OSType, p.InstanceType, reason)
			}
			if got := GetCreateTaskTimeoutForImage(node, p.InstanceType, p.OSType, ""); got != p.CreateTimeoutSeconds || got <= 0 {
				t.Errorf("unexpected timeout %d for %s", got, p.OSType)
			}
		}
	}
	ios, _ := GuestProfileFor("ios", "container")
	unknownMemory := arm
	unknownMemory.TotalMemoryMB = 0
	for _, mem := range []int64{0, 8191} {
		if GuestUnavailableReason(ios, "docker", unknownMemory, mem, 8) == "" {
			t.Fatal("iDroid requires confirmed memory")
		}
	}
	arm.TotalMemoryMB = 16384
	if reason := GuestUnavailableReason(ios, "docker", arm, 0, 8); reason != "" {
		t.Fatal(reason)
	}
}

func TestGuestProfileRejectsUnderProvisionedAndroidEmulatorHost(t *testing.T) {
	profile, ok := GuestProfileForImage("android", "container", "android-emulator-emulator_14.0", "docker://budtmo/docker-android:emulator_14.0")
	if !ok {
		t.Fatal("emulator profile missing")
	}
	if profile.MinCPU != 8 || profile.MinHostCPU != 8 || profile.MinHostMemoryMB != 12288 {
		t.Fatalf("unsafe emulator minima: %+v", profile)
	}
	caps := HostCapabilities{Architecture: "amd64", KVMReadableWritable: true, TotalCPUCores: 2, TotalMemoryMB: 4096, AvailableDiskMB: 65536}
	if reason := GuestUnavailableReason(profile, "docker", caps, 4096, 2); reason == "" {
		t.Fatal("2 CPU/4 GiB host must hide the Android 14 emulator")
	}
	caps.TotalCPUCores = 8
	caps.TotalMemoryMB = 12288
	if reason := GuestUnavailableReason(profile, "docker", caps, 12288, 8); reason != "" {
		t.Fatalf("a qualified host was rejected: %s", reason)
	}
}

func TestStockXPInstallerRestrictions(t *testing.T) {
	const cd = "zh-hans_windows_xp_professional_with_service_pack_3_x86_cd_vl_x14-74070.iso"
	for _, kind := range []string{"lxd", "incus"} {
		for _, raw := range []string{cd, "https://mirror.test/windows/" + strings.ToUpper(cd) + "/download?ref=1"} {
			if reason := InstallerUnavailableReason(kind, "", raw); !strings.Contains(reason, "WIM") {
				t.Fatalf("%s %s: %q", kind, raw, reason)
			}
		}
	}
	for _, raw := range []string{"windows.iso?ref=" + cd, "virtio_" + cd, cd + ".qcow2", "windows_xp_custom.iso"} {
		if IsStockXPInstaller(raw) || InstallerUnavailableReason("incus", "6.0", raw) != "" {
			t.Fatalf("misidentified %s", raw)
		}
	}
}

func TestLegacyPVEMediaRestrictions(t *testing.T) {
	for _, tc := range []struct {
		kind, version, url, want string
	}{
		{"pve", "5.4-15", "https://example.org/windows%2011.ISO?linux", "PVE 5"},
		{"proxmox", "pve-manager/5.4-15/d0ec33c6", "macos.iso.7z", "OpenCore"},
		{"pve", "5.4-15", "Windows11.qcow2", ""},
		{"pve", "6.4-15", "https://example.org/windows%2011.ISO?linux", "TPM"},
		{"proxmoxve", "pve-manager/6.4-15/abc", "https://example.org/macos/sonoma.iso.7z/download", "OpenCore"},
		{"proxmox", "6.4-15", "https://example.org/windows_server_2022.iso?Windows_11", ""},
		{"proxmox", "6.4-15", "https://example.org/Windows11.qcow2", ""},
		{"proxmox", "7.4-20", "windows_11.iso", ""},
		{"proxmox", "", "macos.iso", ""},
		{"incus", "6.4", "macos.iso", ""},
	} {
		if got := InstallerUnavailableReason(tc.kind, tc.version, tc.url); (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%+v: %q", tc, got)
		}
	}
}
