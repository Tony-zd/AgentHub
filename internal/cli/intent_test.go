package cli

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// runCLIRaw 在不注入 --config 的情况下运行 CLI（可指定工作目录与环境变量），用于测试配置发现与无参数入口。
func runCLIRaw(t *testing.T, workDir string, env map[string]string, args ...string) (string, int) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	r, w, _ := os.Pipe()
	os.Stdout, os.Stderr = w, w
	oldArgs := os.Args
	os.Args = append([]string{"agenthub"}, args...)
	oldWd, _ := os.Getwd()
	if workDir != "" {
		if err := os.Chdir(workDir); err != nil {
			t.Fatalf("chdir: %v", err)
		}
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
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
	if workDir != "" {
		_ = os.Chdir(oldWd)
	}
	<-done
	r.Close()
	return buf.String(), code
}

// TestErrorHints 验证错误信封与文本输出都带下一步提示（SECURITY_BLOCKED 漂移场景）。
func TestErrorHints(t *testing.T) {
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
	os.WriteFile(filepath.Join(targetRoot, "skill-alpha", "SKILL.md"), []byte("# edited\n"), 0o644)

	// JSON 模式：error.hints
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "skill-alpha")
	if code != 8 {
		t.Fatalf("exit=%d out=%s", code, out)
	}
	var env struct {
		Error struct {
			Code  string   `json:"code"`
			Hints []string `json:"hints"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("parse: %v (%s)", err, out)
	}
	if env.Error.Code != "SECURITY_BLOCKED" || len(env.Error.Hints) == 0 {
		t.Errorf("expected error.hints: %s", out)
	}
	if !strings.Contains(strings.Join(env.Error.Hints, "\n"), "--confirm") {
		t.Errorf("drift hint should mention --confirm: %v", env.Error.Hints)
	}
	// 文本模式：hint: 行
	out, code = runCLI(t, cfgPath, "asset", "uninstall", "skill-alpha")
	if code != 8 || !contains(out, "hint:") {
		t.Errorf("text output should include hint line: exit=%d out=%s", code, out)
	}
}

// TestIntentAddPlanOnlyAndApply 验证 add 的三态：非 TTY 无 --yes 只出 plan；--yes 执行；重复 add 为 up_to_date。
func TestIntentAddPlanOnlyAndApply(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	targetRoot := filepath.Join(dir, "wb-skills")
	os.MkdirAll(targetRoot, 0o755)
	t.Setenv("AGENTHUB_WORKBUDDY_SKILLS_OVERRIDE", targetRoot)
	cfgPath := prepareWorkspace(t, dir)

	out, code := runCLI(t, cfgPath, "--output", "json", "add", "skill-alpha",
		"--source", "src-a", "--target", "workbuddy", "--scope", "global")
	if code != 0 {
		t.Fatalf("plan-only add exit=%d out=%s", code, out)
	}
	if !contains(out, `"planned": true`) || !contains(out, `"applied": false`) {
		t.Errorf("non-interactive add should be plan-only: %s", out)
	}
	if !contains(out, "non-interactive") {
		t.Errorf("should warn about non-interactive plan-only: %s", out)
	}
	if _, err := os.Stat(filepath.Join(targetRoot, "skill-alpha", "SKILL.md")); err == nil {
		t.Errorf("plan-only add must not write files")
	}

	out, code = runCLI(t, cfgPath, "--output", "json", "add", "skill-alpha",
		"--source", "src-a", "--target", "workbuddy", "--scope", "global", "--yes")
	if code != 0 {
		t.Fatalf("add --yes exit=%d out=%s", code, out)
	}
	if !contains(out, `"applied": true`) {
		t.Errorf("add --yes should apply: %s", out)
	}
	if _, err := os.Stat(filepath.Join(targetRoot, "skill-alpha", "SKILL.md")); err != nil {
		t.Errorf("installed file missing: %v", err)
	}
	// 再次 add：up_to_date
	out, code = runCLI(t, cfgPath, "--output", "json", "add", "skill-alpha",
		"--source", "src-a", "--target", "workbuddy", "--scope", "global", "--yes")
	if code != 0 || !contains(out, `"state": "up_to_date"`) {
		t.Errorf("second add should be up_to_date: exit=%d out=%s", code, out)
	}
}

// TestIntentAddURLTrustGate 验证 URL 流程：--yes 不授予信任（拒绝并清理新来源）；--trust 显式信任后安装成功。
func TestIntentAddURLTrustGate(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	targetRoot := filepath.Join(dir, "wb-skills")
	os.MkdirAll(targetRoot, 0o755)
	t.Setenv("AGENTHUB_WORKBUDDY_SKILLS_OVERRIDE", targetRoot)
	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")
	url := makeAssetRepo(t, dir, "repo-url", "skill-url")

	// --yes 不授予信任：必须拒绝（退出码 8），且不留下新注册的 pending 来源
	out, code := runCLI(t, cfgPath, "--output", "json", "add", url,
		"--target", "workbuddy", "--scope", "global", "--yes")
	if code != 8 || !contains(out, "SECURITY_BLOCKED") {
		t.Fatalf("add URL with --yes only must be blocked, exit=%d out=%s", code, out)
	}
	if !contains(out, `"hints"`) {
		t.Errorf("blocked untrusted add should carry hints: %s", out)
	}
	srcList, _ := runCLI(t, cfgPath, "--output", "json", "asset", "source", "list")
	if contains(srcList, "repo-url") {
		t.Errorf("refused new source should be removed (no pending state): %s", srcList)
	}

	// --trust 显式信任后成功安装
	out, code = runCLI(t, cfgPath, "--output", "json", "add", url,
		"--target", "workbuddy", "--scope", "global", "--trust", "--yes")
	if code != 0 || !contains(out, `"applied": true`) {
		t.Fatalf("add URL --trust exit=%d out=%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(targetRoot, "skill-url", "SKILL.md")); err != nil {
		t.Errorf("installed URL asset missing: %v", err)
	}
	srcList, _ = runCLI(t, cfgPath, "--output", "json", "asset", "source", "list")
	if !contains(srcList, "repo-url") {
		t.Errorf("source should be registered after --trust add: %s", srcList)
	}
}

// TestIntentRemoveLsSearchStatus 验证 remove（plan-only / --yes / 漂移提示）与 ls/search/status。
func TestIntentRemoveLsSearchStatus(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	targetRoot := filepath.Join(dir, "wb-skills")
	os.MkdirAll(targetRoot, 0o755)
	t.Setenv("AGENTHUB_WORKBUDDY_SKILLS_OVERRIDE", targetRoot)
	cfgPath := prepareWorkspace(t, dir)
	if out, code := runCLI(t, cfgPath, "--output", "json", "add", "skill-alpha", "--source", "src-a",
		"--target", "workbuddy", "--scope", "global", "--yes"); code != 0 {
		t.Fatalf("add: %s", out)
	}
	// ls 显示已安装
	out, code := runCLI(t, cfgPath, "--output", "json", "ls")
	if code != 0 || !contains(out, "skill-alpha") {
		t.Errorf("ls should list installed asset: exit=%d out=%s", code, out)
	}
	// ls --all / search
	out, code = runCLI(t, cfgPath, "--output", "json", "search", "alpha")
	if code != 0 || !contains(out, "skill-alpha") {
		t.Errorf("search exit=%d out=%s", code, out)
	}
	out, code = runCLI(t, cfgPath, "--output", "json", "ls", "--all")
	if code != 0 || !contains(out, `"assets"`) {
		t.Errorf("ls --all exit=%d out=%s", code, out)
	}
	// status 聚合三块
	out, code = runCLI(t, cfgPath, "--output", "json", "status")
	if code != 0 {
		t.Fatalf("status exit=%d out=%s", code, out)
	}
	for _, key := range []string{`"installations"`, `"operations_summary"`, `"governance"`} {
		if !contains(out, key) {
			t.Errorf("status missing %s: %s", key, out)
		}
	}
	// remove 非 TTY 无 --yes → plan-only，不删除
	out, code = runCLI(t, cfgPath, "--output", "json", "remove", "skill-alpha")
	if code != 0 || !contains(out, `"planned": true`) {
		t.Errorf("remove plan-only unexpected: exit=%d out=%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(targetRoot, "skill-alpha", "SKILL.md")); err != nil {
		t.Errorf("plan-only remove must not delete files: %v", err)
	}
	// 漂移文件 + --yes（未 --confirm）→ 退出码 8 并带 hint
	os.WriteFile(filepath.Join(targetRoot, "skill-alpha", "SKILL.md"), []byte("# edited\n"), 0o644)
	out, code = runCLI(t, cfgPath, "--output", "json", "remove", "skill-alpha", "--yes")
	if code != 8 || !contains(out, "SECURITY_BLOCKED") {
		t.Errorf("remove modified asset without --confirm exit=%d out=%s", code, out)
	}
	// --yes --confirm → 释放修改文件并完成移除
	out, code = runCLI(t, cfgPath, "--output", "json", "remove", "skill-alpha", "--yes", "--confirm")
	if code != 0 || !contains(out, `"applied": true`) {
		t.Fatalf("remove --yes --confirm exit=%d out=%s", code, out)
	}
	if b, err := os.ReadFile(filepath.Join(targetRoot, "skill-alpha", "SKILL.md")); err != nil || string(b) != "# edited\n" {
		t.Errorf("modified file must be kept after release: %v %q", err, string(b))
	}
	out, _ = runCLI(t, cfgPath, "--output", "json", "ls")
	if contains(out, "skill-alpha") {
		t.Errorf("ls should no longer list uninstalled asset: %s", out)
	}
}

// TestIntentUpdateFlow 验证顶层 update：非 TTY 无 --yes 只出 plan；--yes 执行；--all 批量。
func TestIntentUpdateFlow(t *testing.T) {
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
		t.Fatalf("install: %s", out)
	}
	pushV110(t, work, "skill-alpha", cfgPath)

	out, code := runCLI(t, cfgPath, "--output", "json", "update", "skill-alpha")
	if code != 0 || !contains(out, `"planned": true`) {
		t.Fatalf("update plan-only exit=%d out=%s", code, out)
	}
	if readFileStr(t, filepath.Join(targetRoot, "skill-alpha", "SKILL.md")) != "# v1\n" {
		t.Errorf("plan-only update must not modify files")
	}
	out, code = runCLI(t, cfgPath, "--output", "json", "update", "skill-alpha", "--yes")
	if code != 0 || !contains(out, `"applied": true`) {
		t.Fatalf("update --yes exit=%d out=%s", code, out)
	}
	if readFileStr(t, filepath.Join(targetRoot, "skill-alpha", "SKILL.md")) != "# v2\n" {
		t.Errorf("update did not apply v1.1.0")
	}
	// --all 幂等（已最新）
	out, code = runCLI(t, cfgPath, "--output", "json", "update", "--all", "--yes")
	if code != 0 {
		t.Fatalf("update --all exit=%d out=%s", code, out)
	}
	// 既无 ID 也无 --all → 用法错误
	if _, code := runCLI(t, cfgPath, "--output", "json", "update"); code != 2 {
		t.Errorf("update without id/--all exit=%d, want 2", code)
	}
}

// TestConfigDiscovery 验证就近配置发现与 --config / AGENTHUB_CONFIG 优先级。
func TestConfigDiscovery(t *testing.T) {
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, ".agenthub")
	os.MkdirAll(cfgDir, 0o755)
	localCfg := filepath.Join(cfgDir, "config.yaml")
	if out, code := runCLI(t, localCfg, "init"); code != 0 {
		t.Fatalf("init: %s", out)
	}
	projDir := filepath.Join(dir, "proj1")
	os.MkdirAll(projDir, 0o755)
	if out, code := runCLI(t, localCfg, "project", "add", projDir, "--type", "software"); code != 0 {
		t.Fatalf("project add: %s", out)
	}
	sub := filepath.Join(dir, "a", "b")
	os.MkdirAll(sub, 0o755)

	// 从子目录运行（无 --config）→ 向上找到 local 配置
	out, code := runCLIRaw(t, sub, map[string]string{"AGENTHUB_NO_LOCAL_CONFIG": ""}, "--output", "json", "workspace", "info")
	if code != 0 {
		t.Fatalf("workspace info from subdir exit=%d out=%s", code, out)
	}
	if !contains(out, `"config_source": "local"`) || !contains(out, "config.yaml") {
		t.Errorf("expected local config discovery: %s", out)
	}
	// 禁用本地发现 → 不再命中（回落到默认路径，通常未初始化，退出码 3）
	out, code = runCLIRaw(t, sub, map[string]string{"AGENTHUB_NO_LOCAL_CONFIG": "1"}, "--output", "json", "workspace", "info")
	if code == 0 && contains(out, `"config_source": "local"`) {
		t.Errorf("local discovery should be disabled: %s", out)
	}
	// AGENTHUB_CONFIG 优先于 local
	envCfg := filepath.Join(t.TempDir(), "envconfig.yaml")
	if out, code := runCLI(t, envCfg, "init"); code != 0 {
		t.Fatalf("init env config: %s", out)
	}
	out, code = runCLIRaw(t, sub, map[string]string{"AGENTHUB_NO_LOCAL_CONFIG": "", "AGENTHUB_CONFIG": envCfg}, "--output", "json", "workspace", "info")
	if code != 0 || !contains(out, `"config_source": "env"`) {
		t.Errorf("AGENTHUB_CONFIG should take precedence over local: exit=%d out=%s", code, out)
	}
	// --config 优先于一切
	out, code = runCLIRaw(t, sub, map[string]string{"AGENTHUB_NO_LOCAL_CONFIG": "", "AGENTHUB_CONFIG": envCfg}, "--config", localCfg, "--output", "json", "workspace", "info")
	if code != 0 || !contains(out, `"config_source": "flag"`) {
		t.Errorf("--config should take precedence: exit=%d out=%s", code, out)
	}
}

// TestAutoSyncTTL 验证 search 自动同步过期可信来源，且 sync.auto:false 可关闭。
func TestAutoSyncTTL(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	cfgPath := prepareWorkspace(t, dir)
	// 让 src-a 的上次同步时间过期
	dbPath := filepath.Join(dir, "agenthub.db")
	execSQL := func(q string) {
		t.Helper()
		db, err := sql.Open("sqlite", "file:"+dbPath)
		if err != nil {
			t.Fatalf("open db: %v", err)
		}
		defer db.Close()
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	execSQL(`UPDATE asset_sources SET last_sync_at='2020-01-01T00:00:00Z' WHERE id='src-a'`)

	out, code := runCLI(t, cfgPath, "--output", "json", "search", "alpha")
	if code != 0 {
		t.Fatalf("search exit=%d out=%s", code, out)
	}
	if !contains(out, `"synced"`) || !contains(out, "src-a") {
		t.Errorf("stale trusted source should be auto-synced: %s", out)
	}
	// 关闭自动同步
	f, err := os.OpenFile(cfgPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("\nsync:\n  auto: false\n")
	f.Close()
	execSQL(`UPDATE asset_sources SET last_sync_at='2020-01-01T00:00:00Z' WHERE id='src-a'`)
	out, code = runCLI(t, cfgPath, "--output", "json", "search", "alpha")
	if code != 0 {
		t.Fatalf("search exit=%d out=%s", code, out)
	}
	var env struct {
		Data struct {
			Synced []string `json:"synced"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("parse: %v (%s)", err, out)
	}
	if len(env.Data.Synced) != 0 {
		t.Errorf("sync.auto=false must disable auto sync, got synced=%v", env.Data.Synced)
	}
}

// TestNoArgEntry 验证无参数入口：未初始化给引导；已初始化输出状态总览。
func TestNoArgEntry(t *testing.T) {
	dir := t.TempDir()
	// 未初始化（AGENTHUB_CONFIG 指向不存在的文件，避免命中本机默认工作区）
	out, code := runCLIRaw(t, dir, map[string]string{
		"AGENTHUB_NO_LOCAL_CONFIG": "1",
		"AGENTHUB_CONFIG":          filepath.Join(dir, "missing.yaml"),
	}, "--output", "json")
	if code != 0 {
		t.Fatalf("no-arg uninitialized exit=%d out=%s", code, out)
	}
	if !contains(out, `"initialized": false`) || !contains(out, "next_steps") {
		t.Errorf("expected onboarding guidance: %s", out)
	}
	// 已初始化：--config 指定配置且无子命令 → status 总览
	cfgPath := prepareWorkspace(t, dir)
	out, code = runCLI(t, cfgPath, "--output", "json")
	if code != 0 || !contains(out, `"operations_summary"`) {
		t.Errorf("initialized no-arg should print status: exit=%d out=%s", code, out)
	}
}
