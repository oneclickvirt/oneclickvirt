package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"oneclickvirt/global"
	providerModel "oneclickvirt/model/provider"
	"oneclickvirt/provider"
	"oneclickvirt/utils"

	"go.uber.org/zap"
)

// hostCapabilitiesProbeCommand is intentionally POSIX and emits a small,
// line-oriented payload. It works with both SSH and the legacy Agent shell
// transport, so old agents can still be upgraded from the controller side.
const hostCapabilitiesProbeCommand = `printf 'ARCH='; uname -m 2>/dev/null || true
printf '\nCPU='; nproc 2>/dev/null || true
printf '\nKERNEL='; uname -r 2>/dev/null || true
case "$(uname -m)" in
  aarch64|arm64)
    if mode=$(LC_ALL=C setarch linux32 uname -m 2>&1); then
      case "$mode" in armv*l) printf '\nARM32_EL0=1\n';; esac
    else
      case "$mode" in *personality*"Invalid argument"*) printf '\nARM32_EL0=0\n';; esac
    fi
    ;;
esac
printf '\nKVM='; if [ -r /dev/kvm ] && [ -w /dev/kvm ]; then echo 1; else echo 0; fi
printf '\nBINDER='
if grep -qw binder /proc/filesystems 2>/dev/null; then
  echo 1
elif [ -e /sys/module/binder_linux ] || [ -e /sys/module/binder ] || grep -Eq '^(# CONFIG_ANDROID_BINDERFS is not set|CONFIG_ANDROID_BINDERFS=n)$' "/boot/config-$(uname -r)" 2>/dev/null; then
  echo 0
elif [ "$(id -u)" = 0 ] && modprobe -n binder_linux >/dev/null 2>&1; then
  echo 1
else
  echo 0
fi
printf '\nASHMEM='; if [ -e /sys/module/ashmem_linux ] || [ -e /sys/module/ashmem ]; then echo 1; else echo 0; fi
if [ -c /dev/ashmem ]; then
  printf '\nASHMEM_COMPAT=1\n'
elif command -v python3 >/dev/null 2>&1; then
  python3 -I -S -c '
import errno, fcntl, os
try:
    fd = os.memfd_create("ocv-ashmem", os.MFD_CLOEXEC | os.MFD_ALLOW_SEALING)
    os.ftruncate(fd, 4096)
    fcntl.fcntl(fd, fcntl.F_ADD_SEALS, 0x10)
    print("ASHMEM_COMPAT=" + str(int(fcntl.ioctl(fd, 0x7704, 0) == 4096)))
except OSError as e:
    if e.errno in (errno.ENOTTY, errno.EINVAL, errno.ENOSYS):
        print("ASHMEM_COMPAT=0")
' 2>/dev/null || true
fi
printf '\nPRIV='; if [ "$(id -u 2>/dev/null)" = 0 ]; then echo 1; else echo 0; fi
printf '\nSECCOMP='; if grep -q '^Seccomp:[[:space:]]*0' /proc/self/status 2>/dev/null; then echo 1; elif [ "$(id -u 2>/dev/null)" = 0 ] && { [ -S /var/run/docker.sock ] || [ -S /run/docker.sock ] || [ -S /run/podman/podman.sock ]; }; then echo 1; else echo 0; fi
printf '\nMEMORY='; awk '/^MemTotal:/ {print $2}' /proc/meminfo 2>/dev/null
printf '\nDISK='; df -Pk / 2>/dev/null | awk 'NR==2 {print $4}'
`

// The root disk remains the fallback when the daemon lives outside the
// current mount namespace. The final iDroid check runs on its actual volume.
const dockerDiskProbe = `
if root=$(timeout 3 docker info --format '{{.DockerRootDir}}' 2>/dev/null); then
    case "$root" in
        /*)
            if [ -d "$root/volumes" ]; then root="$root/volumes"; fi
            if [ -d "$root" ]; then
                df -Pk "$root" 2>/dev/null | awk 'NR==2 && $4 ~ /^[0-9]+$/ {print "DISK=" $4}'
            fi
            ;;
    esac
fi
`

func usesDockerStorage(kind string) bool {
	return kind == "docker" || kind == "orbstack"
}

// AgentCapabilities normalizes complete info frames. A missing capability
// requires a remote probe, while a reported false is a valid result.
func AgentCapabilities(raw json.RawMessage, now time.Time, providerType string) string {
	var c utils.HostCapabilities
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &c) != nil || json.Unmarshal(raw, &fields) != nil {
		return ""
	}
	for _, key := range []string{"kvmReadableWritable", "binderLinux", "privilegedContainers", "seccompUnconfined", "availableDiskMB", "totalMemoryMB", "totalCpuCores"} {
		if v := fields[key]; len(v) == 0 || string(v) == "null" {
			return ""
		}
	}
	if usesDockerStorage(providerType) {
		var dockerMB *int64
		if json.Unmarshal(fields["dockerVolumeAvailableMB"], &dockerMB) != nil || dockerMB == nil || *dockerMB < 0 {
			// Older agents only measured /. Let the legacy probe inspect Docker.
			return ""
		}
		c.AvailableDiskMB = *dockerMB
	}
	// Pre-0.4.6 agents only checked the module. Re-probe a positive
	// claim unless this frame also confirms per-instance binderfs. Older
	// ARM64 frames likewise need a remote check for AArch32 EL0.
	if c.BinderLinux {
		var fs *bool
		if json.Unmarshal(fields["binderFS"], &fs) != nil || fs == nil {
			return ""
		}
		c.BinderLinux = *fs
	}
	c.Architecture = utils.NormalizeArchitecture(c.Architecture)
	// Agents before 0.4.7 cannot distinguish a mixed-ABI ReDroid host
	// from a 64-bit-only one. A present null means the probe was inconclusive.
	if c.Architecture == "arm64" && c.BinderLinux && c.ARM32EL0 == nil {
		return ""
	}
	if c.BinderLinux && c.AshmemCompat == nil {
		return ""
	}
	c.KernelVersion = strings.TrimSpace(c.KernelVersion)
	if c.Architecture == "" || c.KernelVersion == "" || c.AvailableDiskMB < 0 || c.TotalMemoryMB <= 0 || c.TotalCPUCores <= 0 {
		return ""
	}
	c.Source = "agent"
	c.ObservedAt = now.UTC().Format(time.RFC3339Nano)
	return formatHostCapabilitiesProbe(c)
}

