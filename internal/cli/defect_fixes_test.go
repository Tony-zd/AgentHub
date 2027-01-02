package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestSameContentNewCommitSyncIsIdempotent（问题 1 回归）：
// 仓库新增无关提交导致 revision 变化但资产内容未变时，sync 必须幂等成功（不再误报不可变违规）。
func TestSameContentNewCommitSyncIsIdempotent(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	cfgPath := prepareWorkspace(t, dir)
	work := filepath.Join(dir, "work-repo-skill")
	// 不触碰 skill-alpha 内容，只加一个无关文件并提交
	os.WriteFile(filepath.Join(work, "UNRELATED.md"), []byte("unrelated change\n"), 0o644)
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "unrelated commit")
	gitRun(t, work, "push")

	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-a")
	if code != 0 {
		t.Fatalf("sync with unchanged asset content must succeed, exit=%d out=%s", code, out)
	}
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "info", "skill-alpha")
	if code != 0 {
		t.Fatalf("asset info exit=%d out=%s", code, out)
	}
	var env struct {
		Data []struct {
			Version     string `json:"version"`
			ContentHash string `json:"content_hash"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || len(env.Data) != 1 {
		t.Fatalf("asset info unexpected: %v %s", err, out)
	}
	if env.Data[0].Version != "1.0.0" || env.Data[0].ContentHash == "" {
		t.Errorf("version/content_hash = %+v", env.Data[0])
	}
}

// TestMultiVersionListSingleRowNoConflict（问题 2/8 回归）：
// 同来源多版本时 list/info 每个 (asset, source) 只返回最新版本一行，不误标 conflict；asset_index 计数正确。
func TestMultiVersionListSingleRowNoConflict(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")
	work, _ := makeVersionedSkillRepo(t, dir, cfgPath, "skill-alpha")
	pushV110(t, work, "skill-alpha", cfgPath)

	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "list")
	if code != 0 {
		t.Fatalf("asset list exit=%d out=%s", code, out)
	}
	var listEnv struct {
		Data []struct {
			ID       string `json:"id"`
			SourceID string `json:"source_id"`
			Version  string `json:"version"`
			Conflict bool   `json:"conflict"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &listEnv); err != nil {
		t.Fatalf("parse asset list: %v (%s)", err, out)
	}
	if len(listEnv.Data) != 1 {
		t.Errorf("asset list rows = %d, want 1 (latest version per source): %s", len(listEnv.Data), out)
	}
	if len(listEnv.Data) == 1 {
		r := listEnv.Data[0]
		if r.Version != "1.1.0" || r.Conflict {
			t.Errorf("list row = %+v, want version 1.1.0 conflict=false", r)
		}
	}

	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "info", "skill-alpha")
	if code != 0 {
		t.Fatalf("asset info exit=%d out=%s", code, out)
	}
	var infoEnv struct {
		Data []struct {
			Version  string `json:"version"`
			Conflict bool   `json:"conflict"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &infoEnv); err != nil {
		t.Fatalf("parse asset info: %v (%s)", err, out)
	}
	if len(infoEnv.Data) != 1 || infoEnv.Data[0].Version != "1.1.0" || infoEnv.Data[0].Conflict {
		t.Errorf("asset info unexpected: %s", out)
	}

	outGov, _ := runCLI(t, cfgPath, "--output", "json", "governance", "check")
	if !contains(outGov, `1 indexed records`) {
		t.Errorf("asset_index should count 1 asset (not version rows): %s", outGov)
	}
}

// TestRejectedUninstallLeavesNoOperation（问题 5 回归）：
// 未加 --confirm 卸载被拒绝（exit 8）时不创建 Operation，governance 不出现未完成 operation 失败项。
func TestRejectedUninstallLeavesNoOperation(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	targetRoot := filepath.Join(dir, "wb-skills")
	os.MkdirAll(targetRoot, 0o755)
	t.Setenv("AGENTHUB_WORKBUDDY_SKILLS_OVERRIDE", targetRoot)
	cfgPath := prepareWorkspace(t, dir)
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "workbuddy", "--scope", "global"); code != 0 {
		t.Fatalf("install: %s", out)
	}
	// 修改托管文件造成漂移
	skillFile := filepath.Join(targetRoot, "skill-alpha", "SKILL.md")
	if err := os.WriteFile(skillFile, []byte("# local edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "skill-alpha")
	if code != 8 || !contains(out, "SECURITY_BLOCKED") {
		t.Fatalf("rejected uninstall exit=%d out=%s", code, out)
	}
	outGov, _ := runCLI(t, cfgPath, "--output", "json", "governance", "check")
	if contains(outGov, `"name": "operation_`) || contains(outGov, "unfinished operation") {
		t.Errorf("rejected uninstall must not leave an unfinished operation: %s", outGov)
	}
	// 带 --confirm 仍可正常卸载（修改过的文件按 release 保留）
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "skill-alpha", "--confirm"); code != 0 {
		t.Fatalf("confirmed uninstall exit=%d out=%s", code, out)
	}
	if b, err := os.ReadFile(skillFile); err != nil || string(b) != "# local edit\n" {
		t.Errorf("modified file should be kept (released) after --confirm uninstall: %v %q", err, string(b))
	}
}

