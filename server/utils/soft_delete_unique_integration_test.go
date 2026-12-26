//go:build dbintegration

package utils

import (
	"fmt"
	"os"
	"strings"
	"testing"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestLiveSoftDeleteUniqueMigrationRefusesActiveDuplicates(t *testing.T) {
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
	db, err := gorm.Open(mysql.Open(config.FormatDSN()), &gorm.Config{})
	if err != nil {
		t.Fatalf("open dedicated database: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.Exec("DROP TABLE IF EXISTS `roles`").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Exec("DROP TABLE IF EXISTS `roles`").Error })
	if err := db.Exec("CREATE TABLE `roles` (`id` BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY, `name` VARCHAR(128), `deleted_at` DATETIME NULL, UNIQUE KEY `idx_role_name_deleted` (`name`, `deleted_at`)) ENGINE=InnoDB").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO `roles` (`name`, `deleted_at`) VALUES ('duplicate-role', NULL), ('duplicate-role', NULL)").Error; err != nil {
		t.Fatal(err)
	}

	if err := EnsureSoftDeleteUniqueIndexes(db); err == nil {
		t.Fatal("migration should refuse to choose between active duplicate rows")
	}
	if db.Migrator().HasColumn("roles", "active_unique_row") {
		t.Fatal("migration changed the schema before rejecting active duplicate rows")
	}
	if !db.Migrator().HasIndex("roles", "idx_role_name_deleted") {
		t.Fatal("migration dropped the legacy index after detecting active duplicates")
	}
	if db.Migrator().HasIndex("roles", "ux_roles_name_active") {
		t.Fatal("migration created a new unique index despite active duplicates")
	}
	var rows int64
	if err := db.Table("roles").Count(&rows).Error; err != nil || rows != 2 {
		t.Fatalf("migration changed duplicate row history: count=%d err=%v", rows, err)
	}
}

// TestLiveSoftDeleteUniqueIndexesMigrationCoversEverySpec exercises the full
// production index inventory against a real MySQL or MariaDB server. The
// SQLite unit test covers the same specs, while this test verifies generated
// active-row columns, real-engine index limits, old-index removal, data
// preservation, and reuse after soft deletion.
func TestLiveSoftDeleteUniqueIndexesMigrationCoversEverySpec(t *testing.T) {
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

	tables := uniqueTables()
	for _, table := range tables {
		if err := db.Exec("DROP TABLE IF EXISTS `" + table + "`").Error; err != nil {
			t.Fatalf("drop test table %s: %v", table, err)
		}
		table := table
		t.Cleanup(func() { _ = db.Exec("DROP TABLE IF EXISTS `" + table + "`").Error })
	}

	columnsByTable := make(map[string]map[string]struct{}, len(tables))
	for _, spec := range softDeleteUniqueSpecs {
		if columnsByTable[spec.table] == nil {
			columnsByTable[spec.table] = make(map[string]struct{})
		}
		for _, column := range spec.columns {
			columnsByTable[spec.table][column] = struct{}{}
		}
	}
	for _, spec := range softDeleteLookupIndexSpecs {
		if columnsByTable[spec.table] == nil {
			columnsByTable[spec.table] = make(map[string]struct{})
		}
		for _, column := range spec.columns {
			if column == "deleted_at" {
				continue
			}
			columnsByTable[spec.table][column] = struct{}{}
		}
	}

	for _, table := range tables {
		definitions := []string{"`id` BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY", "`deleted_at` DATETIME NULL"}
		for column := range columnsByTable[table] {
			definitions = append(definitions, fmt.Sprintf("`%s` %s NULL", column, mysqlUniqueTestColumnType(column)))
		}
		for _, spec := range softDeleteUniqueSpecs {
			if spec.table != table {
				continue
			}
			oldColumns := append(append([]string(nil), spec.columns...), "deleted_at")
			quoted := make([]string, len(oldColumns))
			for index, column := range oldColumns {
				quoted[index] = "`" + column + "`"
			}
			definitions = append(definitions, fmt.Sprintf("UNIQUE KEY `%s` (%s)", spec.old, strings.Join(quoted, ", ")))
		}
		for _, spec := range softDeleteLookupIndexSpecs {
			if spec.table != table {
				continue
			}
			quoted := make([]string, len(spec.columns))
			for index, column := range spec.columns {
				quoted[index] = "`" + column + "`"
			}
			definitions = append(definitions, fmt.Sprintf("UNIQUE KEY `%s` (%s)", spec.old, strings.Join(quoted, ", ")))
		}
		query := fmt.Sprintf("CREATE TABLE `%s` (%s) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4", table, strings.Join(definitions, ", "))
		if err := db.Exec(query).Error; err != nil {
			t.Fatalf("create legacy table %s: %v", table, err)
		}
	}

	// Repeated historical rows with separate deletion timestamps were valid
	// under the old composite unique indexes and must survive the migration.
	for index, spec := range softDeleteUniqueSpecs {
		for _, deletedAt := range []string{"2020-01-01 00:00:00", "2021-01-01 00:00:00"} {
			if err := insertSoftDeleteUniqueTestRow(db, spec, index, deletedAt); err != nil {
				t.Fatalf("seed historical rows for %s: %v", spec.name, err)
			}
		}
	}

	// A prior version could have created this unique active lookup index before
	// the catalogue gained multiple metadata aliases. The migration must remove
	// it while preserving the rows.
	if err := db.Exec("INSERT INTO `system_images` (`uuid`, `provider_type`, `instance_type`, `architecture`, `url`) VALUES ('catalog-a', 'qemu', 'vm', 'amd64', 'https://example.invalid/image.qcow2')").Error; err != nil {
		t.Fatalf("seed image catalogue aliases: %v", err)
	}
	if err := db.Exec("CREATE UNIQUE INDEX `ux_system_images_provider_type_arch_url_active` ON `system_images` (`provider_type`, `instance_type`, `architecture`, `url`)").Error; err != nil {
		t.Fatalf("create previous active image lookup index: %v", err)
	}

	if err := EnsureSoftDeleteUniqueIndexes(db); err != nil {
		t.Fatalf("migrate active-row indexes: %v", err)
	}
	if err := EnsureSoftDeleteUniqueIndexes(db); err != nil {
		t.Fatalf("repeat active-row migration: %v", err)
	}
	for _, spec := range softDeleteLookupIndexSpecs {
		if db.Migrator().HasIndex(spec.table, spec.old) {
			t.Fatalf("legacy unique lookup index %s remains", spec.old)
		}
		if spec.legacyUnique != "" && db.Migrator().HasIndex(spec.table, spec.legacyUnique) {
			t.Fatalf("previous active lookup index %s remains", spec.legacyUnique)
		}
		if !db.Migrator().HasIndex(spec.table, spec.name) {
			t.Fatalf("replacement lookup index %s is missing", spec.name)
		}
		var nonUnique int
		if err := db.Raw("SELECT NON_UNIQUE FROM information_schema.statistics WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND INDEX_NAME = ? LIMIT 1", spec.table, spec.name).Scan(&nonUnique).Error; err != nil {
			t.Fatalf("check replacement index uniqueness %s: %v", spec.name, err)
		}
		if nonUnique != 1 {
			t.Fatalf("catalogue lookup index %s must be non-unique, got NON_UNIQUE=%d", spec.name, nonUnique)
		}
	}
	if err := db.Exec("INSERT INTO `system_images` (`uuid`, `provider_type`, `instance_type`, `architecture`, `url`) VALUES ('catalog-b', 'qemu', 'vm', 'amd64', 'https://example.invalid/image.qcow2'), ('catalog-c', 'qemu', 'vm', 'amd64', 'https://example.invalid/image.qcow2')").Error; err != nil {
		t.Fatalf("distinct image UUIDs must be allowed to share an artifact URL: %v", err)
	}

	for index, spec := range softDeleteUniqueSpecs {
		t.Run(spec.name, func(t *testing.T) {
			if !db.Migrator().HasIndex(spec.table, spec.name) {
				t.Fatalf("new active-row unique index is missing on %s", spec.table)
			}
			if db.Migrator().HasIndex(spec.table, spec.old) {
				t.Fatalf("old soft-delete index %s remains on %s", spec.old, spec.table)
			}
			conditions := make([]string, 0, len(spec.columns)+1)
			values := make([]interface{}, 0, len(spec.columns))
			for _, column := range spec.columns {
				conditions = append(conditions, "`"+column+"` = ?")
				values = append(values, mysqlUniqueTestValue(column, index))
			}
			conditions = append(conditions, "`deleted_at` IS NOT NULL")
			var historicalRows int64
			if err := db.Table(spec.table).Where(strings.Join(conditions, " AND "), values...).Count(&historicalRows).Error; err != nil {
				t.Fatal(err)
			}
			if historicalRows < 2 {
				t.Fatalf("historical soft-deleted rows were lost: count=%d", historicalRows)
			}

			if err := insertSoftDeleteUniqueTestRow(db, spec, index, ""); err != nil {
				t.Fatalf("insert first active row: %v", err)
			}
			if err := insertSoftDeleteUniqueTestRow(db, spec, index, ""); err == nil {
				t.Fatal("active duplicate was accepted")
			}

			activeConditions := make([]string, 0, len(spec.columns)+1)
			activeValues := make([]interface{}, 0, len(spec.columns)+1)
			for _, column := range spec.columns {
				activeConditions = append(activeConditions, "`"+column+"` = ?")
				activeValues = append(activeValues, mysqlUniqueTestValue(column, index))
			}
			activeConditions = append(activeConditions, "`deleted_at` IS NULL")
			var activeID uint64
			query := "SELECT `id` FROM `" + spec.table + "` WHERE " + strings.Join(activeConditions, " AND ") + " ORDER BY `id` DESC LIMIT 1"
			if err := db.Raw(query, activeValues...).Scan(&activeID).Error; err != nil || activeID == 0 {
				t.Fatalf("find active row before soft delete: id=%d err=%v", activeID, err)
			}
			if err := db.Table(spec.table).Where("id = ?", activeID).Update("deleted_at", "2022-01-01 00:00:00").Error; err != nil {
				t.Fatalf("soft delete active row: %v", err)
			}
			if err := insertSoftDeleteUniqueTestRow(db, spec, index, ""); err != nil {
				t.Fatalf("key could not be reused after soft delete: %v", err)
			}
		})
	}
}

func liveDatabaseTestUser() string {
	if user := os.Getenv("OCV_TEST_DB_USER"); user != "" {
		return user
	}
	return "oneclickvirt"
}

func mysqlUniqueTestColumnType(column string) string {
	switch column {
	case "provider_id", "host_port", "user_id", "instance_id":
		return "BIGINT"
	case "uuid":
		return "VARCHAR(36)"
	case "name", "key":
		return "VARCHAR(128)"
	case "provider_type":
		return "VARCHAR(32)"
	case "instance_type":
		return "VARCHAR(16)"
	case "architecture":
		return "VARCHAR(32)"
	case "url":
		return "VARCHAR(512)"
	case "id_number_hash":
		return "VARCHAR(128)"
	default:
		return "VARCHAR(96)"
	}
}

func mysqlUniqueTestValue(column string, index int) interface{} {
	switch column {
	case "provider_id", "host_port", "user_id", "instance_id":
		return int64(index + 100)
	default:
		return fmt.Sprintf("soft-delete-%d", index)
	}
}

func insertSoftDeleteUniqueTestRow(db *gorm.DB, spec softDeleteUniqueSpec, index int, deletedAt string) error {
	columns := make([]string, 0, len(spec.columns)+1)
	placeholders := make([]string, 0, len(spec.columns)+1)
	values := make([]interface{}, 0, len(spec.columns)+1)
	for _, column := range spec.columns {
		columns = append(columns, "`"+column+"`")
		placeholders = append(placeholders, "?")
		values = append(values, mysqlUniqueTestValue(column, index))
	}
	if deletedAt != "" {
		columns = append(columns, "`deleted_at`")
		placeholders = append(placeholders, "?")
		values = append(values, deletedAt)
	}
	query := fmt.Sprintf("INSERT INTO `%s` (%s) VALUES (%s)", spec.table, strings.Join(columns, ", "), strings.Join(placeholders, ", "))
	return db.Exec(query, values...).Error
}
