package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func setupWorkflowEnv(t *testing.T) (cfgPath string) {
	t.Helper()
	dir := t.TempDir()
	cfgPath = filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")

	// 工作流资产仓库：type=workflow，executor=cmd（Windows 自带的真实外部命令）
	work := filepath.Join(dir, "work-wf")
	bare := filepath.Join(dir, "wf.git")
	os.MkdirAll(work, 0o755)
	os.MkdirAll(bare, 0o755)
	manifest := "schema_version: 1\nkind: asset\nid: demo-workflow\nname: Demo Workflow\nversion: 1.0.0\ntype: workflow\ndescription: demo external workflow\nexecutor: cmd\nrequirements:\n  - cmd\n"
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

func TestWorkflowListAndInfo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath := setupWorkflowEnv(t)

	out, code := runCLI(t, cfgPath, "--output", "json", "workflow", "list")
	if code != 0 {
		t.Fatalf("workflow list exit=%d out=%s", code, out)
	}
	if !contains(out, `"id": "demo-workflow"`) {
		t.Errorf("workflow not registered after sync: %s", out)
	}
	if !contains(out, `"executor": "cmd"`) {
		t.Errorf("executor not registered: %s", out)
	}

	out, code = runCLI(t, cfgPath, "--output", "json", "workflow", "info", "demo-workflow")
	if code != 0 {
		t.Fatalf("workflow info exit=%d out=%s", code, out)
	}
	if !contains(out, `"executor": "cmd"`) || !contains(out, `"requirements"`) {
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

	// 1) dry-run：只展示 command / work_dir / digest，不执行
	out, code := runCLI(t, cfgPath, "--output", "json", "workflow", "run", "demo-workflow", "--dry-run",
		"--arg", "/c", "--arg", "echo", "--arg", "hello-wf")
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
	out, code = runCLI(t, cfgPath, "--output", "json", "workflow", "run", "demo-workflow",
		"--arg", "/c", "--arg", "echo", "--arg", "hello-wf")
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
	out, code = runCLI(t, cfgPath, "--output", "json", "workflow", "run", "demo-workflow",
		"--arg", "/c", "--arg", "echo", "--arg", "hello-wf",
		"--authorize", "--digest", "0000000000000000000000000000000000000000000000000000000000000000")
	if code != 8 {
		t.Errorf("digest mismatch exit=%d, want 8; out=%s", code, out)
	}

	// 4) 授权 + 正确 digest → 执行外部命令 cmd /c echo hello-wf
	out, code = runCLI(t, cfgPath, "--output", "json", "workflow", "run", "demo-workflow",
		"--arg", "/c", "--arg", "echo", "--arg", "hello-wf",
		"--authorize", "--digest", digest)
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
	// 先拿 digest（cmd /c exit 3）
	out, code := runCLI(t, cfgPath, "--output", "json", "workflow", "run", "demo-workflow", "--dry-run",
		"--arg", "/c", "--arg", "exit 3")
	if code != 0 {
		t.Fatalf("dry-run: %s", out)
	}
	var env struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal([]byte(out), &env)
	digest, _ := env.Data["command_digest"].(string)

	out, code = runCLI(t, cfgPath, "--output", "json", "workflow", "run", "demo-workflow",
		"--arg", "/c", "--arg", "exit 3", "--authorize", "--digest", digest)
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
