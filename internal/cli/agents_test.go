package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// prepareWorkspace 初始化工作区并索引 skill 资产；返回 cfgPath。
func prepareWorkspace(t *testing.T, dir string) (cfgPath string) {
	t.Helper()
	cfgPath = filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")
	url := makeAssetRepo(t, dir, "repo-skill", "skill-alpha")
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", "src-a", "--url", url, "--branch", "main"); code != 0 {
		t.Fatalf("source add: %s", out)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "trust", "src-a", "trusted"); code != 0 {
		t.Fatalf("source trust: %s", out)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-a"); code != 0 {
		t.Fatalf("source sync: %s", out)
	}
	return cfgPath
}

// makeMCPRepo 创建含 MCP 资产的 bare 仓库并注册/信任/同步为 src-mcp。
func makeMCPRepo(t *testing.T, dir, cfgPath string) {
	t.Helper()
	work := filepath.Join(dir, "work-mcp")
	bare := filepath.Join(dir, "mcp.git")
	os.MkdirAll(work, 0o755)
	os.MkdirAll(bare, 0o755)
	manifest := "schema_version: 1\nkind: asset\nid: mcp-filesystem\nname: MCP Filesystem\nversion: 1.0.0\ntype: mcp\ndescription: filesystem mcp server\nmcp:\n  server: filesystem\n  command: npx\n  args: [\"-y\", \"@modelcontextprotocol/server-filesystem\"]\n  env:\n    TOKEN: \"${GITHUB_TOKEN}\"\n"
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
		t.Fatalf("source add mcp: %s", out)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "trust", "src-mcp", "trusted"); code != 0 {
		t.Fatalf("source trust mcp: %s", out)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", "src-mcp"); code != 0 {
		t.Fatalf("source sync mcp: %s", out)
	}
}

// envPlatform 把平台标识转成覆盖环境变量中段（trae-cn → TRAE_CN）。
func envPlatform(id string) string {
	return strings.ToUpper(strings.ReplaceAll(id, "-", "_"))
}

// TestEnvListAllPlatforms 验证 env list 覆盖全部注册平台。
func TestEnvListAllPlatforms(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{"workbuddy", "trae-cn", "trae", "codebuddy", "codex"} {
		root := filepath.Join(dir, id)
		os.MkdirAll(root, 0o755)
		t.Setenv("AGENTHUB_"+envPlatform(id)+"_SKILLS_OVERRIDE", root)
	}
	dshHome := filepath.Join(dir, "dsh-home")
	os.MkdirAll(filepath.Join(dshHome, ".dsh"), 0o755)
	t.Setenv("AGENTHUB_DSH_HOME_OVERRIDE", dshHome)

	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")
	out, code := runCLI(t, cfgPath, "--output", "json", "env", "list")
	if code != 0 {
		t.Fatalf("env list exit=%d out=%s", code, out)
	}
	for _, id := range []string{"workbuddy", "trae-cn", "trae", "codebuddy", "codex", "dsh"} {
		if !contains(out, `"agent": "`+id+`"`) {
			t.Errorf("env list missing %s: %s", id, out)
		}
	}
	// 目前已无 probe-only 平台（DSH 已支持技能文件式接入）
	if contains(out, `"probe_only": true`) {
		t.Errorf("no platform should be probe_only now: %s", out)
	}
	if !contains(out, `"config_format": "json"`) || !contains(out, `"config_section": "mcpServers"`) {
		t.Errorf("json platform config spec missing: %s", out)
	}
	if !contains(out, `"config_format": "toml"`) || !contains(out, `"config_section": "mcp_servers"`) {
		t.Errorf("codex toml config spec missing: %s", out)
	}
}

func TestEnvInspectPlatform(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "wb")
	os.MkdirAll(root, 0o755)
	t.Setenv("AGENTHUB_WORKBUDDY_SKILLS_OVERRIDE", root)
	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")

	out, code := runCLI(t, cfgPath, "--output", "json", "env", "inspect", "workbuddy")
	if code != 0 {
		t.Fatalf("env inspect exit=%d out=%s", code, out)
	}
	for _, want := range []string{`"agent": "workbuddy"`, `"detected": true`, `"config_format": "json"`, `"config_section": "mcpServers"`, `"config_merge"`} {
		if !contains(out, want) {
			t.Errorf("env inspect missing %s: %s", want, out)
		}
	}

	// 未知平台 → 退出码 2，并提示支持列表
	out, code = runCLI(t, cfgPath, "--output", "json", "env", "inspect", "nosuch")
	if code != 2 {
		t.Errorf("unknown agent exit=%d, want 2; out=%s", code, out)
	}
	if !contains(out, "workbuddy") || !contains(out, "trae") {
		t.Errorf("unknown agent error should list supported agents: %s", out)
	}
}

