package utils

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

type softDeleteUniqueSpec struct {
	table   string
	old     string
	name    string
	columns []string
}

type softDeleteLookupIndexSpec struct {
	table        string
	old          string
	legacyUnique string
	name         string
	columns      []string
}

var softDeleteUniqueSpecs = []softDeleteUniqueSpec{
	{table: "users", old: "idx_user_username_deleted", name: "ux_users_username_active", columns: []string{"username"}},
	{table: "instances", old: "idx_instance_name_provider", name: "ux_instances_name_provider_active", columns: []string{"name", "provider_id"}},
	{table: "ports", old: "idx_provider_host_port", name: "ux_ports_provider_host_port_active", columns: []string{"provider_id", "host_port"}},
	{table: "roles", old: "idx_role_name_deleted", name: "ux_roles_name_active", columns: []string{"name"}},
	{table: "system_configs", old: "idx_system_configs_cat_key", name: "ux_system_configs_key_category_active", columns: []string{"key", "category"}},
	{table: "system_images", old: "idx_system_image_uuid_deleted", name: "ux_system_images_uuid_active", columns: []string{"uuid"}},
	{table: "invite_codes", old: "idx_invite_code_deleted", name: "ux_invite_codes_code_active", columns: []string{"code"}},
	{table: "block_rules", old: "idx_block_rule_name_deleted", name: "ux_block_rules_name_active", columns: []string{"name"}},
	{table: "kyc_records", old: "idx_kyc_user_deleted", name: "ux_kyc_records_user_active", columns: []string{"user_id"}},
	{table: "kyc_records", old: "idx_kyc_id_hash_deleted", name: "ux_kyc_records_id_hash_active", columns: []string{"id_number_hash"}},
	{table: "o_auth2_providers", old: "idx_oauth2_provider_name_deleted", name: "ux_o_auth2_providers_name_active", columns: []string{"name"}},
	{table: "instance_snapshots", old: "idx_snapshot_instance_name_deleted", name: "ux_instance_snapshots_instance_name_active", columns: []string{"instance_id", "name"}},
	{table: "agent_monitors", old: "uk_instance", name: "ux_agent_monitors_instance_active", columns: []string{"instance_id"}},
	{table: "monitoring_configs", old: "uk_provider", name: "ux_monitoring_configs_provider_active", columns: []string{"provider_id"}},
	{table: "pmacct_monitors", old: "idx_pmacct_monitor_instance_deleted", name: "ux_pmacct_monitors_instance_active", columns: []string{"instance_id"}},
	{table: "hardware_test_reports", old: "idx_hardware_report_provider_deleted", name: "ux_hardware_test_reports_provider_active", columns: []string{"provider_id"}},
}

// System image URLs are lookup fields, not row identity. The built-in image
// catalogue intentionally contains multiple entries for the same artifact
// when OS labels, versions, or historical metadata differ. Keep these indexes
// non-unique and enforce soft-delete uniqueness only for the image UUID.
var softDeleteLookupIndexSpecs = []softDeleteLookupIndexSpec{
	{table: "system_images", old: "idx_system_image_provider_url_deleted", name: "idx_system_images_provider_url_deleted", columns: []string{"provider_type", "url", "deleted_at"}},
	{table: "system_images", old: "idx_system_image_provider_url_type_arch_deleted", legacyUnique: "ux_system_images_provider_type_arch_url_active", name: "idx_system_images_provider_type_arch_url_deleted", columns: []string{"provider_type", "instance_type", "architecture", "url", "deleted_at"}},
}

// EnsureSoftDeleteUniqueIndexes replaces the common but incorrect
// (business_key, deleted_at) uniqueness pattern. Active rows are unique while
// any number of historical soft-deleted rows remain valid. The migration
// refuses to guess when active duplicate data already exists.
func EnsureSoftDeleteUniqueIndexes(db *gorm.DB) error {
	dialect := strings.ToLower(db.Dialector.Name())
	if dialect != "sqlite" && dialect != "mysql" && dialect != "mariadb" {
		return nil
	}
	// Preflight the entire migration before changing any schema. MySQL and
	// MariaDB DDL is not transactional, so checking one table at a time while
	// dropping old indexes could leave earlier tables migrated if a later table
	// contains duplicate active data.
	for _, spec := range softDeleteUniqueSpecs {
		if !db.Migrator().HasTable(spec.table) {
			continue
		}
		if err := ensureNoActiveDuplicate(db, spec); err != nil {
			return err
		}
	}
	if dialect == "mysql" || dialect == "mariadb" {
		if err := ensureMySQLActiveUniqueColumn(db); err != nil {
			return err
		}
	}
	for _, spec := range softDeleteUniqueSpecs {
		// The startup migration can also be invoked from the first-run setup
		// path while a legacy database is still being created table by table.
		// Missing tables will be handled on the next pass after AutoMigrate.
		if !db.Migrator().HasTable(spec.table) {
			continue
		}
		if db.Migrator().HasIndex(spec.table, spec.old) {
			if err := db.Migrator().DropIndex(spec.table, spec.old); err != nil {
				return fmt.Errorf("删除旧软删除索引 %s.%s 失败: %w", spec.table, spec.old, err)
			}
		}
		if dialect == "sqlite" {
			if err := createSQLitePartialUnique(db, spec); err != nil {
				return err
			}
		} else if err := createMySQLActiveUnique(db, spec); err != nil {
			return err
		}
	}
	if err := ensureSoftDeleteLookupIndexes(db); err != nil {
		return err
	}
	return nil
}

