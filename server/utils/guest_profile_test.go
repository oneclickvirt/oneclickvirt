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
