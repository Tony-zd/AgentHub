package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"agenthub.dev/agenthub/internal/infrastructure/lockfile"
	"agenthub.dev/agenthub/internal/infrastructure/pathnorm"
)

// targetLockPathForTest 按 install 包的命名规则构造目标锁文件路径。
func targetLockPathForTest(t *testing.T, cfgDir, target string) string {
	t.Helper()
	cf, err := pathnorm.Casefold(target)
	if err != nil {
		t.Fatalf("casefold: %v", err)
	}
	sum := sha256.Sum256([]byte(cf))
	return filepath.Join(cfgDir, "locks", "targets", hex.EncodeToString(sum[:])[:16]+".lock")
}

// TestWriteLockBlocksConcurrentInstall 验证跨进程写锁：
// 目标锁被持有期间，同一目标的 install 返回 TARGET_FILE_LOCKED（退出码 6）且不写入任何文件；
// 释放后安装成功。governance check 报告 write_locks 持锁信息。
func TestWriteLockBlocksConcurrentInstall(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	targetRoot := filepath.Join(dir, "wb-skills")
	os.MkdirAll(targetRoot, 0o755)
	t.Setenv("AGENTHUB_WORKBUDDY_SKILLS_OVERRIDE", targetRoot)
	t.Setenv("AGENTHUB_LOCK_TIMEOUT_MS", "200")
	cfgPath := prepareWorkspace(t, dir)

	lockPath := targetLockPathForTest(t, dir, filepath.Join(targetRoot, "skill-alpha"))
	held, err := lockfile.Acquire(lockPath, lockfile.Info{OperationID: "other-process-op", Target: filepath.Join(targetRoot, "skill-alpha")}, time.Second)
	if err != nil {
		t.Fatalf("hold lock: %v", err)
	}

	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "workbuddy", "--scope", "global")
	if code != 6 {
		t.Errorf("install while target lock held exit=%d, want 6; out=%s", code, out)
	}
	if !contains(out, "TARGET_FILE_LOCKED") {
		t.Errorf("expected TARGET_FILE_LOCKED: %s", out)
	}
	if !contains(out, "other-process-op") {
		t.Errorf("lock error should carry holder operation id: %s", out)
	}
	if _, err := os.Stat(filepath.Join(targetRoot, "skill-alpha", "SKILL.md")); err == nil {
		t.Errorf("blocked install must not write target files")
	}

	// governance 报告当前持锁者
	outGov, _ := runCLI(t, cfgPath, "--output", "json", "governance", "check")
	if !contains(outGov, "write_locks") || !contains(outGov, "write operation(s) in progress") {
		t.Errorf("governance should report active write lock: %s", outGov)
	}

	// 释放后安装成功
	held.Release()
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "workbuddy", "--scope", "global")
	if code != 0 {
		t.Fatalf("install after lock release exit=%d out=%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(targetRoot, "skill-alpha", "SKILL.md")); err != nil {
		t.Errorf("install after release did not write files: %v", err)
	}
	// 无锁时 governance write_locks 为 ok
	outGov, _ = runCLI(t, cfgPath, "--output", "json", "governance", "check")
	if !contains(outGov, `"name": "write_locks"`) || contains(outGov, "write operation(s) in progress") {
		t.Errorf("governance write_locks should be ok when no lock held: %s", outGov)
	}
	if !contains(outGov, "no active write locks") {
		t.Errorf("governance write_locks detail missing: %s", outGov)
	}
}

// TestWriteLockBlocksConfigMerge 验证 config_merge 对同一配置文件的读改写受目标锁保护。
func TestWriteLockBlocksConfigMerge(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	skillsDir := filepath.Join(dir, "codex-home")
	os.MkdirAll(skillsDir, 0o755)
	t.Setenv("AGENTHUB_CODEX_SKILLS_OVERRIDE", skillsDir)
	t.Setenv("AGENTHUB_LOCK_TIMEOUT_MS", "200")
	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")
	makeMCPRepo(t, dir, cfgPath)

	cfgFile := filepath.Join(skillsDir, "config.toml")
	t.Setenv("AGENTHUB_CODEX_CONFIG_OVERRIDE", cfgFile)
	lockPath := targetLockPathForTest(t, dir, cfgFile)
	held, err := lockfile.Acquire(lockPath, lockfile.Info{OperationID: "other-config-op", Target: cfgFile}, time.Second)
	if err != nil {
		t.Fatalf("hold lock: %v", err)
	}
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
		"--source", "src-mcp", "--target", "codex", "--scope", "global")
	if code != 6 || !contains(out, "TARGET_FILE_LOCKED") {
		t.Errorf("config merge while lock held exit=%d out=%s", code, out)
	}
	if _, err := os.Stat(cfgFile); err == nil {
		t.Errorf("blocked config merge must not create/modify config file")
	}
	held.Release()
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
		"--source", "src-mcp", "--target", "codex", "--scope", "global"); code != 0 {
		t.Fatalf("config merge after lock release exit=%d out=%s", code, out)
	}
}
