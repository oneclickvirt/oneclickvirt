package proxmox

import (
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestAndroidInstallerOSType(t *testing.T) {
	for _, raw := range []string{"https://sourceforge.net/projects/blissos-x86/files/Official/BlissOSZenith/FOSS/Generic/Bliss-Zenith-v16.9.6.iso/download", "https://example.test/android-x86_64-9.0-r2-k49.iso"} {
		if !isProxmoxInstallerImageURL(raw) || proxmoxInstallerOSType(raw) != "l26" {
			t.Errorf("unrecognized Android ISO: %s", raw)
		}
	}
}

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

func TestInstallerRunningDistinguishesPausedAndTransientStatuses(t *testing.T) {
	for out, want := range map[string]bool{
		"status: running": true, "status: running\nqmpstatus: running": true,
		"status: running\nqmpstatus: paused": false, "qmpstatus: running\nstatus: stopped": false,
		"qmpstatus: running": false, "status: running-old": false, "status: running\nqmpstatus: io-error": false,
	} {
		if installerVMRunning(out) != want {
			t.Errorf("bad installer status %q", out)
		}
	}
	p := &ProxmoxProvider{}
	if got := p.installerGuestBootTimeout(0); got != 2*time.Minute {
		t.Fatal(got)
	}
	p.kvmUnavailable = true
	if got := p.installerGuestBootTimeout(0); got != 4*time.Minute {
		t.Fatal(got)
	}
	if got := p.installerGuestBootTimeout(179); got != 179*time.Second {
		t.Fatal(got)
	}
}

func TestAndroidVideoCompatibilityIsMediaSpecific(t *testing.T) {
	const base = "https://sourceforge.net/projects/android-x86/files/Release%20"
	for _, tc := range []struct{ url, mode string }{
		{base + "8.1/android-x86_64-8.1-r6.iso/download", "788"},
		{base + "9.0/android-x86_64-9.0-r2.iso/download?mirror=1", "0x343"},
		{base + "9.0/android-x86_64-9.0-r2-k49.iso/download", ""},
		{"https://example.invalid/android-x86_64-8.1-r6.iso", ""},
		{"https://sourceforge.net/projects/blissos-x86/files/Bliss.iso/download", ""},
	} {
		video, ok := androidInstallerVideo(tc.url)
		if ok != (tc.mode != "") || video.mode != tc.mode {
			t.Fatal(tc.url, video)
		}
		if !ok {
			continue
		}
		if len(video.digest) != 64 {
			t.Fatal(video.digest)
		}
		script := video.prepareMenu("/tmp/user's installer.iso", "/tmp/live.iso")
		if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
		for _, part := range []string{"sha256sum < \"$src\"", "command -v xorriso", "maxcpus=1", "HWACCEL=0", "-boot_image any replay", "label livem"} {
			if !strings.Contains(script, part) {
				t.Fatalf("missing %q", part)
			}
		}
	}
}
