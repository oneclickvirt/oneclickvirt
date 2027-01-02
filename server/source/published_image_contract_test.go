package source

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"oneclickvirt/global"
	"oneclickvirt/model/system"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestPublishedImageNamesAndArchitectureAliasesPreserveIdentity(t *testing.T) {
	cases := []struct{ repo, tag, file, provider, kind, arch, os, version string }{
		{"lxd_images", "ubuntu", "ubuntu_26.04_resolute_amd64_cloud.zip", "lxd", "container", "amd64", "ubuntu", "26.04"},
		{"lxd_images", "kvm_images", "ubuntu_24.04_noble_amd64_cloud_kvm.zip", "lxd", "vm", "amd64", "ubuntu", "24.04"},
		{"lxd_images", "kvm_images", "alpine_3.24_3.24_arm64_default_kvm.zip", "lxd", "vm", "arm64", "alpine", "3.24"},
		{"lxc_arm_images", "opensuse", "opensuse_16.0_16.0_arm64_cloud.tar.xz", "proxmox", "container", "arm64", "opensuse", "16.0"},
		// Accept architecture aliases used by other builders as well.
		{"lxd_images", "ubuntu", "ubuntu_26.04_resolute_x86_64_cloud.zip", "lxd", "container", "amd64", "ubuntu", "26.04"},
		{"lxd_images", "kvm_images", "ubuntu_24.04_noble_x86_64_cloud_kvm.zip", "lxd", "vm", "amd64", "ubuntu", "24.04"},
		{"lxd_images", "kvm_images", "alpine_3.24_3.24_aarch64_default_kvm.zip", "lxd", "vm", "arm64", "alpine", "3.24"},
		{"incus_images", "ubuntu", "ubuntu_26.04_resolute_arm64_cloud.zip", "incus", "container", "arm64", "ubuntu", "26.04"},
		{"incus_images", "kvm_images", "rockylinux_9_9_x86_64_default_kvm.zip", "incus", "vm", "amd64", "rockylinux", "9"},
		{"lxc_amd64_images", "almalinux", "almalinux_10_10_x86_64_cloud.tar.xz", "proxmox", "container", "amd64", "almalinux", "10"},
		{"lxc_arm_images", "opensuse", "opensuse_16.0_16.0_aarch64_cloud.tar.xz", "proxmox", "container", "arm64", "opensuse", "16.0"},
		{"pve_lxc_images", "maintained", "debian_13_trixie_x86_64_default_20261015_amd64.tar.zst", "proxmox", "container", "amd64", "debian", "13"},
		{"pve_kvm_images", "ubuntu", "ubuntu2404.qcow2", "proxmox", "vm", "amd64", "ubuntu", "24.04"},
		{"pve_kvm_images", "images", "ubuntu24.qcow2", "proxmox", "vm", "amd64", "ubuntu", "24.04"},
		{"kvm_images", "v2.0", "debian12.qcow2", "proxmox", "vm", "amd64", "debian", "12"},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			url := "https://github.com/oneclickvirt/" + tc.repo + "/releases/download/" + tc.tag + "/" + tc.file
			got := parseImageURL(url)
			if got == nil {
				t.Fatalf("published filename or supported architecture alias not recognized: %s", url)
			}
			if got.ProviderType != tc.provider || got.InstanceType != tc.kind || got.Architecture != tc.arch || got.OSType != tc.os || got.OSVersion != tc.version {
				t.Fatalf("got %s/%s/%s/%s/%s, want %s/%s/%s/%s/%s", got.ProviderType, got.InstanceType, got.Architecture, got.OSType, got.OSVersion, tc.provider, tc.kind, tc.arch, tc.os, tc.version)
			}
		})
	}
}

func TestPublishedImagesPreferMaintainedFamilyRelease(t *testing.T) {
	old := "https://github.com/oneclickvirt/pve_kvm_images/releases/download/images/rockylinux9.qcow2"
	current := "https://github.com/oneclickvirt/pve_kvm_images/releases/download/rockylinux/rockylinux9.qcow2"
	images := buildDesiredSystemImages(prioritizeCloudImages([]string{old, current}))
	if len(images) != 3 {
		t.Fatalf("expected proxmox/qemu/kubevirt images, got %d", len(images))
	}
	for _, image := range images {
		if image.URL != current {
			t.Errorf("%s selected historical release %s over maintained %s", image.ProviderType, image.URL, current)
		}
	}
}

func TestPublishedImagesExcludeArchiveAndUnpromotedAssets(t *testing.T) {
	for _, url := range []string{
		"https://github.com/oneclickvirt/kvm_images/releases/download/legacy-archived/rockylinux8-legacy-119744446.qcow2",
		"https://github.com/oneclickvirt/incus_images/releases/download/ubuntu/ubuntu_24.04_noble_x86_64_cloud.zip.ci-stage-123",
		"https://github.com/oneclickvirt/pve_kvm_images/releases/download/debian/debian12.qcow2.ci-backup-456",
	} {
		if images := buildDesiredSystemImages([]string{url}); len(images) != 0 {
			t.Errorf("archived or unpublished asset advertised: %s", url)
		}
	}
}

