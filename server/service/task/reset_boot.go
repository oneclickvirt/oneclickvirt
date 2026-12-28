package task

import (
	"context"
	"fmt"
	"strings"
	"time"

	providerModel "oneclickvirt/model/provider"
	"oneclickvirt/utils"
)

func resetBootTimeout(providerType string, seconds int) time.Duration {
	fallback := 15 * time.Second
	switch utils.NormalizeProviderType(providerType) {
	case "qemu", "vmware", "virtualbox", "multipass", "vagrant":
		fallback = 120 * time.Second
	case "proxmox":
		fallback = time.Minute
	}
	return utils.ResolveImageLifecycleTimeout(seconds, fallback)
}

type resetBootProvider interface {
	GetInstance(context.Context, string) (*providerModel.ProviderInstance, error)
	StartInstance(context.Context, string) error
}

func waitForResetBoot(ctx context.Context, prov resetBootProvider, name string, limit, interval time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	started := false
	var lastState string
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		instance, err := prov.GetInstance(ctx, name)
		if err == nil && instance != nil {
			lastState = strings.ToLower(strings.TrimSpace(instance.Status))
			switch lastState {
			case "running":
				return ctx.Err()
			case "stopped", "exited":
				if !started && ctx.Err() == nil {
					started = true
					if err := prov.StartInstance(ctx, name); err != nil {
						return fmt.Errorf("重装实例启动失败: %w", err)
					}
					continue
				}
			case "failed", "error", "dead":
				return fmt.Errorf("重装实例启动失败: %s", lastState)
			}
		}
		if err := waitTaskContext(ctx, interval); err != nil {
			return fmt.Errorf("等待重装实例启动失败 (最近状态 %s): %w", lastState, err)
		}
	}
}
