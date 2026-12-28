package vmcli

import (
	"context"
	"testing"
	"time"

	rootProvider "oneclickvirt/provider"
)

type vmcliTimeoutCaptureExecutor struct {
	vmcliDiscoveryExecutor
	timeout time.Duration
}

func (e *vmcliTimeoutCaptureExecutor) ExecuteWithTimeout(_ string, timeout time.Duration) (string, error) {
	e.timeout = timeout
	return "", nil
}

func TestVMCLICreateUsesImageInitOverrideAndKeepsProviderDefault(t *testing.T) {
	for _, test := range []struct {
		name     string
		override int
		want     time.Duration
	}{
		{name: "provider default", want: 20 * time.Minute},
		{name: "image override", override: 1800, want: 30 * time.Minute},
	} {
		t.Run(test.name, func(t *testing.T) {
			executor := &vmcliTimeoutCaptureExecutor{}
			p := &Provider{spec: VirtualBoxSpec(), executor: executor, connected: true}
			config := rootProvider.InstanceConfig{Name: "guest", InstanceType: "vm", InstanceInitTimeoutSeconds: test.override}
			started := time.Now()
			if err := p.CreateInstanceWithProgress(context.Background(), config, nil); err != nil {
				t.Fatal(err)
			}
			if executor.timeout > test.want || executor.timeout < test.want-time.Since(started) {
				t.Fatalf("VMCLI create timeout = %s, want %s", executor.timeout, test.want)
			}
		})
	}
}