func TestStockXPVersionRepairPreservesSettings(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "images.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&system.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	desired := buildDesiredSystemImages([]string{"https://download.testip.xyz/windows/zh-hans_windows_xp_professional_with_service_pack_3_x86_cd_vl_x14-74070.iso"})
	old := desired[0]
	old.OSVersion = "3"
	old.GuestBootTimeoutSeconds = 270
	user := uint(23)
	rows := []system.SystemImage{old, old, old, old}
	rows[1].ProviderType, rows[1].Status = "incus", "active"
	rows[2].ProviderType, rows[2].CreatedBy = "lxd", &user
	rows[3].Name = "custom"
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&rows[1]).UpdateColumn("updated_at", rows[1].CreatedAt.Add(time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := repairSeededImageURLs(db, desired); err != nil {
			t.Fatal(err)
		}
	}
	var got []system.SystemImage
	if err := db.Order("id").Find(&got).Error; err != nil || len(got) != len(rows) {
		t.Fatalf("rows=%d err=%v", len(got), err)
	}
	for i, row := range got {
		want := "3"
		if i == 0 {
			want = "XP SP3"
		}
		if row.OSVersion != want || row.UUID != rows[i].UUID || row.Status != rows[i].Status ||
			row.GuestBootTimeoutSeconds != 270 || SystemImageDedupKey(row) != SystemImageDedupKey(rows[i]) {
			t.Errorf("unexpected XP row %d: %+v", i, row)
		}
	}
}

func TestSeededImageURLRepairPreservesUserData(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "images.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&system.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	old := "https://github.com/oneclickvirt/kvm_images/releases/download/ubuntu24/ubuntu24.qcow2"
	broken := "https://github.com/oneclickvirt/kvm_images/releases/download/centos8-stream/centos8-stream.qcow2"
	user := uint(42)
	rows := []system.SystemImage{
		{Name: "builtin", URL: old, ProviderType: "proxmox", InstanceType: "vm", Architecture: "amd64", OSType: "ubuntu", OSVersion: "24", Status: "inactive", MinMemoryMB: 8192, Checksum: "old-digest", Size: 123},
		{Name: "custom", URL: old, ProviderType: "qemu", InstanceType: "vm", Architecture: "amd64", OSType: "ubuntu", OSVersion: "24", Status: "active", CreatedBy: &user},
		{Name: "unavailable", URL: broken, ProviderType: "proxmox", InstanceType: "vm", Architecture: "amd64", OSType: "centos", OSVersion: "8", Status: "active"},
		{Name: "historical", URL: "https://github.com/oneclickvirt/pve_kvm_images/releases/download/images/ubuntu22.qcow2", ProviderType: "kubevirt", InstanceType: "vm", Architecture: "amd64", OSType: "ubuntu", OSVersion: "22", Status: "active"},
		{Name: "split-architecture", URL: "https://github.com/oneclickvirt/lxd_images/releases/download/kvm_images/ubuntu_24.04_noble_x86_64_cloud_kvm.zip", ProviderType: "lxd", InstanceType: "container", Architecture: "x86", OSType: "ubuntu", OSVersion: "24.04.noble.x86.64", Status: "active"},
		{Name: "compact-version", URL: "https://github.com/oneclickvirt/pve_kvm_images/releases/download/ubuntu/ubuntu2404.qcow2", ProviderType: "qemu", InstanceType: "vm", Architecture: "amd64", OSType: "ubuntu", OSVersion: "2404", Status: "active"},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := repairSeededImageURLs(db, nil); err != nil {
			t.Fatal(err)
		}
	}
	var got []system.SystemImage
	if err := db.Order("id").Find(&got).Error; err != nil {
		t.Fatal(err)
	}
	if len(got) != 6 || got[0].ID != rows[0].ID || got[0].UUID != rows[0].UUID || got[0].Status != "inactive" || got[0].MinMemoryMB != 8192 || got[0].OSVersion != "24.04" || got[0].Checksum != "" || got[0].Size != 0 || got[0].URL != "https://github.com/oneclickvirt/pve_kvm_images/releases/download/ubuntu/ubuntu2404.qcow2" {
		t.Fatalf("builtin migration changed identity or settings: %#v", got)
	}
	if got[1].URL != old || got[1].OSVersion != "24" || got[1].Status != "active" {
		t.Fatalf("custom image changed: %#v", got[1])
	}
	if got[2].URL != broken || got[2].Status != "inactive" {
		t.Fatalf("missing release was not disabled: %#v", got[2])
	}
	if got[3].URL != "https://github.com/oneclickvirt/pve_kvm_images/releases/download/ubuntu/ubuntu2204.qcow2" || got[3].Status != "active" || got[3].OSVersion != "22.04" {
		t.Fatalf("maintained release migration failed: %#v", got[3])
	}
	if got[4].Architecture != "amd64" || got[4].InstanceType != "vm" || got[4].OSVersion != "24.04" || got[4].Status != "active" {
		t.Fatalf("old architecture metadata not repaired: %#v", got[4])
	}
	if got[5].OSVersion != "24.04" {
		t.Fatalf("compact version not normalized: %#v", got[5])
	}

}

