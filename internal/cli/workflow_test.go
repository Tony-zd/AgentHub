package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// shellExecutor 返回当前平台用于测试 workflow 外部调用的解释器名。
// Windows 用系统自带 cmd；POSIX 用 sh。真实 Agent 工具（如 openspec、speckit）
// 在 Windows 上是 .cmd 垫片、在 POSIX 上是可执行脚本，两者都由 Run 直接 exec。
func shellExecutor() string {
	if runtime.GOOS == "windows" {
		return "cmd"
	}
	return "sh"
}

// echoArgs 返回在当前平台打印 marker 的解释器参数（Windows: cmd /c echo marker；POSIX: sh -c "echo marker"）。
func echoArgs(marker string) []string {
	if runtime.GOOS == "windows" {
		return []string{"/c", "echo", marker}
	}
	return []string{"-c", "echo " + marker}
}

// exitArgs 返回在当前平台以指定退出码结束的解释器参数。
func exitArgs(code string) []string {
	if runtime.GOOS == "windows" {
		return []string{"/c", "exit " + code}
	}
	return []string{"-c", "exit " + code}
}

// argFlags 把解释器参数转成 `workflow run --arg ...` 的参数片段。
func argFlags(args []string) []string {
	out := make([]string, 0, len(args)*2)
	for _, a := range args {
		out = append(out, "--arg", a)
	}
	return out
}

func setupWorkflowEnv(t *testing.T) (cfgPath string) {
	t.Helper()
	dir := t.TempDir()
	cfgPath = filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")

	// 工作流资产仓库：type=workflow，executor 取当前平台可用的真实外部命令（cmd / sh）
	work := filepath.Join(dir, "work-wf")
	bare := filepath.Join(dir, "wf.git")
	os.MkdirAll(work, 0o755)
	os.MkdirAll(bare, 0o755)
	sh := shellExecutor()
	manifest := "schema_version: 1\nkind: asset\nid: demo-workflow\nname: Demo Workflow\nversion: 1.0.0\ntype: workflow\ndescription: demo external workflow\nexecutor: " + sh + "\nrequirements:\n  - " + sh + "\n"
	assetDir := filepath.Join(work, "workflows", "demo")
	os.MkdirAll(assetDir, 0o755)
	os.WriteFile(filepath.Join(assetDir, "agenthub.yaml"), []byte(manifest), 0o644)

	gitRun(t, bare, "init", "--bare", "-b", "main")
	gitRun(t, work, "init", "-b", "main")
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "init")
	gitRun(t, work, "remote", "add", "origin", bare)
	gitRun(t, work, "push", "-u", "origin", "main")

	url := "file:///" + filepath.ToSlash(bare)
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", "src-wf", "--url", url, "--branch", "main"); code != 0 {
		t.Fatalf("source add: %s", out)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-wf"); code != 0 {
		t.Fatalf("source sync: %s", out)
	}
	return cfgPath
}

