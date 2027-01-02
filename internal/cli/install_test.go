package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// setupInstallEnv 初始化隔离 config + 本地资产源，返回 (cfgPath, targetRoot, repoDir)。
func setupInstallEnv(t *testing.T) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	targetRoot := filepath.Join(dir, "codex-skills")
	os.MkdirAll(targetRoot, 0o755)
	t.Setenv("AGENTHUB_CODEX_SKILLS_OVERRIDE", targetRoot)

	runCLI(t, cfgPath, "init")
	url := makeAssetRepo(t, dir, "repo", "skill-alpha")
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", "src-a", "--url", url, "--branch", "main")
	if code != 0 {
		t.Fatalf("source add: %s", out)
	}
	// 把来源 trust 设为 trusted（否则写操作被 SECURITY_BLOCKED 拦截）
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "source", "trust", "src-a", "trusted")
	if code != 0 {
		t.Fatalf("source trust: %s", out)
	}
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-a")
	if code != 0 {
		t.Fatalf("source sync: %s", out)
	}
	return cfgPath, targetRoot, dir
}

func TestInstallDryRunAndInstall(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, targetRoot, _ := setupInstallEnv(t)

	// dry-run 不写盘
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "codex", "--scope", "global", "--dry-run", "--target-path", targetRoot)
	if code != 0 {
		t.Fatalf("dry-run code=%d out=%s", code, out)
	}
	if !contains(out, `"dry_run": true`) {
		t.Errorf("expected dry_run true: %s", out)
	}
	if _, err := os.Stat(filepath.Join(targetRoot, "skill-alpha", "SKILL.md")); err == nil {
		t.Error("dry-run must not write files")
	}

	// 真正安装
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "codex", "--scope", "global", "--target-path", targetRoot)
	if code != 0 {
		t.Fatalf("install code=%d out=%s", code, out)
	}
	if !contains(out, `"state": "committed"`) {
		t.Errorf("expected committed: %s", out)
	}
	// 目标文件存在
	if _, err := os.Stat(filepath.Join(targetRoot, "skill-alpha", "SKILL.md")); err != nil {
		t.Errorf("installed file missing: %v", err)
	}
	// 边车文件存在
	if _, err := os.Stat(filepath.Join(targetRoot, "skill-alpha", ".agenthub-installation.json")); err != nil {
		t.Errorf("sidecar missing: %v", err)
	}
	// 安装记录
	out, code = runCLI(t, cfgPath, "--output", "json", "installation", "list")
	if code != 0 || !contains(out, "skill-alpha") {
		t.Errorf("installation list out=%s code=%d", out, code)
	}
	// 再次安装同一资产到同一路径 → 部分唯一索引冲突（active installation 重复）
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "codex", "--scope", "global", "--target-path", targetRoot)
	if code == 0 {
		t.Errorf("duplicate install should fail, got out=%s", out)
	}
}

func TestUninstallProtectedModifiedFile(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, targetRoot, _ := setupInstallEnv(t)
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "codex", "--scope", "global", "--target-path", targetRoot)
	if code != 0 {
		t.Fatalf("install: %s", out)
	}
	// 用户修改托管文件
	target := filepath.Join(targetRoot, "skill-alpha", "SKILL.md")
	if err := os.WriteFile(target, []byte("# user modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 卸载默认拒绝（退出码 8）
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "skill-alpha")
	if code != 8 {
		t.Errorf("uninstall modified file exit=%d want 8; out=%s", code, out)
	}
	if !contains(out, "SECURITY_BLOCKED") {
		t.Errorf("expected SECURITY_BLOCKED: %s", out)
	}
	// 文件仍在
	if _, err := os.Stat(target); err != nil {
		t.Errorf("modified file must not be deleted silently: %v", err)
	}
}

func TestUninstallCleanRemovesFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, targetRoot, _ := setupInstallEnv(t)
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "codex", "--scope", "global", "--target-path", targetRoot)
	if code != 0 {
		t.Fatalf("install: %s", out)
	}
	target := filepath.Join(targetRoot, "skill-alpha", "SKILL.md")
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "skill-alpha")
	if code != 0 {
		t.Errorf("uninstall clean exit=%d out=%s", code, out)
	}
	if _, err := os.Stat(target); err == nil {
		t.Error("clean managed file should be removed on uninstall")
	}
}

func TestTrustBlocksInstall(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	targetRoot := filepath.Join(dir, "codex-skills")
	os.MkdirAll(targetRoot, 0o755)
	t.Setenv("AGENTHUB_CODEX_SKILLS_OVERRIDE", targetRoot)
	runCLI(t, cfgPath, "init")
	url := makeAssetRepo(t, dir, "repo", "skill-alpha")
	runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", "src-a", "--url", url, "--branch", "main")
	runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-a")
	// 默认 trust=unknown + allow_untrusted_sources=false → 写操作阻断（退出码 8）
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "codex", "--scope", "global", "--target-path", targetRoot)
	if code != 8 {
		t.Errorf("untrusted install exit=%d want 8; out=%s", code, out)
	}
	if !contains(out, "SECURITY_BLOCKED") {
		t.Errorf("expected SECURITY_BLOCKED: %s", out)
	}
}
