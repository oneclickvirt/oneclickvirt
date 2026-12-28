package proxmox

import (
	"testing"
	"time"

	"oneclickvirt/provider"
)

func TestProxmoxImageLifecycleTimeoutDefaultsAndOverrides(t *testing.T) {
	config := provider.InstanceConfig{InstanceType: "vm"}
	if got := proxmoxImageImportTimeout(config, "https://images.example/blissos.iso.7z"); got != 8*time.Hour {
		t.Fatalf("installer image import fallback = %s, want 8h", got)
	}
	if got := proxmoxImageImportTimeout(config, "https://images.example/debian.qcow2"); got != 30*time.Minute {
		t.Fatalf("qcow2 image import fallback = %s, want 30m", got)
	}

	config.ImageImportTimeoutSeconds = 45 * 60
	if got := proxmoxImageImportTimeout(config, "https://images.example/blissos.iso.7z"); got != 45*time.Minute {
		t.Fatalf("installer image import override = %s, want 45m", got)
	}

	if got := proxmoxInstanceInitTimeout(provider.InstanceConfig{InstanceType: "vm"}); got != 10*time.Minute {
		t.Fatalf("instance init fallback = %s, want 10m", got)
	}
	if got := proxmoxInstanceInitTimeout(provider.InstanceConfig{InstanceType: "vm", InstanceInitTimeoutSeconds: 1200}); got != 20*time.Minute {
		t.Fatalf("instance init override = %s, want 20m", got)
	}
}
