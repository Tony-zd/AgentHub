package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// bumpAssetRepo 在已有裸仓库的 work 目录里写入新内容、推新提交（保持同 assetID）。
func bumpAssetRepo(t *testing.T, workDir, assetID, version, skillContent string) {
	t.Helper()
	manifest := "schema_version: 1\nkind: asset\nid: " + assetID + "\nname: " + assetID +
		"\nversion: " + version + "\ntype: skill\ndescription: test asset\nentrypoints:\n  skill: SKILL.md\nlicense: MIT\n"
	assetDir := filepath.Join(workDir, "skills", assetID)
	os.MkdirAll(assetDir, 0o755)
	os.WriteFile(filepath.Join(assetDir, "agenthub.yaml"), []byte(manifest), 0o644)
	os.WriteFile(filepath.Join(assetDir, "SKILL.md"), []byte(skillContent), 0o644)
	gitRun(t, workDir, "add", ".")
	gitRun(t, workDir, "commit", "-m", "bump to "+version)
	gitRun(t, workDir, "push", "origin", "main")
}

// makeVersionedRepo 创建带 work 目录路径返回的版本化资产仓库。
// 返回 (fileURL, workDir)。
func makeVersionedRepo(t *testing.T, dir, name, assetID, version, skillContent string) (string, string) {
	t.Helper()
	work := filepath.Join(dir, "work-"+name)
	bare := filepath.Join(dir, name+".git")
	os.MkdirAll(work, 0o755)
	os.MkdirAll(bare, 0o755)
	manifest := "schema_version: 1\nkind: asset\nid: " + assetID + "\nname: " + assetID +
		"\nversion: " + version + "\ntype: skill\ndescription: test asset\nentrypoints:\n  skill: SKILL.md\nlicense: MIT\n"
	assetDir := filepath.Join(work, "skills", assetID)
	os.MkdirAll(assetDir, 0o755)
	os.WriteFile(filepath.Join(assetDir, "agenthub.yaml"), []byte(manifest), 0o644)
	os.WriteFile(filepath.Join(assetDir, "SKILL.md"), []byte(skillContent), 0o644)
	gitRun(t, bare, "init", "--bare", "-b", "main")
	gitRun(t, work, "init", "-b", "main")
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "init")
	gitRun(t, work, "remote", "add", "origin", bare)
	gitRun(t, work, "push", "-u", "origin", "main")
	return "file:///" + filepath.ToSlash(bare), work
}

func setupUpdateEnv(t *testing.T) (cfgPath, targetRoot, workDir string) {
	t.Helper()
	dir := t.TempDir()
	cfgPath = filepath.Join(dir, "config.yaml")
	targetRoot = filepath.Join(dir, "codex-skills")
	os.MkdirAll(targetRoot, 0o755)
	t.Setenv("AGENTHUB_CODEX_SKILLS_OVERRIDE", targetRoot)
	runCLI(t, cfgPath, "init")

	url, wd := makeVersionedRepo(t, dir, "repo", "skill-alpha", "1.0.0", "v1 content\n")
	runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", "src-a", "--url", url, "--branch", "main")
	runCLI(t, cfgPath, "--output", "json", "asset", "source", "trust", "src-a", "trusted")
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-a")
	if code != 0 {
		t.Fatalf("initial sync failed: %s", out)
	}
	return cfgPath, targetRoot, wd
}

func TestAssetUpdateDryRunAndApply(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, targetRoot, workDir := setupUpdateEnv(t)
	// 安装 v1
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "codex", "--scope", "global", "--target-path", targetRoot)
	if code != 0 {
		t.Fatalf("install v1: %s", out)
	}
	target := filepath.Join(targetRoot, "skill-alpha", "SKILL.md")
	if b, _ := os.ReadFile(target); strings.TrimSpace(string(b)) != "v1 content" {
		t.Fatalf("v1 file content = %q", string(b))
	}

	// 推 v1.1.0
	bumpAssetRepo(t, workDir, "skill-alpha", "1.1.0", "v2 content\n")
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-a")
	if code != 0 {
		t.Fatalf("sync v1.1.0: %s", out)
	}

	// dry-run：只报告变更，不写盘
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "update", "skill-alpha", "--dry-run")
	if code != 0 {
		t.Fatalf("update dry-run: %s", out)
	}
	if !contains(out, `"from_version": "1.0.0"`) || !contains(out, `"to_version": "1.1.0"`) {
		t.Errorf("unexpected dry-run result: %s", out)
	}
	if !contains(out, `"dry_run": true`) {
		t.Errorf("expected dry_run true: %s", out)
	}
	if b, _ := os.ReadFile(target); strings.TrimSpace(string(b)) != "v1 content" {
		t.Errorf("dry-run must not change target file, got %q", string(b))
	}

	// 真正 update
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "update", "skill-alpha")
	if code != 0 {
		t.Fatalf("update apply: %s", out)
	}
	if !contains(out, `"state": "committed"`) {
		t.Errorf("update state not committed: %s", out)
	}
	if b, _ := os.ReadFile(target); strings.TrimSpace(string(b)) != "v2 content" {
		t.Errorf("target file after update = %q, want v2", string(b))
	}
	// 安装列表显示 v1.1.0（而非两条）
	out, code = runCLI(t, cfgPath, "--output", "json", "installation", "list")
	if code != 0 {
		t.Fatalf("installation list: %s", out)
	}
	var env struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("parse installation list: %v", err)
	}
	if len(env.Data) != 1 {
		t.Errorf("installation count = %d, want 1 (update must not create a second installation)", len(env.Data))
	}
	if !contains(out, "1.1.0") {
		t.Errorf("installation version not updated: %s", out)
	}

	// 再次 update 应为 up_to_date（无操作）
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "update", "skill-alpha")
	if code != 0 || !contains(out, `"state": "up_to_date"`) {
		t.Errorf("expected up_to_date, code=%d out=%s", code, out)
	}
}

