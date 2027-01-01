package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	full := append([]string{"-C", dir}, args...)
	cmd := exec.Command("git", full...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", full, err, out)
	}
}

// makeAssetRepo 创建含指定资产的 bare 仓库，返回 file URL。
func makeAssetRepo(t *testing.T, dir, name, assetID string) string {
	t.Helper()
	work := filepath.Join(dir, "work-"+name)
	bare := filepath.Join(dir, name+".git")
	os.MkdirAll(work, 0o755)
	os.MkdirAll(bare, 0o755)

	manifest := "schema_version: 1\nkind: asset\nid: " + assetID + "\nname: " + assetID +
		"\nversion: 1.0.0\ntype: skill\ndescription: test asset " + assetID +
		"\ntags:\n  - coding\nentrypoints:\n  skill: SKILL.md\nlicense: MIT\n"
	assetDir := filepath.Join(work, "skills", assetID)
	os.MkdirAll(assetDir, 0o755)
	os.WriteFile(filepath.Join(assetDir, "agenthub.yaml"), []byte(manifest), 0o644)
	os.WriteFile(filepath.Join(assetDir, "SKILL.md"), []byte("# "+assetID+"\n"), 0o644)

	gitRun(t, bare, "init", "--bare", "-b", "main")
	gitRun(t, work, "init", "-b", "main")
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "init")
	gitRun(t, work, "remote", "add", "origin", bare)
	gitRun(t, work, "push", "-u", "origin", "main")
	return "file:///" + filepath.ToSlash(bare)
}

func TestAssetIndexAndConflict(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")

	// 两个来源，各自一个资产；再加一个同名跨源冲突
	urlA := makeAssetRepo(t, dir, "repoA", "skill-alpha")
	urlB := makeAssetRepo(t, dir, "repoB", "skill-beta")

	for _, x := range []struct{ id, url string }{{"src-a", urlA}, {"src-b", urlB}} {
		out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", x.id, "--url", x.url, "--branch", "main")
		if code != 0 {
			t.Fatalf("source add %s exit=%d out=%s", x.id, code, out)
		}
		out, code = runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", x.id)
		if code != 0 {
			t.Fatalf("source sync %s exit=%d out=%s", x.id, code, out)
		}
		if !contains(out, `"manifest_count": 1`) {
			t.Errorf("expected 1 indexed from %s: %s", x.id, out)
		}
	}

	// 搜索
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "search", "alpha")
	if code != 0 || !contains(out, "skill-alpha") {
		t.Errorf("search out=%s code=%d", out, code)
	}
	// 无结果搜索
	out, _ = runCLI(t, cfgPath, "--output", "json", "asset", "search", "zzz-no-match")
	if contains(out, "skill-alpha") {
		t.Errorf("search matched nothing expected: %s", out)
	}

	// 详情
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "info", "skill-alpha")
	if code != 0 || !contains(out, "skill-alpha") {
		t.Errorf("info out=%s code=%d", out, code)
	}

	// 冲突检测：给 src-b 也放一个 skill-alpha（同 ID 跨源）
	urlB2 := makeAssetRepo(t, dir, "repoB2", "skill-alpha")
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", "src-c", "--url", urlB2, "--branch", "main")
	if code != 0 {
		t.Fatalf("source add src-c: %s", out)
	}
	_, code = runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-c")
	if code != 0 {
		t.Fatalf("sync src-c code=%d", code)
	}
	// 两个来源都存在 skill-alpha → 冲突标记
	out, _ = runCLI(t, cfgPath, "--output", "json", "asset", "list", "skill-alpha")
	if !contains(out, `"conflict": true`) {
		t.Errorf("expected conflict flag on cross-source same id: %s", out)
	}
	if !contains(out, "src-a") || !contains(out, "src-c") {
		t.Errorf("both sources should be listed: %s", out)
	}
}

// TestAssetSyncCommandAlias：`asset sync`（无 --all 包装）等价于同步全部已启用来源。
func TestAssetSyncCommandAlias(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")
	url := makeAssetRepo(t, dir, "repo-sync-alias", "skill-sync-alias")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", "src-sync-alias", "--url", url, "--branch", "main"); code != 0 {
		t.Fatalf("source add: %s", out)
	}
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "sync")
	if code != 0 {
		t.Fatalf("asset sync exit=%d out=%s", code, out)
	}
	if !contains(out, `"source_id": "src-sync-alias"`) || !contains(out, `"manifest_count": 1`) {
		t.Errorf("asset sync should sync all sources and report manifest_count: %s", out)
	}
}
