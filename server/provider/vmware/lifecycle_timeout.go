package vmware

import (
	"time"

	"oneclickvirt/provider"
	"oneclickvirt/utils"
)

func vmwareCloneTimeout(config provider.InstanceConfig) time.Duration {
	return utils.ResolveImageLifecycleTimeout(config.InstanceInitTimeoutSeconds, 20*time.Minute)
}