func TestAssetUpdateModifiedFileProtection(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, targetRoot, workDir := setupUpdateEnv(t)
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "codex", "--scope", "global", "--target-path", targetRoot)
	if code != 0 {
		t.Fatalf("install: %s", out)
	}
	// 用户修改托管文件
	target := filepath.Join(targetRoot, "skill-alpha", "SKILL.md")
	os.WriteFile(target, []byte("user custom edit\n"), 0o644)

	bumpAssetRepo(t, workDir, "skill-alpha", "1.1.0", "v2 content\n")
	if out, code = runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-a"); code != 0 {
		t.Fatalf("sync: %s", out)
	}
	// 不带 --confirm → 必须拒绝（退出码 8），且不改变目标文件
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "update", "skill-alpha")
	if code != 8 {
		t.Errorf("update over modified file exit=%d want 8; out=%s", code, out)
	}
	if !contains(out, "SECURITY_BLOCKED") {
		t.Errorf("expected SECURITY_BLOCKED: %s", out)
	}
	if b, _ := os.ReadFile(target); strings.TrimSpace(string(b)) != "user custom edit" {
		t.Errorf("user modified file must not be overwritten without --confirm, got %q", string(b))
	}
	// 带 --confirm → 允许更新
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "update", "skill-alpha", "--confirm")
	if code != 0 {
		t.Errorf("update with --confirm exit=%d out=%s", code, out)
	}
	if b, _ := os.ReadFile(target); strings.TrimSpace(string(b)) != "v2 content" {
		t.Errorf("target after confirmed update = %q", string(b))
	}
}

func TestAssetUpdateAddedAndRemovedFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, targetRoot, workDir := setupUpdateEnv(t)
	// v1 带 extra.md：补提交并提升版本（同 version 不同 revision 会触发不可变违规）
	os.WriteFile(filepath.Join(workDir, "skills", "skill-alpha", "extra.md"), []byte("extra\n"), 0o644)
	bumpAssetRepo(t, workDir, "skill-alpha", "1.0.1", "v1 content\n")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-a"); code != 0 {
		t.Fatalf("sync 1.0.1: %s", out)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "codex", "--scope", "global", "--target-path", targetRoot); code != 0 {
		t.Fatalf("install: %s", out)
	}
	if _, err := os.Stat(filepath.Join(targetRoot, "skill-alpha", "extra.md")); err != nil {
		t.Fatalf("extra.md not installed: %v", err)
	}

	// 推 v1.1.0：删除 extra.md，新增 refs/new.md，改 SKILL.md
	assetDir := filepath.Join(workDir, "skills", "skill-alpha")
	os.Remove(filepath.Join(assetDir, "extra.md"))
	os.MkdirAll(filepath.Join(assetDir, "refs"), 0o755)
	os.WriteFile(filepath.Join(assetDir, "refs", "new.md"), []byte("new ref\n"), 0o644)
	bumpAssetRepo(t, workDir, "skill-alpha", "1.1.0", "v2 content\n")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-a"); code != 0 {
		t.Fatalf("sync v1.1.0: %s", out)
	}

	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "update", "skill-alpha", "--dry-run")
	if code != 0 {
		t.Fatalf("dry-run: %s", out)
	}
	if !contains(out, "extra.md") || !contains(out, "refs/new.md") {
		t.Errorf("diff not reported: %s", out)
	}

	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "update", "skill-alpha")
	if code != 0 {
		t.Fatalf("update: %s", out)
	}
	// removed 文件应被删除
	if _, err := os.Stat(filepath.Join(targetRoot, "skill-alpha", "extra.md")); err == nil {
		t.Error("removed file (extra.md) should be deleted after update")
	}
	// added 文件应存在
	if _, err := os.Stat(filepath.Join(targetRoot, "skill-alpha", "refs", "new.md")); err != nil {
		t.Errorf("added file (refs/new.md) missing after update: %v", err)
	}
	// changed 文件应为新内容
	if b, _ := os.ReadFile(filepath.Join(targetRoot, "skill-alpha", "SKILL.md")); strings.TrimSpace(string(b)) != "v2 content" {
		t.Errorf("changed file content = %q", string(b))
	}
}

