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

// TestPruneBackupsConfigDBProtectAndAudit 验证：
//   - backups/config 按数量清理；
//   - backups/db 下迁移备份与 pre-restore 副本按各自份数清理；
//   - security.backup_protect_globs 命中的项永不清理；
//   - 每次清理写入 audit_events(backup_pruned)。
func TestPruneBackupsConfigDBProtectAndAudit(t *testing.T) {
	svc, db, root := setupPrune(t, 2, 1<<30)
	defer db.Close()
	dbKeep, preKeep := 2, 2
	svc.Cfg.Security.BackupDBKeep = &dbKeep
	svc.Cfg.Security.BackupPreRestoreKeep = &preKeep
	svc.Cfg.Security.BackupProtectGlobs = []string{"ops/oprot"}

	base := time.Now().Add(-2 * time.Hour)
	// ops 新布局：opx(旧)、oprot(受保护)、opy、opz(新) → 保留 opz/opy/oprot，删 opx
	makeBackupDir(t, filepath.Join(root, "ops"), "opx", 10, base)
	makeBackupDir(t, filepath.Join(root, "ops"), "oprot", 10, base.Add(time.Minute))
	makeBackupDir(t, filepath.Join(root, "ops"), "opy", 10, base.Add(2*time.Minute))
	makeBackupDir(t, filepath.Join(root, "ops"), "opz", 10, base.Add(3*time.Minute))

	// config 备份：3 个 → 保留最新 2 个
	cfgDir := filepath.Join(root, "config")
	os.MkdirAll(cfgDir, 0o755)
	for i, name := range []string{"cfg1.json", "cfg2.json", "cfg3.json"} {
		p := filepath.Join(cfgDir, name)
		os.WriteFile(p, []byte(`{"mcpServers":{}}`), 0o644)
		mt := base.Add(time.Duration(i) * time.Minute)
		os.Chtimes(p, mt, mt)
	}

	// db 备份：4 个迁移备份 + 4 个 pre-restore → 各保留最新 2 个
	dbDir := filepath.Join(root, "db")
	os.MkdirAll(dbDir, 0o755)
	for i := 0; i < 4; i++ {
		mt := base.Add(time.Duration(i) * time.Minute)
		for _, name := range []string{
			"agenthub-backup-2026010" + string(rune('1'+i)) + ".db",
			"pre-restore-2026010" + string(rune('1'+i)) + ".db",
		} {
			p := filepath.Join(dbDir, name)
			os.WriteFile(p, []byte("x"), 0o644)
			os.Chtimes(p, mt, mt)
		}
	}

	removed := svc.PruneBackups()
	// 期望删除：opx(1) + cfg1(1) + 迁移备份最旧 2 个 + pre-restore 最旧 2 个 = 6
	if removed != 6 {
		t.Errorf("removed = %d, want 6", removed)
	}
	for p, want := range map[string]bool{
		filepath.Join(root, "ops", "opx"):                   false,
		filepath.Join(root, "ops", "oprot"):                 true, // 受保护
		filepath.Join(root, "ops", "opy"):                   true,
		filepath.Join(root, "ops", "opz"):                   true,
		filepath.Join(cfgDir, "cfg1.json"):                  false,
		filepath.Join(cfgDir, "cfg2.json"):                  true,
		filepath.Join(cfgDir, "cfg3.json"):                  true,
		filepath.Join(dbDir, "agenthub-backup-20260101.db"): false,
		filepath.Join(dbDir, "agenthub-backup-20260104.db"): true,
		filepath.Join(dbDir, "pre-restore-20260101.db"):     false,
		filepath.Join(dbDir, "pre-restore-20260104.db"):     true,
	} {
		if _, err := os.Stat(p); (err == nil) != want {
			t.Errorf("%s exists=%v, want %v", p, err == nil, want)
		}
	}
	// 审计事件：每条删除一条 backup_pruned
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE event_type='backup_pruned'`).Scan(&n); err != nil {
		t.Fatalf("query audit_events: %v", err)
	}
	if n != 6 {
		t.Errorf("backup_pruned audit events = %d, want 6", n)
	}
}