func TestUnsupportedDockurrMacOSSeedsAreDisabled(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "macos-runtime.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&system.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	rows := []system.SystemImage{
		{Name: "macos-10.15", URL: "docker://dockurr/macos:10.15", ProviderType: "docker", InstanceType: "container", Architecture: "amd64", OSType: "macos", OSVersion: "10.15", Status: "active"},
		{Name: "macos-sonoma", URL: "docker://dockurr/macos:sonoma", ProviderType: "docker", InstanceType: "container", Architecture: "amd64", OSType: "macos", OSVersion: "sonoma", Status: "active"},
		{Name: "macos-14", URL: "docker://dockurr/macos:14", ProviderType: "docker", InstanceType: "container", Architecture: "amd64", OSType: "macos", OSVersion: "14", Status: "active", StatusManuallySet: true},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if err := repairSeededImageURLs(db, buildDesiredSystemImages([]string{"docker://dockurr/macos:11", "docker://dockurr/macos:14"})); err != nil {
		t.Fatal(err)
	}
	var got []system.SystemImage
	if err := db.Order("id").Find(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got[0].Status != "inactive" || got[1].Status != "inactive" || got[2].Status != "active" {
		t.Fatalf("macOS selector migration statuses = %q, %q, %q", got[0].Status, got[1].Status, got[2].Status)
	}
}

func TestPublishedUbuntuVersionsDeduplicateAcrossReleaseNames(t *testing.T) {
	old := "https://github.com/oneclickvirt/pve_kvm_images/releases/download/images/ubuntu24.qcow2"
	current := "https://github.com/oneclickvirt/pve_kvm_images/releases/download/ubuntu/ubuntu2404.qcow2"
	images := buildDesiredSystemImages([]string{old, current})
	if len(images) != 3 {
		t.Fatalf("expected one image for each VM provider, got %d", len(images))
	}
	for _, image := range images {
		if image.URL != current || image.OSVersion != "24.04" {
			t.Fatalf("incorrect Ubuntu selection: %#v", image)
		}
	}
}

// CI supplies a freshly downloaded public catalogue. Ordinary unit tests use
// fixed fixtures and do not require the network.
func TestPublishedImageCatalogContract(t *testing.T) {
	filename := os.Getenv("ONECLICKVIRT_IMAGE_CATALOG_FILE")
	if filename == "" {
		t.Skip("live catalogue supplied by the image catalogue workflow")
	}
	file, err := os.Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	repos := map[string]int{"incus_images": 0, "lxd_images": 0, "lxc_amd64_images": 0, "lxc_arm_images": 0, "kvm_images": 0, "pve_kvm_images": 0, "pve_lxc_images": 0}
	available := map[string]bool{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		imageURL := strings.TrimSpace(scanner.Text())
		available[imageURL] = true
		for repo := range repos {
			if !strings.HasPrefix(imageURL, "https://github.com/oneclickvirt/"+repo+"/releases/download/") {
				continue
			}
			imageAsset := false
			for _, ext := range []string{".qcow2", ".zip", ".tar.xz", ".tar.zst", ".tar.gz"} {
				if strings.HasSuffix(imageURL, ext) {
					imageAsset = true
				}
			}
			if isUnpublishedSystemImageURL(imageURL) {
				t.Errorf("unpromoted or archived asset in catalogue: %s", imageURL)
				continue
			}
			if !imageAsset {
				continue
			}
			repos[repo]++
			got := parseImageURL(imageURL)
			if got == nil {
				t.Errorf("published asset not recognized: %s", imageURL)
				continue
			}
			if got.Architecture != "amd64" && got.Architecture != "arm64" {
				t.Errorf("invalid architecture %s: %s", got.Architecture, imageURL)
			}
			if isUnresolvedSystemImageOS(got.OSType) || got.OSVersion == "unknown" || got.OSVersion == "" {
				t.Errorf("invalid OS identity: %#v", got)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	// Filename parsing alone does not detect removed release addresses. Keep
	// every built-in organization image and explicit migration target usable.
	for _, imageURL := range getDefaultImageURLs() {
		if strings.HasPrefix(imageURL, "docker://") || strings.Contains(imageURL, "/projects/android-x86/") || strings.Contains(imageURL, "/projects/blissos-x86/") {
			if !available[imageURL] {
				t.Errorf("required installer or runtime missing from public catalogue: %s", imageURL)
			}
		}
		for repo := range repos {
			if strings.HasPrefix(imageURL, "https://github.com/oneclickvirt/"+repo+"/releases/download/") && !available[imageURL] {
				t.Errorf("built-in image is no longer published in the catalogue: %s", imageURL)
			}
		}
	}
	for _, target := range seededImageURLReplacements() {
		if !available[target] {
			t.Errorf("migration target is no longer published in the catalogue: %s", target)
		}
	}
	for repo, count := range repos {
		if count == 0 {
			t.Errorf("catalogue has no images from %s", repo)
		}
		t.Logf("%s: %d image assets", repo, count)
	}
}

func TestMaintainedPVETemplatesPreferNewestAndPreserveSettings(t *testing.T) {
	prefix := "https://github.com/oneclickvirt/pve_lxc_images/releases/download/maintained/"
	old := prefix + "ubuntu_24.04_noble_x86_64_default_20261014_amd64.tar.zst"
	current := prefix + "ubuntu_24.04_noble_x86_64_default_20261015_amd64.tar.zst"
	images := buildDesiredSystemImages([]string{old, current})
	if len(images) != 2 || images[0].URL != current || images[1].URL != current {
		t.Fatalf("old daily template selected: %#v", images)
	}
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "templates.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&system.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	row := images[0]
	row.URL = old
	row.Status = "inactive"
	row.Name = "administrator label"
	row.MinMemoryMB = 4096
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err := repairSeededImageURLs(db, images); err != nil {
		t.Fatal(err)
	}
	var got system.SystemImage
	if err := db.First(&got, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.URL != current || got.Status != "inactive" || got.Name != row.Name || got.ID != row.ID || got.MinMemoryMB != 4096 {
		t.Fatalf("template settings changed: %#v", got)
	}
}

func TestSyncRepairsExistingSeedBeforeDeduplication(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "sync.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&system.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	previousDB, previousConfig := global.APP_DB, global.GetAppConfig()
	global.APP_DB = db
	t.Cleanup(func() { global.APP_DB = previousDB; global.SetAppConfig(previousConfig) })
	current := "https://github.com/oneclickvirt/pve_kvm_images/releases/download/ubuntu/ubuntu2404.qcow2"
	row := system.SystemImage{Name: "saved", URL: "https://github.com/oneclickvirt/kvm_images/releases/download/ubuntu24/ubuntu24.qcow2", ProviderType: "proxmox", InstanceType: "vm", Architecture: "amd64", OSType: "ubuntu", OSVersion: "24", Status: "inactive", MinMemoryMB: 8192}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(current + "\n")) }))
	defer server.Close()
	for i := 0; i < 2; i++ {
		result, err := SyncSystemImagesFromURL(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		want := 2
		if i == 1 {
			want = 0
		}
		if result.Processed != want || result.Desired != 3 {
			t.Fatalf("non-idempotent synchronization: %#v", result)
		}
	}
	var got system.SystemImage
	if err := db.First(&got, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.URL != current || got.Status != "inactive" || got.MinMemoryMB != 8192 || got.OSVersion != "24.04" {
		t.Fatalf("existing seed not safely repaired: %#v", got)
	}
}

func TestSeededAndroidMirrorRepair(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "android.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&system.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	old := "https://mirrors.tuna.tsinghua.edu.cn/osdn/android-x86/71931/android-x86_64-9.0-r2.iso"
	row := system.SystemImage{Name: "android", URL: old, ProviderType: "proxmox", InstanceType: "vm", Architecture: "amd64", OSType: "android", OSVersion: "9.0-r2", Status: "inactive"}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err := repairSeededImageURLs(db, nil); err != nil {
		t.Fatal(err)
	}
	var got system.SystemImage
	if err := db.First(&got, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.URL == old || !strings.HasPrefix(got.URL, "https://sourceforge.net/projects/android-x86/") || got.OSVersion != "9.0-r2" || got.Status != "inactive" {
		t.Fatalf("retired mirror not repaired: %#v", got)
	}
}

func TestPublishedArchiveFormatsKeepIndependentVariantSelection(t *testing.T) {
	raw := "https://github.com/oneclickvirt/lxc_amd64_images/releases/download/ubuntu/ubuntu_24.04_noble_x86_64_cloud.tar.xz"
	previous := "https://github.com/oneclickvirt/pve_lxc_images/releases/download/maintained/ubuntu_24.04_noble_x86_64_default_20261014_amd64.tar.zst"
	current := "https://github.com/oneclickvirt/pve_lxc_images/releases/download/maintained/ubuntu_24.04_noble_x86_64_default_20261015_amd64.tar.zst"
	images := buildDesiredSystemImages([]string{raw, previous, current})
	if len(images) != 4 {
		t.Fatalf("archive format lost during variant selection: %#v", images)
	}
	for _, image := range images {
		if image.URL != raw && image.URL != current {
			t.Fatalf("old native PVE template selected: %#v", image)
		}
	}
}

func TestMobileCatalogFallbackAndAdminOverrides(t *testing.T) {
	previousDB, previousConfig := global.GetDB(), global.GetAppConfig()
	t.Cleanup(func() { global.SetDB(previousDB); global.SetAppConfig(previousConfig) })
	for _, scenario := range []string{"unavailable", "empty", "partial"} {
		t.Run(scenario, func(t *testing.T) {
			db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "mobile.db")), &gorm.Config{})
			if err != nil {
				t.Fatal(err)
			}
			if err := db.AutoMigrate(&system.SystemImage{}); err != nil {
				t.Fatal(err)
			}
			global.SetDB(db)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch scenario {
				case "unavailable":
					w.WriteHeader(http.StatusServiceUnavailable)
				case "partial":
					_, _ = w.Write([]byte("docker://redroid/redroid:12.0.0-latest\n" + oldOpenCoreImageURL + "\n"))
				}
			}))
			defer server.Close()
			cfg := global.GetAppConfig()
			cfg.CDN.BaseEndpoint = server.URL + "/"
			global.SetAppConfig(cfg)
			initial := buildDesiredSystemImages([]string{"docker://ghcr.io/tiann/idroid:latest", "docker://budtmo/docker-android:emulator_14.0"})
			initial = append(initial, buildDesiredSystemImages([]string{"docker://ghcr.io/tiann/idroid:v0.14.1"})...)
			for i := range initial {
				initial[i].Status = "inactive"
				if initial[i].OSType == "ios" {
					// Simulate a previous release that seeded iDroid as active.
					initial[i].Status = "active"
				}
				if initial[i].OSType == "android" {
					initial[i].MinMemoryMB = 2048
					initial[i].MinDiskMB = 15360
				}
			}
			if err := db.Create(&initial).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&system.SystemImage{}).Where("provider_type = ? AND url = ?", "orbstack", "docker://ghcr.io/tiann/idroid:latest").UpdateColumn("status", "inactive").Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&system.SystemImage{}).Where("provider_type = ? AND os_type = ?", "orbstack", "android").UpdateColumn("updated_at", gorm.Expr("datetime(created_at, '+1 minute')")).Error; err != nil {
				t.Fatal(err)
			}
			const selected = "docker://ghcr.io/tiann/idroid:v0.15.2"
			for pass := 0; pass < 2; pass++ {
				result, err := SyncSystemImages()
				if err != nil {
					t.Fatal(err)
				}
				if pass == 0 {
					// Opt in on Docker only. The second sync must preserve both
					// the explicit choice and OrbStack's inactive default.
					change := db.Model(&system.SystemImage{}).
						Where("url = ? AND provider_type = ? AND status = ?", selected, "docker", "inactive").
						Update("status", "active")
					if change.Error != nil || change.RowsAffected != 1 {
						t.Fatalf("expected one inactive Docker seed, changed %d: %v", change.RowsAffected, change.Error)
					}
				}
				if pass == 1 && result.Processed != 0 {
					t.Fatalf("second sync inserted %d duplicates", result.Processed)
				}
			}
			var rows []system.SystemImage
			if err := db.Where("os_type IN ?", []string{"ios", "android", "macos"}).Find(&rows).Error; err != nil {
				t.Fatal(err)
			}
			found := map[string]int{}
			for _, img := range rows {
				if img.URL == oldOpenCoreImageURL || strings.Contains(img.URL, "/osdn/android-x86/") {
					t.Errorf("obsolete seed %s", img.URL)
				}
				found[img.URL]++
				wantStatus := "inactive"
				if img.URL == selected && img.ProviderType == "docker" {
					wantStatus = "active"
				}
				if img.OSType == "ios" && (img.Architecture != "arm64" || img.Status != wantStatus) {
					t.Errorf("unexpected iDroid settings: %#v", img)
				}
				if img.URL == "docker://budtmo/docker-android:emulator_14.0" && ((img.ProviderType == "docker" && (img.MinMemoryMB != 12288 || img.MinDiskMB != 16384)) || (img.ProviderType == "orbstack" && img.MinMemoryMB != 2048)) {
					t.Errorf("unexpected emulator settings: %#v", img)
				}
			}
			for url, count := range map[string]int{
				"docker://ghcr.io/tiann/idroid:latest":         2,
				"docker://ghcr.io/tiann/idroid:v0.14.1":        2,
				"docker://ghcr.io/tiann/idroid:v0.15.0":        2,
				"docker://ghcr.io/tiann/idroid:v0.15.1":        2,
				selected:                                       2,
				"docker://budtmo/docker-android:emulator_14.0": 2,
				"docker://redroid/redroid:12.0.0-latest":       4,
				"https://sourceforge.net/projects/android-x86/files/Release%209.0/android-x86_64-9.0-r2.iso/download":     1,
				"https://sourceforge.net/projects/android-x86/files/Release%209.0/android-x86_64-9.0-r2-k49.iso/download": 1,
			} {
				if found[url] != count {
					t.Errorf("%s found %d, want %d", url, found[url], count)
				}
			}
		})
	}
}

