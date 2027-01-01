package cli

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// makeDBBackup 用 VACUUM INTO 生成一致性数据库快照（与迁移备份同机制）。
func makeDBBackup(t *testing.T, dbPath, backupPath string) {
	t.Helper()
	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`VACUUM INTO ?`, backupPath); err != nil {
		t.Fatalf("vacuum into %s: %v", backupPath, err)
	}
}

// TestWorkspaceRestoreFromBackup 验证 09 §6 恢复入口：备份后新增的项目在恢复后消失，
// 当前库另存安全副本；非法备份被拒绝且不改动现有数据。
func TestWorkspaceRestoreFromBackup(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")

	projA := filepath.Join(dir, "proj-a")
	projB := filepath.Join(dir, "proj-b")
	os.MkdirAll(projA, 0o755)
	os.MkdirAll(projB, 0o755)
	if out, code := runCLI(t, cfgPath, "--output", "json", "project", "add", projA, "--name", "A"); code != 0 {
		t.Fatalf("add A: %s", out)
	}

	dbPath := filepath.Join(dir, "agenthub.db")
	backupPath := filepath.Join(dir, "agenthub-backup-test.db")
	makeDBBackup(t, dbPath, backupPath)

	if out, code := runCLI(t, cfgPath, "--output", "json", "project", "add", projB, "--name", "B"); code != 0 {
		t.Fatalf("add B: %s", out)
	}
	out, _ := runCLI(t, cfgPath, "--output", "json", "project", "list")
	if !contains(out, "proj-b") {
		t.Fatalf("project B missing before restore: %s", out)
	}

	// 非法备份：拒绝且不改动现有数据（退出码 3 = DB 相关错误）
	garbage := filepath.Join(dir, "garbage.db")
	os.WriteFile(garbage, []byte("not a sqlite database"), 0o644)
	out, code := runCLI(t, cfgPath, "--output", "json", "workspace", "restore", "--from", garbage)
	if code != 3 {
		t.Errorf("invalid backup exit=%d, want 3; out=%s", code, out)
	}
	if out, _ := runCLI(t, cfgPath, "--output", "json", "project", "list"); !contains(out, "proj-b") {
		t.Errorf("invalid restore must not change database: %s", out)
	}

	// 缺少 --from → 退出码 2
	if _, code := runCLI(t, cfgPath, "workspace", "restore"); code != 2 {
		t.Errorf("missing --from exit=%d, want 2", code)
	}

	// 合法恢复：回到备份时刻（只有 A）
	out, code = runCLI(t, cfgPath, "--output", "json", "workspace", "restore", "--from", backupPath)
	if code != 0 {
		t.Fatalf("restore exit=%d out=%s", code, out)
	}
	if !contains(out, `"previous_backup"`) {
		t.Errorf("expected previous_backup in result: %s", out)
	}
	out, _ = runCLI(t, cfgPath, "--output", "json", "project", "list")
	if contains(out, "proj-b") {
		t.Errorf("restore did not roll back to backup state: %s", out)
	}
	if !contains(out, "proj-a") {
		t.Errorf("restored database lost project A: %s", out)
	}
	// 安全副本存在（统一收口到 <backups>/db/pre-restore-*.db）
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(dbPath), "backups", "db", "pre-restore-*.db"))
	if len(matches) == 0 {
		t.Errorf("previous database safety copy not found")
	}
}
