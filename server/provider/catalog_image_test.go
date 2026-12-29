package provider

import (
	"testing"

	"oneclickvirt/model/system"
)

func TestApplyCatalogImageKeepsExplicitBudgets(t *testing.T) {
	cfg := InstanceConfig{Image: "windows", InstanceInitTimeoutSeconds: 333, GuestBootTimeoutSeconds: -1}
	image := &system.SystemImage{URL: "https://example.org/windows.iso", UseCDN: true, ImageImportTimeoutSeconds: 9000, InstanceInitTimeoutSeconds: 360, GuestBootTimeoutSeconds: 7200}
	ApplyCatalogImage(&cfg, image)
	if cfg.ImageURL != image.URL || !cfg.UseCDN || cfg.ImageImportTimeoutSeconds != 9000 || cfg.InstanceInitTimeoutSeconds != 333 || cfg.GuestBootTimeoutSeconds != 7200 {
		t.Fatalf("unexpected catalog defaults: %+v", cfg)
	}
	cfg = InstanceConfig{}
	ApplyCatalogImage(&cfg, image)
	if cfg.InstanceInitTimeoutSeconds != 360 {
		t.Fatalf("lost per-image initialization budget: %+v", cfg)
	}
}
