package install

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"agenthub.dev/agenthub/internal/config"
	"agenthub.dev/agenthub/internal/infrastructure/database"
)

func setupPrune(t *testing.T, maxCount int, maxBytes int64) (*Service, *database.DB, string) {
	t.Helper()
	home := t.TempDir()
	cfg := config.DefaultConfig(home)
	cfg.Security.BackupMaxCount = &maxCount
	cfg.Security.BackupMaxBytes = &maxBytes
	paths := cfg.ResolvedPaths()
	if err := os.MkdirAll(paths.Backups, 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := database.OpenAndMigrate(paths.Database, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.EnsureWorkspace(cfg.Workspace.ID, cfg.Workspace.Name, cfg.Workspace.Root, home); err != nil {
		t.Fatal(err)
	}
	return New(db, cfg), db, paths.Backups
}

func makeBackupDir(t *testing.T, root, name string, size int, mod time.Time) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "f.bin"), make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(dir, mod, mod); err != nil {
		t.Fatal(err)
	}
}

// TestPruneBackupsCount 验证按数量保留最近 N 个，且未结束 operation 的备份被跳过。
func TestPruneBackupsCount(t *testing.T) {
	svc, db, root := setupPrune(t, 2, 1<<20)
	defer db.Close()
	base := time.Now().Add(-time.Hour)
	makeBackupDir(t, root, "op1", 10, base)
	makeBackupDir(t, root, "op2", 10, base.Add(time.Minute))
	makeBackupDir(t, root, "op3", 10, base.Add(2*time.Minute))
	makeBackupDir(t, root, "op4", 10, base.Add(3*time.Minute))
	// op2 对应未结束 operation → 必须保留（即使超出数量上限）
	if _, err := db.Exec(`INSERT INTO operations (id, workspace_id, operation_type, status, started_at, journal_path) VALUES ('op2', ?, 'install', 'staged', 'now', 'x')`, svc.Cfg.Workspace.ID); err != nil {
		t.Fatal(err)
	}
	if n := svc.PruneBackups(); n != 1 {
		t.Errorf("pruned = %d, want 1", n)
	}
	for name, want := range map[string]bool{"op1": false, "op2": true, "op3": true, "op4": true} {
		_, err := os.Stat(filepath.Join(root, name))
		if exists := err == nil; exists != want {
			t.Errorf("%s exists=%v, want %v", name, exists, want)
		}
	}
}

// TestPruneBackupsBytes 验证超出 backup_max_bytes 时从最旧开始删（至少保留最新 1 个）。
func TestPruneBackupsBytes(t *testing.T) {
	svc, db, root := setupPrune(t, 10, 1)
	defer db.Close()
	base := time.Now().Add(-time.Hour)
	makeBackupDir(t, root, "op1", 100, base)
	makeBackupDir(t, root, "op2", 100, base.Add(time.Minute))
	makeBackupDir(t, root, "op3", 100, base.Add(2*time.Minute))
	svc.PruneBackups()
	if _, err := os.Stat(filepath.Join(root, "op3")); err != nil {
		t.Errorf("newest backup must be kept: %v", err)
	}
	for _, name := range []string{"op1", "op2"} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			t.Errorf("%s should be pruned under byte limit", name)
		}
	}
}