func TestSyncDeactivatesUntouchedNewSeedsAndPreservesAdminActivation(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "recent-unversioned-seeds.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&system.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	const lxdURL = "https://github.com/oneclickvirt/lxd_images/releases/download/alpine/alpine_3.26_3.26_amd64_cloud.zip"
	const incusURL = "https://github.com/oneclickvirt/incus_images/releases/download/alpine/alpine_3.26_3.26_x86_64_cloud.zip"
	rows := buildDesiredSystemImages([]string{lxdURL, incusURL})
	if len(rows) != 2 {
		t.Fatalf("expected two recent image rows, got %d", len(rows))
	}
	for _, row := range rows {
		if row.Status != "inactive" {
			t.Fatalf("new image %s started %q, want inactive", row.URL, row.Status)
		}
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&system.SystemImage{}).Where("url IN ?", []string{lxdURL, incusURL}).UpdateColumn("status", "active").Error; err != nil {
		t.Fatal(err)
	}
	// A catalogue refresh changes UpdatedAt even though the operator did not
	// explicitly choose a status. That must not block the new inactive default.
	if err := db.Model(&system.SystemImage{}).Where("url = ?", lxdURL).UpdateColumn("updated_at", gorm.Expr("datetime(created_at, '+1 minute')")).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&system.SystemImage{}).Where("url = ?", incusURL).UpdateColumn("status_manually_set", true).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&system.SystemImage{}).Where("url = ?", incusURL).UpdateColumn("updated_at", gorm.Expr("datetime(created_at, '+1 minute')")).Error; err != nil {
		t.Fatal(err)
	}
	if err := repairSeededImageURLs(db, rows); err != nil {
		t.Fatal(err)
	}
	var got []system.SystemImage
	if err := db.Order("id").Find(&got).Error; err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].URL != lxdURL || got[0].Status != "inactive" || got[1].URL != incusURL || got[1].Status != "active" {
		t.Fatalf("sync did not restore only untouched image defaults: %#v", got)
	}
}

