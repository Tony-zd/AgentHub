package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// makeLFRepo 创建一个提交 LF 内容的 bare 仓库：提交时强制 core.autocrlf=false，
// 保证仓库内 blob 为 LF（不受运行器全局 autocrlf 影响）。返回 file:// URL。
func makeLFRepo(t *testing.T, dir, name, assetID string) string {
	t.Helper()
	work := filepath.Join(dir, "work-"+name)
	bare := filepath.Join(dir, name+".git")
	os.MkdirAll(work, 0o755)
	os.MkdirAll(bare, 0o755)

	manifest := "schema_version: 1\nkind: asset\nid: " + assetID + "\nname: " + assetID +
		"\nversion: 1.0.0\ntype: skill\ndescription: eol test " + assetID +
		"\nentrypoints:\n  skill: SKILL.md\nlicense: MIT\n"
	assetDir := filepath.Join(work, "skills", assetID)
	os.MkdirAll(assetDir, 0o755)
	os.WriteFile(filepath.Join(assetDir, "agenthub.yaml"), []byte(manifest), 0o644)
	os.WriteFile(filepath.Join(assetDir, "SKILL.md"), []byte("# "+assetID+"\nline two\n"), 0o644)

	gitRun(t, bare, "init", "--bare", "-b", "main")
	gitRun(t, work, "init", "-b", "main")
	gitRun(t, work, "config", "core.autocrlf", "false")
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "init")
	gitRun(t, work, "remote", "add", "origin", bare)
	gitRun(t, work, "push", "-u", "origin", "main")
	return "file:///" + filepath.ToSlash(bare)
}

// addSourceWithAutocrlf 注册来源、预 clone 到缓存目录并写入仓库级 core.autocrlf，
// 再执行 sync（fetch + reset --hard 按该策略重新 checkout）。
func addSourceWithAutocrlf(t *testing.T, cfgPath, id, url, autocrlf string) (localPath string) {
	t.Helper()
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", id, "--url", url, "--branch", "main"); code != 0 {
		t.Fatalf("source add %s: %s", id, out)
	}
	localPath = filepath.Join(filepath.Dir(cfgPath), "cache", "sources", id)
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		t.Fatal(err)
	}
	// 预 clone 时即带 -c core.autocrlf，保证 Linux/Windows 的首次 checkout 都按该策略转换
	gitRun(t, filepath.Dir(localPath), "-c", "core.autocrlf="+autocrlf, "clone", "--branch", "main", url, localPath)
	gitRun(t, localPath, "config", "core.autocrlf", autocrlf)
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", id); code != 0 {
		t.Fatalf("source sync %s: %s", id, out)
	}
	return localPath
}

