package lxd

import (
	"testing"
	"time"

	"oneclickvirt/provider"
)

func TestLXDExecReadyTimeout(t *testing.T) {
	if got := lxdExecReadyTimeout("vm"); got != 1800 {
		t.Fatalf("vm timeout = %d, want 1800", got)
	}
	if got := lxdExecReadyTimeout("container"); got != 30 {
		t.Fatalf("container timeout = %d, want 30", got)
	}
	if got := lxdExecReadyTimeout("vm", 3600); got != 3600 {
		t.Fatalf("overridden VM timeout = %d, want 3600", got)
	}
	if got := lxdExecReadyTimeout("container", 0); got != 30 {
		t.Fatalf("zero override should use container fallback, got %d", got)
	}
}

func TestLXDCreateCommandTimeoutOverride(t *testing.T) {
	config := provider.InstanceConfig{InstanceType: "vm", InstanceInitTimeoutSeconds: 1200}
	if got := lxdCreateCommandTimeout(config); got != 20*time.Minute {
		t.Fatalf("create timeout = %s, want 20m", got)
	}
	config.InstanceInitTimeoutSeconds = 0
	if got := lxdCreateCommandTimeout(config); got != 15*time.Minute {
		t.Fatalf("zero override should preserve VM fallback, got %s", got)
	}
}

func TestLXDStoragePoolArg(t *testing.T) {
	if got := lxdStoragePoolArg(""); got != "default" {
		t.Fatalf("empty pool storage arg = %q", got)
	}
	if got := lxdStoragePoolArg("local"); got != "local" {
		t.Fatalf("custom pool storage arg = %q", got)
	}
}
