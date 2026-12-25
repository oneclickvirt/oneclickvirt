package checkin

import (
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestEnsureDailyCheckinUniquenessPreservesHistory(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:checkin-unique-test?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&CheckinRecord{}); err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	for _, record := range []CheckinRecord{
		{UserID: 1, InstanceID: 2, ProviderID: 3, CreatedAt: created, Method: "captcha", RenewalDays: 1, NewExpireAt: created.Add(24 * time.Hour)},
		{UserID: 1, InstanceID: 2, ProviderID: 3, CreatedAt: created.Add(time.Hour), Method: "pow", RenewalDays: 1, NewExpireAt: created.Add(48 * time.Hour)},
	} {
		if err := db.Create(&record).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := EnsureDailyCheckinUniqueness(db); err != nil {
		t.Fatal(err)
	}
	var records []CheckinRecord
	if err := db.Order("id").Find(&records).Error; err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || records[0].CheckinDayKey != "2026-12-25" || records[1].CheckinDayKey == "2026-12-25" {
		t.Fatalf("historical rows were not preserved with a stable day key: %#v", records)
	}
	third := CheckinRecord{UserID: 1, InstanceID: 2, ProviderID: 3, CreatedAt: created.Add(2 * time.Hour), Method: "captcha", RenewalDays: 1, NewExpireAt: created.Add(72 * time.Hour)}
	if err := db.Create(&third).Error; err == nil {
		t.Fatal("the daily unique index must reject a second active check-in")
	}
}