// TestRollbackPrunesEmptyDirsAndSidecarLifecycle（问题 6/7 回归）：
// 回滚删除新增文件后清理空目录；边车位于资产目录且卸载时清理。
func TestRollbackPrunesEmptyDirsAndSidecarLifecycle(t *testing.T) {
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
	assetDir := filepath.Join(targetRoot, "skill-alpha")
	sidecar := filepath.Join(assetDir, ".agenthub-installation.json")
	if _, err := os.Stat(sidecar); err != nil {
		t.Fatalf("per-asset sidecar missing: %v", err)
	}
	// v1.1.0：新增子目录 refs/new.md、改 SKILL.md、删 helper.txt
	repoAsset := filepath.Join(work, "skills", "skill-alpha")
	writeSkillManifest(t, repoAsset, "skill-alpha", "1.1.0")
	os.WriteFile(filepath.Join(repoAsset, "SKILL.md"), []byte("# v2\n"), 0o644)
	os.Remove(filepath.Join(repoAsset, "helper.txt"))
	os.MkdirAll(filepath.Join(repoAsset, "refs"), 0o755)
	os.WriteFile(filepath.Join(repoAsset, "refs", "new.md"), []byte("ref\n"), 0o644)
	gitRun(t, work, "add", "-A")
	gitRun(t, work, "commit", "-m", "v1.1.0 with refs")
	gitRun(t, work, "push")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-rb"); code != 0 {
		t.Fatalf("sync v1.1.0: %s", out)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "update", "skill-alpha"); code != 0 {
		t.Fatalf("update exit=%d out=%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(assetDir, "refs", "new.md")); err != nil {
		t.Fatalf("refs/new.md missing after update: %v", err)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "rollback", "skill-alpha", "--to-version", "1.0.0"); code != 0 {
		t.Fatalf("rollback exit=%d out=%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(assetDir, "refs")); err == nil {
		t.Errorf("empty directory refs/ should be pruned after rollback")
	}
	// 干净卸载（v1.0.0 文件均为 created，全部删除且空目录被清理，边车被移除）
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "skill-alpha"); code != 0 {
		t.Fatalf("uninstall exit=%d out=%s", code, out)
	}
	if _, err := os.Stat(sidecar); err == nil {
		t.Errorf("sidecar should be removed after uninstall")
	}
	if _, err := os.Stat(assetDir); err == nil {
		t.Errorf("empty asset dir should be pruned after uninstall")
	}
}

// TestTwoAssetsSidecarsIsolated（问题 7 回归）：同一目标根安装两个资产，边车互不覆盖，卸载一个不影响另一个。
func TestTwoAssetsSidecarsIsolated(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	targetRoot := filepath.Join(dir, "wb-skills")
	os.MkdirAll(targetRoot, 0o755)
	t.Setenv("AGENTHUB_WORKBUDDY_SKILLS_OVERRIDE", targetRoot)
	cfgPath := prepareWorkspace(t, dir)

	// 第二个资产 skill-beta（新来源 src-b）
	urlB := makeAssetRepo(t, dir, "repo-beta", "skill-beta")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", "src-b", "--url", urlB, "--branch", "main"); code != 0 {
		t.Fatalf("source add src-b: %s", out)
	}
	runCLI(t, cfgPath, "--output", "json", "asset", "source", "trust", "src-b", "trusted")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-b"); code != 0 {
		t.Fatalf("sync src-b: %s", out)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha", "--source", "src-a", "--target", "workbuddy", "--scope", "global"); code != 0 {
		t.Fatalf("install alpha: %s", out)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-beta", "--source", "src-b", "--target", "workbuddy", "--scope", "global"); code != 0 {
		t.Fatalf("install beta: %s", out)
	}
	sideA := filepath.Join(targetRoot, "skill-alpha", ".agenthub-installation.json")
	sideB := filepath.Join(targetRoot, "skill-beta", ".agenthub-installation.json")
	for _, p := range []string{sideA, sideB} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("sidecar %s missing: %v", p, err)
		}
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "skill-alpha"); code != 0 {
		t.Fatalf("uninstall alpha exit=%d out=%s", code, out)
	}
	if _, err := os.Stat(sideA); err == nil {
		t.Errorf("alpha sidecar should be removed")
	}
	if _, err := os.Stat(sideB); err != nil {
		t.Errorf("beta sidecar must remain: %v", err)
	}
	if _, err := os.Stat(filepath.Join(targetRoot, "skill-beta", "SKILL.md")); err != nil {
		t.Errorf("beta files must remain: %v", err)
	}
	// governance sidecar 检查仍通过
	outGov, _ := runCLI(t, cfgPath, "--output", "json", "governance", "check")
	if strings.Contains(outGov, `"name": "sidecar",
            "ok": false`) {
		t.Errorf("sidecar check should pass with remaining beta install: %s", outGov)
	}
}

// TestProjectScopeRequiresRegisteredProject（问题 3 配套）：未登记项目无法做项目级安装，给出 project add 提示。
func TestProjectScopeRequiresRegisteredProject(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	targetRoot := filepath.Join(dir, "wb-skills")
	os.MkdirAll(targetRoot, 0o755)
	t.Setenv("AGENTHUB_WORKBUDDY_SKILLS_OVERRIDE", targetRoot)
	cfgPath := prepareWorkspace(t, dir)
	unreg := filepath.Join(dir, "unregistered-project")
	os.MkdirAll(unreg, 0o755)
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "workbuddy", "--scope", "project", "--project", unreg)
	if code != 2 || !contains(out, "project add") {
		t.Errorf("install to unregistered project exit=%d out=%s", code, out)
	}
	// 登记后成功
	if out, code := runCLI(t, cfgPath, "--output", "json", "project", "add", unreg, "--type", "software"); code != 0 {
		t.Fatalf("project add: %s", out)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "workbuddy", "--scope", "project", "--project", unreg); code != 0 {
		t.Fatalf("install to registered project exit=%d out=%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(unreg, ".workbuddy", "skills", "skill-alpha", "SKILL.md")); err != nil {
		t.Errorf("project-level install target missing: %v", err)
	}
}
