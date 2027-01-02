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
		{base + "8.1/android-x86_64-8.1-r6-k49.iso/download?mirror=1", "788"},
		{"https://example.invalid/android-x86_64-8.1-r6-k49.iso", ""},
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
		script := video.prepareMenu("/tmp/user's installer.iso", "/tmp/live.iso", false)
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
	const base = "https://sourceforge.net/projects/android-x86/files/Release%20"
	for _, release := range []string{"8.1/android-x86_64-8.1-r6.iso", "8.1/android-x86_64-8.1-r6-k49.iso", "9.0/android-x86_64-9.0-r2.iso"} {
		v, ok := androidInstallerVideo(base + release + "/download")
		if !ok {
			t.Fatal(release)
		}
		mode := v.mode
		skipWizard := strings.HasSuffix(release, "-k49.iso")
		if skipWizard && v.digest != "44790d7275b1a8707625285b6b2a4a7f4b06e3659a6424c9ea7e5aca2face2bb" {
			t.Fatal("unexpected Oreo K49 pin", v.digest)
		}
		dst := filepath.Join(dir, v.menuName(false))
		// Substitute only the source digest for the miniature ISO fixture.
		script := strings.Replace(v.prepareMenu(src, dst, false), v.digest, fmt.Sprintf("%x", sha256.Sum256([]byte("pinned"))), 1)
		run := func() ([]byte, error) {
			return exec.Command("sh", "-c", script).CombinedOutput()
		}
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
		for _, entry := range []string{live, install} {
			if strings.Contains(entry, " SETUPWIZARD=0 ") != skipWizard || strings.Contains(entry, "No setup wizard") != skipWizard {
				t.Fatal(release, entry)
			}
		}
		if !strings.Contains(install, "Erase disk after confirmation") {
			t.Fatal(install)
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

func TestPieManagedNetworkInit(t *testing.T) {
	const upstream = "https://sourceforge.net/projects/android-x86/files/Release%20"
	pie, _ := androidInstallerVideo(upstream + "9.0/android-x86_64-9.0-r2.iso")
	oreo, _ := androidInstallerVideo(upstream + "8.1/android-x86_64-8.1-r6.iso")
	if !strings.HasSuffix(pie.menuName(true), "-v5-nat.iso") || !strings.HasSuffix(pie.menuName(false), "-v2.iso") || oreo.menuName(true) != oreo.menuName(false) {
		t.Fatal("wrong ISO cache identity")
	}
	for _, tc := range []struct {
		v             androidVideoMode
		managed, seed bool
	}{{pie, true, true}, {pie, false, false}, {oreo, true, false}, {oreo, false, false}} {
		script := tc.v.prepareMenu("in.iso", "out.iso", tc.managed)
		if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
		for _, needle := range []string{"wizard=' SETUPWIZARD=0'", "nr_cpus=1 VIRT_WIFI=0 OCV_NET=1", "ocvnet.bin", "ro.adb.secure=1", "-map \"$work/initrd.img\" /initrd.img"} {
			if strings.Contains(script, needle) != tc.seed {
				t.Fatal(tc, needle)
			}
		}
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	// Reconstruct one small newc entry. Check the next header, alignment,
	// first-boot guard and refusal to patch ambiguous or modified scripts.
	test := `
body = b"#!/bin/busybox sh\nmount_data\npost_detect\nexit 0\n"
def archive(body):
    fields = (0, 0o100750, 0, 0, 1, 0, len(body), 0, 0, 0, 0, 5, 0)
    return (b"070701" + b"".join(b"%08x" % n for n in fields) + b"init\0\0" +
            body + bytes(-len(body) % 4) + b"070701next")
new = patch(archive(body))
size = int(new[54:62],16)
assert new[116:116+size] == body.replace(b"post_detect\n", b"post_detect\n"+seed)
assert new[116+((size+3)&~3):].rstrip(b"\0") == b"070701next"
assert b'[ ! -e data/misc ]' in seed and b"ro,nodev,nosuid,noexec" in seed
assert b"stat -t /iso/ocvnet.bin" in seed and b"stat -c" not in seed
for invalid in (archive(body*2), archive(body.replace(b"post_detect", b"other")), archive(body)[:128], b'bad'):
    try:
        patch(invalid)
    except ValueError:
        continue
    raise AssertionError("invalid init accepted")
sys.stdout.buffer.write(new[116:116+size])
`
	fixture := "__name__='test'\n" + pieNetworkInit + "\n" + test
	out, err := exec.Command("python3", "-IS", "-c", fixture).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	if out, err := exec.Command("sh", "-n", "-c", string(out)).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}

func TestVMBootArgs(t *testing.T) {
	for _, tc := range []struct{ version, order, want string }{
		{"5.4-15", "scsi0", "--boot c"},
		{"pve-manager/5.4-15/d0ec33c6", "sata0;ide2", "--boot cd --bootdisk sata0"},
		{"5.4-15", "ide2;sata0", "--boot dc --bootdisk sata0"},
		{"5.4-15", "ide0;ide2", "--boot cd --bootdisk ide0"},
		{"6.4-15", "ide0;ide2", "--boot 'order=ide0;ide2'"},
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

func TestStockXPInstallerHardware(t *testing.T) {
	const iso = "https://download.testip.xyz/windows/zh-hans_windows_xp_professional_with_service_pack_3_x86_cd_vl_x14-74070.iso"
	for _, version := range []string{"5.4-15", "6.4-15", "7.4-20", "8.4.1", "9.3.1"} {
		raw := iso + "?ref=windows_11"
		kind, opts, err := installerTarget(raw, version)
		hw := selectInstallerHardware(raw, "local", "", opts)
		if err != nil || kind != "wxp" || hw.disk != "ide0" || hw.nic != "rtl8139" ||
			hw.bootOrder != "ide0;ide2" || hw.flags != "" || supportsWindowsNetworkMedia(raw) {
			t.Fatalf("XP on %s: %s %+v %v", version, kind, hw, err)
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
		{"Windows 7", "https://download.testip.xyz/windows/cn_windows_7_professional_with_sp1_vl_build_x64_dvd_u_677816.iso", false, false, "win10", "e1000", "sata0;ide2", nil},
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
			if !isProxmoxInstallerImageURL(tc.url) || proxmoxInstallerOSType(tc.url) != tc.ostype || hw.nic != tc.nic || hw.disk != "sata0" || hw.bootOrder != tc.order || (tc.flags == nil && hw.flags != "") {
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

const bliss16Base = "https://sourceforge.net/projects/blissos-x86/files/Official/BlissOS16/"
const bliss16FOSS = bliss16Base + "FOSS/Generic/Bliss-v16.9.7-x86_64-OFFICIAL-foss-20241011.iso"

func TestBlissEFIVerifiedMedia(t *testing.T) {
	cache := make(map[string]bool)
	for raw, want := range map[string]string{
		bliss16FOSS: "735cb962ec6bd92b62eb82a812831a38d79a0dfdf12b7973d2d0f7ab001ba68e",
		bliss16Base + "Gapps/Generic/Bliss-v16.9.7-x86_64-OFFICIAL-gapps-20241011.iso": "17137711fb42236640ac6fe4421fcb3bd15710065fcf75c20807c018f42e3751",
		bliss16Base + "FOSS/Go/Bliss-Go-v16.9.7-x86_64-OFFICIAL-foss-20241011.iso":     "1074f02c4c171d11a6f820a95ec3fccf939412ff1b6528f58e4a560e30923cca",
	} {
		if blissEFIDigest(raw) != want || blissEFIDigest(raw+"/download?mirror=1") != want || cache[want[:16]] {
			t.Fatalf("wrong digest or cache collision for %s", raw)
		}
		cache[want[:16]] = true
	}
	for _, raw := range []string{strings.Replace(bliss16FOSS, "FOSS", "Gapps", 1), bliss16FOSS + ".other",
		strings.Replace(bliss16FOSS, "20241011", "20241012", 1), "https://mirror.test/?url=" + bliss16FOSS,
		bliss16Base + "Gapps/Go/Bliss-Go-v16.9.7-x86_64-OFFICIAL-gapps-20241012.iso"} {
		if blissEFIDigest(raw) != "" {
			t.Fatalf("unverified media selected: %s", raw)
		}
	}
}

func TestBlissEFIAutoAnswerAndRecoveryMenu(t *testing.T) {
	for _, dep := range []string{"python3", "gzip", "sha256sum"} {
		if _, err := exec.LookPath(dep); err != nil {
			t.Skipf("%s unavailable", dep)
		}
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	const fake = `#!/bin/sh
set -eu
case "$*" in
 *"-extract /install.img"*)
   printf '070701\nconfirm\n%s\nextra\n%s\nsize\n%s\nend' "$CASE" "$INSTALLER" "$SIZES" | gzip > "$7"
   printf '%s\n' 'add_entry "$live" quiet' 'add_entry "Installation" INSTALL=1' 'add_entry "Auto" AUTO_INSTALL=0' 'add_entry "Update" AUTO_INSTALL=update' > "${10}"
   printf '070701\n%s\nruntime\n%s\n' "$PROMPT" "$RUNTIME" | gzip > "${13}";;
 *"-outdev "*)
   gzip -dc "$6" > "$4"
   cat "$9" >> "$4"
   gzip -dc "${12}" >> "$4";;
 *) exit 1;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "xorriso"), []byte(fake), 0755); err != nil {
		t.Fatal(err)
	}
	src, dst := filepath.Join(dir, "user's disk.iso"), filepath.Join(dir, "fixed.iso")
	if err := os.WriteFile(src, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(pin string) ([]byte, error) {
		return exec.Command("sh", "-c", prepareBlissEFI(src, dst, pin)).CombinedOutput()
	}
	const choice = "\t\t\t*Grub2*)\n\t\t\t\tinstall_grub_efi $1"
	t.Setenv("CASE", choice)
	const sizes = `	# Get the current size of the file
	final_size=$(wc -c < "$reference_file")
	current_size=$(wc -c < "$existing_file")

	# Calculate the remaining size to reach the final size`
	t.Setenv("SIZES", sizes)
	const extra = `	# Create boot entry for shim in nvram
	# Check if the entry has been created, if not, it may due to the efivar got full
	# Remove all /sys/firmware/efi/efivars/dump-* and run the command again
label
		dialog --backtitle "$BACK_TITLE" --title " Question " --nook --nocancel --inputbox \
			"\nWould you like to customize the formatted drive name ?` + " \n" + `\n\nYou can change it here or press Enter to skip:" 10 63 "$INSTALL_LABEL" 2> /tmp/install_drive_name
ota
	## Ask if user want to prepare for delta update
	## If NTFS is chosen, automatically choose no
	if [ "$(blkid /dev/$1 | grep "ntfs")" ]; then
finish
	[ -n "$VESA" ] || runit="Run $OS_TITLE"
	dialog --backtitle "$BACK_TITLE" --clear --title ' Congratulations! ' \`
	t.Setenv("INSTALLER", extra)
	t.Setenv("RUNTIME", `if [ -d system/apex/com.android.runtime.debug ]; then
	ln -s ../android/system/apex/com.android.runtime.debug /apex/com.android.runtime
elif [ -d system/apex/com.android.runtime.release ]; then
	ln -s ../android/system/apex/com.android.runtime.release /apex/com.android.runtime
elif [ -d system/apex/com.android.runtime ]; then
	ln -s ../android/system/apex/com.android.runtime /apex/com.android.runtime
fi`)
	t.Setenv("PROMPT", `if [ -n "$AUTO_INSTALL" ]; then
	echo -n "This will replace all operating-systems on this device with a read-only version of this OS. Are you sure you want to continue (y/n)? "
	read answer
	if [ "$answer" != "${answer#[Yy]}" ] ;then
		echo "Booting in Live Mode instead"
	else
		echo "Starting Installer"
		INSTALL=1
	fi
fi`)
	pin := fmt.Sprintf("%x", sha256.Sum256([]byte("original")))
	if out, err := run(pin); err != nil || strings.TrimSpace(string(out)) != "ready" {
		t.Fatalf("Bliss EFI preparation: %s %v", out, err)
	}
	b, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	payload, menu, found := strings.Cut(string(b), "end")
	menu, prompt, hasPrompt := strings.Cut(menu, "070701\n")
	prompt, runtimeLink, hasLink := strings.Cut(prompt, "runtime\n")
	if !found || !hasPrompt || !hasLink || len(payload) != len("070701\nconfirm\n"+choice+"\nextra\n"+extra+"\nsize\n"+sizes+"\n") ||
		!strings.Contains(payload, "1|*Grub2*)") || strings.Contains(menu, "AUTO_INSTALL=force") ||
		!strings.Contains(menu, "(hd0,gpt2)/android-2024-10-11/system.img") ||
		!strings.Contains(menu, "SRC=/android-2024-10-11") ||
		!strings.Contains(menu, "fi\nadd_entry \"$live\" quiet\nadd_entry \"Quick Install (erase disk, no OTA)\" AUTO_INSTALL=ocv efi=noruntime\n") ||
		!strings.HasSuffix(menu, "INSTALL=1 efi=noruntime\nadd_entry \"Auto\" AUTO_INSTALL=0 efi=noruntime\nadd_entry \"Update\" AUTO_INSTALL=update efi=noruntime\n") {
		t.Fatal(string(b))
	}
	_, snippets, _ := strings.Cut(payload, "extra\n")
	fallback, snippets, _ := strings.Cut(snippets, "label\n")
	label, snippets, _ := strings.Cut(snippets, "ota\n")
	ota, snippets, _ := strings.Cut(snippets, "finish\n")
	finish, _, _ := strings.Cut(snippets, "size\n")
	testBlissBootFiles(t, dir, fallback, runtimeLink)
	testBlissQuickInstall(t, dir, label, ota, finish)
	_, measure, ok := strings.Cut(payload, "size\n")
	if !ok || strings.Count(measure, "stat -c %s") != 2 {
		t.Fatal("missing OTA measurements", measure)
	}
	for _, stat := range []string{`stat() { case "$3" in ref) echo 4294967296;; *) echo 4718592000;; esac; }`, "stat() { return 1; }"} {
		cmd := exec.Command("sh", "-c", stat+`
reference_file=ref
existing_file=sys
printf 'abc' > ref
printf 'abcde' > sys
`+measure+`printf '%s %s' "$final_size" "$current_size"`)
		cmd.Dir = dir
		want := "4294967296 4718592000"
		if strings.Contains(stat, "return 1") {
			want = "3 5"
		}
		if out, err := cmd.CombinedOutput(); err != nil || strings.Join(strings.Fields(string(out)), " ") != want {
			t.Fatalf("OTA file sizes: %q %v, want %s", out, err, want)
		}
	}
	// The second run gets only exported variables, exactly as with cttyhack.
	if err := os.WriteFile(filepath.Join(dir, "init"), []byte(prompt+`printf 'state=%s,%s,%s' "$AUTO_INSTALL" "$INSTALL" "$answer"`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"0", "ocv"} {
		for _, answer := range []string{"Y\n", "y\n", "n\n", "N\n", "\n", "yes\n", "1\n", " y\n", "y", ""} {
			cmd := exec.Command("sh", "-c", "unset HAS_CTTY INSTALL answer\nexport AUTO_INSTALL="+mode+"\n"+prompt+"exec env HAS_CTTY=Yes sh ./init")
			cmd.Dir = dir
			cmd.Stdin = strings.NewReader(answer)
			out, err := cmd.CombinedOutput()
			want := "state=,,"
			if answer == "y\n" || answer == "Y\n" {
				want = "state=" + mode + ",1,"
			}
			if err != nil || strings.Count(string(out), "(y/n)") != 1 || !strings.HasSuffix(string(out), want) {
				t.Fatalf("confirmation %q: %q %v", answer, out, err)
			}
		}
	}
	if out, err := run(blissEFIDigest(bliss16FOSS)); err != nil || len(out) != 0 {
		t.Fatal("reused derivative for an unverified source", string(out), err)
	}
	t.Setenv("CASE", choice+choice)
	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	if out, err := run(pin); err == nil || !strings.Contains(string(out), "unexpected Bliss EFI installer") {
		t.Fatal("ambiguous patch applied", string(out), err)
	}
	if b, err := os.ReadFile(src); err != nil || string(b) != "original" {
		t.Fatal("input modified")
	}
}

func testBlissBootFiles(t *testing.T, dir, fallback, runtimeLink string) {
	t.Helper()
	// Run the generated snippets with both roots inside the fixture.
	fallback = strings.ReplaceAll(fallback, "/efi/EFI", "efi/EFI")
	runtimeLink = strings.ReplaceAll(runtimeLink, " /apex/", " apex/")
	runtimeLink = strings.ReplaceAll(runtimeLink, " /android/", " android/")
	cmd := exec.Command("sh", "-ec", `
efi=64 efidir=/EFI/BlissOS grubefi=grubx64.efi
mkdir -p efi/EFI/BlissOS
echo grub > efi/EFI/BlissOS/grubx64.efi
add_boot() {
`+fallback+`
}
add_boot
test "$(cat efi/EFI/BOOT/BOOTX64.EFI)" = grub
echo existing > efi/EFI/BOOT/BOOTX64.EFI
add_boot
test "$(cat efi/EFI/BOOT/BOOTX64.EFI)" = existing
unset INSTALL
mkdir -p android/apex apex android/system/apex/com.android.runtime.release
ln -s android/system system
`+runtimeLink+`
test -d apex/com.android.runtime
test -d android/apex/com.android.runtime
test "$(readlink android/apex/com.android.runtime)" = ../system/apex/com.android.runtime.release
`)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Bliss EFI or runtime link: %v %s", err, out)
	}
}

func testBlissQuickInstall(t *testing.T, dir, label, ota, finish string) {
	t.Helper()
	label = strings.ReplaceAll(label, "/tmp/install_drive_name", "label.txt")
	for _, mode := range []string{"ocv", "0", "update", ""} {
		cmd := exec.Command("sh", "-c", `
AUTO_INSTALL=$1 INSTALL_LABEL=BlissOS
dialog() { echo selected >&2; }
blkid() { echo ext4; }
rebooting() { echo reboot; exit 0; }
`+label+`
cat label.txt
`+ota+`
echo single
else
echo choose
fi
`+finish+`--menu done 2>/dev/null
echo menu
`, "sh", mode)
		cmd.Dir = dir
		want := "selected\nchoose\nmenu\n"
		if mode == "ocv" {
			want = "BlissOS\nsingle\nreboot\n"
		}
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != want {
			t.Fatalf("AUTO_INSTALL=%q: %v %q, want %q", mode, err, out, want)
		}
	}
}
