package proxmox

import (
	"strings"
	"testing"
)

func TestMacOSInstallerImageDetection(t *testing.T) {
	for _, url := range []string{
		"https://github.com/oneclickvirt/macos/releases/download/images/sonoma.iso.7z",
		"https://example.test/mac-os.iso",
	} {
		if !isProxmoxMacOSInstallerImageURL(url) {
			t.Fatalf("%q should be detected as macOS installer", url)
		}
	}
	if isProxmoxMacOSInstallerImageURL("https://example.test/android-x86.iso") {
		t.Fatal("Android installer must not be detected as macOS")
	}
}

func TestMacOSInstallerBootOrderAndMachine(t *testing.T) {
	flags := macOSMachineFlags("local-lvm", "-cpu host,kvm=on,vendor=GenuineIntel")
	for _, part := range []string{"--machine q35", "--bios ovmf", "--efidisk0", "local-lvm:1", "pre-enrolled-keys=0", "-device isa-applesmc", "vendor=GenuineIntel", "--balloon 0", "-cpu host,kvm=on"} {
		if !strings.Contains(flags, part) {
			t.Fatalf("missing %s in %s", part, flags)
		}
	}
	if !strings.Contains(installerBootCommand(101, true), "'order=sata1;sata2;sata0'") || !strings.Contains(installerBootCommand(101, false), "'order=ide2;sata0'") {
		t.Fatal("wrong firmware boot order")
	}
	media, err := macOSInstallerMediaCommand(101, "local-lvm", "/var/lib/vz/template/iso/sonoma.iso")
	if err != nil || !strings.Contains(media, "--sata1 'local-lvm:0,import-from="+openCorePath+"'") || strings.Contains(media, "cache=unsafe") ||
		!strings.Contains(media, "local:iso/sonoma.iso,media=cdrom") || !strings.Contains(media, "local-lvm:0,import-from=/var/lib/vz/template/iso/sonoma.iso") {
		t.Fatalf("unexpected disk import: %s (%v)", media, err)
	}
	for _, path := range []string{"/root/other.iso", "/var/lib/vz/template/iso/../bad.iso", "/var/lib/vz/template/iso/mac,cache=unsafe.iso"} {
		if _, err := macOSInstallerMediaCommand(101, "local-lvm", path); err == nil {
			t.Fatalf("unsafe import path accepted: %q", path)
		}
	}
	if len(openCoreDigest) != 64 || !strings.HasSuffix(openCoreURL, "/EFI/opencore.iso") {
		t.Fatal("invalid EFI source pin")
	}
}
