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
		"CREATE TABLE system_images (id INTEGER PRIMARY KEY, deleted_at DATETIME, provider_type TEXT, instance_type TEXT, architecture TEXT, os_type TEXT, name TEXT, url TEXT, status TEXT, created_at DATETIME, min_memory_mb INTEGER, min_disk_mb INTEGER)",
	} {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatal(err)
		}
	}
	initial := `{"architecture":"amd64","kernelVersion":"6.8.0","kvmReadableWritable":true,"binderLinux":false,"privilegedContainers":true,"seccompUnconfined":true,"availableDiskMB":65536,"totalMemoryMB":16384,"source":"remote-probe"}`
	if err := db.Exec("INSERT INTO providers VALUES (1,'docker','amd64',?,16384,true,false)", initial).Error; err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		id        int
		name, url string
	}{
		{1, "android-12", "docker://redroid/redroid:12.0.0-latest"},
		{2, "android-emulator-emulator_14.0", "docker://budtmo/docker-android:emulator_14.0"},
	} {
		if err := db.Exec("INSERT INTO system_images VALUES (?,NULL,'docker','container','amd64','android',?,?,'active',CURRENT_TIMESTAMP,0,0)", row.id, row.name, row.url).Error; err != nil {
			t.Fatal(err)
		}
	}
	service := &ImageService{}
	filtered, err := service.GetFilteredImages(1, "container")
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 1 || filtered[0].Name != "android-emulator-emulator_14.0" || filtered[0].MinMemoryMB != 12288 || filtered[0].MinDiskMB != 16384 {
		t.Fatalf("binder-incapable host should expose only the KVM emulator, got %#v", filtered)
	}
	caps := `{"architecture":"amd64","kernelVersion":"6.8.0","kvmReadableWritable":true,"binderLinux":true,"privilegedContainers":true,"seccompUnconfined":true,"availableDiskMB":65536,"totalMemoryMB":16384,"source":"agent"}`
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
	if err := db.Exec(`INSERT INTO system_images VALUES (3,NULL,'docker','container','arm64','ios','idroid-latest','docker://ghcr.io/tiann/idroid:latest','active',CURRENT_TIMESTAMP,512,49152)`).Error; err != nil {
		t.Fatal(err)
	}
	arm := `{"architecture":"arm64","kernelVersion":"6.8.0","seccompUnconfined":true,"availableDiskMB":65536,"totalMemoryMB":16384,"source":"agent"}`
	if err := db.Exec("UPDATE providers SET capabilities=?", arm).Error; err != nil {
		t.Fatal(err)
	}
	filtered, err = service.GetFilteredImages(1, "container")
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 1 || filtered[0].Name != "idroid-latest" || filtered[0].MinMemoryMB != 8192 || filtered[0].MinDiskMB != 49152 {
		t.Fatalf("catalog must combine iDroid memory and the stricter image disk limit, got %#v", filtered)
	}
	var stored int
	if err := db.Raw("SELECT min_memory_mb FROM system_images WHERE id = 3").Scan(&stored).Error; err != nil || stored != 512 {
		t.Fatalf("filtering must not change stored image limits: %d, %v", stored, err)
	}
	for _, sql := range []string{
		"ALTER TABLE providers ADD COLUMN version TEXT",
		"INSERT INTO providers VALUES (2,'proxmox','amd64','',16384,false,true,'6.4-15')",
		"INSERT INTO system_images VALUES (4,NULL,'proxmox','vm','amd64','windows','windows11','https://example.org/windows_11.iso','active',CURRENT_TIMESTAMP,0,0)",
		"INSERT INTO system_images VALUES (5,NULL,'proxmox','vm','amd64','macos','sonoma','https://example.org/macos/sonoma.iso.7z','active',CURRENT_TIMESTAMP,0,0)",
		"INSERT INTO system_images VALUES (6,NULL,'proxmox','vm','amd64','android','bliss','https://example.org/Bliss-v16.iso','active',CURRENT_TIMESTAMP,0,0)",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	filtered, err = service.GetFilteredImages(2, "vm")
	if err != nil || len(filtered) != 1 || filtered[0].Name != "bliss" {
		t.Fatalf("PVE 6 installer catalog: %#v, %v", filtered, err)
	}
	if err := db.Exec("UPDATE providers SET version='7.4-20' WHERE id=2").Error; err != nil {
		t.Fatal(err)
	}
	if filtered, err = service.GetFilteredImages(2, "vm"); err != nil || len(filtered) != 3 {
		t.Fatalf("PVE 7 installer catalog: %#v, %v", filtered, err)
	}
}
