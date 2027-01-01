package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// setupMCPEnv 初始化隔离环境：带一个已存在的用户 config.toml（含其它 server 与自定义字段）。
func setupMCPEnv(t *testing.T) (cfgPath, skillsDir string) {
	t.Helper()
	dir := t.TempDir()
	cfgPath = filepath.Join(dir, "config.yaml")
	skillsDir = filepath.Join(dir, "codex-home")
	os.MkdirAll(skillsDir, 0o755)
	t.Setenv("AGENTHUB_CODEX_SKILLS_OVERRIDE", skillsDir)

	// 已存在的用户配置：其它 server + 顶层模型 + 自定义字段
	os.WriteFile(filepath.Join(skillsDir, "config.toml"), []byte(`model = "gpt-5"

[mcp_servers.existing]
command = "node"
args = ["server.js"]
custom_field = "keep-me"

[mcp_servers.existing.env]
EXISTING_KEY = "existing-value"
`), 0o644)
	runCLI(t, cfgPath, "init")

	work := filepath.Join(dir, "work-mcp")
	bare := filepath.Join(dir, "mcp.git")
	os.MkdirAll(work, 0o755)
	os.MkdirAll(bare, 0o755)
	manifest := `schema_version: 1
kind: asset
id: mcp-filesystem
name: MCP Filesystem
version: 1.0.0
type: mcp
description: filesystem mcp server
mcp:
  server: filesystem
  command: npx
  args: ["-y", "@modelcontextprotocol/server-filesystem"]
  env:
    TOKEN: "${GITHUB_TOKEN}"
`
	assetDir := filepath.Join(work, "mcps", "filesystem")
	os.MkdirAll(assetDir, 0o755)
	os.WriteFile(filepath.Join(assetDir, "agenthub.yaml"), []byte(manifest), 0o644)

	gitRun(t, bare, "init", "--bare", "-b", "main")
	gitRun(t, work, "init", "-b", "main")
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "init")
	gitRun(t, work, "remote", "add", "origin", bare)
	gitRun(t, work, "push", "-u", "origin", "main")

	url := "file:///" + filepath.ToSlash(bare)
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", "src-mcp", "--url", url, "--branch", "main"); code != 0 {
		t.Fatalf("source add: %s", out)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "trust", "src-mcp", "trusted"); code != 0 {
		t.Fatalf("source trust: %s", out)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-mcp"); code != 0 {
		t.Fatalf("source sync: %s", out)
	}
	return cfgPath, skillsDir
}

func TestMCPConfigMergeInstall(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, skillsDir := setupMCPEnv(t)
	configFile := filepath.Join(skillsDir, "config.toml")

	// dry-run 不改文件
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
		"--source", "src-mcp", "--target", "codex", "--scope", "global", "--dry-run")
	if code != 0 {
		t.Fatalf("dry-run exit=%d out=%s", code, out)
	}
	if !contains(out, `"placement": "config_merge"`) {
		t.Errorf("expected placement config_merge in dry-run: %s", out)
	}
	before, _ := os.ReadFile(configFile)
	if strings.Contains(string(before), "[mcp_servers.filesystem]") {
		t.Error("dry-run must not modify config file")
	}

	// 真正安装
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
		"--source", "src-mcp", "--target", "codex", "--scope", "global")
	if code != 0 {
		t.Fatalf("install exit=%d out=%s", code, out)
	}
	if !contains(out, `"state": "committed"`) {
		t.Errorf("expected committed: %s", out)
	}
	after, _ := os.ReadFile(configFile)
	content := string(after)
	// 1) 我方条目写入且 env 保持引用原文（不展开）
	if !strings.Contains(content, "[mcp_servers.filesystem]") {
		t.Errorf("mcp server entry not merged: %s", content)
	}
	if !strings.Contains(content, `GITHUB_TOKEN`) || !strings.Contains(content, "${GITHUB_TOKEN}") {
		t.Errorf("env reference must be preserved verbatim: %s", content)
	}
	// 2) 用户原有 server / 自定义字段 / 顶层字段被保留
	for _, want := range []string{`model = `, "gpt-5", "[mcp_servers.existing]", "custom_field", "keep-me", "EXISTING_KEY", "existing-value"} {
		if !strings.Contains(content, want) {
			t.Errorf("user config lost %q: %s", want, content)
		}
	}
	// 3) operation 记录为 config_write 且 placement=config_merge
	outOps, _ := runCLI(t, cfgPath, "--output", "json", "operation", "list")
	if !contains(outOps, `"operation_type": "config_write"`) {
		t.Errorf("expected config_write operation: %s", outOps)
	}
	outInst, _ := runCLI(t, cfgPath, "--output", "json", "installation", "list")
	if !contains(outInst, `"placement": "config_merge"`) && !contains(outInst, "mcp-filesystem") {
		t.Errorf("installation not recorded: %s", outInst)
	}
}

