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
	if err := EnsureSoftDeleteUniqueIndexes(db); err != nil {
		t.Fatal(err)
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
