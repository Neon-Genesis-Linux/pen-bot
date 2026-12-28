package db

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstanceFileName(t *testing.T) {
	for _, id := range []string{"pen-bot-1", "a_B-c1", "ab", strings.Repeat("x", 236)} {
		if got, err := instanceFileName(id); err != nil || got != "pen-bot-"+id+".db" {
			t.Errorf("instanceFileName(%q) = %q, %v", id, got, err)
		}
	}
	for _, id := range []string{"///", "..", "../evil", `a\b`, "a/b", "a?b", "a b", "🐟", strings.Repeat("x", 237)} {
		if got, err := instanceFileName(id); got != "" || !errors.Is(err, ErrInvalidInstanceID) {
			t.Errorf("instanceFileName(%q) = %q, %v", id, got, err)
		}
	}
}

func TestInstanceDatabasePath(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("DB_PATH", "")
	t.Setenv("DB_BOT_INSTANCE_ID", "a/b")
	if _, err := NewFromEnv(); !errors.Is(err, ErrInvalidInstanceID) {
		t.Fatalf("ambiguous ID: %v", err)
	}
	if _, err := os.Stat(defaultDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected database directory: %v", err)
	}

	t.Setenv("DB_BOT_INSTANCE_ID", "")
	database, err := NewFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec("CREATE TABLE existing (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}

	t.Setenv("DB_PATH", filepath.Join(defaultDir, "pen-bot-default.db"))
	t.Setenv("DB_BOT_INSTANCE_ID", "///")
	existing, err := NewFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	defer existing.Close()
	if _, err := existing.Exec("INSERT INTO existing DEFAULT VALUES"); err != nil {
		t.Fatalf("DB_PATH did not reopen the original database: %v", err)
	}
}

// TestDSNResolvesToAnAbsolutePath checks that the connection string names one
// file whatever the working directory is.
func TestDSNResolvesToAnAbsolutePath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pen-bot.db")

	got, err := dsn(path)
	if err != nil {
		t.Fatalf("dsn: %v", err)
	}

	if !strings.HasPrefix(got, "file:///") {
		t.Errorf("got %q, want an absolute file URI", got)
	}
	if !strings.Contains(got, "pen-bot.db") {
		t.Errorf("got %q, want it to name the database file", got)
	}
	for _, want := range []string{"_pragma=journal_mode(WAL)", "_time_integer_format=unix_milli", "_inttotime=1", "_txlock=immediate"} {
		if !strings.Contains(got, want) {
			t.Errorf("got %q, want it to contain %q", got, want)
		}
	}
}

// TestDSNCreatesTheParentDirectory checks that the directory holding the
// database is created, because SQLite does not create it itself.
func TestDSNCreatesTheParentDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "deeper")
	path := filepath.Join(dir, "pen-bot.db")

	if _, err := dsn(path); err != nil {
		t.Fatalf("dsn: %v", err)
	}

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat parent directory: %v", err)
	}
	if !info.IsDir() {
		t.Error("got a file, want a directory")
	}
}