// TestSourceSyncEOLPolicyAndContentHash 验证 03 §9.1 的换行契约：
//   - 同一 commit 在 core.autocrlf=true 与 false 两种 checkout 下 content_hash 必须不同（不做归一化）；
//   - asset_versions.eol_policy 记录建立该版本时的 autocrlf 值（true / false）；
//   - 从 CRLF checkout 安装时字节原样落盘，卸载不会误判为用户修改（漂移基线 = 安装字节）；
//   - 再次同步幂等：同 revision 不触发不可变违规，哈希与 eol 记录不变。
func TestSourceSyncEOLPolicyAndContentHash(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	targetRoot := filepath.Join(dir, "codex-skills")
	os.MkdirAll(targetRoot, 0o755)
	t.Setenv("AGENTHUB_CODEX_SKILLS_OVERRIDE", targetRoot)
	runCLI(t, cfgPath, "init")

	url := makeLFRepo(t, dir, "repo-eol", "eol-skill")
	crlfCache := addSourceWithAutocrlf(t, cfgPath, "src-crlf", url, "true")
	lfCache := addSourceWithAutocrlf(t, cfgPath, "src-lf", url, "false")

	// 1) checkout 字节：CRLF 源为 CRLF，LF 源不含 CR
	crlfBytes, err := os.ReadFile(filepath.Join(crlfCache, "skills", "eol-skill", "SKILL.md"))
	if err != nil {
		t.Fatalf("read crlf checkout: %v", err)
	}
	if !strings.Contains(string(crlfBytes), "\r\n") {
		t.Fatalf("autocrlf=true checkout must contain CRLF, got %q", crlfBytes)
	}
	lfBytes, err := os.ReadFile(filepath.Join(lfCache, "skills", "eol-skill", "SKILL.md"))
	if err != nil {
		t.Fatalf("read lf checkout: %v", err)
	}
	if strings.Contains(string(lfBytes), "\r") {
		t.Fatalf("autocrlf=false checkout must be LF only, got %q", lfBytes)
	}

	// 2) 资产信息：content_hash 必须不同，eol_policy 记录实际策略
	type rec struct {
		SourceID    string `json:"source_id"`
		ContentHash string `json:"content_hash"`
		EOLPolicy   string `json:"eol_policy"`
	}
	info := func() map[string]rec {
		t.Helper()
		out, code := runCLI(t, cfgPath, "--output", "json", "asset", "info", "eol-skill")
		if code != 0 {
			t.Fatalf("asset info exit=%d out=%s", code, out)
		}
		var env struct {
			Data []rec `json:"data"`
		}
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("parse asset info: %v (%s)", err, out)
		}
		m := map[string]rec{}
		for _, r := range env.Data {
			m[r.SourceID] = r
		}
		return m
	}
	got := info()
	if len(got) != 2 {
		t.Fatalf("expected 2 asset records, got %d (%+v)", len(got), got)
	}
	crlfRec, lfRec := got["src-crlf"], got["src-lf"]
	if crlfRec.EOLPolicy != "true" || lfRec.EOLPolicy != "false" {
		t.Errorf("eol_policy = crlf:%q lf:%q, want true/false", crlfRec.EOLPolicy, lfRec.EOLPolicy)
	}
	if crlfRec.ContentHash == "" || lfRec.ContentHash == "" {
		t.Fatalf("content_hash missing: %+v", got)
	}
	if crlfRec.ContentHash == lfRec.ContentHash {
		t.Errorf("content_hash must differ between CRLF and LF checkouts (03 §9.1), both = %s", crlfRec.ContentHash)
	}

	// 3) 从 CRLF 源安装：字节原样落盘
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "trust", "src-crlf", "trusted"); code != 0 {
		t.Fatalf("trust: %s", out)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "eol-skill",
		"--source", "src-crlf", "--target", "codex", "--scope", "global", "--target-path", targetRoot); code != 0 {
		t.Fatalf("install exit=%d out=%s", code, out)
	}
	installed, err := os.ReadFile(filepath.Join(targetRoot, "eol-skill", "SKILL.md"))
	if err != nil {
		t.Fatalf("read installed file: %v", err)
	}
	if string(installed) != string(crlfBytes) {
		t.Errorf("installed bytes differ from CRLF checkout:\n got=%q\nwant=%q", installed, crlfBytes)
	}

	// 4) 卸载不被误判为用户修改（installed_sha256 基线基于安装时的原始字节）
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "eol-skill")
	if code != 0 {
		t.Fatalf("uninstall clean CRLF install must succeed (no false drift); exit=%d out=%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(targetRoot, "eol-skill", "SKILL.md")); err == nil {
		t.Error("uninstalled file still exists")
	}

	// 5) 再次同步幂等：同 revision，哈希与 eol 记录不变
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-crlf"); code != 0 {
		t.Fatalf("re-sync exit=%d out=%s", code, out)
	}
	again := info()
	if again["src-crlf"].ContentHash != crlfRec.ContentHash || again["src-crlf"].EOLPolicy != "true" {
		t.Errorf("re-sync changed recorded version metadata: %+v", again["src-crlf"])
	}
}
