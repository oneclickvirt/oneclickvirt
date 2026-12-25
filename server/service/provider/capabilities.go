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
printf '\nKERNEL='; uname -r 2>/dev/null || true
printf '\nKVM='; if [ -r /dev/kvm ] && [ -w /dev/kvm ]; then echo 1; else echo 0; fi
printf '\nBINDER='; if [ -e /sys/module/binder_linux ] || [ -e /sys/module/binder ]; then echo 1; else echo 0; fi
printf '\nASHMEM='; if [ -e /sys/module/ashmem_linux ] || [ -e /sys/module/ashmem ]; then echo 1; else echo 0; fi
printf '\nPRIV='; if [ "$(id -u 2>/dev/null)" = 0 ]; then echo 1; else echo 0; fi
printf '\nSECCOMP='; if grep -q '^Seccomp:[[:space:]]*0' /proc/self/status 2>/dev/null; then echo 1; elif [ "$(id -u 2>/dev/null)" = 0 ] && { [ -S /var/run/docker.sock ] || [ -S /run/docker.sock ] || [ -S /run/podman/podman.sock ]; }; then echo 1; else echo 0; fi
printf '\nDISK='; df -Pk / 2>/dev/null | awk 'NR==2 {print $4}'
`

// DetectAndUpdateHostCapabilities probes a connected provider and persists
// the result. Agent-reported capabilities are authoritative and are never
// replaced by a later legacy probe.
func DetectAndUpdateHostCapabilities(providerID uint, prov provider.Provider) {
	if prov == nil || global.GetDB() == nil {
		return
	}

	var current providerModel.Provider
	if err := global.GetDB().Select("id, architecture, capabilities").First(&current, providerID).Error; err != nil {
		return
	}
	if capabilitiesSource(current.Capabilities) == "agent" {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	output, err := prov.ExecuteSSHCommand(ctx, hostCapabilitiesProbeCommand)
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
	caps.ObservedAt = time.Now().UTC().Format(time.RFC3339)

	updates := map[string]interface{}{"capabilities": formatHostCapabilitiesProbe(caps)}
	if caps.Architecture != "" && (current.Architecture == "" || utils.NormalizeArchitecture(current.Architecture) != caps.Architecture) {
		updates["architecture"] = caps.Architecture
	}
	if err := global.GetDB().Model(&providerModel.Provider{}).Where("id = ?", providerID).Updates(updates).Error; err != nil {
		global.APP_LOG.Warn("保存宿主能力探测结果失败", zap.Uint("providerID", providerID), zap.Error(err))
	}
}

func capabilitiesSource(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var caps utils.HostCapabilities
	if err := json.Unmarshal([]byte(raw), &caps); err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(caps.Source))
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
	diskKB, _ := strconv.ParseInt(values["DISK"], 10, 64)
	if diskKB < 0 {
		diskKB = 0
	}
	return utils.HostCapabilities{
		Architecture:         arch,
		KernelVersion:        kernel,
		KVMReadableWritable:  toBool("KVM"),
		BinderLinux:          toBool("BINDER"),
		AshmemLinux:          toBool("ASHMEM"),
		PrivilegedContainers: toBool("PRIV"),
		SeccompUnconfined:    toBool("SECCOMP"),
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
