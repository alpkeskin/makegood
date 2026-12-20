package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/testpg"
)

func TestDatabaseSetting(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "makegood.yaml")
	load := func(database string) (*config, error) {
		t.Helper()
		if err := os.WriteFile(cfg, []byte("database: "+database+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return loadConfig(cfg)
	}

	if _, err := load("postgres://u:secret@db.example.com/makegood"); err == nil || !strings.Contains(err.Error(), "env: or file:") {
		t.Errorf("a password in the file: %v", err)
	}
	t.Setenv("DB", "postgres://u:secret@db.example.com/makegood")
	if c, err := load("env:DB"); err != nil || c.Database != "postgres://u:secret@db.example.com/makegood" {
		t.Errorf("from the environment: %v %v", c, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "db.url"), []byte("postgresql://u:p@h/db\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := load("file:db.url"); err != nil || c.Database != "postgresql://u:p@h/db" {
		t.Errorf("from a file: %v %v", c, err)
	}
	if c, err := load("postgres://u@h/db?sslmode=require"); err != nil || c.Database != "postgres://u@h/db?sslmode=require" {
		t.Errorf("without a password, it may stay in the file: %v %v", c, err)
	}
	if c, err := load("data/x.db"); err != nil || c.Database != filepath.Join(dir, "data/x.db") {
		t.Errorf("a path: %v %v", c, err)
	}
}

func TestServeStopsWhenTheLockIsLost(t *testing.T) {
	if !testpg.On() {
		t.Skip(testpg.Var + " is not set")
	}
	cfg, logs, stop := live(t, "operations:\n  ping: { effect: none, request: { method: GET, url: \"http://127.0.0.1:1/\" } }\n")
	c, err := loadConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if n := testpg.KillLock(t, c.Database); n != 1 {
		t.Fatalf("found %d lock connections", n)
	}
	for range 500 {
		if strings.Contains(logs.String(), "lost the database lock") {
			if code := stop(); code == 0 {
				t.Error("stopped as if all was well")
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("still running without its lock: %s", logs)
}