func TestPublishedTemplateRefreshPreservesAdminActivation(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "published-seeds.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&system.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	oldURL := "https://github.com/oneclickvirt/pve_lxc_images/releases/download/maintained/alpine_3.25_3.25_x86_64_default_20261220_amd64.tar.zst"
	newURL := strings.Replace(oldURL, "20261220", "20261227", 1)
	current := buildDesiredSystemImages([]string{newURL})
	if len(current) != 2 {
		t.Fatalf("expected PVE and QEMU entries, got %d", len(current))
	}
	rows := append([]system.SystemImage(nil), current...)
	rows[0].URL, rows[1].URL = oldURL, oldURL
	rows[0].ProviderType, rows[1].ProviderType = "proxmox", "qemu"
	rows[0].Status, rows[1].Status = "active", "active"
	// The previous catalogue refresh already changed this system row's URL and
	// UpdatedAt. That timestamp must not make its stale active default stick.
	rows[0].UpdatedAt = rows[0].CreatedAt.Add(time.Minute)
	rows[1].StatusManuallySet = true
	rows[1].UpdatedAt = rows[1].CreatedAt.Add(time.Minute)
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if err := repairSeededImageURLs(db, current); err != nil {
		t.Fatal(err)
	}
	var got []system.SystemImage
	if err := db.Order("id").Find(&got).Error; err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("rows changed: %d", len(got))
	}
	for i, want := range []string{"inactive", "active"} {
		if got[i].URL != newURL {
			t.Errorf("row %d URL=%s", i, got[i].URL)
		}
		if got[i].Status != want {
			t.Errorf("row %d status=%s, want %s", i, got[i].Status, want)
		}
	}
	// A manual status update remains intact through another publisher rebuild.
	if err := db.Model(&system.SystemImage{}).Where("id = ?", got[0].ID).Updates(map[string]any{"status": "active", "status_manually_set": true, "updated_at": time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	newerURL := strings.Replace(newURL, "20261227", "20270102", 1)
	newer := buildDesiredSystemImages([]string{newerURL})
	if err := repairSeededImageURLs(db, newer); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&got[0], got[0].ID).Error; err != nil {
		t.Fatal(err)
	}
	if got[0].Status != "active" {
		t.Fatalf("manual activation was overwritten: %+v", got[0])
	}
}

