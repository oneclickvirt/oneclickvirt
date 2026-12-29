package provider

import (
	"oneclickvirt/model/system"
	"oneclickvirt/utils"
)

// ApplyCatalogImage fills a name-only request. A caller may already have
// supplied one of the budgets without overriding the other two stages.
func ApplyCatalogImage(config *InstanceConfig, image *system.SystemImage) {
	config.ImageURL = image.URL
	config.UseCDN = image.UseCDN
	if !utils.ValidImageLifecycleTimeout(config.ImageImportTimeoutSeconds) {
		config.ImageImportTimeoutSeconds = image.ImageImportTimeoutSeconds
	}
	if !utils.ValidImageLifecycleTimeout(config.InstanceInitTimeoutSeconds) {
		config.InstanceInitTimeoutSeconds = image.InstanceInitTimeoutSeconds
	}
	if !utils.ValidImageLifecycleTimeout(config.GuestBootTimeoutSeconds) {
		config.GuestBootTimeoutSeconds = image.GuestBootTimeoutSeconds
	}
}
