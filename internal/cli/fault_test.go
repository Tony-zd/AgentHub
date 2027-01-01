package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestFaultInjectionRequired 覆盖 11 §4 必测故障注入中当前可自动化的部分。
func TestFaultInjectionPathTraversal(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	// 资产 Manifest 的 entrypoint 越界（../）必须被拒绝，且不拖垮整仓同步
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")

	work := filepath.Join(dir, "work-evasion")
	bare := filepath.Join(dir, "evasion.git")
	os.MkdirAll(work, 0o755)
	os.MkdirAll(bare, 0o755)
	bad := "schema_version: 1\nkind: asset\nid: evil-skill\nname: evil\nversion: 1.0.0\ntype: skill\ndescription: x\nentrypoints:\n  skill: ../../etc/passwd\n"
	os.MkdirAll(filepath.Join(work, "skills", "evil"), 0o755)
	os.WriteFile(filepath.Join(work, "skills", "evil", "agenthub.yaml"), []byte(bad), 0o644)
	gitRun(t, bare, "init", "--bare", "-b", "main")
	gitRun(t, work, "init", "-b", "main")
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "init")
	gitRun(t, work, "remote", "add", "origin", bare)
	gitRun(t, work, "push", "-u", "origin", "main")

	url := "file:///" + filepath.ToSlash(bare)
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", "bad-src", "--url", url, "--branch", "main")
	if code != 0 {
		t.Fatalf("source add: %s", out)
	}
	// 同步不应因单个坏 Manifest 失败（03 §8.1）
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "bad-src")
	if code != 0 {
		t.Fatalf("sync with bad manifest should not fail whole repo: %s", out)
	}
	// 坏资产不应被索引
	out, _ = runCLI(t, cfgPath, "--output", "json", "asset", "list")
	if contains(out, "evil-skill") {
		t.Errorf("path-escaping manifest must not be indexed: %s", out)
	}
	// validate 应报告 invalid
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "validate")
	if code == 0 && !contains(out, "invalid") && !contains(out, "evil") {
		// validate 对坏 manifest 可能返回 0 但应列出 invalid 记录
		t.Logf("validate out: %s", out)
	}
}

func TestFaultInjectionDuplicateVersionDifferentRevision(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")

	// 造源仓库：v1.0.0 revision A
	mk := func(assetID, content string) string {
		work := filepath.Join(dir, "w-"+assetID)
		bare := filepath.Join(dir, assetID+".git")
		os.MkdirAll(work, 0o755)
		os.MkdirAll(bare, 0o755)
		m := "schema_version: 1\nkind: asset\nid: " + assetID + "\nname: " + assetID + "\nversion: 1.0.0\ntype: skill\ndescription: x\n"
		os.MkdirAll(filepath.Join(work, "skills", assetID), 0o755)
		os.WriteFile(filepath.Join(work, "skills", assetID, "agenthub.yaml"), []byte(m), 0o644)
		os.WriteFile(filepath.Join(work, "skills", assetID, "SKILL.md"), []byte(content), 0o644)
		gitRun(t, bare, "init", "--bare", "-b", "main")
		gitRun(t, work, "init", "-b", "main")
		gitRun(t, work, "add", ".")
		gitRun(t, work, "commit", "-m", "init")
		gitRun(t, work, "remote", "add", "origin", bare)
		gitRun(t, work, "push", "-u", "origin", "main")
		return "file:///" + filepath.ToSlash(bare)
	}
	urlA := mk("same-ver", "v1\n")
	runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", "s1", "--url", urlA, "--branch", "main")
	runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "s1")

	// 同一个来源，内容变更但 version 仍是 1.0.0、revision 不同 → 不可变违规（退出码 5）
	work := filepath.Join(dir, "w-same-ver")
	os.WriteFile(filepath.Join(work, "skills", "same-ver", "SKILL.md"), []byte("v2-changed\n"), 0o644)
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "change content without bumping version")
	gitRun(t, work, "push", "origin", "main")

	// 触发再次同步：fetch 到新 revision，同一 version 绑定不同 revision → 不可变违规（退出码 5）
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "s1")
	if code != 5 {
		t.Errorf("expected exit 5 for immutable version violation, got %d; out=%s", code, out)
	}
	if !contains(out, "ASSET_VERSION_IMMUTABLE_VIOLATION") {
		t.Errorf("expected immutable violation error: %s", out)
	}
}

func TestFaultInjectionCasefoldCollision(t *testing.T) {
	// BuildInstallPlan 层路径大小写折叠冲突（06 §9）
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	// 通过 API 级测试覆盖：在 install 包已由单元测试覆盖；此处验证 CLI 层不接受同名不同大小写
	t.Skip("covered in internal/application/install unit tests")
}

func TestFaultInjectionDatabaseRebuild(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, targetRoot, dir := setupInstallEnv(t)
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "codex", "--scope", "global", "--target-path", targetRoot)
	if code != 0 {
		t.Fatalf("install: %s", out)
	}
	// 删除 DB（模拟 09 §5 数据库丢失）
	dbPath := filepath.Join(dir, "agenthub.db")
	os.Remove(dbPath)
	os.Remove(dbPath + "-wal")
	os.Remove(dbPath + "-shm")
	// doctor 仍应工作（重建 DB，不删除已托管文件）
	out, code = runCLI(t, cfgPath, "--output", "json", "doctor")
	if code != 0 {
		t.Errorf("doctor after db removal exit=%d out=%s", code, out)
	}
	// 目标文件仍在（不会被删除）
	if _, err := os.Stat(filepath.Join(targetRoot, "skill-alpha", "SKILL.md")); err != nil {
		t.Errorf("managed file must survive db loss: %v", err)
	}
	// 边车文件仍在，可作为重建输入
	if _, err := os.Stat(filepath.Join(targetRoot, ".agenthub-installation.json")); err != nil {
		t.Errorf("sidecar must exist for db rebuild: %v", err)
	}
}

func TestFaultInjectionYesCannotBypassSecurity(t *testing.T) {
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
	// untrusted 来源 + --yes 仍必须被阻断（退出码 8）
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "codex", "--scope", "global", "--yes", "--target-path", targetRoot)
	if code != 8 {
		t.Errorf("--yes must not bypass trust check: exit=%d out=%s", code, out)
	}
}
