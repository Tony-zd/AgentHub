package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// runCLI 在隔离目录跑 CLI，返回 stdout。
// 注意：必须边执行边读管道——Windows 匿名管道缓冲区只有约 4KB，同步输出较大 JSON
// （如 env list）后再读会写端阻塞死锁。
func runCLI(t *testing.T, cfgPath string, args ...string) (string, int) {
	t.Helper()
	oldOut := os.Stdout
	oldErr := os.Stderr
	r, w, _ := os.Pipe()
	os.Stdout, os.Stderr = w, w
	oldArgs := os.Args
	os.Args = append([]string{"agenthub", "--config", cfgPath}, args...)

	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&buf, r)
		close(done)
	}()
	code := Execute()
	w.Close()
	os.Stdout, os.Stderr = oldOut, oldErr
	os.Args = oldArgs
	<-done
	r.Close()
	return buf.String(), code
}

func TestInitIdempotentAndIsolated(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")

	out, code := runCLI(t, cfgPath, "init")
	if code != 0 {
		t.Fatalf("init exit=%d out=%s", code, out)
	}
	// 配置目录隔离：数据库与各子目录都在 dir 下
	for _, p := range []string{"agenthub.db", "config.yaml", "backups", "logs", "operations", "staging", "cache"} {
		if _, err := os.Stat(filepath.Join(dir, p)); err != nil {
			t.Errorf("expected %s under config dir: %v", p, err)
		}
	}
	// 幂等：二次 init 不覆盖配置
	if _, err := os.Stat(cfgPath); err != nil {
		t.Fatal("config not created")
	}
	orig, _ := os.ReadFile(cfgPath)
	out, code = runCLI(t, cfgPath, "init")
	if code != 0 {
		t.Fatalf("second init exit=%d out=%s", code, out)
	}
	now, _ := os.ReadFile(cfgPath)
	if string(orig) != string(now) {
		t.Error("second init modified config.yaml (must be idempotent)")
	}
}

func TestJSONEnvelopeAndExitCode(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")

	out, code := runCLI(t, cfgPath, "--output", "json", "version")
	if code != 0 {
		t.Fatalf("version exit=%d", code)
	}
	if !contains(out, `"schema_version": 1`) || !contains(out, `"ok": true`) || !contains(out, `"command": "version"`) {
		t.Errorf("unexpected envelope: %s", out)
	}

	// 非法命令 → 退出码 2
	_, code = runCLI(t, cfgPath, "project", "add", filepath.Join(dir, "nope"))
	if code != 2 {
		t.Errorf("missing path exit = %d, want 2", code)
	}

	// JSON 错误信封
	out, code = runCLI(t, cfgPath, "--output", "json", "project", "add", filepath.Join(dir, "nope"))
	if code != 2 {
		t.Errorf("exit = %d", code)
	}
	if !contains(out, `"ok": false`) || !contains(out, "USAGE_INVALID_ARGUMENT") {
		t.Errorf("unexpected error envelope: %s", out)
	}
}

func TestVersionCommand(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	out, code := runCLI(t, cfgPath, "version")
	if code != 0 || !contains(out, "agenthub") {
		t.Errorf("version out=%q code=%d", out, code)
	}
}

func TestDoctorCommand(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")
	out, code := runCLI(t, cfgPath, "doctor")
	if code != 0 {
		t.Errorf("doctor exit=%d out=%s", code, out)
	}
	if !contains(out, "OK") {
		t.Errorf("expected OK checks: %s", out)
	}
}

func TestURLCredentialRejected(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")
	// 带 token 的 URL 必须被拒绝（退出码 4）
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", "bad",
		"--url", "https://ghp_secret123@github.com/org/repo.git", "--branch", "main")
	if code != 4 {
		t.Errorf("exit = %d, want 4 (config page); out=%s", code, out)
	}
	if !contains(out, "URL_CONTAINS_CREDENTIALS") {
		t.Errorf("expected URL_CONTAINS_CREDENTIALS: %s", out)
	}
	if contains(out, "ghp_secret123") {
		t.Errorf("token leaked in output: %s", out)
	}
}

func TestProjectLifecycle(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")
	projDir := filepath.Join(dir, "myproj")
	os.MkdirAll(projDir, 0o755)

	out, code := runCLI(t, cfgPath, "--output", "json", "project", "add", projDir, "--name", "My Proj", "--type", "software")
	if code != 0 {
		t.Fatalf("project add exit=%d out=%s", code, out)
	}
	// 重复注册 → 退出码 2
	_, code = runCLI(t, cfgPath, "project", "add", projDir)
	if code != 2 {
		t.Errorf("duplicate add exit=%d, want 2", code)
	}
	// 列表
	out, code = runCLI(t, cfgPath, "--output", "json", "project", "list")
	if code != 0 || !contains(out, "my-proj") {
		t.Errorf("list out=%s code=%d", out, code)
	}
	// 详情
	out, code = runCLI(t, cfgPath, "--output", "json", "project", "info", "my-proj")
	if code != 0 || !contains(out, "My Proj") {
		t.Errorf("info out=%s code=%d", out, code)
	}
	// 更新
	out, code = runCLI(t, cfgPath, "--output", "json", "project", "update", "my-proj", "--type", "documentation")
	if code != 0 || !contains(out, "documentation") {
		t.Errorf("update out=%s code=%d", out, code)
	}
	// doctor
	out, code = runCLI(t, cfgPath, "--output", "json", "project", "doctor", "my-proj")
	if code != 0 {
		t.Errorf("doctor out=%s code=%d", out, code)
	}
	// relocate
	newDir := filepath.Join(dir, "myproj2")
	os.MkdirAll(newDir, 0o755)
	out, code = runCLI(t, cfgPath, "--output", "json", "project", "relocate", "my-proj", "--path", newDir)
	if code != 0 || !contains(out, "myproj2") {
		t.Errorf("relocate out=%s code=%d", out, code)
	}
	// remove（不删目录）
	out, code = runCLI(t, cfgPath, "--output", "json", "project", "remove", "my-proj")
	if code != 0 {
		t.Errorf("remove out=%s code=%d", out, code)
	}
	if _, err := os.Stat(newDir); err != nil {
		t.Error("remove must not delete project directory")
	}
	// 移除后列表为空
	out, _ = runCLI(t, cfgPath, "--output", "json", "project", "list")
	if contains(out, "my-proj") {
		t.Errorf("project still listed after remove: %s", out)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}
