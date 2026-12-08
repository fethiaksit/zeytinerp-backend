package db

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestRunMigrationsIgnoresAppleDoubleMetadata(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "001_probe.up.sql"), []byte("CREATE TABLE migration_probe(id INTEGER);"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "._001_probe.up.sql"), []byte("APPLEDOUBLE-NOT-SQL"), 0600); err != nil {
		t.Fatal(err)
	}
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err = RunMigrations(context.Background(), database, dir); err != nil {
		t.Fatal(err)
	}
	if !database.Migrator().HasTable("migration_probe") {
		t.Fatal("real migration was skipped")
	}
}
