package images

import (
	"strings"
	"testing"

	"oneclickvirt/model/system"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

const debianAsset = "https://github.com/oneclickvirt/docker/releases/download/debian/spiritlhl_debian_amd64.tar.gz"

func TestImageChoicesPreserveHistoryAndExplicitSelection(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)
	if err := db.AutoMigrate(&system.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	base := system.SystemImage{Name: "Debian", ProviderType: "docker", InstanceType: "container", Architecture: "amd64", URL: debianAsset, Status: "active", GuestBootTimeoutSeconds: 321}
	rows := []system.SystemImage{base, base, base, base, base, base}
	rows[1].URL = strings.Replace(debianAsset, "/docker/", "/podman/", 1)
	rows[1].Name, rows[1].Architecture = " DEBIAN ", "x86_64"
	rows[2].Architecture = "arm64"
	rows[3].ProviderType = "podman"
	rows[4].InstanceType = "vm"
	rows[5].Name = "Debian 13"
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if got := uniqueChoices(rows, ""); len(got) != 5 || got[0].ID != rows[0].ID {
		t.Fatalf("incorrect grouping: %v", got)
	}
	reconcile := func(ids ...uint) {
		t.Helper()
		if err := db.Transaction(func(tx *gorm.DB) error { return ReconcileActive(tx, ids) }); err != nil {
			t.Fatal(err)
		}
	}
	check := func(index int) {
		t.Helper()
		var saved []system.SystemImage
		if err := db.Order("id").Find(&saved).Error; err != nil {
			t.Fatal(err)
		}
		if len(saved) != 6 {
			t.Fatalf("history lost: %d", len(saved))
		}
		for j, im := range saved {
			if (im.Status == "active") != (j >= 2 || j == index) || im.GuestBootTimeoutSeconds != 321 {
				t.Fatalf("incorrect row after switch: %+v", im)
			}
		}
		for _, lookup := range []func(*gorm.DB, string, string, string, string) (system.SystemImage, error){ResolveCreateImage, ResolveResetImage} {
			got, err := lookup(db, "docker", "amd64", "container", "Debian")
			if err != nil || got.ID != rows[index].ID {
				t.Fatalf("wrong image %v: %v", got.ID, err)
			}
		}
	}
	reconcile()
	check(0)
	if err := db.Model(&rows[1]).Updates(map[string]any{"status": "active", "status_manually_set": true}).Error; err != nil {
		t.Fatal(err)
	}
	reconcile(rows[1].ID)
	check(1)
	if err := db.Model(&rows[0]).UpdateColumn("status", "active").Error; err != nil {
		t.Fatal(err)
	}
	reconcile()
	check(1)
	if err := db.Model(&rows[0]).UpdateColumn("status", "active").Error; err != nil {
		t.Fatal(err)
	}
	reconcile(rows[0].ID)
	check(0)
}

func TestImageSetupModesAreSpecificToMediaAndHost(t *testing.T) {
	const bliss = "https://sourceforge.net/projects/blissos-x86/files/Official/BlissOS16/FOSS/Generic/Bliss-v16.9.7-x86_64-OFFICIAL-foss-20241011.iso/download"
	for _, tc := range []struct{ provider, kind, arch, os, url, want string }{
		{"docker", "container", "amd64", "debian", debianAsset, "unattended"},
		{"docker", "container", "arm64", "debian", debianAsset, "unverified"},
		{"docker", "container", "amd64", "debian", strings.Replace(debianAsset, "github.com", "github.com.example", 1), "unverified"},
		{"docker", "container", "amd64", "debian", strings.Replace(debianAsset, "spiritlhl_debian", "spiritlhl_unknown", 1), "unverified"},
		{"lxd", "container", "arm64", "oracle", "https://example.org/oracle_7_7_arm64_default.zip", "host_required"},
		{"proxmox", "vm", "amd64", "android", bliss, "environment"},
		{"proxmox", "vm", "amd64", "android", "https://sourceforge.net/projects/android-x86/files/Release%208.1/android-x86_64-8.1-r6-k49.iso/download?mirror=1", "environment"},
		{"proxmox", "vm", "amd64", "android", "https://sourceforge.net/projects/android-x86/files/Release%209.0/android-x86_64-9.0-r2.iso/download", "network"},
		{"proxmox", "vm", "amd64", "android", strings.Replace(bliss, "16.9.7", "16.8.0", 1), "installer"},
		{"proxmox", "vm", "amd64", "android", "https://example.org/android-x86_64-8.1-r6.iso", "network"},
		{"proxmox", "vm", "amd64", "macos", "https://example.org/ventura.iso.7z", "boot"},
		{"proxmox", "vm", "amd64", "macos", "https://example.org/opencore.iso", "limited"},
		{"incus", "vm", "amd64", "windows", "https://example.org/win11.iso", "installer"},
		{"docker", "container", "amd64", "windows", "docker://dockurr/windows:10l", "auto_install"},
		{"docker", "container", "amd64", "windows", "docker://dockurr/windows:2022", "installer"},
		{"docker", "container", "amd64", "android", "docker://redroid/redroid:14.0.0-latest", "unattended"},
		{"docker", "container", "arm64", "android", "docker://redroid/redroid:14.0.0-latest", "auto_init"},
		{"docker", "container", "amd64", "android", "docker://budtmo/docker-android:emulator_14.0", "limited"},
		{"docker", "container", "amd64", "android", "docker://budtmo/docker-android:emulator_10.0", "check_desktop"},
		{"docker", "container", "arm64", "ios", "docker://ghcr.io/tiann/idroid:v0.7.1", "limited"},
		{"docker", "container", "arm64", "ios", "docker://ghcr.io/tiann/idroid:v0.15.0", "unattended"},
		{"docker", "container", "amd64", "ios", "docker://ghcr.io/tiann/idroid:v0.15.0", "unverified"},
		{"docker", "container", "arm64", "ios", "docker://ghcr.io/tiann/idroid:v0.15.2", "auto_init"},
		{"orbstack", "container", "arm64", "ios", "docker://ghcr.io/tiann/idroid:v0.15.0", "auto_init"},
	} {
		got := Presentation(system.SystemImage{ProviderType: tc.provider, InstanceType: tc.kind, Architecture: tc.arch, OSType: tc.os, URL: tc.url})
		if got.SetupMode != tc.want || got.DescriptionZh == "" || got.DescriptionEn == "" || got.DescriptionEn == got.DescriptionZh {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
}

func TestImageSetupKeepsManualTranslationsSeparate(t *testing.T) {
	img := system.SystemImage{URL: debianAsset, OSType: "debian", Description: "Docker debian amd64 image", InstanceType: "container", ProviderType: "docker", Architecture: "amd64"}
	original := Presentation(img)
	if original.DescriptionEn == img.Description {
		t.Fatal("seed boilerplate obscured setup guidance")
	}
	owner := uint(1)
	img.CreatedBy = &owner
	img.Description = "旧描述"
	got := Presentation(img)
	if got.SetupMode != "unverified" || got.DescriptionZh != "旧描述" || got.DescriptionEn == "旧描述" {
		t.Fatal(got)
	}
	img.Description = "Operator note"
	img.DescriptionZh = " 中文备注 "
	got = Presentation(img)
	if got.DescriptionZh != "中文备注" || got.DescriptionEn != "Operator note" {
		t.Fatal(got)
	}
	img.DescriptionEn = "English note"
	if Presentation(img).DescriptionEn != "English note" {
		t.Fatal("override not applied")
	}
}

func TestImageChoiceDifferentProvidersStayActive(t *testing.T) {
	var rows []system.SystemImage
	for n, provider := range []string{"docker", "podman", "containerd", "orbstack", "kubevirt", "proxmox", "pve", "proxmoxve", "qemu", "lxd", "incus"} {
		rows = append(rows, system.SystemImage{ID: uint(n + 1), ProviderType: provider, Name: "Debian", Architecture: "amd64", InstanceType: "container", Status: "active"})
	}
	kept, disabled := distinctChoices(rows, map[uint]bool{1: true, 7: true}, "")
	if len(disabled) > 0 || len(kept) != len(rows) {
		t.Fatalf("different providers lost images: %v", disabled)
	}
}

func TestPieSetupGuidanceIsSpecificToStandardMedia(t *testing.T) {
	img := system.SystemImage{ProviderType: "proxmox", InstanceType: "vm", Architecture: "amd64", OSType: "android", URL: "https://sourceforge.net/projects/android-x86/files/Release%209.0/android-x86_64-9.0-r2.iso/download"}
	guidance := Presentation(img)
	for _, text := range []string{guidance.DescriptionZh, guidance.DescriptionEn} {
		for _, item := range []string{"OCV_NET", "eth0", "Quickstep", "KVM"} {
			if !strings.Contains(text, item) {
				t.Fatal(item, text)
			}
		}
	}
	img.URL = strings.Replace(img.URL, "-r2.iso", "-r2-k49.iso", 1)
	other := Presentation(img)
	if strings.Contains(other.DescriptionZh, "OCV_NET") || strings.Contains(other.DescriptionEn, "OCV_NET") {
		t.Fatal(other)
	}
}
