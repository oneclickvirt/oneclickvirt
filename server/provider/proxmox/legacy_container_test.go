package proxmox

import (
	"context"
	"strings"
	"testing"

	"oneclickvirt/provider"
)

func TestArchivedPCTFamilyIsNarrowAndCaseInsensitive(t *testing.T) {
	tests := map[string]string{
		"https://github.com/oneclickvirt/pve_lxc_images/releases/download/images/archlinux-base_20171214-1_amd64.tar.gz":        "archlinux",
		"https://github.com/oneclickvirt/pve_lxc_images/releases/download/images/fedora-27-default_20171212_arm64.tar.xz?x=1":   "fedora",
		"https://github.com/oneclickvirt/lxc_amd64_images/releases/download/images/centos-7-default_20190926_amd64.tar.zst":     "centos",
		"https://github.com/oneclickvirt/pve_lxc_images/releases/download/images/ubuntu-16.04-standard_16.04.5-1_amd64.tar.zst": "ubuntu",
		"https://example.org/ubuntu-16.04-standard_16.04-1_amd64.tar.zst":                                                       "",
		"https://github.com/oneclickvirt/pve_lxc_images/releases/download/maintained/ubuntu_24.04_amd64.tar.zst":                "",
		"https://github.com/oneclickvirt/pve_lxc_images/releases/download/images/fedora-40-default_20250101_amd64.tar.xz":       "",
	}
	for url, want := range tests {
		if got := archivedPCTFamily(url); got != want {
			t.Errorf("family(%q)=%q, want %q", url, got, want)
		}
	}
}

func TestResolveContainerTemplatePreservesSelectedRelease(t *testing.T) {
	p := NewProxmoxProvider().(*ProxmoxProvider)
	want := "https://github.com/oneclickvirt/pve_lxc_images/releases/download/images/fedora-27-default_20171212_amd64.tar.xz"
	p.config.Architecture = "amd64"
	ex := &ipv6CommandExecutor{}
	p.sshClient.SetExecutor(ex)
	cfg := &provider.InstanceConfig{Image: "fedora", InstanceType: "container", ImageURL: want}
	if err := p.resolveContainerTemplate(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.ImageURL != want {
		t.Fatalf("URL changed to %q", cfg.ImageURL)
	}
	if got := p.generateRemoteFileName("legacy", want, "amd64"); !strings.HasSuffix(got, ".tar.xz") {
		t.Fatalf("bad cache name %s", got)
	}
}

func TestArchivedContainerSSHUsesOnlyGuestScopedCommands(t *testing.T) {
	p := NewProxmoxProvider().(*ProxmoxProvider)
	ex := &ipv6CommandExecutor{}
	p.sshClient.SetExecutor(ex)
	if err := p.configureArchivedContainerSSH(context.Background(), 101, "fedora"); err != nil {
		t.Fatal(err)
	}
	command := strings.Join(ex.commands, "\n")
	for _, want := range []string{"pct exec 101", "KeyringMode=inherit", "systemctl restart sshd.service"} {
		if !strings.Contains(command, want) {
			t.Fatalf("missing %q in %q", want, command)
		}
	}
	if strings.Contains(command, "systemctl disable") || strings.Contains(command, "privileged") {
		t.Fatal("unsafe workaround")
	}
}

func TestGenerateRemoteFileNameSupportsGzipContainerTemplates(t *testing.T) {
	p := NewProxmoxProvider().(*ProxmoxProvider)
	name := p.generateRemoteFileName("archlinux", "https://example.org/archlinux-base_20171214-1_amd64.tar.gz?download=1", "amd64")
	if !strings.HasSuffix(name, ".tar.gz") {
		t.Fatalf("expected pct-compatible gzip archive, got %q", name)
	}
	if !strings.Contains(name, "_") {
		t.Fatalf("missing stable image identity: %q", name)
	}
}