func TestBlissRefreshKeepsLegacyNamesAndRespectsManualChanges(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "bliss.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&system.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	build := func(date string) system.SystemImage {
		return buildDesiredSystemImages([]string{blissOfficialURL + "BlissOS15/FOSS/Generic/Bliss-v15.9.2-x86_64-OFFICIAL-foss-" + date + ".iso/download"})[0]
	}
	initial := build("20240602")
	user := uint(42)
	rows := []system.SystemImage{initial, initial, initial, initial, initial}
	rows[0].Name = installerImageNameFromFile(imageURLBaseForParsing(initial.URL))
	rows[1].Size, rows[1].Checksum = 123, "old"
	rows[2].Name = "custom"
	rows[3].CreatedBy = &user
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&rows[4]).UpdateColumns(map[string]any{"updated_at": rows[4].CreatedAt.Add(time.Second), "description": "edited"}).Error; err != nil {
		t.Fatal(err)
	}
	for _, date := range []string{"20241011", "20241125", "20241011", "20241125"} {
		if err := repairSeededImageURLs(db, []system.SystemImage{build(date)}); err != nil {
			t.Fatal(err)
		}
	}
	var got []system.SystemImage
	if err := db.Order("id").Find(&got).Error; err != nil {
		t.Fatal(err)
	}
	if len(got) != len(rows) {
		t.Fatalf("unexpected image count %d", len(got))
	}
	latest := build("20241125")
	for i, image := range got {
		if image.Name != rows[i].Name || image.UUID != rows[i].UUID {
			t.Errorf("changed identity: %#v", image)
		}
		if i < 2 {
			if image.URL != latest.URL || image.Description != latest.Description || image.Checksum != "" || image.Size != 0 {
				t.Errorf("did not refresh seed: %#v", image)
			}
		} else if image.URL != initial.URL {
			t.Errorf("replaced custom image: %#v", image)
		}
	}
}

