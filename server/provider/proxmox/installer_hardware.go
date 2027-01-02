package proxmox

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"

	"oneclickvirt/provider"
	"oneclickvirt/utils"
)

func installerMediaPath(raw string) string { return utils.InstallerMediaPath(raw) }

func isBlissInstaller(media string) bool {
	name := path.Base(media)
	return strings.Contains(media, "blissos") || strings.HasPrefix(name, "bliss-v") ||
		strings.HasPrefix(name, "bliss-go-v") || strings.HasPrefix(name, "bliss-zenith-v") ||
		strings.HasPrefix(name, "bliss-surface-v")
}

// Probe the actual headless rendering path without attaching a guest disk,
// networking or a PVE VMID. Missing dependencies leave VirtIO as the default.
const blissGLProbe = `test -c /dev/dri/renderD128 && test -r /dev/dri/renderD128 && test -w /dev/dri/renderD128 || exit 1
qm help create --verbose 2>&1 | grep -qw virtio-gl || exit 1
printf 'quit\n' | timeout 5 kvm -no-user-config -nodefaults -S -machine q35,accel=kvm -m 64 -display egl-headless -device virtio-vga-gl -monitor stdio >/dev/null 2>&1 && echo gl-ready`

func (p *ProxmoxProvider) canUseBlissGL(ctx context.Context) bool {
	out, err := utils.ExecuteShellCommandTimeoutContext(ctx, p.sshClient, blissGLProbe, 10*time.Second)
	return err == nil && strings.TrimSpace(out) == "gl-ready"
}

type installerHardware struct {
	nic, flags, disk, bootOrder string
}

// PVE 5.4 and 6.4 support Q35 and OVMF but their qm schemas predate efitype,
// tpmstate0, the win11 OS hint and import-from on disk arguments.
type installerOptions struct {
	legacyVGA, virgl, legacyEFI bool
}

func installerTarget(raw, version string) (string, installerOptions, error) {
	major := utils.PVEMajorVersion(version)
	opts := installerOptions{legacyEFI: major == 5 || major == 6}
	if reason := utils.InstallerUnavailableReason("proxmox", version, raw); reason != "" {
		return "", opts, errors.New(reason)
	}
	osType := proxmoxInstallerOSType(raw)
	if opts.legacyEFI && osType == "win11" {
		// Server 2022 can use the previous Windows guest hint.
		osType = "win10"
	}
	return osType, opts, nil
}

func selectInstallerHardware(raw, storage, macCPU string, opts installerOptions) installerHardware {
	media := installerMediaPath(raw)
	ostype := proxmoxInstallerOSType(raw)
	hw := installerHardware{nic: "e1000", disk: "sata0", bootOrder: "sata0;ide2"}
	switch {
	case isProxmoxMacOSInstallerImageURL(raw):
		hw.nic, hw.flags, hw.bootOrder = "vmxnet3", macOSMachineFlags(storage, macCPU), "sata1;sata0;sata2"
	case ostype == "wxp":
		// The SP3 text-mode installer has PIIX IDE but no AHCI driver.
		// NETRTSNT.INF includes the emulated RTL8139 adapter.
		hw.nic, hw.disk, hw.bootOrder = "rtl8139", "ide0", "ide0;ide2"
	case ostype == "l26":
		// The new system disk starts empty. Fall through to the DVD once,
		// then prefer the installed bootloader without ejecting the ISO.
		hw.nic, hw.flags = "virtio", " --vga virtio"
		switch {
		case opts.legacyVGA:
			hw.flags = " --vga std"
		case isBlissInstaller(media):
			if opts.virgl && !opts.legacyEFI {
				hw.flags = " --vga virtio-gl"
			}
			efi := storage + ":1"
			if !opts.legacyEFI {
				efi += ",efitype=4m,pre-enrolled-keys=0"
			}
			hw.flags += " --machine q35 --bios ovmf --efidisk0 " + shellSingleQuote(efi)
		case strings.Contains(media, "android-x86"):
			hw.flags = " --vga vmware"
		}
	case provider.IsWindows11Installer(media):
		hw.flags = " --machine q35 --bios ovmf --efidisk0 " + shellSingleQuote(storage+":1,efitype=4m,pre-enrolled-keys=1") + " --tpmstate0 " + shellSingleQuote(storage+":1,version=v2.0")
	case strings.Contains(media, "/windows-virtio/") && strings.HasPrefix(path.Base(media), "virtio_"):
		hw.nic, hw.flags = "virtio", " --machine q35 --scsihw virtio-scsi-pci --vga virtio"
	case !strings.HasPrefix(ostype, "win"):
		hw.bootOrder = "ide2;sata0"
	}
	return hw
}

// Only request optional CPUID features exposed by this host. Nested KVM
// frequently exposes constant_tsc but cannot provide invariant TSC to guests.
func macOSCPUOptions(cpuInfo string) string {
	cpu := "host"
	flags := make(map[string]bool)
	for _, line := range strings.Split(cpuInfo, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "vendor_id":
			if strings.TrimSpace(value) == "AuthenticAMD" {
				cpu = "Penryn"
			}
		case "flags":
			for _, feature := range strings.Fields(value) {
				flags[feature] = true
			}
		}
	}
	options := "-cpu " + cpu + ",kvm=on,vendor=GenuineIntel,+kvm_pv_unhalt,+kvm_pv_eoi,+hypervisor"
	if flags["invtsc"] {
		options += ",+invtsc"
	}
	if cpu == "Penryn" {
		for _, flag := range []string{"ssse3", "sse4_2", "popcnt", "avx", "avx2", "aes", "fma", "bmi1", "bmi2", "xsave", "xsaveopt"} {
			if flags[flag] {
				options += ",+" + strings.ReplaceAll(flag, "_", ".")
			}
		}
		options += ",check"
	}
	return options
}
