package initialize

import (
	"fmt"
	"testing"
	"time"

	"oneclickvirt/global"

	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// RegisterTables is the real application migration path. Keep this smoke test
// on SQLite so index-name collisions and the soft-delete migration are caught
// before a release is built.
func TestRegisterTablesCompletesSQLiteMigration(t *testing.T) {
	dsn := fmt.Sprintf("file:register_tables_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Error)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	previousDB, previousLog := global.GetDB(), global.APP_LOG
	global.SetDB(db)
	global.APP_LOG = zap.NewNop()
	t.Cleanup(func() {
		global.SetDB(previousDB)
		global.APP_LOG = previousLog
	})

	if err := RegisterTables(db); err != nil {
		t.Fatal(err)
	}
	var createdTables []string
	if err := db.Raw("SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name").Scan(&createdTables).Error; err != nil {
		t.Fatal(err)
	}

	for _, table := range []string{
		"users", "roles", "instances", "ports", "system_configs", "system_images",
		"invite_codes", "block_rules", "kyc_records", "o_auth2_providers",
		"instance_snapshots", "agent_monitors", "monitoring_configs",
		"pmacct_monitors", "hardware_test_reports", "api_tokens",
	} {
		if !db.Migrator().HasTable(table) {
			t.Errorf("application migration did not create table %s (created tables: %v)", table, createdTables)
		}
	}
	for _, index := range []struct{ table, name string }{
		{"users", "ux_users_username_active"},
		{"instances", "ux_instances_name_provider_active"},
		{"ports", "ux_ports_provider_host_port_active"},
		{"system_configs", "ux_system_configs_key_category_active"},
		{"system_images", "ux_system_images_uuid_active"},
	} {
		if !db.Migrator().HasIndex(index.table, index.name) {
			t.Errorf("application migration did not create %s on %s", index.name, index.table)
		}
	}
}
