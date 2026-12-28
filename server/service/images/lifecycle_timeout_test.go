package images

import (
	"errors"
	"fmt"
	"testing"

	providerModel "oneclickvirt/model/provider"
	"oneclickvirt/model/system"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newLifecycleTimeoutDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&providerModel.Provider{}, &system.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestCreateTaskTimeoutForImageNameUsesOverridesAndRetainsFallback(t *testing.T) {
	db := newLifecycleTimeoutDB(t)
	if err := db.Create(&system.SystemImage{
		Name: "slow-linux", ProviderType: "lxd", InstanceType: "container", Architecture: "amd64",
		URL: "https://example.test/slow-linux.tar.zst", OSType: "linux",
		ImageImportTimeoutSeconds: 7200, InstanceInitTimeoutSeconds: 1200,
	}).Error; err != nil {
		t.Fatal(err)
	}

	got, err := CreateTaskTimeoutForImageName(db, "lxd", "amd64", "container", "SLOW-LINUX", 1800)
	if err != nil {
		t.Fatal(err)
	}
	if got != 2*60*60+20*60+2*30+45*60+30*60 {
		t.Fatalf("overridden task budget = %d seconds, want 12960", got)
	}

	fallback, err := CreateTaskTimeoutForImageName(db, "lxd", "amd64", "container", "missing-image", 0)
	if err != nil {
		t.Fatal(err)
	}
	if fallback != 60*60 {
		t.Fatalf("missing-image fallback = %d seconds, want provider default 3600", fallback)
	}
}

func TestCreateTaskTimeoutForProviderImageUsesProviderArchitecture(t *testing.T) {
	db := newLifecycleTimeoutDB(t)
	provider := providerModel.Provider{Type: "proxmox", Architecture: "amd64"}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&system.SystemImage{
		Name: "android-x86", ProviderType: "proxmox", InstanceType: "vm", Architecture: "amd64",
		URL: "https://example.test/android-x86.iso", OSType: "android", GuestBootTimeoutSeconds: 1800,
	}).Error; err != nil {
		t.Fatal(err)
	}

	got, err := CreateTaskTimeoutForProviderImage(db, provider.ID, "vm", "android-x86", 1800)
	if err != nil {
		t.Fatal(err)
	}
	if got < 8*60*60+1800 {
		t.Fatalf("installer reset budget = %d seconds, want at least the image create budget plus reset overhead", got)
	}
}

func TestCreateImageAliasMatchesTaskBudgetWithoutCrossingArchitectures(t *testing.T) {
	db := newLifecycleTimeoutDB(t)
	for _, row := range []struct {
		name, arch, version string
		timeout             int
	}{
		{"Debian stable", "amd64", "12.1", 10000},
		{"debian:12", "arm64", "12", 24000},
		{"different release", "amd64", "120", 33000},
	} {
		image := system.SystemImage{Name: row.name, ProviderType: "lxd", Architecture: row.arch, InstanceType: "container", OSType: "debian", OSVersion: row.version, URL: "https://example.test/" + row.name, InstanceInitTimeoutSeconds: row.timeout}
		if err := db.Create(&image).Error; err != nil {
			t.Fatal(err)
		}
	}
	img, err := ResolveCreateImage(db, "lxd", "amd64", "container", "debian:12")
	if err != nil || img.Name != "Debian stable" {
		t.Fatalf("wrong alias match: %+v, %v", img, err)
	}
	budget, err := CreateTaskTimeoutForImageName(db, "lxd", "amd64", "container", "debian:12", 0)
	if err != nil || budget != 3600+10000+60+2700 {
		t.Fatalf("wrong alias budget: %d, %v", budget, err)
	}
	for _, name := range []string{"debian:9", "debian:1", "%"} {
		if _, err := ResolveCreateImage(db, "lxd", "amd64", "container", name); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("unexpected %q match: %v", name, err)
		}
	}
	if _, err := ResolveCreateImage(db, "lxd", "s390x", "container", "debian:12"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("mismatched architecture: %v", err)
	}
}
