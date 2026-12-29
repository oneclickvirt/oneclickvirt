package proxmox

import (
	"context"
	"net/url"
	"path"
	"strings"
	"time"

	"oneclickvirt/provider"
	"oneclickvirt/utils"
)

// Ignore query parameters and fragments. Signed URLs often contain the
// original referrer or an unrelated OS name in their download token.
func installerMediaPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if u, err := url.Parse(raw); err == nil {
		raw = u.Path
	} else {
		raw = strings.SplitN(strings.SplitN(raw, "?", 2)[0], "#", 2)[0]
	}
	return strings.TrimSuffix(strings.ToLower(raw), "/download")
}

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
	nic, flags, bootOrder string
}

func selectInstallerHardware(raw, storage, macCPU string, legacyVGA, virgl bool) installerHardware {
	media := installerMediaPath(raw)
	switch {
	case isProxmoxMacOSInstallerImageURL(raw):
		return installerHardware{"vmxnet3", macOSMachineFlags(storage, macCPU), "sata1;sata2;sata0"}
	case proxmoxInstallerOSType(raw) == "l26":
		// The new system disk starts empty. Fall through to the DVD once,
		// then prefer the installed bootloader without ejecting the ISO.
		hw := installerHardware{"virtio", " --vga virtio", "sata0;ide2"}
		switch {
		case legacyVGA:
			hw.flags = " --vga std"
		case isBlissInstaller(media):
			if virgl {
				hw.flags = " --vga virtio-gl"
			}
			hw.flags += " --machine q35 --bios ovmf --efidisk0 " + shellSingleQuote(storage+":1,efitype=4m,pre-enrolled-keys=0")
		case strings.Contains(media, "android-x86"):
			hw.flags = " --vga vmware"
		}
		return hw
	case provider.IsWindows11Installer(media):
		return installerHardware{"e1000", " --machine q35 --bios ovmf --efidisk0 " + shellSingleQuote(storage+":1,efitype=4m,pre-enrolled-keys=1") + " --tpmstate0 " + shellSingleQuote(storage+":1,version=v2.0"), "ide2;sata0"}
	case strings.Contains(media, "/windows-virtio/") && strings.HasPrefix(path.Base(media), "virtio_"):
		return installerHardware{"virtio", " --machine q35 --scsihw virtio-scsi-pci --vga virtio", "ide2;sata0"}
	default:
		return installerHardware{"e1000", "", "ide2;sata0"}
	}
}
