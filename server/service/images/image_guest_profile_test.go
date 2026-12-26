package images

import (
	"testing"

	"oneclickvirt/global"

	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestGetFilteredImagesUsesHostCapabilities(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:guest-image-filter?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	oldDB, oldLog := global.GetDB(), global.APP_LOG
	global.SetDB(db)
	global.APP_LOG = zap.NewNop()
	defer func() { global.SetDB(oldDB); global.APP_LOG = oldLog }()

	for _, ddl := range []string{
		"CREATE TABLE providers (id INTEGER PRIMARY KEY, type TEXT, architecture TEXT, capabilities TEXT, node_memory_total INTEGER, container_enabled BOOLEAN, virtual_machine_enabled BOOLEAN)",
		"CREATE TABLE system_images (id INTEGER PRIMARY KEY, deleted_at DATETIME, provider_type TEXT, instance_type TEXT, architecture TEXT, os_type TEXT, name TEXT, url TEXT, status TEXT, created_at DATETIME)",
	} {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatal(err)
		}
	}
	initial := `{"architecture":"amd64","kernelVersion":"6.8.0","kvmReadableWritable":true,"binderLinux":false,"privilegedContainers":true,"seccompUnconfined":true,"availableDiskMB":65536,"totalMemoryMB":8192,"source":"remote-probe"}`
	if err := db.Exec("INSERT INTO providers VALUES (1,'docker','amd64',?,8192,true,false)", initial).Error; err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		id        int
		name, url string
	}{
		{1, "android-12", "docker://redroid/redroid:12.0.0-latest"},
		{2, "android-emulator-emulator_14.0", "docker://budtmo/docker-android:emulator_14.0"},
	} {
		if err := db.Exec("INSERT INTO system_images VALUES (?,NULL,'docker','container','amd64','android',?,?,'active',CURRENT_TIMESTAMP)", row.id, row.name, row.url).Error; err != nil {
			t.Fatal(err)
		}
	}
	service := &ImageService{}
	filtered, err := service.GetFilteredImages(1, "container")
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 1 || filtered[0].Name != "android-emulator-emulator_14.0" {
		t.Fatalf("binder-incapable host should expose only the KVM emulator, got %#v", filtered)
	}
	caps := `{"architecture":"amd64","kernelVersion":"6.8.0","kvmReadableWritable":true,"binderLinux":true,"privilegedContainers":true,"seccompUnconfined":true,"availableDiskMB":65536,"totalMemoryMB":8192,"source":"agent"}`
	if err := db.Exec("UPDATE providers SET capabilities=?", caps).Error; err != nil {
		t.Fatal(err)
	}
	filtered, err = service.GetFilteredImages(1, "container")
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 2 {
		t.Fatalf("binder-capable host should expose Redroid and KVM emulator, got %#v", filtered)
	}
}