// TestInstallTargetPlatforms 验证 file_tree 安装按平台落到各自技能目录（WorkBuddy / Trae CN / Trae / CodeBuddy）。
func TestInstallTargetPlatforms(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	for _, target := range []string{"workbuddy", "trae-cn", "trae", "codebuddy"} {
		t.Run(target, func(t *testing.T) {
			dir := t.TempDir()
			targetRoot := filepath.Join(dir, target+"-skills")
			os.MkdirAll(targetRoot, 0o755)
			t.Setenv("AGENTHUB_"+envPlatform(target)+"_SKILLS_OVERRIDE", targetRoot)
			cfgPath := prepareWorkspace(t, dir)

			out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
				"--source", "src-a", "--target", target, "--scope", "global")
			if code != 0 {
				t.Fatalf("install exit=%d out=%s", code, out)
			}
			if _, err := os.Stat(filepath.Join(targetRoot, "skill-alpha", "SKILL.md")); err != nil {
				t.Errorf("installed file missing under %s: %v", target, err)
			}
			out, code = runCLI(t, cfgPath, "--output", "json", "installation", "list")
			if code != 0 || !contains(out, `"target_agent": "`+target+`"`) {
				t.Errorf("installation target_agent mismatch: %s", out)
			}
			out, code = runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "skill-alpha")
			if code != 0 {
				t.Fatalf("uninstall exit=%d out=%s", code, out)
			}
			if _, err := os.Stat(filepath.Join(targetRoot, "skill-alpha", "SKILL.md")); err == nil {
				t.Error("uninstalled file still exists")
			}
		})
	}
}

// TestMCPMergeJSONPlatforms 验证 JSON 平台（mcpServers 顶层键）的 MCP 合并：
// 保留其它 server 与自定义字段（含 fromGalleryId）、env 引用不展开、卸载只删我方、修改保护。
func TestMCPMergeJSONPlatforms(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	for _, target := range []string{"workbuddy", "trae-cn", "trae", "codebuddy"} {
		t.Run(target, func(t *testing.T) {
			dir := t.TempDir()
			skillsDir := filepath.Join(dir, target+"-home")
			os.MkdirAll(skillsDir, 0o755)
			t.Setenv("AGENTHUB_"+envPlatform(target)+"_SKILLS_OVERRIDE", skillsDir)
			cfgFile := filepath.Join(skillsDir, "mcp.json")
			t.Setenv("AGENTHUB_"+envPlatform(target)+"_CONFIG_OVERRIDE", cfgFile)
			orig := `{
  "theme": "dark",
  "mcpServers": {
    "existing": {
      "command": "node",
      "args": ["server.js"],
      "fromGalleryId": "g-1",
      "custom_field": "keep-me"
    }
  }
}
`
			os.WriteFile(cfgFile, []byte(orig), 0o644)

			cfgPath := filepath.Join(dir, "config.yaml")
			runCLI(t, cfgPath, "init")
			makeMCPRepo(t, dir, cfgPath)

			out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
				"--source", "src-mcp", "--target", target, "--scope", "global")
			if code != 0 {
				t.Fatalf("install mcp exit=%d out=%s", code, out)
			}
			if !contains(out, `"placement": "config_merge"`) || !contains(out, `"format": "json"`) || !contains(out, `"section": "mcpServers"`) {
				t.Errorf("result missing json placement info: %s", out)
			}

			var doc map[string]any
			if err := json.Unmarshal(mustRead(t, cfgFile), &doc); err != nil {
				t.Fatalf("parse merged config: %v", err)
			}
			if doc["theme"] != "dark" {
				t.Errorf("top-level field lost: %v", doc["theme"])
			}
			ms, _ := doc["mcpServers"].(map[string]any)
			existing, _ := ms["existing"].(map[string]any)
			if existing == nil || existing["fromGalleryId"] != "g-1" || existing["custom_field"] != "keep-me" {
				t.Errorf("existing server/custom fields lost: %v", existing)
			}
			mine, _ := ms["filesystem"].(map[string]any)
			if mine == nil || mine["command"] != "npx" {
				t.Fatalf("managed entry missing: %v", ms)
			}
			env, _ := mine["env"].(map[string]any)
			if env == nil || env["TOKEN"] != "${GITHUB_TOKEN}" {
				t.Errorf("env reference must stay unexpanded: %v", env)
			}
			outOps, _ := runCLI(t, cfgPath, "--output", "json", "operation", "list")
			if !contains(outOps, `"operation_type": "config_write"`) {
				t.Errorf("expected config_write operation recorded: %s", outOps)
			}

			// 卸载：只删我方条目
			out, code = runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "mcp-filesystem")
			if code != 0 {
				t.Fatalf("uninstall mcp exit=%d out=%s", code, out)
			}
			doc = map[string]any{}
			if err := json.Unmarshal(mustRead(t, cfgFile), &doc); err != nil {
				t.Fatalf("parse after uninstall: %v", err)
			}
			ms, _ = doc["mcpServers"].(map[string]any)
			if _, exists := ms["filesystem"]; exists {
				t.Errorf("managed entry not removed: %v", ms)
			}
			if existing, _ := ms["existing"].(map[string]any); existing["fromGalleryId"] != "g-1" {
				t.Errorf("existing server lost after uninstall: %v", ms)
			}

			// 修改保护：重新安装后手改 command，未确认卸载被拒（退出码 8）
			out, code = runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
				"--source", "src-mcp", "--target", target, "--scope", "global")
			if code != 0 {
				t.Fatalf("reinstall exit=%d out=%s", code, out)
			}
			edited := strings.Replace(string(mustRead(t, cfgFile)), `"command": "npx"`, `"command": "user-edited"`, -1)
			os.WriteFile(cfgFile, []byte(edited), 0o644)
			out, code = runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "mcp-filesystem")
			if code != 8 {
				t.Errorf("modified entry uninstall exit=%d, want 8; out=%s", code, out)
			}
			if !strings.Contains(string(mustRead(t, cfgFile)), "user-edited") {
				t.Error("modified entry must not be removed without --confirm")
			}
			out, code = runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "mcp-filesystem", "--confirm")
			if code != 0 {
				t.Errorf("confirmed uninstall exit=%d out=%s", code, out)
			}
		})
	}
}

