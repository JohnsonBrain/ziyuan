package storage

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestSnapshotIncludesWALAndSurvivesFailedReplacement(t *testing.T) {
	dir := t.TempDir()
	db, err := InitDB(filepath.Join(dir, "live.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.db.Exec("INSERT INTO settings(key,value) VALUES ('snapshot-test','latest')"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "today.db")
	if err := db.BackupTo(path); err != nil {
		t.Fatal(err)
	}
	snapshot, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	var value string
	err = snapshot.QueryRow("SELECT value FROM settings WHERE key='snapshot-test'").Scan(&value)
	snapshot.Close()
	if err != nil || value != "latest" {
		t.Fatalf("snapshot value %q, err %v", value, err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := db.BackupTo(path); err == nil {
		t.Fatal("expected snapshot failure")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("previous snapshot changed: %v", err)
	}
}
