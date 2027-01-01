package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestConfigBackupConsolidated 验证 config_merge 备份统一落到 <backups>/config/，
// 不再在用户配置目录写 .agenthub-backups；边车按 server 唯一命名。
func TestConfigBackupConsolidated(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, skillsDir := setupMCPEnv(t)
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
		"--source", "src-mcp", "--target", "codex", "--scope", "global"); code != 0 {
		t.Fatalf("install: %s", out)
	}
	bumpMCPRepo(t, filepath.Dir(cfgPath), cfgPath)
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "update", "mcp-filesystem"); code != 0 {
		t.Fatalf("update exit=%d out=%s", code, out)
	}
	// 备份统一在 <backups>/config/
	cfgBackups := filepath.Join(filepath.Dir(cfgPath), "backups", "config")
	ents, err := os.ReadDir(cfgBackups)
	if err != nil || len(ents) < 2 {
		t.Fatalf("expected >=2 config backups under %s, got %v (%v)", cfgBackups, ents, err)
	}
	// 旧位置不再生成
	if _, err := os.Stat(filepath.Join(skillsDir, ".agenthub-backups")); err == nil {
		t.Errorf("legacy .agenthub-backups must not be created beside config")
	}
	// 边车按 server 唯一命名
	if _, err := os.Stat(filepath.Join(skillsDir, ".agenthub-mcp-filesystem.json")); err != nil {
		t.Errorf("per-server sidecar missing: %v", err)
	}
	// 回滚仍可用新位置备份
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "rollback", "mcp-filesystem", "--to-version", "1.0.0")
	if code != 0 {
		t.Fatalf("rollback with consolidated backups exit=%d out=%s", code, out)
	}
}
