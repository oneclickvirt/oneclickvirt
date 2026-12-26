package utils

import (
	"os"
	"testing"
)

func TestImageMirrorURLCanonicalPaths(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want string
	}{
		{"pve-kvm", "https://github.com/oneclickvirt/pve_kvm_images/releases/download/images/debian12.qcow2", "https://www.spiritlhl.com/pve/kvm/debian/amd64/debian12.qcow2"},
		{"pve-lxc-arm", "https://github.com/oneclickvirt/lxc_arm_images/releases/download/debian/debian_12_bookworm_arm64_cloud.tar.xz", "https://www.spiritlhl.com/pve/lxc/debian/arm64/debian_12_bookworm_arm64_cloud.tar.xz"},
		{"incus-kvm", "https://github.com/oneclickvirt/incus_images/releases/download/kvm_images/debian_12_bookworm_x86_64_cloud_kvm.zip", "https://www.spiritlhl.com/incus/kvm/debian/amd64/debian_12_bookworm_x86_64_cloud_kvm.zip"},
		{"runtime", "https://github.com/oneclickvirt/docker/releases/download/debian/spiritlhl_debian_arm64.tar.gz", "https://www.spiritlhl.com/runtime/docker/debian/arm64/spiritlhl_debian_arm64.tar.gz"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ImageMirrorURL(tt.url); got != tt.want {
				t.Fatalf("ImageMirrorURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestImageMirrorURLCanBeDisabledAndConfigured(t *testing.T) {
	t.Setenv("ONECLICKVIRT_IMAGE_MIRROR_URL", "https://mirror.example.test/base/")
	if got := ImageMirrorURL("https://github.com/oneclickvirt/kvm_images/releases/download/v2.0/debian12.qcow2"); got != "https://mirror.example.test/base/pve/kvm/debian/amd64/debian12.qcow2" {
		t.Fatalf("configured mirror URL = %q", got)
	}
	t.Setenv("ONECLICKVIRT_IMAGE_MIRROR_DISABLE", "true")
	if got := ImageMirrorURL("https://github.com/oneclickvirt/kvm_images/releases/download/v2.0/debian12.qcow2"); got != "" {
		t.Fatalf("disabled mirror URL = %q", got)
	}
	_ = os.Unsetenv("ONECLICKVIRT_IMAGE_MIRROR_DISABLE")
}

func TestImageDownloadCandidatesPreserveFallbackOrder(t *testing.T) {
	got := ImageDownloadCandidates("https://github.com/oneclickvirt/kvm_images/releases/download/v2.0/debian12.qcow2", "https://cdn.example.test/original", "https://github.com/oneclickvirt/kvm_images/releases/download/v2.0/debian12.qcow2")
	want := []string{
		"https://www.spiritlhl.com/pve/kvm/debian/amd64/debian12.qcow2",
		"https://cdn.example.test/original",
		"https://github.com/oneclickvirt/kvm_images/releases/download/v2.0/debian12.qcow2",
	}
	if len(got) != len(want) {
		t.Fatalf("candidate count = %d, want %d (%v)", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("candidate[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestMacOSPinnedInstallerFallbacks(t *testing.T) {
	t.Setenv("ONECLICKVIRT_IMAGE_MIRROR_URL", "https://mirror.test")
	t.Setenv("ONECLICKVIRT_IMAGE_MIRROR_DISABLE", "")
	for _, name := range []string{"high-sierra", "mojave", "catalina", "big-sur", "monterey", "ventura", "sonoma", "sequoia"} {
		original := macOSReleasePrefix + name + ".iso.7z"
		cdn := "https://cdn.test/" + original
		digest := MacOSInstallerSHA256(original)
		if len(digest) != 64 || MacOSInstallerSHA256(cdn) != digest {
			t.Fatalf("missing LFS digest for %s", name)
		}
		asset := name
		if name == "big-sur" {
			asset = "big%E2%80%91sur"
		}
		got := ImageDownloadCandidates(original, cdn)
		if len(got) != 4 || got[0] != "https://mirror.test/pve/kvm/macos/amd64/"+asset+".iso.7z" || got[1] != "https://cnb.cool/oneclickvirt/template/-/lfs/"+digest || got[2] != cdn || got[3] != original {
			t.Fatalf("unexpected fallback sequence: %q", got)
		}
	}
	for _, u := range []string{macOSReleasePrefix + "unknown.iso.7z", "https://github.com/oneclickvirt/macos/releases/download/staging/sonoma.iso.7z", "https://example.org/sonoma.iso.7z"} {
		if got := ImageDownloadCandidates(u); len(got) != 1 || got[0] != u {
			t.Fatalf("unexpected mapping for %s: %v", u, got)
		}
	}
}