func ensureSoftDeleteLookupIndexes(db *gorm.DB) error {
	for _, spec := range softDeleteLookupIndexSpecs {
		if !db.Migrator().HasTable(spec.table) {
			continue
		}
		if db.Migrator().HasIndex(spec.table, spec.old) {
			if err := db.Migrator().DropIndex(spec.table, spec.old); err != nil {
				return fmt.Errorf("删除镜像目录旧查找索引 %s.%s 失败: %w", spec.table, spec.old, err)
			}
		}
		if spec.legacyUnique != "" && db.Migrator().HasIndex(spec.table, spec.legacyUnique) {
			if err := db.Migrator().DropIndex(spec.table, spec.legacyUnique); err != nil {
				return fmt.Errorf("删除镜像目录旧唯一索引 %s.%s 失败: %w", spec.table, spec.legacyUnique, err)
			}
		}
		if db.Migrator().HasIndex(spec.table, spec.name) {
			continue
		}
		columns := make([]string, len(spec.columns))
		for index, column := range spec.columns {
			columns[index] = quoteSoftDeleteIdentifier(column)
		}
		query := fmt.Sprintf("CREATE INDEX %s ON %s (%s)", quoteSoftDeleteIdentifier(spec.name), quoteSoftDeleteIdentifier(spec.table), strings.Join(columns, ", "))
		if err := db.Exec(query).Error; err != nil {
			return fmt.Errorf("创建镜像目录查找索引 %s 失败: %w", spec.name, err)
		}
	}
	return nil
}

func ensureMySQLActiveUniqueColumn(db *gorm.DB) error {
	for _, table := range uniqueTables() {
		if !db.Migrator().HasTable(table) {
			continue
		}
		if db.Migrator().HasColumn(table, "active_unique_row") {
			continue
		}
		// MySQL does not allow a generated column to reference an AUTO_INCREMENT
		// primary key. A NULL marker for soft-deleted rows gives the same desired
		// behavior because MySQL and MariaDB unique indexes allow multiple NULLs.
		query := fmt.Sprintf("ALTER TABLE `%s` ADD COLUMN `active_unique_row` TINYINT GENERATED ALWAYS AS (IF(`deleted_at` IS NULL, 1, NULL)) STORED", table)
		if err := db.Exec(query).Error; err != nil {
			return fmt.Errorf("为 %s 添加软删除唯一辅助列失败: %w", table, err)
		}
	}
	return nil
}

func uniqueTables() []string {
	seen := map[string]bool{}
	result := make([]string, 0)
	for _, spec := range softDeleteUniqueSpecs {
		if !seen[spec.table] {
			seen[spec.table] = true
			result = append(result, spec.table)
		}
	}
	return result
}

func ensureNoActiveDuplicate(db *gorm.DB, spec softDeleteUniqueSpec) error {
	columns := make([]string, len(spec.columns))
	for index, column := range spec.columns {
		columns[index] = quoteSoftDeleteIdentifier(column)
	}
	columnList := strings.Join(columns, ", ")
	table := quoteSoftDeleteIdentifier(spec.table)
	query := fmt.Sprintf("SELECT %s, COUNT(*) AS duplicate_count FROM %s WHERE %s IS NULL GROUP BY %s HAVING COUNT(*) > 1 LIMIT 1", columnList, table, quoteSoftDeleteIdentifier("deleted_at"), columnList)
	rows, err := db.Raw(query).Rows()
	if err != nil {
		return fmt.Errorf("检查 %s 活跃重复数据失败: %w", spec.table, err)
	}
	defer rows.Close()
	if rows.Next() {
		return fmt.Errorf("%s 的唯一键字段 %s 存在活跃重复数据，无法安全建立唯一约束，请先人工处理", spec.table, strings.Join(spec.columns, ", "))
	}
	return rows.Err()
}

func createSQLitePartialUnique(db *gorm.DB, spec softDeleteUniqueSpec) error {
	if db.Migrator().HasIndex(spec.table, spec.name) {
		return nil
	}
	columns := make([]string, len(spec.columns))
	for index, column := range spec.columns {
		columns[index] = quoteSoftDeleteIdentifier(column)
	}
	query := fmt.Sprintf("CREATE UNIQUE INDEX IF NOT EXISTS %s ON %s (%s) WHERE %s IS NULL", quoteSoftDeleteIdentifier(spec.name), quoteSoftDeleteIdentifier(spec.table), strings.Join(columns, ", "), quoteSoftDeleteIdentifier("deleted_at"))
	if err := db.Exec(query).Error; err != nil {
		return fmt.Errorf("创建 SQLite 活跃唯一索引 %s 失败: %w", spec.name, err)
	}
	return nil
}

func createMySQLActiveUnique(db *gorm.DB, spec softDeleteUniqueSpec) error {
	if db.Migrator().HasIndex(spec.table, spec.name) {
		return nil
	}
	columns := make([]string, 0, len(spec.columns)+1)
	for _, column := range spec.columns {
		columns = append(columns, quoteSoftDeleteIdentifier(column))
	}
	columns = append(columns, quoteSoftDeleteIdentifier("active_unique_row"))
	query := fmt.Sprintf("CREATE UNIQUE INDEX %s ON %s (%s)", quoteSoftDeleteIdentifier(spec.name), quoteSoftDeleteIdentifier(spec.table), strings.Join(columns, ", "))
	if err := db.Exec(query).Error; err != nil {
		return fmt.Errorf("创建 MySQL 活跃唯一索引 %s 失败: %w", spec.name, err)
	}
	return nil
}

func quoteSoftDeleteIdentifier(value string) string {
	return "`" + strings.ReplaceAll(value, "`", "``") + "`"
}
