package source

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestEffectiveEOLPolicy 验证 core.autocrlf 探测：未设置返回 unset，
// 仓库级 true / false / input 原样返回（03 §9.1 的可复现元数据）。
func TestEffectiveEOLPolicy(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	// 隔离全局与系统配置，使 unset 情形可判定（不受运行器 git 配置影响）
	emptyCfg := filepath.Join(dir, "empty.gitconfig")
	if err := os.WriteFile(emptyCfg, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", emptyCfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	repo := filepath.Join(dir, "repo")
	if out, err := exec.Command("git", "init", "-q", "-b", "main", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if got := effectiveEOLPolicy(repo); got != "unset" {
		t.Errorf("unset core.autocrlf => %q, want unset", got)
	}
	for _, want := range []string{"true", "false", "input"} {
		if out, err := exec.Command("git", "-C", repo, "config", "core.autocrlf", want).CombinedOutput(); err != nil {
			t.Fatalf("git config core.autocrlf %s: %v %s", want, err, out)
		}
		if got := effectiveEOLPolicy(repo); got != want {
			t.Errorf("core.autocrlf=%s => %q, want %q", want, got, want)
		}
	}
}
