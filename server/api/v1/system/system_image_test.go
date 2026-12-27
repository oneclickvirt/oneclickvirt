package system

import (
	"encoding/json"
	systemModel "oneclickvirt/model/system"
	"strings"
	"testing"
)

func TestValidateImageURLQEMUContainerRootfs(t *testing.T) {
	if err := validateImageURL("qemu", "container", "https://example.com/rootfs.tar.xz"); err != nil {
		t.Fatalf("qemu container rootfs tar.xz should be accepted: %v", err)
	}
	if err := validateImageURL("proxmox", "container", "https://download.proxmox.com/images/system/debian-12-standard_12.12-1_amd64.tar.zst"); err != nil {
		t.Fatalf("proxmox official tar.zst container template should be accepted: %v", err)
	}
	if err := validateImageURL("qemu", "container", "https://example.com/docker.tar.gz"); err == nil {
		t.Fatalf("qemu container docker tar.gz should be rejected")
	}
}

func TestValidateImageURLKubeVirtContainerArchive(t *testing.T) {
	if err := validateImageURL("kubevirt", "container", "https://example.com/docker.tar.gz"); err != nil {
		t.Fatalf("kubevirt container tar.gz should be accepted: %v", err)
	}
	if err := validateImageURL("kubevirt", "container", "https://example.com/rootfs.tar.xz"); err == nil {
		t.Fatalf("kubevirt container tar.xz should be rejected")
	}
}

func TestValidateImageURLDockerRuntimeRefs(t *testing.T) {
	for _, url := range []string{
		"docker://spiritlhl/wds:2022",
		"docker://redroid/redroid:12.0.0-latest",
		"docker://dockurr/macos:15",
	} {
		if err := validateImageURL("docker", "container", url); err != nil {
			t.Fatalf("docker runtime ref %q should be accepted: %v", url, err)
		}
	}
	if err := validateImageURL("podman", "container", "docker://spiritlhl/wds:2022"); err == nil {
		t.Fatalf("podman should reject docker runtime refs")
	}
}

func TestValidateImageURLInstallerVMs(t *testing.T) {
	if err := validateImageURL("proxmox", "vm", "https://example.com/windows.iso"); err != nil {
		t.Fatalf("proxmox vm should accept ISO installers: %v", err)
	}
	if err := validateImageURL("proxmox", "vm", "https://example.com/sonoma.iso.7z"); err != nil {
		t.Fatalf("proxmox vm should accept compressed ISO installers: %v", err)
	}
	if err := validateImageURL("lxd", "vm", "https://example.com/windows.iso?token=1"); err != nil {
		t.Fatalf("lxd vm should accept Windows ISO installers: %v", err)
	}
	if err := validateImageURL("incus", "vm", "https://example.com/windows.iso/download"); err != nil {
		t.Fatalf("incus vm should accept Windows ISO installers from redirect-style URLs: %v", err)
	}
	if err := validateImageURL("lxd", "container", "https://example.com/rootfs.iso"); err == nil {
		t.Fatalf("lxd container should not accept ISO installers")
	}
}

func TestPVEGzipRootfs(t *testing.T) {
	if err := validateImageURL("proxmox", "container", "https://github.com/oneclickvirt/pve_lxc_images/releases/download/images/archlinux-base_20171214-1_amd64.tar.gz"); err != nil {
		t.Fatal(err)
	}
	if err := validateImageURL("proxmox", "vm", "https://example.org/rootfs.tar.gz"); err == nil {
		t.Fatal("container archive accepted as VM")
	}
}

func TestBootWarningTracksTheArchiveAndPreservesDescription(t *testing.T) {
	sample := systemModel.SystemImage{Description: "manual note", Architecture: "amd64", InstanceType: "container", ProviderType: "proxmox"}
	const base = "https://github.com/oneclickvirt/pve_lxc_images/releases/download/images/"
	for _, provider := range []string{"proxmox", "qemu"} {
		sample.ProviderType = provider
		for _, filename := range []string{"centos-7-default_20170504_amd64.tar.zst",
			"centos-7-default_20171212_amd64.tar.zst",
			"centos-7-default_20190926_amd64.tar.zst",
			"fedora-24-default_20161207_amd64.tar.xz",
			"opensuse-42.2-default_20170406_amd64.tar.zst",
			"opensuse-42.3-default_20171214_amd64.tar.zst",
			"ubuntu-16.04-standard_16.04-1_amd64.tar.zst",
			"ubuntu-16.04-standard_16.04.5-1_amd64.tar.zst"} {
			sample.URL = base + filename + "?download=1#fragment"
			raw, err := json.Marshal(systemImageResponse(sample))
			if err != nil || !strings.Contains(string(raw), `"bootWarning":"requires_cgroup_v1"`) || !strings.Contains(string(raw), `"description":"manual note"`) {
				t.Fatalf("%s %s: %s (%v)", provider, filename, raw, err)
			}
		}
	}
	for _, filename := range []string{"fedora-36-default_20220622_amd64.tar.xz", "centos-7-default_20261212_amd64.tar.zst", "opensuse-15.6-default_20170406_amd64.tar.zst", "ubuntu-16.04-standard_16.04-1_arm64.tar.zst", "anything?file=centos-7-default_20171212_amd64.tar.zst"} {
		sample.URL = base + filename
		raw, err := json.Marshal(systemImageResponse(sample))
		if err != nil || strings.Contains(string(raw), "bootWarning") {
			t.Fatalf("unexpected warning %s", raw)
		}
	}
	sample.URL = base + "centos-7-default_20171212_amd64.tar.zst"
	for _, change := range []func(*systemModel.SystemImage){
		func(s *systemModel.SystemImage) { s.InstanceType = "vm" },
		func(s *systemModel.SystemImage) { s.ProviderType = "docker" },
		func(s *systemModel.SystemImage) { s.Architecture = "arm64" },
	} {
		img := sample
		change(&img)
		if img.BootWarning() != "" {
			t.Fatal("unrelated image warned")
		}
	}
}