// TestDSHSkillInstallAndMCPRejected 验证 DSH 技能文件式接入成功，而 MCP 走 bundle 不走 config_merge（拒绝且提示）。
func TestDSHSkillInstallAndMCPRejected(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	dshHome := filepath.Join(dir, "dsh-home")
	os.MkdirAll(filepath.Join(dshHome, ".dsh"), 0o755)
	t.Setenv("AGENTHUB_DSH_HOME_OVERRIDE", dshHome)
	cfgPath := prepareWorkspace(t, dir)

	out, code := runCLI(t, cfgPath, "--output", "json", "env", "inspect", "dsh")
	if code != 0 {
		t.Fatalf("env inspect dsh exit=%d out=%s", code, out)
	}
	if !contains(out, `"detected": true`) || contains(out, `"probe_only": true`) {
		t.Errorf("dsh should be detected and not probe-only: %s", out)
	}
	if !contains(out, `"file_tree"`) {
		t.Errorf("dsh should declare file_tree capability: %s", out)
	}

	// 技能可安装到 ~/.dsh/skills/<asset>/SKILL.md（目录不存在时按需创建）
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "dsh", "--scope", "global")
	if code != 0 {
		t.Fatalf("install skill to dsh exit=%d out=%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(dshHome, ".dsh", "skills", "skill-alpha", "SKILL.md")); err != nil {
		t.Errorf("dsh skill file not installed: %v", err)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "skill-alpha"); code != 0 {
		t.Fatalf("uninstall dsh skill exit=%d out=%s", code, out)
	}

	// MCP 资产走 config_merge → 明确拒绝（ENV_UNAVAILABLE，退出码 7），提示走 bundle
	makeMCPRepo(t, dir, cfgPath)
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
		"--source", "src-mcp", "--target", "dsh", "--scope", "global")
	if code != 7 {
		t.Errorf("install mcp to dsh exit=%d, want 7; out=%s", code, out)
	}
	if !contains(out, "ENV_UNAVAILABLE") {
		t.Errorf("expected ENV_UNAVAILABLE: %s", out)
	}

	// 未知 target → 退出码 2，提示支持列表
	out, code = runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "nosuch", "--scope", "global")
	if code != 2 {
		t.Errorf("unknown target exit=%d, want 2; out=%s", code, out)
	}
	if !contains(out, "workbuddy") || !contains(out, "trae") || !contains(out, "trae-cn") {
		t.Errorf("unknown target error should list supported agents: %s", out)
	}
}

