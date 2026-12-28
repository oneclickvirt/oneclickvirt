package vmware

import (
	"testing"
	"time"

	"oneclickvirt/provider"
)

func TestVMwareCloneTimeoutUsesImageOverrideAndProviderDefault(t *testing.T) {
	if got := vmwareCloneTimeout(provider.InstanceConfig{}); got != 20*time.Minute {
		t.Fatalf("clone fallback = %s, want 20m", got)
	}
	if got := vmwareCloneTimeout(provider.InstanceConfig{InstanceInitTimeoutSeconds: 2700}); got != 45*time.Minute {
		t.Fatalf("clone override = %s, want 45m", got)
	}
	if got := vmwareCloneTimeout(provider.InstanceConfig{InstanceInitTimeoutSeconds: 172801}); got != 20*time.Minute {
		t.Fatalf("invalid clone override = %s, want provider fallback 20m", got)
	}
}
