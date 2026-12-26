//go:build dbintegration

package database

import (
	"os"
	"testing"

	"oneclickvirt/global"
	"oneclickvirt/utils"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestLivePortsActiveUniqueIndexMigration(t *testing.T) {
	address := os.Getenv("OCV_TEST_DB_ADDR")
	password := os.Getenv("OCV_TEST_DB_PASSWORD")
	databaseName := os.Getenv("OCV_TEST_DB_NAME")
	if address == "" || password == "" || databaseName == "" {
		t.Skip("real MySQL or MariaDB test environment is not configured")
	}

	config := mysqlDriver.NewConfig()
	config.User = liveDatabaseTestUser()
	config.Passwd = password
	config.Net = "tcp"
	config.Addr = address
	config.DBName = databaseName
	config.ParseTime = true
	config.Params = map[string]string{"charset": "utf8mb4"}
	db, err := gorm.Open(mysql.Open(config.FormatDSN()), &gorm.Config{})
	if err != nil {
		t.Fatalf("open dedicated database: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.Exec("DROP TABLE IF EXISTS `ports`").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Exec("DROP TABLE IF EXISTS `ports`").Error })
	createTable := "CREATE TABLE `ports` (`id` BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY, `provider_id` BIGINT NOT NULL, `host_port` INT NOT NULL, `deleted_at` DATETIME NULL, UNIQUE KEY `idx_provider_host_port` (`provider_id`, `host_port`, `deleted_at`)) ENGINE=InnoDB"
	if err := db.Exec(createTable).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO `ports` (`provider_id`, `host_port`, `deleted_at`) VALUES (7, 22000, '2020-01-01 00:00:00'), (7, 22000, '2021-01-01 00:00:00'), (7, 22000, NULL)").Error; err != nil {
		t.Fatalf("seed legacy soft-deleted and active rows: %v", err)
	}

	if err := utils.EnsureSoftDeleteUniqueIndexes(db); err != nil {
		t.Fatalf("first active-row migration: %v", err)
	}
	if err := utils.EnsureSoftDeleteUniqueIndexes(db); err != nil {
		t.Fatalf("repeated active-row migration: %v", err)
	}
	if !db.Migrator().HasIndex("ports", "ux_ports_provider_host_port_active") {
		t.Fatal("new active-row unique index is missing")
	}
	var historyRows int64
	if err := db.Table("ports").Count(&historyRows).Error; err != nil || historyRows != 3 {
		t.Fatalf("migration changed historical rows: count=%d err=%v", historyRows, err)
	}
	if err := db.Exec("INSERT INTO `ports` (`provider_id`, `host_port`, `deleted_at`) VALUES (7, 22000, NULL)").Error; err == nil {
		t.Fatal("active duplicate port was accepted")
	}
	if err := db.Exec("UPDATE `ports` SET `deleted_at` = '2022-01-01 00:00:00' WHERE `provider_id` = 7 AND `host_port` = 22000 AND `deleted_at` IS NULL").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO `ports` (`provider_id`, `host_port`, `deleted_at`) VALUES (7, 22000, NULL)").Error; err != nil {
		t.Fatalf("port could not be reused after soft delete: %v", err)
	}

	previousDB, previousLogger := global.GetDB(), global.APP_LOG
	global.SetDB(db)
	global.APP_LOG = zap.NewNop()
	t.Cleanup(func() {
		global.SetDB(previousDB)
		global.APP_LOG = previousLogger
	})
	if err := (&DatabaseService{}).MigratePortsIndex(); err != nil {
		t.Fatalf("legacy ports migration hook failed after new migration: %v", err)
	}
	if !db.Migrator().HasIndex("ports", "ux_ports_provider_host_port_active") {
		t.Fatal("legacy migration hook removed the new active-row index")
	}
	if err := db.Table("ports").Count(&historyRows).Error; err != nil || historyRows != 4 {
		t.Fatalf("legacy migration hook changed port history: count=%d err=%v", historyRows, err)
	}
	if err := utils.EnsureSoftDeleteUniqueIndexes(db); err != nil {
		t.Fatalf("migration after legacy hook: %v", err)
	}
	if err := db.Exec("INSERT INTO `ports` (`provider_id`, `host_port`, `deleted_at`) VALUES (7, 22000, NULL)").Error; err == nil {
		t.Fatal("active duplicate port was accepted after legacy hook")
	}
}

func liveDatabaseTestUser() string {
	if user := os.Getenv("OCV_TEST_DB_USER"); user != "" {
		return user
	}
	return "oneclickvirt"
}
