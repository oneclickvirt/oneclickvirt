package source

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"oneclickvirt/global"
	"oneclickvirt/model/system"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestImageChoiceRefreshPrefersNativeAndKeepsManualSwitch(t *testing.T) {
	base := "https://github.com/oneclickvirt/"
	asset := "/releases/download/debian/spiritlhl_debian_amd64.tar.gz"
	urls := []string{base + "containerd" + asset, base + "podman" + asset, base + "docker" + asset}
	for _, feed := range [][]string{urls, {urls[2], urls[0], urls[1]}} {
		rows := buildDesiredSystemImages(feed)
		if len(rows) != 5 {
			t.Fatalf("expected five selectable runtimes: %+v", rows)
		}
		for _, row := range rows {
			want := row.ProviderType
			if want == "kubevirt" || want == "orbstack" {
				want = "docker"
			}
			if row.URL != base+want+asset || row.Status != "active" {
				t.Errorf("wrong image for %s: %+v", want, row)
			}
		}
	}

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
	oldDB, oldCfg := global.GetDB(), global.GetAppConfig()
	t.Cleanup(func() { global.SetDB(oldDB); global.SetAppConfig(oldCfg) })
	global.SetDB(db)
	if err := db.AutoMigrate(&system.SystemImage{}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(strings.Join(urls, "\n"))) }))
	defer server.Close()
	rows := buildDesiredSystemImages(urls[:1])
	for _, row := range rows {
		if row.ProviderType != "docker" && row.ProviderType != "podman" {
			continue
		}
		row.OSVersion = "latest"
		row.StatusManuallySet = true
		if row.ProviderType == "podman" {
			row.Status = "inactive"
		}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		res, err := SyncSystemImagesFromURL(server.URL)
		if err != nil || i == 1 && res.Processed != 0 {
			t.Fatalf("refresh %d: %v %v", i, res, err)
		}
		var active []system.SystemImage
		if err := db.Where("provider_type IN ? AND status = ?", []string{"docker", "podman"}, "active").Find(&active).Error; err != nil {
			t.Fatal(err)
		}
		if len(active) != 1 || active[0].ProviderType != "docker" || active[0].URL != urls[0] || !active[0].StatusManuallySet {
			t.Fatalf("manual choice overwritten: %+v", active)
		}
	}
}