func TestRestoredDebianLXCIsVisibleWithoutAutomaticActivation(t *testing.T) {
	const base = "https://github.com/oneclickvirt/lxc_amd64_images/releases/download/debian/"
	for _, file := range []string{"debian_12_bookworm_x86_64_cloud.tar.xz", "debian_13_trixie_x86_64_cloud.tar.xz"} {
		fallback := strings.Replace(file, "_cloud.", "_default.", 1)
		images := buildDesiredSystemImages([]string{base + fallback, base + file})
		providers := map[string]bool{"proxmox": true, "qemu": true}
		for _, image := range images {
			if !providers[image.ProviderType] || image.URL != base+file || image.Status != "inactive" || image.BootWarning() != "" {
				t.Fatalf("unexpected Debian catalogue entry: %+v", image)
			}
			delete(providers, image.ProviderType)
		}
		if len(providers) != 0 {
			t.Fatalf("missing %s on %v", file, providers)
		}
	}
}

func TestContainerBootNoticesSurviveCatalogueSelection(t *testing.T) {
	for _, tc := range []struct {
		repo, tag, file string
		expected        int
	}{
		{"incus_images", "centos", "centos_7_7_x86_64_cloud.zip", 1},
		{"lxc_amd64_images", "centos", "centos_7_7_x86_64_cloud.tar.xz", 2},
		{"lxc_arm_images", "centos", "centos_7_7_arm64_cloud.tar.xz", 2},
		{"lxd_images", "oracle", "oracle_7_7_amd64_default.zip", 1},
		{"lxd_images", "oracle", "oracle_7_7_arm64_default.zip", 1},
	} {
		base := "https://github.com/oneclickvirt/" + tc.repo + "/releases/download/" + tc.tag + "/"
		url := base + tc.file
		images := buildDesiredSystemImages([]string{strings.Replace(url, "_cloud.", "_default.", 1), url})
		if len(images) != tc.expected {
			t.Fatalf("unexpected entry count for %s: %d", tc.file, len(images))
		}
		for _, image := range images {
			if image.URL != url || image.BootWarning() != "requires_cgroup_v1" {
				t.Errorf("missing selected archive or warning: %+v", image)
			}
		}
	}
}

func TestRepairUneditedVirtIOAndOracleSeeds(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "repair.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	checkUneditedVirtIOAndOracleSeeds(t, db)
}