// setupShimWorkflowEnv 创建一个以 PATH 中脚本垫片（shim）为 executor 的工作流资产：
//
//	Windows：<dir>/bin/wfshim.cmd（npm 全局安装的 CLI 在 Windows 上的真实形态）
//	POSIX：  <dir>/bin/wfshim（带 shebang 的可执行脚本）
//
// 垫片行为：wfshim <arg> → 打印 "shim-output <arg>" 并退出 0；wfshim fail → 退出 3。
func setupShimWorkflowEnv(t *testing.T) (cfgPath string) {
	t.Helper()
	dir := t.TempDir()
	cfgPath = filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")

	shimDir := filepath.Join(dir, "bin")
	os.MkdirAll(shimDir, 0o755)
	shimName := "wfshim"
	if runtime.GOOS == "windows" {
		shimName = "wfshim.cmd"
		script := "@echo off\r\nif \"%1\"==\"fail\" exit 3\r\necho shim-output %1\r\n"
		os.WriteFile(filepath.Join(shimDir, shimName), []byte(script), 0o755)
	} else {
		script := "#!/bin/sh\nif [ \"$1\" = \"fail\" ]; then exit 3; fi\necho shim-output \"$1\"\n"
		os.WriteFile(filepath.Join(shimDir, shimName), []byte(script), 0o755)
	}
	// 通过 PATH 查找到垫片（与 npm 全局安装的工具一致）
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	work := filepath.Join(dir, "work-shim")
	bare := filepath.Join(dir, "shim.git")
	os.MkdirAll(work, 0o755)
	os.MkdirAll(bare, 0o755)
	manifest := "schema_version: 1\nkind: asset\nid: shim-workflow\nname: Shim Workflow\nversion: 1.0.0\ntype: workflow\ndescription: path shim workflow\nexecutor: " + shimName + "\nrequirements:\n  - " + shimName + "\n"
	assetDir := filepath.Join(work, "workflows", "shim")
	os.MkdirAll(assetDir, 0o755)
	os.WriteFile(filepath.Join(assetDir, "agenthub.yaml"), []byte(manifest), 0o644)

	gitRun(t, bare, "init", "--bare", "-b", "main")
	gitRun(t, work, "init", "-b", "main")
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "init")
	gitRun(t, work, "remote", "add", "origin", bare)
	gitRun(t, work, "push", "-u", "origin", "main")

	url := "file:///" + filepath.ToSlash(bare)
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", "src-shim", "--url", url, "--branch", "main"); code != 0 {
		t.Fatalf("source add: %s", out)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-shim"); code != 0 {
		t.Fatalf("source sync: %s", out)
	}
	return cfgPath
}

func TestWorkflowListAndInfo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath := setupWorkflowEnv(t)
	sh := shellExecutor()

	out, code := runCLI(t, cfgPath, "--output", "json", "workflow", "list")
	if code != 0 {
		t.Fatalf("workflow list exit=%d out=%s", code, out)
	}
	if !contains(out, `"id": "demo-workflow"`) {
		t.Errorf("workflow not registered after sync: %s", out)
	}
	if !contains(out, `"executor": "`+sh+`"`) {
		t.Errorf("executor %q not registered: %s", sh, out)
	}

	out, code = runCLI(t, cfgPath, "--output", "json", "workflow", "info", "demo-workflow")
	if code != 0 {
		t.Fatalf("workflow info exit=%d out=%s", code, out)
	}
	if !contains(out, `"executor": "`+sh+`"`) || !contains(out, `"requirements"`) {
		t.Errorf("workflow info missing fields: %s", out)
	}
	if !contains(out, `"name": "Demo Workflow"`) {
		t.Errorf("workflow info missing name: %s", out)
	}

	// 不存在的 workflow → 退出码 2
	_, code = runCLI(t, cfgPath, "workflow", "info", "nope")
	if code != 2 {
		t.Errorf("missing workflow exit=%d, want 2", code)
	}
}

