package checkin

import (
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

// EnsureDailyCheckinUniqueness backfills the day key without deleting history,
// then creates the unique constraint used by new check-ins. Historical
// duplicate rows receive a stable #ID suffix so the migration is lossless.
func EnsureDailyCheckinUniqueness(db *gorm.DB) error {
	var records []CheckinRecord
	if err := db.Order("id ASC").Find(&records).Error; err != nil {
		return err
	}
	seen := make(map[string]bool)
	for _, record := range records {
		day := record.CheckinDate
		if day == "" {
			createdAt := record.CreatedAt
			if createdAt.IsZero() {
				createdAt = time.Now()
			}
			day = createdAt.Format("2006-01-02")
		}
		key := fmt.Sprintf("%d:%d:%s", record.UserID, record.InstanceID, day)
		dayKey := day
		if seen[key] {
			dayKey = fmt.Sprintf("%s#%d", day, record.ID)
		} else {
			seen[key] = true
		}
		if record.CheckinDate != day || record.CheckinDayKey != dayKey {
			if err := db.Model(&CheckinRecord{}).Where("id = ?", record.ID).
				Updates(map[string]interface{}{"checkin_date": day, "checkin_day_key": dayKey}).Error; err != nil {
				return err
			}
		}
	}
	// Do not put the unique tag on the model. AutoMigrate would create the
	// constraint before this backfill and could fail on an installation that
	// already contains historical same-day rows. The explicit DDL below runs
	// after the lossless backfill and works for every supported local dialect.
	if db.Migrator().HasIndex(&CheckinRecord{}, "idx_checkin_user_instance_day") {
		if err := db.Migrator().DropIndex(&CheckinRecord{}, "idx_checkin_user_instance_day"); err != nil {
			return fmt.Errorf("删除旧签到唯一索引失败: %w", err)
		}
	}
	dialect := strings.ToLower(db.Dialector.Name())
	var query string
	switch dialect {
	case "sqlite":
		query = "CREATE UNIQUE INDEX IF NOT EXISTS idx_checkin_user_instance_day ON checkin_records (user_id, instance_id, checkin_day_key)"
	case "mysql", "mariadb":
		query = "CREATE UNIQUE INDEX idx_checkin_user_instance_day ON `checkin_records` (`user_id`, `instance_id`, `checkin_day_key`)"
	default:
		return fmt.Errorf("签到每日唯一约束不支持数据库方言 %s", dialect)
	}
	if err := db.Exec(query).Error; err != nil {
		// A repeated migration can race with another startup process. Treat an
		// already-existing index as success and preserve the normal error for any
		// other DDL failure.
		if !strings.Contains(strings.ToLower(err.Error()), "already exists") {
			return fmt.Errorf("创建签到每日唯一索引失败: %w", err)
		}
	}
	return nil
}
