package proxmox

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
	if selectInstallerHardware("macos.iso", "local", "", installerOptions{}).bootOrder != "sata1;sata0;sata2" || selectInstallerHardware("windows.iso", "local", "", installerOptions{}).bootOrder != "sata0;ide2" {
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

func TestAndroidCompatibilityMenuPreservesConfirmationAndBootPath(t *testing.T) {
	for _, dependency := range []string{"python3", "gzip", "sha256sum", "awk"} {
		if _, err := exec.LookPath(dependency); err != nil {
			t.Skipf("%s unavailable", dependency)
		}
	}
	// Exercise the actual menu transformation and pin check without needing
	// a multi-gigabyte ISO, privileged mounts or guest executables in CI.
	const fakeISO = `#!/bin/sh
set -eu
case "$*" in
  *"-extract /isolinux/isolinux.cfg"*) printf 'label livem\nlabel install\nlabel auto_install\n' > "$7";;
  *"-extract /install.img"*) printf '070701\n%s\nend' "$ASSIGNMENT" | gzip > "$7";;
  *"-outdev "*)
    cat "$6" > "$4"
    if [ "$8" = -map ]; then gzip -dc "$9" >> "$4"; fi;;
  *) exit 1;;
esac
`
	const assignment = `[ -n "$VESA" ] && vga=" vga=788 modeset=0"`
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ASSIGNMENT", assignment)
	if err := os.WriteFile(filepath.Join(dir, "xorriso"), []byte(fakeISO), 0755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "original 'disk.iso")
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(src, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("pinned")
	for _, mode := range []string{"788", "0x343"} {
		dst := filepath.Join(dir, mode+".iso")
		v := androidVideoMode{fmt.Sprintf("%x", sha256.Sum256([]byte("pinned"))), mode}
		run := func() ([]byte, error) { return exec.Command("sh", "-c", v.prepareMenu(src, dst)).CombinedOutput() }
		if out, err := run(); err != nil || strings.TrimSpace(string(out)) != "ready" {
			t.Fatalf("menu %s: %s %v", mode, out, err)
		}
		b, err := os.ReadFile(dst)
		if err != nil {
			t.Fatal(err)
		}
		menu := string(b)
		live, rest, found := strings.Cut(menu, "label ocvinstall")
		install, _, original := strings.Cut(rest, "label livem\nlabel install\nlabel auto_install")
		if !found || !original || !strings.HasPrefix(live, "label ocvvesa") || strings.Contains(live, "AUTO_INSTALL") ||
			!strings.Contains(live, "vga="+mode) || !strings.Contains(install, "AUTO_INSTALL=0 VESA=1") ||
			strings.Contains(install, "vga=") || strings.Contains(menu, "AUTO_INSTALL=force") {
			t.Fatal(menu)
		}
		if (mode == "0x343") != strings.Contains(menu, `vga=" vga=0x343"`) || strings.Contains(menu, assignment) {
			t.Fatal(menu)
		}
		write("not pinned")
		if out, err := run(); err != nil || len(out) != 0 {
			t.Fatal("stale cache selected for different media", string(out), err)
		}
		write("pinned")
		if mode == "0x343" {
			t.Setenv("ASSIGNMENT", "unknown")
			if err := os.WriteFile(dst, []byte("damaged"), 0600); err != nil {
				t.Fatal(err)
			}
			if out, err := run(); err == nil || !strings.Contains(string(out), "unexpected Android-x86") {
				t.Fatal("unexpected layout accepted", string(out), err)
			}
		}
	}
}

func TestVMBootArgs(t *testing.T) {
	for _, tc := range []struct{ version, order, want string }{
		{"5.4-15", "scsi0", "--boot c"},
		{"pve-manager/5.4-15/d0ec33c6", "sata0;ide2", "--boot cd --bootdisk sata0"},
		{"5.4-15", "ide2;sata0", "--boot dc --bootdisk sata0"},
		{"6.4-15", "sata0;ide2", "--boot 'order=sata0;ide2'"},
		{"9.3.1", "sata1;sata0;sata2", "--boot 'order=sata1;sata0;sata2'"},
		{"unknown", "scsi0", "--boot 'order=scsi0'"},
	} {
		if got := vmBootArgs(tc.version, tc.order); got != tc.want {
			t.Errorf("%s %s: got %q, want %q", tc.version, tc.order, got, tc.want)
		}
	}
}

func TestInstallerTargetByPVEVersion(t *testing.T) {
	for _, version := range []string{"5.4-15", "6.4-15", "7.4-20", "8.4.21", "9.3.1", "unknown"} {
		legacy := version == "5.4-15" || version == "6.4-15"
		for _, img := range []string{"windows_11.iso", "macos.iso.7z"} {
			if _, _, err := installerTarget(img, version); (err != nil) != legacy {
				t.Fatalf("%s %s: %v", version, img, err)
			}
		}
		osType, _, err := installerTarget("windows_server_2022.iso", version)
		if err != nil || (osType == "win10") != legacy {
			t.Fatalf("%s: %s %v", version, osType, err)
		}
		const media = "Bliss-v16.9.7.iso"
		osType, opts, err := installerTarget(media, version)
		if err != nil || osType != "l26" || opts.legacyEFI != legacy {
			t.Fatalf("%s: %s %+v %v", version, osType, opts, err)
		}
		opts.virgl = true
		flags := selectInstallerHardware(media, "local", "", opts).flags
		if !strings.Contains(flags, "--bios ovmf") || strings.Contains(flags, "efitype=") == legacy ||
			strings.Contains(flags, "virtio-gl") == legacy || (legacy && !strings.Contains(flags, "--efidisk0 'local:1'")) {
			t.Fatal(version, flags)
		}
	}
}

func TestInstallerMediaHardware(t *testing.T) {
	for _, tc := range []struct {
		name, url          string
		legacy, gl         bool
		ostype, nic, order string
		flags              []string
	}{
		{"pie", "https://example.org/android-x86_64-9.0-r2.iso/download?x=macos", false, false, "l26", "virtio", "sata0;ide2", []string{"--vga vmware"}},
		{"nested VESA", "https://example.org/android-x86_64-8.1-r6.iso", true, false, "l26", "virtio", "sata0;ide2", []string{"--vga std"}},
		{"no GPU", "https://example.org/Bliss-Go-v15.9.1.iso/download", false, false, "l26", "virtio", "sata0;ide2", []string{"--machine q35", "--bios ovmf", "--efidisk0 'local-lvm:1,efitype=4m,pre-enrolled-keys=0'", "--vga virtio "}},
		{"rendering verified", "https://example.org/blissos-x86/Bliss-Zenith-v16.9.6.iso", false, true, "l26", "virtio", "sata0;ide2", []string{"--vga virtio-gl", "--bios ovmf"}},
		{"virtio drivers", "https://example.org/windows-virtio/virtio_zh-cn_windows_server_2022_updated.iso", false, false, "win11", "virtio", "sata0;ide2", []string{"--machine q35", "--vga virtio"}},
		{"standard Windows", "https://example.org/windows_11.iso?mirror=android-x86", false, false, "win11", "e1000", "sata0;ide2", []string{"--machine q35", "--bios ovmf", "pre-enrolled-keys=1", "--tpmstate0 'local-lvm:1,version=v2.0'"}},
		{"stock installer", "https://example.org/debian.iso?token=macos&from=blissos", false, false, "other", "e1000", "ide2;sata0", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hw := selectInstallerHardware(tc.url, "local-lvm", "", installerOptions{legacyVGA: tc.legacy, virgl: tc.gl})
			if !isProxmoxInstallerImageURL(tc.url) || proxmoxInstallerOSType(tc.url) != tc.ostype || hw.nic != tc.nic || hw.bootOrder != tc.order || (tc.flags == nil && hw.flags != "") {
				t.Fatalf("unexpected installer hardware: %+v", hw)
			}
			for _, flag := range tc.flags {
				if !strings.Contains(hw.flags, flag) {
					t.Fatalf("expected %q in %q", flag, hw.flags)
				}
			}
		})
	}
	if out, err := exec.Command("sh", "-n", "-c", blissGLProbe).CombinedOutput(); err != nil {
		t.Fatalf("%s %v", out, err)
	}
	for _, raw := range []string{"https://example.org/disk.qcow2?image=android.iso", "https://example.org/windows.iso.sha256", "https://example.org/windows.iso.partial"} {
		if isProxmoxInstallerImageURL(raw) {
			t.Fatalf("not an installer: %s", raw)
		}
	}
}

func TestMacOSCPUFeaturesFollowHost(t *testing.T) {
	amd := macOSCPUOptions("vendor_id  : AuthenticAMD\nflags : sse4_2 avx aes constant_tsc xsave")
	if !strings.Contains(amd, "Penryn") || !strings.Contains(amd, "+sse4.2,+avx,+aes,+xsave,check") || strings.Contains(amd, "invtsc") || strings.Contains(amd, "avx2") {
		t.Fatal(amd)
	}
	intel := macOSCPUOptions("vendor_id : GenuineIntel\nflags : invtsc avx")
	if !strings.HasPrefix(intel, "-cpu host,") || !strings.HasSuffix(intel, ",+invtsc") || strings.Contains(macOSCPUOptions(""), "+invtsc") {
		t.Fatal(intel)
	}
}
