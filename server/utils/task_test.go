package utils

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type taskLogTestRow struct {
	ID           uint `gorm:"primarykey"`
	ProgressLogs string
}

func (taskLogTestRow) TableName() string { return "task_log_test_rows" }

func TestGetCreateTaskTimeout(t *testing.T) {
	tests := []struct {
		name         string
		providerType string
		instanceType string
		want         int
	}{
		{name: "docker container", providerType: "docker", instanceType: "container", want: 1800},
		{name: "incus container", providerType: "incus", instanceType: "container", want: 3600},
		{name: "incus vm", providerType: "incus", instanceType: "vm", want: 7200},
		{name: "lxd vm mixed case", providerType: "LXD", instanceType: "VM", want: 7200},
		{name: "kubevirt vm", providerType: "kubevirt", instanceType: "vm", want: 7200},
		{name: "kubevirt container", providerType: "kubevirt", instanceType: "container", want: 3600},
		{name: "generic vm", providerType: "cloud", instanceType: "vm", want: 3600},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := GetCreateTaskTimeout(tt.providerType, tt.instanceType); got != tt.want {
				t.Fatalf("GetCreateTaskTimeout(%q, %q) = %d, want %d", tt.providerType, tt.instanceType, got, tt.want)
			}
		})
	}
}

func TestGetCreateTaskTimeoutForImageWithLifecycleOverrides(t *testing.T) {
	base := GetCreateTaskTimeoutForImage("lxd", "container", "linux", "")
	if got, want := GetCreateTaskTimeoutForImageWithOverrides("lxd", "container", "linux", "", 0, 0, 0), 60*60+5*60+2*30+45*60; got != want {
		t.Fatalf("default lifecycle budgets were not included in task timeout: got %d, want %d", got, want)
	}
	got := GetCreateTaskTimeoutForImageWithOverrides("lxd", "container", "linux", "", 7200, 1200, 0)
	if want := 7200 + 1200 + 2*30 + 45*60; got != want {
		t.Fatalf("effective stage overrides were not included in task timeout: got %d, want %d (base %d)", got, want, base)
	}
	if got, want := GetCreateTaskTimeoutForImageWithOverrides("lxd", "container", "linux", "", 0, 0, 1800), 60*60+5*60+2*1800+45*60; got != want {
		t.Fatalf("guest boot override did not cover provider and SSH readiness: got %d, want %d", got, want)
	}
	if got, want := GetCreateTaskTimeoutForImageWithOverrides("lxd", "container", "linux", "", MaxImageLifecycleTimeoutSeconds+1, -10, 0), 60*60+5*60+2*30+45*60; got != want {
		t.Fatalf("invalid overrides should use provider defaults: got %d, want %d", got, want)
	}
}

func TestGetCreateTaskTimeoutForSlowProviderDefaults(t *testing.T) {
	if got, want := GetCreateTaskTimeoutForImageWithOverrides("docker", "container", "linux", "docker://redroid/redroid:latest", 0, 0, 0), 2*60*60+2*30*60+2*3*60+45*60; got != want {
		t.Fatalf("slow Docker default task budget = %d, want %d", got, want)
	}
	if got, want := GetCreateTaskTimeoutForImageWithOverrides("proxmox", "vm", "android", "https://images.example/bliss.iso/download", 0, 0, 0), 8*60*60+10*60+2*2*60+45*60; got != want {
		t.Fatalf("PVE installer default task budget = %d, want %d", got, want)
	}
}

func TestTaskLogAppendSQLiteRepairsLegacyValues(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:task_log_%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&taskLogTestRow{}); err != nil {
		t.Fatal(err)
	}
	entry := `{"t":"12:00:00","p":10,"m":"step"}`
	for _, initial := range []string{"", "[]", "null", "not-json", `{"old":true}`, `[{"t":"11:59:00","p":1,"m":"old"}]`} {
		row := taskLogTestRow{ProgressLogs: initial}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&taskLogTestRow{}).Where("id = ?", row.ID).
			Update("progress_logs", gorm.Expr(taskLogAppendSQL(db), entry, entry, entry, entry, entry)).Error; err != nil {
			t.Fatalf("append %q: %v", initial, err)
		}
		var saved taskLogTestRow
		if err := db.First(&saved, row.ID).Error; err != nil {
			t.Fatal(err)
		}
		var values []map[string]interface{}
		if err := json.Unmarshal([]byte(saved.ProgressLogs), &values); err != nil {
			t.Fatalf("append %q produced invalid JSON %q: %v", initial, saved.ProgressLogs, err)
		}
		if len(values) == 0 || values[len(values)-1]["m"] != "step" {
			t.Fatalf("append %q produced unexpected log %q", initial, saved.ProgressLogs)
		}
	}
}