func TestMCPConfigMergeUninstallRemovesOnlyOurs(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, skillsDir := setupMCPEnv(t)
	configFile := filepath.Join(skillsDir, "config.toml")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
		"--source", "src-mcp", "--target", "codex", "--scope", "global"); code != 0 {
		t.Fatalf("install: %s", out)
	}
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "mcp-filesystem")
	if code != 0 {
		t.Fatalf("uninstall exit=%d out=%s", code, out)
	}
	content := string(mustRead(t, configFile))
	if strings.Contains(content, "[mcp_servers.filesystem]") {
		t.Errorf("managed server entry not removed: %s", content)
	}
	// 用户其它 server 与自定义字段保留
	for _, want := range []string{`model = `, "[mcp_servers.existing]", "custom_field", "keep-me", "EXISTING_KEY"} {
		if !strings.Contains(content, want) {
			t.Errorf("user config lost %q after uninstall: %s", want, content)
		}
	}
}

func TestMCPConfigMergeModifiedEntryProtected(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, skillsDir := setupMCPEnv(t)
	configFile := filepath.Join(skillsDir, "config.toml")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
		"--source", "src-mcp", "--target", "codex", "--scope", "global"); code != 0 {
		t.Fatalf("install: %s", out)
	}
	// 用户修改托管条目：把 command 改成自己的
	raw, _ := os.ReadFile(configFile)
	modified := strings.Replace(string(raw), `command = 'npx'`, `command = 'my-custom-npx'`, 1)
	if modified == string(raw) {
		// go-toml 输出可能用双引号
		modified = strings.Replace(string(raw), `command = "npx"`, `command = "my-custom-npx"`, 1)
	}
	os.WriteFile(configFile, []byte(modified), 0o644)

	// 未确认 → 拒绝（退出码 8），条目仍在
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "mcp-filesystem")
	if code != 8 {
		t.Errorf("uninstall modified entry exit=%d want 8; out=%s", code, out)
	}
	if !strings.Contains(string(mustRead(t, configFile)), "mcp_servers.filesystem") {
		t.Error("modified entry must not be removed without --confirm")
	}
	// 确认 → 移除
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "mcp-filesystem", "--confirm")
	if code != 0 {
		t.Errorf("confirmed uninstall exit=%d out=%s", code, out)
	}
	if strings.Contains(string(mustRead(t, configFile)), "mcp_servers.filesystem") {
		t.Error("entry should be removed after --confirm")
	}
}

func TestMCPConfigMergeUpdate(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, skillsDir := setupMCPEnv(t)
	configFile := filepath.Join(skillsDir, "config.toml")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
		"--source", "src-mcp", "--target", "codex", "--scope", "global"); code != 0 {
		t.Fatalf("install: %s", out)
	}
	// 推 v1.1.0：改 args
	work := filepath.Join(filepath.Dir(cfgPath), "work-mcp")
	manifest := `schema_version: 1
kind: asset
id: mcp-filesystem
name: MCP Filesystem
version: 1.1.0
type: mcp
description: filesystem mcp server
mcp:
  server: filesystem
  command: npx
  args: ["-y", "@modelcontextprotocol/server-filesystem", "/extra"]
  env:
    TOKEN: "${GITHUB_TOKEN}"
`
	os.WriteFile(filepath.Join(work, "mcps", "filesystem", "agenthub.yaml"), []byte(manifest), 0o644)
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "bump 1.1.0")
	gitRun(t, work, "push", "origin", "main")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-mcp"); code != 0 {
		t.Fatalf("sync: %s", out)
	}
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "update", "mcp-filesystem")
	if code != 0 {
		t.Fatalf("update exit=%d out=%s", code, out)
	}
	if !contains(out, `"to_version": "1.1.0"`) {
		t.Errorf("expected to_version 1.1.0: %s", out)
	}
	content := string(mustRead(t, configFile))
	if !strings.Contains(content, "/extra") {
		t.Errorf("new args not merged: %s", content)
	}
	// 安装记录版本更新
	outInst, _ := runCLI(t, cfgPath, "--output", "json", "installation", "list")
	if !contains(outInst, "1.1.0") {
		t.Errorf("installation version not updated: %s", outInst)
	}
}

