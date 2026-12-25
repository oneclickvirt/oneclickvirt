package utils

import "testing"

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

func TestGuestProfileAndroidContainerVariants(t *testing.T) {
	redroid, ok := GuestProfileForImage("android", "container", "android-12.0.0-latest", "docker://redroid/redroid:12.0.0-latest")
	if !ok || redroid.Variant != "redroid" || !redroid.NeedBinder || !redroid.NeedPrivileged || redroid.NeedKVM {
		t.Fatalf("unexpected Redroid requirements: %+v, found=%v", redroid, ok)
	}

	emulator, ok := GuestProfileForImage("android", "container", "android-emulator-emulator_14.0", "docker://budtmo/docker-android:emulator_14.0")
	if !ok || emulator.Variant != "kvm-emulator" || !emulator.NeedKVM || emulator.NeedBinder || emulator.MinMemoryMB != 4096 || emulator.MinDiskMB != 16384 {
		t.Fatalf("unexpected Android emulator requirements: %+v, found=%v", emulator, ok)
	}

	if reason := ValidateGuestProfile(emulator, HostCapabilities{
		Architecture:        "amd64",
		KVMReadableWritable: true,
		AvailableDiskMB:     32768,
	}, 4096, 16384); reason != "" {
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
	if !profile.NeedKVM || !profile.NeedPrivileged || profile.MinCPU != 6 || profile.MinMemoryMB != 6144 || profile.MinDiskMB != 51200 {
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
	if reason := ValidateGuestProfile(profile, noPrivileged, 6144, 51200); reason == "" {
		t.Fatal("Docker macOS must reject a host without privileged container support")
	}

	if reason := ValidateGuestProfile(profile, validHost, 6143, 51200); reason == "" {
		t.Fatal("Docker macOS must reject memory below 6 GB")
	}
	if reason := ValidateGuestProfile(profile, validHost, 6144, 51199); reason == "" {
		t.Fatal("Docker macOS must reject disk below 50 GB")
	}
}
