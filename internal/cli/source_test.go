package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// makeLocalGitRepo 创建一个本地 bare 仓库并推一个初始提交，返回 file URL。
func makeLocalGitRepo(t *testing.T, dir string) string {
	t.Helper()
	work := filepath.Join(dir, "work")
	bare := filepath.Join(dir, "remote.git")
	for _, d := range []string{work, bare} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(d string, args ...string) {
		t.Helper()
		args = append([]string{"-C", d}, args...)
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run(bare, "init", "--bare", "-b", "main")
	run(work, "init", "-b", "main")
	// 放一个最小资产（Task 6 前只验证同步；manifest 可后补）
	os.WriteFile(filepath.Join(work, "README.md"), []byte("asset repo\n"), 0o644)
	run(work, "add", ".")
	run(work, "commit", "-m", "init")
	run(work, "remote", "add", "origin", bare)
	run(work, "push", "-u", "origin", "main")
	return "file:///" + filepath.ToSlash(bare)
}

func TestSourceSyncLocalRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")

	url := makeLocalGitRepo(t, dir)

	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", "local-src",
		"--url", url, "--branch", "main")
	if code != 0 {
		t.Fatalf("source add exit=%d out=%s", code, out)
	}
	if !contains(out, `"trust": "unknown"`) {
		t.Errorf("expected default trust unknown: %s", out)
	}

	// sync
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "local-src")
	if code != 0 {
		t.Fatalf("source sync exit=%d out=%s", code, out)
	}
	if !contains(out, `"status": "ok"`) || !contains(out, `"revision"`) {
		t.Errorf("unexpected sync result: %s", out)
	}

	// list / info
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "source", "list")
	if code != 0 || !contains(out, "local-src") {
		t.Errorf("list out=%s code=%d", out, code)
	}
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "source", "info", "local-src")
	if code != 0 || !contains(out, "file:///") {
		t.Errorf("info out=%s code=%d", out, code)
	}

	// trust 变更
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "source", "trust", "local-src", "trusted")
	if code != 0 || !contains(out, `"trust": "trusted"`) {
		t.Errorf("trust out=%s code=%d", out, code)
	}
	// 非法 trust → 退出码 2
	_, code = runCLI(t, cfgPath, "asset", "source", "trust", "local-src", "bogus")
	if code != 2 {
		t.Errorf("invalid trust exit=%d, want 2", code)
	}
	// disable / enable
	_, code = runCLI(t, cfgPath, "asset", "source", "disable", "local-src")
	if code != 0 {
		t.Errorf("disable exit=%d", code)
	}
	// 禁用后 sync 被安全策略阻断（退出码 8）
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "local-src")
	if code != 8 || !contains(out, "SECURITY_BLOCKED") {
		t.Errorf("disabled sync code=%d out=%s", code, out)
	}
	_, code = runCLI(t, cfgPath, "asset", "source", "enable", "local-src")
	if code != 0 {
		t.Errorf("enable exit=%d", code)
	}
	// remove
	_, code = runCLI(t, cfgPath, "asset", "source", "remove", "local-src")
	if code != 0 {
		t.Errorf("remove exit=%d", code)
	}
	out, _ = runCLI(t, cfgPath, "--output", "json", "asset", "source", "list")
	if contains(out, "local-src") {
		t.Errorf("source still listed after remove: %s", out)
	}
}