func TestMCPConfigMergeAddsNewConfigFile(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	// 配置目录存在但没有 config.toml：安装应创建
	cfgPath, skillsDir := setupMCPEnv(t)
	os.Remove(filepath.Join(skillsDir, "config.toml"))
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
		"--source", "src-mcp", "--target", "codex", "--scope", "global"); code != 0 {
		t.Fatalf("install: %s", out)
	}
	b, err := os.ReadFile(filepath.Join(skillsDir, "config.toml"))
	if err != nil {
		t.Fatalf("config file not created: %v", err)
	}
	if !strings.Contains(string(b), "[mcp_servers.filesystem]") {
		t.Errorf("entry missing: %s", b)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return b
}

var _ = json.Marshal

// TestMCPConfigMergeOverwriteRestoresOnUninstall：用户原有同名 server 时，
// 安装覆盖（write_mode=overwritten），卸载应还原用户原定义而不是直接删掉。
func TestMCPConfigMergeOverwriteRestoresOnUninstall(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, skillsDir := setupMCPEnv(t)
	configFile := filepath.Join(skillsDir, "config.toml")
	// 用户已有同名 filesystem server（自定义命令）
	orig := `model = "gpt-5"

[mcp_servers.filesystem]
command = "user-old-cmd"
args = ["--old"]

[mcp_servers.existing]
command = "node"
args = ["server.js"]
`
	os.WriteFile(configFile, []byte(orig), 0o644)
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
		"--source", "src-mcp", "--target", "codex", "--scope", "global")
	if code != 0 {
		t.Fatalf("install exit=%d out=%s", code, out)
	}
	if !contains(out, `"write_mode": "overwritten"`) {
		t.Errorf("expected overwritten write_mode: %s", out)
	}
	installed := string(mustRead(t, configFile))
	if !strings.Contains(installed, "npx") {
		t.Errorf("managed entry not merged: %s", installed)
	}
	// 卸载 → 还原用户原定义
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "mcp-filesystem")
	if code != 0 {
		t.Fatalf("uninstall exit=%d out=%s", code, out)
	}
	restored := string(mustRead(t, configFile))
	if !strings.Contains(restored, "user-old-cmd") || !strings.Contains(restored, `--old`) {
		t.Errorf("overwritten entry not restored to user definition: %s", restored)
	}
	if strings.Contains(restored, "npx") {
		t.Errorf("managed value still present after uninstall: %s", restored)
	}
	if !strings.Contains(restored, "[mcp_servers.existing]") {
		t.Errorf("other server lost: %s", restored)
	}
}

// latestConfigWriteOp 返回最近一次已提交的 config_write 操作 ID（update 或 install）。
func latestConfigWriteOp(t *testing.T, cfgPath string) string {
	t.Helper()
	out, code := runCLI(t, cfgPath, "--output", "json", "operation", "list")
	if code != 0 {
		t.Fatalf("operation list exit=%d out=%s", code, out)
	}
	var env struct {
		Data []struct {
			ID     string `json:"id"`
			Type   string `json:"operation_type"`
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("parse operations: %v (%s)", err, out)
	}
	for _, op := range env.Data {
		if op.Type == "config_write" && op.Status == "committed" {
			return op.ID
		}
	}
	return ""
}

// bumpMCPRepo 将 MCP 资产改为 1.1.0（args 增加一项）并同步。
func bumpMCPRepo(t *testing.T, dir, cfgPath string) {
	t.Helper()
	work := filepath.Join(dir, "work-mcp")
	manifest := `schema_version: 1
kind: asset
id: mcp-filesystem
name: MCP Filesystem
version: 1.1.0
type: mcp
description: filesystem mcp server
mcp:
  server: filesystem
  command: npx
  args: ["-y", "@modelcontextprotocol/server-filesystem", "/extra"]
  env:
    TOKEN: "${GITHUB_TOKEN}"
`
	os.WriteFile(filepath.Join(work, "mcps", "filesystem", "agenthub.yaml"), []byte(manifest), 0o644)
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "bump 1.1.0")
	gitRun(t, work, "push", "origin", "main")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-mcp"); code != 0 {
		t.Fatalf("sync: %s", out)
	}
}

