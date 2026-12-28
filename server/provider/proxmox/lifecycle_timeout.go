package proxmox

import (
	"context"
	"fmt"
	"time"

	"oneclickvirt/provider"
	"oneclickvirt/utils"
)

func proxmoxImageImportTimeout(config provider.InstanceConfig, imageURL string) time.Duration {
	defaults := utils.DefaultImageLifecycleTimeouts("proxmox", config.InstanceType, imageURL)
	return utils.ResolveImageLifecycleTimeout(config.ImageImportTimeoutSeconds, defaults.ImageImport)
}

func proxmoxInstanceInitTimeout(config provider.InstanceConfig) time.Duration {
	defaults := utils.DefaultImageLifecycleTimeouts("proxmox", config.InstanceType)
	return utils.ResolveImageLifecycleTimeout(config.InstanceInitTimeoutSeconds, defaults.InstanceInit)
}

func remainingLifecycleTimeout(deadline time.Time, phase string) (time.Duration, error) {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return 0, fmt.Errorf("等待%s超时", phase)
	}
	return remaining, nil
}

func withLifecycleTimeout(ctx context.Context, timeout time.Duration, run func(context.Context) error) error {
	if timeout <= 0 {
		return fmt.Errorf("阶段等待时长必须大于零")
	}
	phaseCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return run(phaseCtx)
}