// A fresh agent frame takes precedence unless the newly connected agent
// explicitly lacks capability support.
func DetectAndUpdateHostCapabilities(providerID uint, prov provider.Provider) {
	probeHostCapabilities(providerID, prov, false)
}

func ProbeLegacyAgent(providerID uint, prov provider.Provider) {
	probeHostCapabilities(providerID, prov, true)
}

func probeHostCapabilities(providerID uint, prov provider.Provider, legacy bool) {
	db := global.GetDB()
	if prov == nil || db == nil {
		return
	}
	var current providerModel.Provider
	if err := db.Select("id, type, architecture, capabilities, connection_type").First(&current, providerID).Error; err != nil {
		return
	}
	var saved utils.HostCapabilities
	if !legacy && current.ConnectionType == "agent" && json.Unmarshal([]byte(current.Capabilities), &saved) == nil && saved.Source == "agent" {
		observed, err := time.Parse(time.RFC3339Nano, saved.ObservedAt)
		if age := time.Since(observed); err == nil && age >= 0 && age < 5*time.Minute {
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	command := hostCapabilitiesProbeCommand
	if usesDockerStorage(current.Type) {
		command += dockerDiskProbe
	}
	output, err := prov.ExecuteSSHCommand(ctx, command)
	if err != nil {
		global.APP_LOG.Debug("宿主能力远程探测失败", zap.Uint("providerID", providerID), zap.Error(err))
		return
	}
	caps, ok := parseHostCapabilitiesProbe(output)
	if !ok {
		global.APP_LOG.Debug("宿主能力远程探测返回格式无效", zap.Uint("providerID", providerID))
		return
	}
	caps.Source = "remote-probe"
	caps.ObservedAt = time.Now().UTC().Format(time.RFC3339Nano)

	updates := map[string]interface{}{"capabilities": formatHostCapabilitiesProbe(caps)}
	if caps.Architecture != "" && (current.Architecture == "" || utils.NormalizeArchitecture(current.Architecture) != caps.Architecture) {
		updates["architecture"] = caps.Architecture
	}
	// Do not let a slow remote response replace a newer report.
	if err := db.Model(&providerModel.Provider{}).Where("id = ? AND connection_type = ? AND COALESCE(CAST(capabilities AS CHAR), '') = ?", providerID, current.ConnectionType, current.Capabilities).Updates(updates).Error; err != nil {
		global.APP_LOG.Warn("保存宿主能力探测结果失败", zap.Uint("providerID", providerID), zap.Error(err))
	}
}

func parseHostCapabilitiesProbe(output string) (utils.HostCapabilities, bool) {
	values := make(map[string]string)
	for _, line := range strings.Split(output, "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if found {
			values[strings.ToUpper(strings.TrimSpace(key))] = strings.TrimSpace(value)
		}
	}
	arch := utils.NormalizeArchitecture(values["ARCH"])
	kernel := values["KERNEL"]
	if arch == "" || kernel == "" {
		return utils.HostCapabilities{}, false
	}
	toBool := func(key string) bool { return values[key] == "1" || strings.EqualFold(values[key], "true") }
	var arm32EL0 *bool
	var ashmemCompat *bool
	if values["ASHMEM_COMPAT"] == "0" || values["ASHMEM_COMPAT"] == "1" {
		available := toBool("ASHMEM_COMPAT")
		ashmemCompat = &available
	}
	if arch == "arm64" && (values["ARM32_EL0"] == "0" || values["ARM32_EL0"] == "1") {
		available := toBool("ARM32_EL0")
		arm32EL0 = &available
	}
	memoryKB, _ := strconv.ParseInt(values["MEMORY"], 10, 64)
	cpuCores, _ := strconv.Atoi(values["CPU"])
	diskKB, _ := strconv.ParseInt(values["DISK"], 10, 64)
	if diskKB < 0 {
		diskKB = 0
	}
	return utils.HostCapabilities{
		Architecture:         arch,
		KernelVersion:        kernel,
		KVMReadableWritable:  toBool("KVM"),
		BinderLinux:          toBool("BINDER"),
		ARM32EL0:             arm32EL0,
		AshmemLinux:          toBool("ASHMEM"),
		AshmemCompat:         ashmemCompat,
		PrivilegedContainers: toBool("PRIV"),
		SeccompUnconfined:    toBool("SECCOMP"),
		TotalMemoryMB:        max(memoryKB, 0) / 1024,
		TotalCPUCores:        max(cpuCores, 0),
		AvailableDiskMB:      diskKB / 1024,
	}, true
}

func formatHostCapabilitiesProbe(caps utils.HostCapabilities) string {
	b, err := json.Marshal(caps)
	if err != nil {
		return fmt.Sprintf("%+v", caps)
	}
	return string(b)
}