// TestMCPConfigMergeRollbackToOperation：更新后按 --to-operation 回滚，恢复上一版托管键且不破坏其它内容。
func TestMCPConfigMergeRollbackToOperation(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, skillsDir := setupMCPEnv(t)
	configFile := filepath.Join(skillsDir, "config.toml")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
		"--source", "src-mcp", "--target", "codex", "--scope", "global"); code != 0 {
		t.Fatalf("install: %s", out)
	}
	bumpMCPRepo(t, filepath.Dir(cfgPath), cfgPath)
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "update", "mcp-filesystem"); code != 0 {
		t.Fatalf("update exit=%d out=%s", code, out)
	}
	if !strings.Contains(string(mustRead(t, configFile)), "/extra") {
		t.Fatal("update did not apply new args")
	}
	updOp := latestConfigWriteOp(t, cfgPath)
	if updOp == "" {
		t.Fatal("no config_write operation found")
	}
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "rollback", "mcp-filesystem", "--to-operation", updOp)
	if code != 0 {
		t.Fatalf("rollback to operation exit=%d out=%s", code, out)
	}
	content := string(mustRead(t, configFile))
	if strings.Contains(content, "/extra") {
		t.Errorf("rolled back entry still has new args: %s", content)
	}
	if !strings.Contains(content, "@modelcontextprotocol/server-filesystem") {
		t.Errorf("old args missing after rollback: %s", content)
	}
	if !strings.Contains(content, "[mcp_servers.existing]") || !strings.Contains(content, "custom_field") || !strings.Contains(content, "EXISTING_KEY") {
		t.Errorf("other server or custom fields lost after rollback: %s", content)
	}
	outInst, _ := runCLI(t, cfgPath, "--output", "json", "installation", "list")
	// 配置条目仍在：回滚后 Installation 保持 installed 且版本回退到目标版本（修复前会置 rolled_back 导致后续 update/uninstall 失效）
	if !contains(outInst, `"status": "installed"`) || !contains(outInst, `"version": "1.0.0"`) {
		t.Errorf("installation should stay installed at target version 1.0.0: %s", outInst)
	}
	// 回滚后仍可正常卸载
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "mcp-filesystem"); code != 0 {
		t.Errorf("uninstall after config rollback exit=%d out=%s", code, out)
	}
}

// TestMCPConfigMergeRollbackToVersion：按 --to-version 找到 from_version=1.0.0 的更新备份并恢复。
func TestMCPConfigMergeRollbackToVersion(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, skillsDir := setupMCPEnv(t)
	configFile := filepath.Join(skillsDir, "config.toml")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
		"--source", "src-mcp", "--target", "codex", "--scope", "global"); code != 0 {
		t.Fatalf("install: %s", out)
	}
	bumpMCPRepo(t, filepath.Dir(cfgPath), cfgPath)
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "update", "mcp-filesystem"); code != 0 {
		t.Fatalf("update exit=%d out=%s", code, out)
	}
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "rollback", "mcp-filesystem", "--to-version", "1.0.0")
	if code != 0 {
		t.Fatalf("rollback to version exit=%d out=%s", code, out)
	}
	if strings.Contains(string(mustRead(t, configFile)), "/extra") {
		t.Errorf("rollback by version did not restore old args")
	}
}

// TestMCPConfigMergeRollbackToInstallRemovesEntry：回滚到首次安装操作（之前无该 server）应移除条目。
func TestMCPConfigMergeRollbackToInstallRemovesEntry(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, skillsDir := setupMCPEnv(t)
	configFile := filepath.Join(skillsDir, "config.toml")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
		"--source", "src-mcp", "--target", "codex", "--scope", "global"); code != 0 {
		t.Fatalf("install: %s", out)
	}
	installOp := latestConfigWriteOp(t, cfgPath)
	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "rollback", "mcp-filesystem", "--to-operation", installOp)
	if code != 0 {
		t.Fatalf("rollback to install exit=%d out=%s", code, out)
	}
	content := string(mustRead(t, configFile))
	if strings.Contains(content, "[mcp_servers.filesystem]") {
		t.Errorf("rollback to install should remove managed server entry: %s", content)
	}
	if !strings.Contains(content, "[mcp_servers.existing]") {
		t.Errorf("other server lost: %s", content)
	}
}

// TestMCPConfigMergeGovernanceNoFalseDrift：config_merge 的安装文件哈希是托管键哈希，
// 治理检查的 file_drift 必须按条目哈希比较，不能误报整份配置文件漂移。
func TestMCPConfigMergeGovernanceNoFalseDrift(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath, _ := setupMCPEnv(t)
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
		"--source", "src-mcp", "--target", "codex", "--scope", "global"); code != 0 {
		t.Fatalf("install: %s", out)
	}
	checks := runGovernanceChecks(t, cfgPath)
	c, ok := checks["file_drift"]
	if !ok || !c.OK {
		t.Errorf("config_merge should not report false file drift: %+v", c)
	}
}