func TestWorkflowRunRequiresAuthorization(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath := setupWorkflowEnv(t)
	args := argFlags(echoArgs("hello-wf"))

	// 1) dry-run：只展示 command / work_dir / digest，不执行
	cmdArgs := append([]string{"--output", "json", "workflow", "run", "demo-workflow", "--dry-run"}, args...)
	out, code := runCLI(t, cfgPath, cmdArgs...)
	if code != 0 {
		t.Fatalf("dry-run exit=%d out=%s", code, out)
	}
	var env struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("parse dry-run: %v (%s)", err, out)
	}
	digest, _ := env.Data["command_digest"].(string)
	if digest == "" {
		t.Fatalf("dry-run missing command_digest: %s", out)
	}
	if env.Data["requires_authorize"] != true {
		t.Errorf("expected requires_authorize true: %s", out)
	}

	// 2) 未授权执行：必须 EXECUTE_AUTH_REQUIRED（退出码 8），且不产生 operation
	cmdArgs = append([]string{"--output", "json", "workflow", "run", "demo-workflow"}, args...)
	out, code = runCLI(t, cfgPath, cmdArgs...)
	if code != 8 {
		t.Fatalf("unauthorized run exit=%d, want 8; out=%s", code, out)
	}
	if !contains(out, "EXECUTE_AUTH_REQUIRED") {
		t.Errorf("expected EXECUTE_AUTH_REQUIRED: %s", out)
	}
	outOps, _ := runCLI(t, cfgPath, "--output", "json", "operation", "list")
	if contains(outOps, "workflow_run") {
		t.Errorf("unauthorized run must not create an operation: %s", outOps)
	}

	// 3) 授权 digest 不匹配：仍被拒（退出码 8）
	cmdArgs = append(append([]string{"--output", "json", "workflow", "run", "demo-workflow"}, args...),
		"--authorize", "--digest", "0000000000000000000000000000000000000000000000000000000000000000")
	out, code = runCLI(t, cfgPath, cmdArgs...)
	if code != 8 {
		t.Errorf("digest mismatch exit=%d, want 8; out=%s", code, out)
	}

	// 4) 授权 + 正确 digest → 执行外部命令（Windows: cmd /c echo hello-wf；POSIX: sh -c "echo hello-wf"）
	cmdArgs = append(append([]string{"--output", "json", "workflow", "run", "demo-workflow"}, args...),
		"--authorize", "--digest", digest)
	out, code = runCLI(t, cfgPath, cmdArgs...)
	if code != 0 {
		t.Fatalf("authorized run exit=%d out=%s", code, out)
	}
	if !contains(out, "hello-wf") {
		t.Errorf("stdout not captured: %s", out)
	}
	if !contains(out, `"exit_code": 0`) {
		t.Errorf("expected exit_code 0: %s", out)
	}
	if !contains(out, `"executed": true`) {
		t.Errorf("expected executed true: %s", out)
	}

	// 5) 运行结果已记录为 workflow_run operation（committed）
	outOps, code = runCLI(t, cfgPath, "--output", "json", "operation", "list")
	if code != 0 || !contains(outOps, `"operation_type": "workflow_run"`) || !contains(outOps, `"status": "committed"`) {
		t.Errorf("workflow_run operation not recorded: %s", outOps)
	}
}

func TestWorkflowRunNonZeroExitRecorded(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath := setupWorkflowEnv(t)
	args := argFlags(exitArgs("3"))
	// 先拿 digest（Windows: cmd /c exit 3；POSIX: sh -c "exit 3"）
	cmdArgs := append([]string{"--output", "json", "workflow", "run", "demo-workflow", "--dry-run"}, args...)
	out, code := runCLI(t, cfgPath, cmdArgs...)
	if code != 0 {
		t.Fatalf("dry-run: %s", out)
	}
	var env struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal([]byte(out), &env)
	digest, _ := env.Data["command_digest"].(string)

	cmdArgs = append(append([]string{"--output", "json", "workflow", "run", "demo-workflow"}, args...),
		"--authorize", "--digest", digest)
	out, code = runCLI(t, cfgPath, cmdArgs...)
	// 外部命令非零退出：命令本身已执行，结果记录为 exit_code=3 / operation failed
	if code != 0 {
		t.Errorf("run should return result (not CLI error) even on non-zero external exit; code=%d out=%s", code, out)
	}
	if !contains(out, `"exit_code": 3`) {
		t.Errorf("expected exit_code 3 in result: %s", out)
	}
	outOps, _ := runCLI(t, cfgPath, "--output", "json", "operation", "list")
	if !contains(outOps, `"status": "failed"`) {
		t.Errorf("non-zero workflow run should record failed operation: %s", outOps)
	}
}

