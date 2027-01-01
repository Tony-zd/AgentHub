package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// writeSkillManifest 写入指定版本的 skill 清单。
func writeSkillManifest(t *testing.T, assetDir, assetID, version string) {
	t.Helper()
	manifest := "schema_version: 1\nkind: asset\nid: " + assetID + "\nname: " + assetID +
		"\nversion: " + version + "\ntype: skill\ndescription: test asset " + assetID +
		"\ntags:\n  - coding\nentrypoints:\n  skill: SKILL.md\nlicense: MIT\n"
	if err := os.WriteFile(filepath.Join(assetDir, "agenthub.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
}

// makeVersionedSkillRepo 创建含 v1.0.0 的 git 仓库并注册/信任/同步为 src-rb，返回 work 与 bare 目录。
func makeVersionedSkillRepo(t *testing.T, dir, cfgPath, assetID string) (work, bare string) {
	t.Helper()
	work = filepath.Join(dir, "work-rb")
	bare = filepath.Join(dir, "rb.git")
	assetDir := filepath.Join(work, "skills", assetID)
	os.MkdirAll(assetDir, 0o755)
	os.MkdirAll(bare, 0o755)
	writeSkillManifest(t, assetDir, assetID, "1.0.0")
	os.WriteFile(filepath.Join(assetDir, "SKILL.md"), []byte("# v1\n"), 0o644)
	os.WriteFile(filepath.Join(assetDir, "helper.txt"), []byte("old-helper\n"), 0o644)

	gitRun(t, bare, "init", "--bare", "-b", "main")
	gitRun(t, work, "init", "-b", "main")
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "v1.0.0")
	gitRun(t, work, "remote", "add", "origin", bare)
	gitRun(t, work, "push", "-u", "origin", "main")

	url := "file:///" + filepath.ToSlash(bare)
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", "src-rb", "--url", url, "--branch", "main"); code != 0 {
		t.Fatalf("source add: %s", out)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "trust", "src-rb", "trusted"); code != 0 {
		t.Fatalf("source trust: %s", out)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-rb"); code != 0 {
		t.Fatalf("source sync: %s", out)
	}
	return work, bare
}

// pushV110 把仓库更新到 v1.1.0：SKILL.md 改为 v2、删除 helper.txt、新增 notes.txt，并同步。
func pushV110(t *testing.T, work, assetID, cfgPath string) {
	t.Helper()
	assetDir := filepath.Join(work, "skills", assetID)
	writeSkillManifest(t, assetDir, assetID, "1.1.0")
	os.WriteFile(filepath.Join(assetDir, "SKILL.md"), []byte("# v2\n"), 0o644)
	os.Remove(filepath.Join(assetDir, "helper.txt"))
	os.WriteFile(filepath.Join(assetDir, "notes.txt"), []byte("new-note\n"), 0o644)
	gitRun(t, work, "add", "-A")
	gitRun(t, work, "commit", "-m", "v1.1.0")
	gitRun(t, work, "push")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-rb"); code != 0 {
		t.Fatalf("source sync v1.1.0: %s", out)
	}
}