func TestLiveUneditedVirtIOAndOracleSeeds(t *testing.T) {
	if os.Getenv("OCV_TEST_DB_NAME") != "ocv_softdelete_integration" || os.Getenv("OCV_TEST_DB_ADDR") == "" || os.Getenv("OCV_TEST_DB_PASSWORD") == "" {
		t.Skip("requires the disposable database compatibility runner")
	}
	cfg := mysqlDriver.NewConfig()
	cfg.Net, cfg.Addr, cfg.DBName = "tcp", os.Getenv("OCV_TEST_DB_ADDR"), os.Getenv("OCV_TEST_DB_NAME")
	cfg.User, cfg.Passwd, cfg.ParseTime = "oneclickvirt", os.Getenv("OCV_TEST_DB_PASSWORD"), true
	db, err := gorm.Open(mysql.Open(cfg.FormatDSN()), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if db.Migrator().HasTable(&system.SystemImage{}) {
		t.Fatal("expected a clean disposable image database")
	}
	checkUneditedVirtIOAndOracleSeeds(t, db)
}

func checkUneditedVirtIOAndOracleSeeds(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := db.AutoMigrate(&system.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	old := legacyVirtIOURLs()
	if len(old) != 14 {
		t.Fatalf("expected 14 VirtIO directories to repair, got %d", len(old))
	}
	desired := buildDesiredSystemImages(mergeDefaultImageURLs([]string{
		oracle7Arm64LXDURL, legacyWindowsVirtIODirectory + "virtio_zh-cn_windows_server_2019_x64_dvd_19d65722.iso",
	}))
	var rows []system.SystemImage
	owner := uint(123)
	var windows int
	for _, item := range desired {
		initial := item
		switch {
		case item.URL == oracle7Arm64LXDURL:
			initial.InstanceInitTimeoutSeconds = 0
		case strings.HasPrefix(item.URL, windowsVirtIODirectory):
			initial.URL = legacyWindowsVirtIODirectory + strings.TrimPrefix(item.URL, windowsVirtIODirectory)
			windows++
		case strings.HasPrefix(item.URL, legacyWindowsVirtIODirectory):
			t.Fatal("a cached feed introduced a broken URL")
		default:
			continue
		}
		initial.Size, initial.Checksum = 57, "preserved"
		custom, edited, renamed := initial, initial, initial
		custom.CreatedBy = &owner
		edited.CreatedAt, edited.UpdatedAt = time.Unix(100, 0), time.Unix(101, 0)
		renamed.Name += "-local"
		rows = append(rows, initial, custom, edited, renamed)
	}
	if windows != 14 || len(rows) != 60 {
		t.Fatalf("unexpected selection %d/%d", windows, len(rows))
	}
	for _, item := range rows {
		if item.URL == oracle7Arm64LXDURL {
			item.InstanceInitTimeoutSeconds = 487
			rows = append(rows, item)
			break
		}
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := repairSeededImageURLs(db, desired); err != nil {
			t.Fatal(err)
		}
	}
	var got []system.SystemImage
	if err := db.Order("id").Find(&got).Error; err != nil {
		t.Fatal(err)
	}
	if len(got) != len(rows) {
		t.Fatalf("record count changed to %d", len(got))
	}
	for i, want := range rows {
		if i%4 == 0 && i < 60 {
			if want.URL == oracle7Arm64LXDURL {
				want.InstanceInitTimeoutSeconds = 360
			} else {
				want.URL = old[want.URL]
			}
		}
		img := got[i]
		if img.UUID != want.UUID || img.URL != want.URL || img.InstanceInitTimeoutSeconds != want.InstanceInitTimeoutSeconds || img.Size != want.Size || img.Checksum != want.Checksum || !img.UpdatedAt.Equal(want.UpdatedAt) {
			t.Errorf("wrong migration at %d: %s init %d (expected %s init %d)", i, img.URL, img.InstanceInitTimeoutSeconds, want.URL, want.InstanceInitTimeoutSeconds)
		}
	}
}

func TestUpgradeEmulatorSeedsPreservesOverrides(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "emulators.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&system.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	var urls []string
	for _, raw := range getDefaultImageURLs() {
		if strings.HasPrefix(raw, "docker://budtmo/docker-android:") {
			urls = append(urls, raw)
		}
	}
	if len(urls) == 0 {
		t.Fatal("no built-in emulator URLs")
	}
	seeds := buildDesiredSystemImages(urls)
	rows := append([]system.SystemImage(nil), seeds...)
	for i := range rows {
		rows[i].MinMemoryMB, rows[i].MinDiskMB = 4096, 16384
		if i%2 == 1 {
			rows[i].Status = "inactive"
		}
		rows[i].Description = "preserved"
		rows[i].GuestBootTimeoutSeconds = 1982
		if rows[i].URL == android9EmulatorURL {
			if seeds[i].GuestBootTimeoutSeconds != 3600 || seeds[i].InstanceInitTimeoutSeconds != 0 || seeds[i].ImageImportTimeoutSeconds != 0 {
				t.Fatalf("wrong Pie lifecycle defaults: %+v", seeds[i])
			}
			if rows[i].ProviderType == "docker" {
				rows[i].GuestBootTimeoutSeconds = 0
			}
		} else if seeds[i].GuestBootTimeoutSeconds != 0 {
			t.Fatalf("unexpected emulator boot override on %s", seeds[i].URL)
		}
	}
	uid := uint(17)
	for _, change := range []func(*system.SystemImage){
		func(r *system.SystemImage) { r.CreatedBy = &uid },
		func(r *system.SystemImage) { r.Name += "-manual" },
		func(r *system.SystemImage) { r.MinMemoryMB = 6144 },
		func(r *system.SystemImage) { r.MinDiskMB = 20480 },
		func(r *system.SystemImage) { r.URL = strings.ToUpper(r.URL) },
		func(r *system.SystemImage) { r.Architecture = "arm64" },
		func(r *system.SystemImage) { r.CreatedAt = time.Now().Add(-time.Hour); r.UpdatedAt = time.Now() },
	} {
		other := rows[0]
		change(&other)
		rows = append(rows, other)
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	for pass := 0; pass < 2; pass++ {
		if err := repairMobileRuntimeDefaults(db, seeds); err != nil {
			t.Fatal(err)
		}
		var after []system.SystemImage
		if err := db.Order("id").Find(&after).Error; err != nil {
			t.Fatal(err)
		}
		if len(rows) != len(after) {
			t.Fatal("image count changed")
		}
		for i, old := range rows {
			got := after[i]
			if i < len(seeds) {
				old.MinMemoryMB, old.MinDiskMB = seeds[i].MinMemoryMB, seeds[i].MinDiskMB
				if old.URL == android9EmulatorURL && old.GuestBootTimeoutSeconds == 0 {
					old.GuestBootTimeoutSeconds = 3600
				}
			}
			if got.MinMemoryMB != old.MinMemoryMB || got.MinDiskMB != old.MinDiskMB || got.Status != old.Status || !got.UpdatedAt.Equal(old.UpdatedAt) || got.Description != old.Description || got.GuestBootTimeoutSeconds != old.GuestBootTimeoutSeconds {
				t.Errorf("pass %d unexpected change for %+v: %+v", pass, old, got)
			}
		}
	}
}
