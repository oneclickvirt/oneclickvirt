package utils

import (
	"fmt"
	"strings"
	"testing"

	userModel "oneclickvirt/model/user"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestEnsureSoftDeleteUniqueIndexesSQLite(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:soft-delete-unique-test?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&userModel.User{}); err != nil {
		t.Fatal(err)
	}
	if err := EnsureSoftDeleteUniqueIndexes(db); err != nil {
		t.Fatal(err)
	}

	first := userModel.User{UUID: "u-1", Username: "same", Password: "hash"}
	if err := db.Create(&first).Error; err != nil {
		t.Fatal(err)
	}
	duplicate := userModel.User{UUID: "u-2", Username: "same", Password: "hash"}
	if err := db.Create(&duplicate).Error; err == nil {
		t.Fatal("active usernames must be unique")
	}
	if err := db.Model(&userModel.User{}).Where("id = ?", first.ID).Update("deleted_at", gorm.Expr("CURRENT_TIMESTAMP")).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&duplicate).Error; err != nil {
		t.Fatalf("a soft-deleted username should be reusable: %v", err)
	}
}

func TestEnsureSoftDeleteUniqueIndexesRefusesActiveDuplicatesWithoutDroppingLegacyIndex(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:soft-delete-unique-duplicates-test?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE roles (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT, deleted_at DATETIME)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE UNIQUE INDEX idx_role_name_deleted ON roles (name, deleted_at)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO roles (name, deleted_at) VALUES ('duplicate-role', NULL), ('duplicate-role', NULL)`).Error; err != nil {
		t.Fatal(err)
	}

	if err := EnsureSoftDeleteUniqueIndexes(db); err == nil {
		t.Fatal("migration should refuse to choose between active duplicate rows")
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

func TestEnsureSoftDeleteUniqueIndexesPreflightsAllTablesBeforeSchemaChanges(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:soft-delete-unique-preflight-test?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT, deleted_at DATETIME)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE UNIQUE INDEX idx_user_username_deleted ON users (username, deleted_at)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE roles (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT, deleted_at DATETIME)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE UNIQUE INDEX idx_role_name_deleted ON roles (name, deleted_at)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO roles (name, deleted_at) VALUES ('duplicate-role', NULL), ('duplicate-role', NULL)`).Error; err != nil {
		t.Fatal(err)
	}

	if err := EnsureSoftDeleteUniqueIndexes(db); err == nil {
		t.Fatal("migration should refuse to choose between active duplicate rows")
	}
	for table, index := range map[string]string{
		"users": "idx_user_username_deleted",
		"roles": "idx_role_name_deleted",
	} {
		if !db.Migrator().HasIndex(table, index) {
			t.Fatalf("preflight dropped legacy index %s.%s", table, index)
		}
	}
	if db.Migrator().HasIndex("users", "ux_users_username_active") {
		t.Fatal("preflight created an active unique index on an earlier table")
	}
}

func TestEnsureSoftDeleteUniqueIndexesSQLiteCoversEverySpec(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:soft-delete-unique-all-test?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}

	columnsByTable := make(map[string]map[string]struct{})
	for _, spec := range softDeleteUniqueSpecs {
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
	quote := func(value string) string { return `"` + strings.ReplaceAll(value, `"`, `""`) + `"` }
	for table, columns := range columnsByTable {
		definitions := []string{`"id" INTEGER PRIMARY KEY AUTOINCREMENT`, `"deleted_at" DATETIME`}
		for column := range columns {
			definitions = append(definitions, quote(column)+" TEXT")
		}
		if err := db.Exec(fmt.Sprintf("CREATE TABLE %s (%s)", quote(table), strings.Join(definitions, ", "))).Error; err != nil {
			t.Fatalf("create %s: %v", table, err)
		}
	}
	for _, spec := range softDeleteLookupIndexSpecs {
		columns := make([]string, len(spec.columns))
		for index, column := range spec.columns {
			columns[index] = quote(column)
		}
		if err := db.Exec(fmt.Sprintf("CREATE UNIQUE INDEX %s ON %s (%s)", quote(spec.old), quote(spec.table), strings.Join(columns, ", "))).Error; err != nil {
			t.Fatalf("create legacy lookup index %s: %v", spec.old, err)
		}
	}
	if err := db.Exec(`INSERT INTO "system_images" ("uuid", "provider_type", "instance_type", "architecture", "url") VALUES ('image-a', 'qemu', 'vm', 'amd64', 'https://example.invalid/image.qcow2')`).Error; err != nil {
		t.Fatalf("seed distinct image rows that share an artifact URL: %v", err)
	}
	if err := db.Exec(`CREATE UNIQUE INDEX "ux_system_images_provider_type_arch_url_active" ON "system_images" ("provider_type", "instance_type", "architecture", "url") WHERE "deleted_at" IS NULL`).Error; err != nil {
		t.Fatalf("create legacy replacement image index: %v", err)
	}
	if err := EnsureSoftDeleteUniqueIndexes(db); err != nil {
		t.Fatal(err)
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
	}
	if err := db.Exec(`INSERT INTO "system_images" ("uuid", "provider_type", "instance_type", "architecture", "url") VALUES ('image-b', 'qemu', 'vm', 'amd64', 'https://example.invalid/image.qcow2'), ('image-c', 'qemu', 'vm', 'amd64', 'https://example.invalid/image.qcow2')`).Error; err != nil {
		t.Fatalf("distinct image UUIDs must be allowed to share an artifact URL: %v", err)
	}

	for specIndex, spec := range softDeleteUniqueSpecs {
		if !db.Migrator().HasIndex(spec.table, spec.name) {
			t.Fatalf("missing migrated index %s on %s", spec.name, spec.table)
		}
		value := fmt.Sprintf("spec-%d", specIndex)
		columns := make([]string, len(spec.columns))
		placeholders := make([]string, len(spec.columns))
		values := make([]interface{}, len(spec.columns))
		for index, column := range spec.columns {
			columns[index] = quote(column)
			placeholders[index] = "?"
			values[index] = value
		}
		insert := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", quote(spec.table), strings.Join(columns, ", "), strings.Join(placeholders, ", "))
		if err := db.Exec(insert, values...).Error; err != nil {
			t.Fatalf("insert active row for %s: %v", spec.name, err)
		}
		if err := db.Exec(insert, values...).Error; err == nil {
			t.Fatalf("active duplicate was accepted by %s", spec.name)
		}
		if err := db.Exec(fmt.Sprintf("UPDATE %s SET \"deleted_at\" = CURRENT_TIMESTAMP WHERE \"id\" = (SELECT MAX(\"id\") FROM %s)", quote(spec.table), quote(spec.table))).Error; err != nil {
			t.Fatalf("soft delete row for %s: %v", spec.name, err)
		}
		if err := db.Exec(insert, values...).Error; err != nil {
			t.Fatalf("soft-deleted value was not reusable for %s: %v", spec.name, err)
		}
	}
}