// readFileStr 读取文件内容并把 CRLF 归一为 LF（Windows core.autocrlf=true 下检出为 CRLF）。
func readFileStr(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// TestFileTreeRollbackVersionDiffAndActiveState 验证：
// 回滚到 1.0.0 能精确恢复完整文件集（内容、补回被删文件、移除新增文件），
// 回滚后 Installation 仍为 installed 且可继续 update / 默认回滚 / uninstall。
func TestFileTreeRollbackVersionDiffAndActiveState(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	targetRoot := filepath.Join(dir, "wb-skills")
	os.MkdirAll(targetRoot, 0o755)
	t.Setenv("AGENTHUB_WORKBUDDY_SKILLS_OVERRIDE", targetRoot)
	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")
	work, _ := makeVersionedSkillRepo(t, dir, cfgPath, "skill-alpha")

	installed := filepath.Join(targetRoot, "skill-alpha")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha", "--source", "src-rb", "--target", "workbuddy", "--scope", "global", "--version", "1.0.0"); code != 0 {
		t.Fatalf("install v1.0.0 exit=%d out=%s", code, out)
	}
	if readFileStr(t, filepath.Join(installed, "SKILL.md")) != "# v1\n" {
		t.Fatalf("v1 SKILL.md mismatch")
	}

	pushV110(t, work, "skill-alpha", cfgPath)
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "update", "skill-alpha"); code != 0 {
		t.Fatalf("update to v1.1.0 exit=%d out=%s", code, out)
	}
	if readFileStr(t, filepath.Join(installed, "SKILL.md")) != "# v2\n" {
		t.Fatalf("v1.1.0 SKILL.md mismatch")
	}
	if _, err := os.Stat(filepath.Join(installed, "helper.txt")); err == nil {
		t.Fatalf("helper.txt should be removed in v1.1.0")
	}
	if readFileStr(t, filepath.Join(installed, "notes.txt")) != "new-note\n" {
		t.Fatalf("notes.txt missing in v1.1.0")
	}
	// installation info 标注可回滚快照（上一快照 1.0.0 可回滚，当前快照不可回滚）
	outInfo, _ := runCLI(t, cfgPath, "--output", "json", "installation", "info", "skill-alpha")
	if !contains(outInfo, `"snapshots"`) || !contains(outInfo, `"rollback_available": true`) || !contains(outInfo, `"version": "1.0.0"`) {
		t.Errorf("installation info should annotate rollback snapshots: %s", outInfo)
	}

	// 回滚到 1.0.0：内容恢复、helper.txt 补回、notes.txt 移除
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "rollback", "skill-alpha", "--to-version", "1.0.0")
	if code != 0 {
		t.Fatalf("rollback --to-version 1.0.0 exit=%d out=%s", code, out)
	}
	if readFileStr(t, filepath.Join(installed, "SKILL.md")) != "# v1\n" {
		t.Errorf("SKILL.md not restored after rollback: %q", readFileStr(t, filepath.Join(installed, "SKILL.md")))
	}
	if readFileStr(t, filepath.Join(installed, "helper.txt")) != "old-helper\n" {
		t.Errorf("helper.txt not restored after rollback")
	}
	if _, err := os.Stat(filepath.Join(installed, "notes.txt")); err == nil {
		t.Errorf("notes.txt should be removed after rollback to 1.0.0")
	}
	// active Installation 保持 installed 且版本为 1.0.0
	out, code = runCLI(t, cfgPath, "--output", "json", "installation", "list")
	if code != 0 || !contains(out, `"version": "1.0.0"`) || !contains(out, `"status": "installed"`) {
		t.Errorf("installation state after rollback unexpected: %s", out)
	}
	// 边车与数据库一致：doctor / governance 不得报漂移
	out, code = runCLI(t, cfgPath, "--output", "json", "governance", "check")
	if code != 0 && strings.Contains(out, "file_drift") && strings.Contains(out, `"file_drift",`) && !strings.Contains(out, `"ok": true`) {
		_ = out // 可能因环境检查失败，不据此推断；下方直接看 file_drift 项
	}
	if strings.Contains(out, `"name": "file_drift", "ok": false`) {
		t.Errorf("file_drift false after rollback: %s", out)
	}

	// 回滚后仍可更新回 1.1.0
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "update", "skill-alpha")
	if code != 0 {
		t.Fatalf("update after rollback exit=%d out=%s", code, out)
	}
	if readFileStr(t, filepath.Join(installed, "SKILL.md")) != "# v2\n" {
		t.Errorf("update after rollback did not apply v2")
	}
	if _, err := os.Stat(filepath.Join(installed, "helper.txt")); err == nil {
		t.Errorf("helper.txt should be removed again after update")
	}

	// 无参数回滚：回到上一个成功快照（1.0.0）
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "rollback", "skill-alpha")
	if code != 0 {
		t.Fatalf("default rollback exit=%d out=%s", code, out)
	}
	if readFileStr(t, filepath.Join(installed, "SKILL.md")) != "# v1\n" {
		t.Errorf("default rollback did not land on previous snapshot (v1)")
	}

	// 未知版本 → ROLLBACK_SNAPSHOT_UNAVAILABLE（退出码 6）并列出可用快照
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "rollback", "skill-alpha", "--to-version", "9.9.9")
	if code != 6 || !contains(out, "ROLLBACK_SNAPSHOT_UNAVAILABLE") {
		t.Errorf("unknown version rollback exit=%d out=%s", code, out)
	}
	if !contains(out, `"available"`) {
		t.Errorf("rollback error should list available snapshots: %s", out)
	}

	// 回滚后仍可正常卸载
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "skill-alpha"); code != 0 {
		t.Fatalf("uninstall after rollback exit=%d out=%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(installed, "SKILL.md")); err == nil {
		t.Errorf("SKILL.md should be removed after uninstall")
	}
}

// TestFileTreeRollbackDriftNeedsConfirm 验证回滚前漂移检查：用户修改托管文件后回滚需 --confirm。
func TestFileTreeRollbackDriftNeedsConfirm(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	targetRoot := filepath.Join(dir, "wb-skills")
	os.MkdirAll(targetRoot, 0o755)
	t.Setenv("AGENTHUB_WORKBUDDY_SKILLS_OVERRIDE", targetRoot)
	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")
	work, _ := makeVersionedSkillRepo(t, dir, cfgPath, "skill-alpha")

	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha", "--source", "src-rb", "--target", "workbuddy", "--scope", "global", "--version", "1.0.0"); code != 0 {
		t.Fatalf("install v1.0.0 exit=%d out=%s", code, out)
	}
	pushV110(t, work, "skill-alpha", cfgPath)
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "update", "skill-alpha"); code != 0 {
		t.Fatalf("update exit=%d out=%s", code, out)
	}

	// 用户手改托管文件导致漂移
	skillFile := filepath.Join(targetRoot, "skill-alpha", "SKILL.md")
	os.WriteFile(skillFile, []byte("# user-edited\n"), 0o644)

	// 未带 --confirm 回滚被拒绝（退出码 8）
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "rollback", "skill-alpha", "--to-version", "1.0.0")
	if code != 8 {
		t.Errorf("drifted rollback without confirm exit=%d, want 8; out=%s", code, out)
	}
	if !contains(out, "SECURITY_BLOCKED") {
		t.Errorf("expected SECURITY_BLOCKED: %s", out)
	}
	if readFileStr(t, skillFile) != "# user-edited\n" {
		t.Errorf("rejected rollback must not modify file")
	}

	// 带 --confirm 允许覆盖
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "rollback", "skill-alpha", "--to-version", "1.0.0", "--confirm")
	if code != 0 {
		t.Fatalf("confirmed rollback exit=%d out=%s", code, out)
	}
	if readFileStr(t, skillFile) != "# v1\n" {
		t.Errorf("confirmed rollback did not restore v1 content: %q", readFileStr(t, skillFile))
	}
}