func TestOperationListInfoAndRecover(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, targetRoot, _ := setupInstallEnv(t)
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "codex", "--scope", "global", "--target-path", targetRoot)
	if code != 0 {
		t.Fatalf("install: %s", out)
	}
	// operation list 至少有一条 install，且为 committed
	out, code = runCLI(t, cfgPath, "--output", "json", "operation", "list")
	if code != 0 || !contains(out, `"operation_type": "install"`) || !contains(out, `"status": "committed"`) {
		t.Errorf("operation list: code=%d out=%s", code, out)
	}
	// 解析出 op id
	var env struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || len(env.Data) == 0 {
		t.Fatalf("parse operation list: %v (%s)", err, out)
	}
	opID, _ := env.Data[0]["id"].(string)
	if opID == "" {
		t.Fatalf("no operation id in %s", out)
	}
	// operation info 含 journal 重放
	out, code = runCLI(t, cfgPath, "--output", "json", "operation", "info", opID)
	if code != 0 || !contains(out, `"journal"`) || !contains(out, `"step": "commit"`) {
		t.Errorf("operation info: code=%d out=%s", code, out)
	}
	// 无未完成操作时 recover 空
	out, code = runCLI(t, cfgPath, "--output", "json", "operation", "recover")
	if code != 0 {
		t.Errorf("recover when clean exit=%d out=%s", code, out)
	}
	if !contains(out, `"count": 0`) {
		t.Errorf("expected count 0, got %s", out)
	}
}

// 直接构造未完成操作（模拟崩溃）：install 完成后把 operation 状态改回 staged 并写 journal，
// 验证 recover 按判定表标记 failed（目标无副作用）且不改动目标文件。
func TestOperationRecoverAbandonedStaged(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, targetRoot, _ := setupInstallEnv(t)
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "codex", "--scope", "global", "--target-path", targetRoot)
	if code != 0 {
		t.Fatalf("install: %s", out)
	}
	// 从 journal 找 op id
	opsDir := filepath.Join(filepath.Dir(cfgPath), "operations")
	ents, err := os.ReadDir(opsDir)
	if err != nil {
		t.Fatalf("read ops dir: %v", err)
	}
	var opID string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".jsonl") {
			opID = strings.TrimSuffix(e.Name(), ".jsonl")
		}
	}
	if opID == "" {
		t.Fatal("no journal file found")
	}
	// 模拟崩溃：journal 是权威输入，把 journal 截断到 staged 状态，并把 DB 状态改回 staged
	journalPath := filepath.Join(opsDir, opID+".jsonl")
	truncateJournalTo(t, journalPath, "staged")
	dbPath := filepath.Join(filepath.Dir(cfgPath), "agenthub.db")
	if err := execSQLiteStatus(t, dbPath, opID, "staged"); err != nil {
		t.Fatalf("simulate crash: %v", err)
	}
	// 同时把已提交的 installation 记录移除，让它回到"staged 未提交"的真实半途状态
	if err := deleteInstallation(t, dbPath); err != nil {
		t.Fatalf("simulate crash installation: %v", err)
	}
	// dry-run recover 只报告
	out, code = runCLI(t, cfgPath, "--output", "json", "operation", "recover", "--dry-run")
	if code != 0 {
		t.Errorf("recover dry-run exit=%d out=%s", code, out)
	}
	if !contains(out, `"dry_run": true`) || !contains(out, `"action": "mark_failed"`) {
		t.Errorf("unexpected dry-run recover output: %s", out)
	}
	// 真正 recover：标记 failed
	out, code = runCLI(t, cfgPath, "--output", "json", "operation", "recover")
	if code != 0 {
		t.Errorf("recover exit=%d out=%s", code, out)
	}
	if !contains(out, `"action": "mark_failed"`) {
		t.Errorf("expected mark_failed action: %s", out)
	}
	// operation list 显示 failed
	out, _ = runCLI(t, cfgPath, "--output", "json", "operation", "info", opID)
	if !contains(out, `"status": "failed"`) {
		t.Errorf("operation should be failed after recover: %s", out)
	}
	// 目标文件不受影响（staged 阶段无副作用 → 只标记失败）
	if _, err := os.Stat(filepath.Join(targetRoot, "skill-alpha", "SKILL.md")); err != nil {
		t.Errorf("target file must remain intact after recovering abandoned staged op: %v", err)
	}
}

// execSQLiteStatus 直接改 DB 中某 op 的状态（用 modernc sqlite 通过临时 Go 程序太慢，
// 改用 sqlite3 命令行不可用时跳过）。
func execSQLiteStatus(t *testing.T, dbPath, opID, status string) error {
	t.Helper()
	// 用 sqlite3 命令行若可用，否则用 Go 的 modernc 驱动（本包已依赖，直接 import）
	return setOperationStatus(t, dbPath, opID, status)
}