// TestCodeBuddyProjectJSONC 验证 CodeBuddy 项目级 MCP 写入项目根 .mcp.json（非 .codebuddy/mcp.json），
// 且带注释/尾随逗号的 JSONC 配置可被正常解析合并并保留既有 server。
func TestCodeBuddyProjectJSONC(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	home := filepath.Join(dir, "cb-home")
	os.MkdirAll(filepath.Join(home, ".codebuddy"), 0o755)
	t.Setenv("AGENTHUB_CODEBUDDY_HOME_OVERRIDE", home)

	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")
	makeMCPRepo(t, dir, cfgPath)

	proj := filepath.Join(dir, "proj")
	os.MkdirAll(proj, 0o755)
	if out, code := runCLI(t, cfgPath, "--output", "json", "project", "add", proj, "--type", "software"); code != 0 {
		t.Fatalf("project add exit=%d out=%s", code, out)
	}
	cfgFile := filepath.Join(proj, ".mcp.json")
	orig := `// project mcp config (JSONC)
{
  "mcpServers": {
    "existing": { "command": "node", "args": ["srv.js"], },
  },
}
`
	os.WriteFile(cfgFile, []byte(orig), 0o644)

	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "mcp-filesystem",
		"--source", "src-mcp", "--target", "codebuddy", "--scope", "project", "--project", proj)
	if code != 0 {
		t.Fatalf("install mcp to codebuddy project exit=%d out=%s", code, out)
	}
	if !contains(out, ".mcp.json") {
		t.Errorf("result should reference project .mcp.json: %s", out)
	}
	if !contains(out, "codebuddy_project_mcp_requires_approval") {
		t.Errorf("expected approval warning for codebuddy project mcp: %s", out)
	}
	if _, err := os.Stat(filepath.Join(proj, ".codebuddy", "mcp.json")); err == nil {
		t.Error("must not write legacy .codebuddy/mcp.json for project scope")
	}
	var doc map[string]any
	raw := mustRead(t, cfgFile)
	// 规范化写入：注释在重写后移除（原文已备份），输出必须是合法 JSON
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("merged project config is not valid JSON: %v\n%s", err, raw)
	}
	ms, _ := doc["mcpServers"].(map[string]any)
	if _, ok := ms["existing"]; !ok {
		t.Errorf("existing server lost: %v", ms)
	}
	if _, ok := ms["filesystem"]; !ok {
		t.Errorf("managed server missing: %v", ms)
	}
	// 项目级 MCP 安装后治理检查不得误报 mcp_shadowed / sidecar（问题 3/4 回归）
	outGov, _ := runCLI(t, cfgPath, "--output", "json", "governance", "check")
	if strings.Contains(outGov, `"name": "mcp_shadowed_mcp-filesystem",
            "ok": false`) || strings.Contains(outGov, `"name": "sidecar",
            "ok": false`) {
		t.Errorf("governance should not false-fail for project-scope config_merge: %s", outGov)
	}
	if !contains(outGov, `"name": "mcp_shadowed_mcp-filesystem"`) {
		t.Errorf("governance should include mcp_shadowed check: %s", outGov)
	}
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "uninstall", "mcp-filesystem"); code != 0 {
		t.Fatalf("uninstall exit=%d out=%s", code, out)
	}
	outGov, _ = runCLI(t, cfgPath, "--output", "json", "governance", "check")
	if strings.Contains(outGov, `"name": "sidecar",
            "ok": false`) {
		t.Errorf("sidecar check failed after uninstall: %s", outGov)
	}
	if err := json.Unmarshal(mustRead(t, cfgFile), &doc); err != nil {
		t.Fatalf("parse after uninstall: %v", err)
	}
	ms, _ = doc["mcpServers"].(map[string]any)
	if _, ok := ms["filesystem"]; ok {
		t.Errorf("managed entry not removed: %v", ms)
	}
}

func TestInstallAutoDetectTarget(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	targetRoot := filepath.Join(dir, "wb-skills")
	os.MkdirAll(targetRoot, 0o755)
	t.Setenv("AGENTHUB_WORKBUDDY_SKILLS_OVERRIDE", targetRoot)
	// 其余平台指向空目录，排除本机安装状态干扰
	for _, id := range []string{"trae-cn", "trae", "codebuddy", "codex", "dsh"} {
		empty := filepath.Join(dir, "empty-"+id)
		os.MkdirAll(empty, 0o755)
		t.Setenv("AGENTHUB_"+envPlatform(id)+"_HOME_OVERRIDE", empty)
	}
	cfgPath := prepareWorkspace(t, dir)

	out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--scope", "global")
	if code != 0 {
		t.Fatalf("auto-detect install exit=%d out=%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(targetRoot, "skill-alpha", "SKILL.md")); err != nil {
		t.Errorf("auto-detected install did not land in workbuddy skills: %v", err)
	}
	out, code = runCLI(t, cfgPath, "--output", "json", "installation", "list")
	if code != 0 || !contains(out, `"target_agent": "workbuddy"`) {
		t.Errorf("auto-detected target_agent = %s", out)
	}
}