// TestWorkflowRunPathShimExecutor 验证 executor 为 PATH 上的脚本垫片时可被解析并执行：
// Windows 为 .cmd 包装脚本（npm/pip 全局安装 CLI 的真实形态），POSIX 为可执行脚本；
// 同时验证垫片非零退出码被记录为 failed operation。
func TestWorkflowRunPathShimExecutor(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath := setupShimWorkflowEnv(t)

	run := func(extra ...string) (string, int) {
		base := []string{"--output", "json", "workflow", "run", "shim-workflow"}
		return runCLI(t, cfgPath, append(base, extra...)...)
	}

	// 1) dry-run 取 digest
	out, code := run("--dry-run", "--arg", "alpha")
	if code != 0 {
		t.Fatalf("dry-run exit=%d out=%s", code, out)
	}
	var env struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("parse dry-run: %v (%s)", err, out)
	}
	digest, _ := env.Data["command_digest"].(string)
	if digest == "" {
		t.Fatalf("missing command_digest: %s", out)
	}

	// 2) 授权执行：垫片经 PATH 查找到，输出被捕获
	out, code = run("--arg", "alpha", "--authorize", "--digest", digest)
	if code != 0 {
		t.Fatalf("authorized shim run exit=%d out=%s", code, out)
	}
	if !contains(out, "shim-output alpha") {
		t.Errorf("shim stdout not captured: %s", out)
	}
	if !contains(out, `"exit_code": 0`) {
		t.Errorf("expected exit_code 0: %s", out)
	}

	// 3) 垫片非零退出 → exit_code 3，operation failed
	out, code = run("--dry-run", "--arg", "fail")
	if code != 0 {
		t.Fatalf("dry-run fail: %s", out)
	}
	_ = json.Unmarshal([]byte(out), &env)
	failDigest, _ := env.Data["command_digest"].(string)

	out, code = run("--arg", "fail", "--authorize", "--digest", failDigest)
	if code != 0 {
		t.Errorf("shim non-zero exit must still return result object; code=%d out=%s", code, out)
	}
	if !contains(out, `"exit_code": 3`) {
		t.Errorf("expected exit_code 3 from shim: %s", out)
	}
	outOps, _ := runCLI(t, cfgPath, "--output", "json", "operation", "list")
	if !contains(outOps, `"status": "failed"`) {
		t.Errorf("shim non-zero exit should record failed operation: %s", outOps)
	}
}

// TestWorkflowRunMissingExecutor：授权执行前预检 executor，缺失返回 ENV_UNAVAILABLE（退出码 7）
// 且不产生 workflow_run 操作记录。
func TestWorkflowRunMissingExecutor(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath := setupWorkflowEnv(t)
	dir := filepath.Dir(cfgPath)
	// 把 workflow 的 executor 改成 PATH 上不存在的命令并重新同步
	work := filepath.Join(dir, "work-wf")
	manifest := "schema_version: 1\nkind: asset\nid: demo-workflow\nname: Demo Workflow\nversion: 1.0.1\ntype: workflow\ndescription: demo external workflow\nexecutor: agenthub-no-such-executor-xyz\n"
	os.WriteFile(filepath.Join(work, "workflows", "demo", "agenthub.yaml"), []byte(manifest), 0o644)
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "bogus executor")
	gitRun(t, work, "push", "origin", "main")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-wf"); code != 0 {
		t.Fatalf("sync: %s", out)
	}
	out, code := runCLI(t, cfgPath, "--output", "json", "workflow", "run", "demo-workflow", "--dry-run")
	if code != 0 {
		t.Fatalf("dry-run should still succeed: exit=%d out=%s", code, out)
	}
	digest := extractDigest(t, out)
	out, code = runCLI(t, cfgPath, "--output", "json", "workflow", "run", "demo-workflow", "--authorize", "--digest", digest)
	if code != 7 {
		t.Fatalf("missing executor should exit 7, got %d: %s", code, out)
	}
	if !contains(out, "ENV_UNAVAILABLE") {
		t.Errorf("expected ENV_UNAVAILABLE: %s", out)
	}
	ops, _ := runCLI(t, cfgPath, "--output", "json", "operation", "list")
	if contains(ops, `"operation_type": "workflow_run"`) {
		t.Errorf("missing executor must not create workflow_run operation: %s", ops)
	}
}

func extractDigest(t *testing.T, out string) string {
	t.Helper()
	var env struct {
		Data struct {
			CommandDigest string `json:"command_digest"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("parse workflow run output: %v (%s)", err, out)
	}
	if env.Data.CommandDigest == "" {
		t.Fatalf("missing command_digest: %s", out)
	}
	return env.Data.CommandDigest
}
