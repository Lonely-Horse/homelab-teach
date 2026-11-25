package db_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"homelab-teach/internal/db"
)

func TestEnsureDailyBackupOncePerDay(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	created, rel, err := store.EnsureDailyBackup(t.Context(), dir, now)
	if err != nil {
		t.Fatalf("first backup: %v", err)
	}
	if !created || rel == "" {
		t.Fatalf("first backup = %v %q, want created", created, rel)
	}
	info, err := os.Stat(filepath.Join(dir, rel))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("perm = %o, want 600（FR-14 验收 3）", perm)
	}

	// 同一天再跑一次：不新建。
	created, _, err = store.EnsureDailyBackup(t.Context(), dir, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("second backup in the same day should be skipped")
	}

	// 超过 24 小时：新建一份。
	created, rel2, err := store.EnsureDailyBackup(t.Context(), dir, now.Add(25*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !created || rel2 == rel {
		t.Fatalf("next-day backup = %v %q (first %q)", created, rel2, rel)
	}
}

func TestPruneBackupsOnlyAutoAndOld(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	backupDir := filepath.Join(dir, "backups")
	if err := os.MkdirAll(backupDir, 0o750); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	write := func(name string, age time.Duration) {
		p := filepath.Join(backupDir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	write("auto-old.db", 8*24*time.Hour)        // 该删
	write("auto-fresh.db", 2*time.Hour)         // 该留
	write("app-manual-old.db", 30*24*time.Hour) // 手动备份不归它管

	removed, err := db.PruneBackups(backupDir, db.BackupPrefixAuto, db.AutoBackupKeep, now)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	if _, err := os.Stat(filepath.Join(backupDir, "auto-old.db")); !os.IsNotExist(err) {
		t.Fatal("old auto backup not removed")
	}
	for _, keep := range []string{"auto-fresh.db", "app-manual-old.db"} {
		if _, err := os.Stat(filepath.Join(backupDir, keep)); err != nil {
			t.Fatalf("%s should be kept: %v", keep, err)
		}
	}
}

func TestPruneTrash(t *testing.T) {
	dir := t.TempDir()
	trash := filepath.Join(dir, "trash")
	if err := os.MkdirAll(trash, 0o750); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	write := func(name string, age time.Duration) {
		p := filepath.Join(trash, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	write("old.html", 40*24*time.Hour)
	write("old.json", 40*24*time.Hour)
	write("fresh.html", time.Hour)
	write("fresh.json", time.Hour)

	n, err := db.PruneTrash(dir, db.TrashKeep, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("removed = %d, want 1", n)
	}
	for _, gone := range []string{"old.html", "old.json"} {
		if _, err := os.Stat(filepath.Join(trash, gone)); !os.IsNotExist(err) {
			t.Fatalf("%s 应该被删除", gone)
		}
	}
	for _, kept := range []string{"fresh.html", "fresh.json"} {
		if _, err := os.Stat(filepath.Join(trash, kept)); err != nil {
			t.Fatalf("%s 应该保留: %v", kept, err)
		}
	}
}
