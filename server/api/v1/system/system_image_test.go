package system

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"oneclickvirt/global"
	systemModel "oneclickvirt/model/system"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type legacySystemImageSchema struct {
	ID           uint   `gorm:"primarykey"`
	UUID         string `gorm:"not null;size:36"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    gorm.DeletedAt `gorm:"index"`
	Name         string         `gorm:"not null;size:128"`
	Description  string         `gorm:"size:512"`
	URL          string         `gorm:"not null;size:512"`
	Status       string         `gorm:"default:active;size:16"`
	ProviderType string         `gorm:"not null;size:32"`
	InstanceType string         `gorm:"not null;size:16"`
	Architecture string         `gorm:"not null;size:16"`
	Checksum     string         `gorm:"size:128"`
	Size         int64          `gorm:"default:0"`
	OSType       string         `gorm:"size:32"`
	OSVersion    string         `gorm:"size:32"`
	Tags         string         `gorm:"size:255"`
	MinMemoryMB  int            `gorm:"default:0"`
	MinDiskMB    int            `gorm:"default:0"`
	UseCDN       bool           `gorm:"default:true"`
	CreatedBy    *uint
}

func (legacySystemImageSchema) TableName() string { return "system_images" }

func TestSystemImageLifecycleTimeoutsPersistAndLegacyRowsDefaultToProvider(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&legacySystemImageSchema{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&legacySystemImageSchema{
		UUID: "legacy-id", Name: "legacy", URL: "https://example.test/image.qcow2",
		ProviderType: "qemu", InstanceType: "vm", Architecture: "amd64",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&systemModel.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	var legacy systemModel.SystemImage
	if err := db.Where("name = ?", "legacy").First(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	if legacy.ImageImportTimeoutSeconds != 0 || legacy.InstanceInitTimeoutSeconds != 0 || legacy.GuestBootTimeoutSeconds != 0 || legacy.StatusManuallySet {
		t.Fatalf("legacy image should retain provider defaults, got %+v", legacy)
	}

	configured := systemModel.SystemImage{
		Name: "configured", ImageImportTimeoutSeconds: 7200,
		InstanceInitTimeoutSeconds: 1800, GuestBootTimeoutSeconds: 900,
	}
	if err := db.Create(&configured).Error; err != nil {
		t.Fatal(err)
	}
	var saved systemModel.SystemImage
	if err := db.First(&saved, configured.ID).Error; err != nil {
		t.Fatal(err)
	}
	if saved.ImageImportTimeoutSeconds != 7200 || saved.InstanceInitTimeoutSeconds != 1800 || saved.GuestBootTimeoutSeconds != 900 {
		t.Fatalf("configured image timeouts were not persisted: %+v", saved)
	}
}

func TestImageTimeoutRoundTripThroughHandlers(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	oldDB, oldLog := global.GetDB(), global.APP_LOG
	global.SetDB(db)
	global.APP_LOG = zap.NewNop()
	t.Cleanup(func() { global.SetDB(oldDB); global.APP_LOG = oldLog; _ = sqlDB.Close() })
	if err := db.AutoMigrate(&systemModel.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("user_id", uint(1)); c.Next() })
	router.POST("/images", CreateSystemImage)
	router.PUT("/images/:id", UpdateSystemImage)
	call := func(method, path, body string) systemModel.SystemImage {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var response struct{ Data systemModel.SystemImage }
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || rec.Code != 200 || response.Data.ID == 0 {
			t.Fatalf("%s: %d %s", method, rec.Code, rec.Body.String())
		}
		return response.Data
	}
	image := call("POST", "/images", `{"name":"debian","url":"https://example.org/debian.qcow2","providerType":"qemu","instanceType":"vm","architecture":"amd64","status":"inactive","minMemoryMB":512,"minDiskMB":2048,"imageImportTimeoutSeconds":5400,"instanceInitTimeoutSeconds":360,"guestBootTimeoutSeconds":180}`)
	if image.InstanceInitTimeoutSeconds != 360 {
		t.Fatalf("missing create value: %+v", image)
	}
	updated := call("PUT", fmt.Sprintf("/images/%d", image.ID), `{"status":"active","instanceInitTimeoutSeconds":0}`)
	var saved systemModel.SystemImage
	if err := db.First(&saved, image.ID).Error; err != nil {
		t.Fatal(err)
	}
	for _, img := range []systemModel.SystemImage{updated, saved} {
		if img.ImageImportTimeoutSeconds != 5400 || img.InstanceInitTimeoutSeconds != 0 || img.GuestBootTimeoutSeconds != 180 {
			t.Fatalf("partial update changed other stages: %+v", img)
		}
	}
	if !saved.StatusManuallySet {
		t.Fatal("explicit status edit was not recorded as a manual override")
	}
}

func TestBatchStatusUpdateMarksManualOverride(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	oldDB, oldLog := global.GetDB(), global.APP_LOG
	global.SetDB(db)
	global.APP_LOG = zap.NewNop()
	t.Cleanup(func() { global.SetDB(oldDB); global.APP_LOG = oldLog; _ = sqlDB.Close() })
	if err := db.AutoMigrate(&systemModel.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	image := systemModel.SystemImage{Name: "debian", URL: "https://example.org/debian.qcow2", Status: "active"}
	if err := db.Create(&image).Error; err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.PUT("/images/batch-status", BatchUpdateSystemImageStatus)
	req := httptest.NewRequest("PUT", "/images/batch-status", strings.NewReader(fmt.Sprintf(`{"ids":[%d],"status":"inactive"}`, image.ID)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("batch status update failed: %d %s", rec.Code, rec.Body.String())
	}
	var saved systemModel.SystemImage
	if err := db.First(&saved, image.ID).Error; err != nil {
		t.Fatal(err)
	}
	if saved.Status != "inactive" || !saved.StatusManuallySet {
		t.Fatalf("batch status update did not preserve the explicit operator choice: %+v", saved)
	}
}

func TestSystemImageLifecycleTimeoutRequestBounds(t *testing.T) {
	for _, field := range []string{"imageImportTimeoutSeconds", "instanceInitTimeoutSeconds", "guestBootTimeoutSeconds"} {
		for _, seconds := range []int{-1, 0, 1, 172800, 172801} {
			create := CreateSystemImageRequest{Name: "alpine", ProviderType: "lxd", InstanceType: "container",
				Architecture: "amd64", URL: "https://example.org/alpine.zip", MinMemoryMB: 64, MinDiskMB: 512}
			for _, req := range []any{&create, &UpdateSystemImageRequest{}} {
				if err := json.Unmarshal([]byte(fmt.Sprintf(`{"%s":%d}`, field, seconds)), req); err != nil {
					t.Fatal(err)
				}
				err := binding.Validator.ValidateStruct(req)
				if want := seconds >= 0 && seconds <= 172800; (err == nil) != want {
					t.Errorf("%T %s=%d: validation error %v, want valid=%v", req, field, seconds, err, want)
				}
			}
		}
	}
}

func TestUpdateSystemImageRequestCanClearTimeoutOverrides(t *testing.T) {
	var request UpdateSystemImageRequest
	if err := json.Unmarshal([]byte(`{"imageImportTimeoutSeconds":0,"instanceInitTimeoutSeconds":300,"guestBootTimeoutSeconds":0}`), &request); err != nil {
		t.Fatal(err)
	}
	if request.ImageImportTimeoutSeconds == nil || *request.ImageImportTimeoutSeconds != 0 ||
		request.InstanceInitTimeoutSeconds == nil || *request.InstanceInitTimeoutSeconds != 300 ||
		request.GuestBootTimeoutSeconds == nil || *request.GuestBootTimeoutSeconds != 0 {
		t.Fatalf("update request did not preserve explicit zeroes: %+v", request)
	}
}

func TestValidateImageURLQEMUContainerRootfs(t *testing.T) {
	if err := validateImageURL("qemu", "container", "https://example.com/rootfs.tar.xz"); err != nil {
		t.Fatalf("qemu container rootfs tar.xz should be accepted: %v", err)
	}
	if err := validateImageURL("proxmox", "container", "https://download.proxmox.com/images/system/debian-12-standard_12.12-1_amd64.tar.zst"); err != nil {
		t.Fatalf("proxmox official tar.zst container template should be accepted: %v", err)
	}
	if err := validateImageURL("qemu", "container", "https://example.com/docker.tar.gz"); err == nil {
		t.Fatalf("qemu container docker tar.gz should be rejected")
	}
}

func TestValidateImageURLKubeVirtContainerArchive(t *testing.T) {
	if err := validateImageURL("kubevirt", "container", "https://example.com/docker.tar.gz"); err != nil {
		t.Fatalf("kubevirt container tar.gz should be accepted: %v", err)
	}
	if err := validateImageURL("kubevirt", "container", "https://example.com/rootfs.tar.xz"); err == nil {
		t.Fatalf("kubevirt container tar.xz should be rejected")
	}
}

func TestValidateImageURLDockerRuntimeRefs(t *testing.T) {
	for _, url := range []string{
		"docker://spiritlhl/wds:2022",
		"docker://redroid/redroid:12.0.0-latest",
		"docker://dockurr/macos:15",
	} {
		if err := validateImageURL("docker", "container", url); err != nil {
			t.Fatalf("docker runtime ref %q should be accepted: %v", url, err)
		}
	}
	if err := validateImageURL("podman", "container", "docker://spiritlhl/wds:2022"); err == nil {
		t.Fatalf("podman should reject docker runtime refs")
	}
}

func TestValidateImageURLInstallerVMs(t *testing.T) {
	if err := validateImageURL("proxmox", "vm", "https://example.com/windows.iso"); err != nil {
		t.Fatalf("proxmox vm should accept ISO installers: %v", err)
	}
	if err := validateImageURL("proxmox", "vm", "https://example.com/sonoma.iso.7z"); err != nil {
		t.Fatalf("proxmox vm should accept compressed ISO installers: %v", err)
	}
	if err := validateImageURL("lxd", "vm", "https://example.com/windows.iso?token=1"); err != nil {
		t.Fatalf("lxd vm should accept Windows ISO installers: %v", err)
	}
	if err := validateImageURL("incus", "vm", "https://example.com/windows.iso/download"); err != nil {
		t.Fatalf("incus vm should accept Windows ISO installers from redirect-style URLs: %v", err)
	}
	if err := validateImageURL("lxd", "container", "https://example.com/rootfs.iso"); err == nil {
		t.Fatalf("lxd container should not accept ISO installers")
	}
}

func TestPVEGzipRootfs(t *testing.T) {
	if err := validateImageURL("proxmox", "container", "https://github.com/oneclickvirt/pve_lxc_images/releases/download/images/archlinux-base_20171214-1_amd64.tar.gz"); err != nil {
		t.Fatal(err)
	}
	if err := validateImageURL("proxmox", "vm", "https://example.org/rootfs.tar.gz"); err == nil {
		t.Fatal("container archive accepted as VM")
	}
}

func TestNestedAndroidWarningOnlyForTestedEmulator(t *testing.T) {
	const imageURL = "docker://budtmo/docker-android:emulator_14.0"
	img := systemModel.SystemImage{ProviderType: "docker", InstanceType: "container", URL: imageURL, Name: "custom", Description: "manual note", Status: "active"}
	for _, arch := range []string{"x86_64", "x86-64", "amd64"} {
		img.Architecture = arch
		resp := systemImageResponse(img)
		if resp.BootWarning != "android_emulator_nested_anr" || resp.SystemImage != img {
			t.Fatalf("expected a read-only nested KVM warning for %s", arch)
		}
	}
	for _, url := range []string{
		"docker://budtmo/docker-android:emulator_13.0",
		"docker://budtmo/docker-android:emulator_playstore_14.0",
		"docker://redroid/redroid:14.0.0-latest",
		"docker://mirror.example/budtmo/docker-android:emulator_14.0",
		imageURL + "_v123", imageURL + "1", imageURL + "@sha256:abc",
	} {
		other := img
		other.URL = url
		other.Name = "android-emulator-emulator_14.0"
		if other.BootWarning() != "" {
			t.Errorf("unexpected warning for %q", url)
		}
	}
	for _, change := range []func(*systemModel.SystemImage){
		func(s *systemModel.SystemImage) { s.Architecture = "arm64" },
		func(s *systemModel.SystemImage) { s.ProviderType = "orbstack" },
		func(s *systemModel.SystemImage) { s.InstanceType = "vm" },
	} {
		other := img
		change(&other)
		if other.BootWarning() != "" {
			t.Errorf("unexpected warning for %+v", other)
		}
	}
}

func TestIDroidWarningFollowsExactViewerTag(t *testing.T) {
	img := systemModel.SystemImage{ProviderType: "docker", InstanceType: "container", Architecture: "arm64", Name: "custom", Description: "manual note", URL: "docker://ghcr.io/tiann/idroid:v0.7.1?source=local"}
	resp := systemImageResponse(img)
	if resp.BootWarning != "idroid_display_unavailable" || resp.Description != "manual note" {
		t.Fatalf("expected derived display warning: %+v", resp)
	}
	for _, change := range []func(*systemModel.SystemImage){
		func(s *systemModel.SystemImage) { s.Architecture = "amd64" },
		func(s *systemModel.SystemImage) { s.ProviderType = "lxd" },
		func(s *systemModel.SystemImage) { s.InstanceType = "vm" },
		func(s *systemModel.SystemImage) { s.URL = "docker://ghcr.io/tiann/idroid:v0.7.10" },
		func(s *systemModel.SystemImage) { s.URL = "docker://example.org/tiann/idroid:v0.7.1" },
		func(s *systemModel.SystemImage) { s.URL = "docker://ghcr.io/other/tiann/idroid:v0.7.1" },
		func(s *systemModel.SystemImage) { s.URL = "docker://ghcr.io/tiann/idroid:v0.8" },
		func(s *systemModel.SystemImage) { s.URL = "https://ghcr.io/tiann/idroid:v0.7.1" },
	} {
		other := img
		change(&other)
		if warning := other.BootWarning(); warning != "" {
			t.Errorf("unexpected warning %s for %+v", warning, other)
		}
	}
}

func TestBootWarningTracksTheArchiveAndPreservesDescription(t *testing.T) {
	sample := systemModel.SystemImage{Description: "manual note", Architecture: "amd64", InstanceType: "container", ProviderType: "proxmox"}
	const base = "https://github.com/oneclickvirt/pve_lxc_images/releases/download/images/"
	for _, provider := range []string{"proxmox", "qemu"} {
		sample.ProviderType = provider
		for _, filename := range []string{"centos-7-default_20170504_amd64.tar.zst",
			"centos-7-default_20171212_amd64.tar.zst",
			"centos-7-default_20190926_amd64.tar.zst",
			"fedora-24-default_20161207_amd64.tar.xz",
			"opensuse-42.2-default_20170406_amd64.tar.zst",
			"opensuse-42.3-default_20171214_amd64.tar.zst",
			"ubuntu-16.04-standard_16.04-1_amd64.tar.zst",
			"ubuntu-16.04-standard_16.04.5-1_amd64.tar.zst"} {
			sample.URL = base + filename + "?download=1#fragment"
			raw, err := json.Marshal(systemImageResponse(sample))
			if err != nil || !strings.Contains(string(raw), `"bootWarning":"requires_cgroup_v1"`) || !strings.Contains(string(raw), `"description":"manual note"`) {
				t.Fatalf("%s %s: %s (%v)", provider, filename, raw, err)
			}
		}
	}
	for _, filename := range []string{"fedora-36-default_20220622_amd64.tar.xz", "centos-7-default_20261212_amd64.tar.zst", "opensuse-15.6-default_20170406_amd64.tar.zst", "ubuntu-16.04-standard_16.04-1_arm64.tar.zst", "anything?file=centos-7-default_20171212_amd64.tar.zst"} {
		sample.URL = base + filename
		raw, err := json.Marshal(systemImageResponse(sample))
		if err != nil || strings.Contains(string(raw), "bootWarning") {
			t.Fatalf("unexpected warning %s", raw)
		}
	}
	sample.URL = base + "centos-7-default_20171212_amd64.tar.zst"
	for _, change := range []func(*systemModel.SystemImage){
		func(s *systemModel.SystemImage) { s.InstanceType = "vm" },
		func(s *systemModel.SystemImage) { s.ProviderType = "docker" },
		func(s *systemModel.SystemImage) { s.Architecture = "arm64" },
	} {
		img := sample
		change(&img)
		if img.BootWarning() != "" {
			t.Fatal("unrelated image warned")
		}
	}
}

func TestBootWarningMatchesOnlyTestedContainerArchives(t *testing.T) {
	const base = "https://cache.example.test/releases/"
	for _, tc := range []struct{ provider, arch, file string }{
		{"proxmox", "amd64", "centos_7_7_x86_64_cloud.tar.xz"},
		{"qemu", "x86_64", "centos_7_7_x86_64_default.tar.xz"},
		{"proxmox", "aarch64", "centos_7_7_arm64_default.tar.xz"},
		{"qemu", "arm64", "centos_7_7_arm64_cloud.tar.xz"},
		{"incus", "x86_64", "centos_7_7_x86_64_cloud.zip"},
		{"incus", "amd64", "centos_7_7_x86_64_default.zip"},
		{"lxd", "amd64", "oracle_7_7_amd64_default.zip"},
		{"lxd", "aarch64", "oracle_7_7_arm64_default.zip"},
	} {
		img := systemModel.SystemImage{ProviderType: tc.provider, InstanceType: "container", Architecture: tc.arch,
			Description: "operator note", URL: base + tc.file + "?download=1#fragment"}
		got := systemImageResponse(img)
		if got.BootWarning != "requires_cgroup_v1" || got.Description != img.Description {
			t.Errorf("%s: %+v", tc.file, got)
		}
		for _, change := range []func(*systemModel.SystemImage){
			func(s *systemModel.SystemImage) { s.InstanceType = "vm" },
			func(s *systemModel.SystemImage) { s.Architecture = "s390x" },
			func(s *systemModel.SystemImage) {
				s.Architecture = "arm64"
				if strings.Contains(tc.file, "arm64") {
					s.Architecture = "amd64"
				}
			},
			func(s *systemModel.SystemImage) {
				s.ProviderType = "incus"
				if tc.provider == "incus" {
					s.ProviderType = "lxd"
				}
			},
			func(s *systemModel.SystemImage) { s.URL = base + tc.file + ".old" },
			func(s *systemModel.SystemImage) { s.URL = base + "download?file=" + tc.file },
			func(s *systemModel.SystemImage) { s.URL = "file:///" + tc.file },
		} {
			other := img
			change(&other)
			if systemImageResponse(other).BootWarning != "" {
				t.Errorf("warning leaked to an unrelated archive: %+v", other)
			}
		}
	}
	for _, tc := range []struct{ provider, arch, file string }{
		{"proxmox", "arm64", "opensuse_15.6_15.6_arm64_cloud.tar.xz"},
		{"incus", "amd64", "fedora_40_40_x86_64_cloud.zip"},
		{"incus", "arm64", "centos_7_7_arm64_default.zip"},
		{"lxd", "amd64", "oracle_7_7_amd64_cloud.zip"},
		{"lxd", "arm64", "oracle_8_8_arm64_default.zip"},
		{"lxd", "arm64", "oracle_7_7_arm64_cloud.zip"},
	} {
		img := systemModel.SystemImage{ProviderType: tc.provider, InstanceType: "container", Architecture: tc.arch, URL: base + tc.file}
		if img.BootWarning() != "" {
			t.Errorf("unexpected warning for %s", tc.file)
		}
	}
}

func TestImageChoiceAPIActivatesOneAndLocalizesDescriptions(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	oldDB, oldLog := global.GetDB(), global.APP_LOG
	global.SetDB(db)
	global.APP_LOG = zap.NewNop()
	t.Cleanup(func() { global.SetDB(oldDB); global.APP_LOG = oldLog; _ = sqlDB.Close() })
	if err := db.AutoMigrate(&systemModel.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("user_id", uint(1)); c.Next() })
	router.POST("/images", CreateSystemImage)
	router.PUT("/images/:id", UpdateSystemImage)
	router.PUT("/images/batch", BatchUpdateSystemImageStatus)
	router.GET("/images", GetSystemImageList)
	router.GET("/choices", GetAvailableSystemImages)
	call := func(method, path, body string, dest any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var resp struct {
			Code int
			Data json.RawMessage
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || rec.Code != 200 || resp.Code != 200 {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
		}
		if dest != nil {
			if err := json.Unmarshal(resp.Data, dest); err != nil {
				t.Fatal(err)
			}
		}
	}
	type fields struct {
		ID                                                           uint
		SetupMode, DescriptionZh, DescriptionEn, Description, Status string
	}
	var img fields
	call("POST", "/images", `{"name":"manual","url":"https://example.org/foo.qcow2","providerType":"qemu","instanceType":"vm","architecture":"amd64","minMemoryMB":512,"minDiskMB":2048,"descriptionZh":"说明","descriptionEn":"English note"}`, &img)
	if img.SetupMode != "unverified" || img.DescriptionZh != "说明" || img.DescriptionEn != "English note" {
		t.Fatal(img)
	}
	row := systemModel.SystemImage{Name: "redroid", ProviderType: "docker", Architecture: "amd64", InstanceType: "container", OSType: "android", Status: "active", URL: "docker://redroid/redroid:14.0.0-latest", Description: "Docker Android 14.0.0-latest runtime image"}
	legacy := []systemModel.SystemImage{row, row, row}
	legacy[1].Status = "inactive"
	legacy[2].Architecture = "arm64"
	if err := db.Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	id := legacy[1].ID
	path := fmt.Sprintf("/images/%d", id)
	call("PUT", path, `{"status":"active","descriptionZh":"  手动说明  ","descriptionEn":"Personalized","url":"docker://redroid/redroid:14.0.0-latest"}`, &img)
	if img.ID != id || img.SetupMode != "unattended" || img.DescriptionZh != "手动说明" || img.DescriptionEn != "Personalized" || img.Description != row.Description {
		t.Fatal(img)
	}
	var results struct {
		Total int
		List  []fields
	}
	call("GET", "/images?search=Personalized", "", &results)
	if results.Total != 1 || len(results.List) != 1 || results.List[0].ID != id {
		t.Fatal(results)
	}
	call("PUT", path, `{"descriptionEn":""}`, &img)
	if img.DescriptionZh != "手动说明" || img.DescriptionEn == "" || img.DescriptionEn == "Personalized" || img.DescriptionEn == row.Description {
		t.Fatal(img)
	}
	check := func(want uint) {
		t.Helper()
		var saved []systemModel.SystemImage
		if err := db.Where("status = ? AND provider_type = ?", "active", "docker").Order("id").Find(&saved).Error; err != nil {
			t.Fatal(err)
		}
		if len(saved) != 2 || saved[0].ID != want || saved[1].ID != legacy[2].ID {
			t.Fatal(saved)
		}
		var choices []fields
		call("GET", "/choices?providerType=docker&architecture=amd64", "", &choices)
		if len(choices) != 1 || choices[0].ID != want || choices[0].SetupMode != "unattended" || choices[0].DescriptionZh == "" || choices[0].DescriptionEn == "" {
			t.Fatal(choices)
		}
	}
	check(id)
	call("PUT", "/images/batch", fmt.Sprintf(`{"ids":[%d],"status":"active"}`, legacy[0].ID), nil)
	check(legacy[0].ID)
	call("PUT", "/images/batch", fmt.Sprintf(`{"ids":[%d,%d],"status":"active"}`, id, legacy[0].ID), nil)
	check(id)
}
