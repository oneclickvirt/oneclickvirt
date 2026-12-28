package task

import (
	"context"
	"errors"
	"testing"
	"time"

	providerModel "oneclickvirt/model/provider"
)

type resetBootFixture struct {
	states         []string
	starts, probes int
}

func (p *resetBootFixture) GetInstance(context.Context, string) (*providerModel.ProviderInstance, error) {
	state := p.states[min(len(p.states)-1, p.probes)]
	p.probes++
	return &providerModel.ProviderInstance{Status: state}, nil
}
func (p *resetBootFixture) StartInstance(context.Context, string) error { p.starts++; return nil }
func TestResetBootOverrideIsALimitAndDoesNotReplayStart(t *testing.T) {
	if resetBootTimeout("qemu", 0) != 120*time.Second || resetBootTimeout("proxmox", 0) != time.Minute || resetBootTimeout("docker", 0) != 15*time.Second || resetBootTimeout("qemu", 700) != 700*time.Second {
		t.Fatal("unexpected reset boot limits")
	}
	for _, tt := range []struct {
		states []string
		starts int
	}{{[]string{"STARTING", "running"}, 0}, {[]string{"stopped", "stopped", "running"}, 1}} {
		p := &resetBootFixture{states: tt.states}
		if err := waitForResetBoot(context.Background(), p, "guest", time.Second, time.Millisecond); err != nil || p.starts != tt.starts {
			t.Fatalf("unexpected boot actions %+v: %v", p, err)
		}
	}
	p := &resetBootFixture{states: []string{"starting"}}
	if err := waitForResetBoot(context.Background(), p, "guest", 20*time.Millisecond, time.Second); !errors.Is(err, context.DeadlineExceeded) || p.starts != 0 {
		t.Fatalf("reset deadline: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p.probes = 0
	if err := waitForResetBoot(ctx, p, "guest", time.Hour, time.Second); !errors.Is(err, context.Canceled) || p.probes != 0 {
		t.Fatalf("canceled reset was probed: %v", err)
	}
}
