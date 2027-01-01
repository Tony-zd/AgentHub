package agent

import (
	stdErrors "errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	apierrors "agenthub.dev/agenthub/internal/errors"
)

func TestRegistryOrderAndMCPSpec(t *testing.T) {
	want := []string{"workbuddy", "trae-cn", "trae", "codebuddy", "codex", "dsh"}
	got := IDs()
	if len(got) != len(want) {
		t.Fatalf("IDs = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("IDs[%d] = %q, want %q", i, got[i], want[i])
		}
		if a := Get(want[i]); a == nil || a.ID() != want[i] {
			t.Errorf("Get(%q) = %v", want[i], a)
		}
	}
	if Get("nope") != nil {
		t.Error("Get(unknown) should be nil")
	}

	cases := []struct{ id, format, section string }{
		{"workbuddy", "json", "mcpServers"},
		{"trae-cn", "json", "mcpServers"},
		{"trae", "json", "mcpServers"},
		{"codebuddy", "json", "mcpServers"},
		{"codex", "toml", "mcp_servers"},
		{"dsh", "", ""},
	}
	for _, c := range cases {
		f, s := MCPSpecOf(c.id)
		if f != c.format || s != c.section {
			t.Errorf("MCPSpecOf(%s) = (%q,%q), want (%q,%q)", c.id, f, s, c.format, c.section)
		}
	}
}

func TestCapabilitiesPerPlatform(t *testing.T) {
	hasCap := func(caps []map[string]any, id string) map[string]any {
		for _, c := range caps {
			if c["id"] == id {
				return c
			}
		}
		return nil
	}
	for _, id := range []string{"workbuddy", "trae-cn", "trae", "codebuddy"} {
		a := Get(id)
		caps := a.Capabilities()
		if hasCap(caps, "file_tree") == nil {
			t.Errorf("%s missing file_tree capability", id)
		}
		cm := hasCap(caps, "config_merge")
		if cm == nil {
			t.Errorf("%s missing config_merge capability", id)
			continue
		}
		if cm["format"] != "json" || cm["section"] != "mcpServers" {
			t.Errorf("%s config_merge = %v", id, cm)
		}
	}
	// DSH：技能可走 file_tree，但 MCP 不走配置文件合并（需 Cordis bundle）
	dshCaps := Get("dsh").Capabilities()
	if hasCap(dshCaps, "file_tree") == nil {
		t.Errorf("dsh missing file_tree capability: %v", dshCaps)
	}
	if cm := hasCap(dshCaps, "config_merge"); cm != nil {
		t.Errorf("dsh must not declare config_merge: %v", cm)
	}
	if cm := hasCap(Get("codex").Capabilities(), "config_merge"); cm == nil || cm["format"] != "toml" {
		t.Errorf("codex config_merge = %v", cm)
	}
}

// TestDetectHomeLayouts 用 HOME_OVERRIDE 模拟各平台真实目录布局（不依赖本机是否安装）。
func TestDetectHomeLayouts(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // 屏蔽可执行文件探测，保证结果只由目录布局决定

	t.Run("workbuddy", func(t *testing.T) {
		home := t.TempDir()
		skills := filepath.Join(home, ".workbuddy", "skills")
		os.MkdirAll(filepath.Join(skills, "my-skill"), 0o755)
		t.Setenv("AGENTHUB_WORKBUDDY_HOME_OVERRIDE", home)

		a := Get("workbuddy")
		p, err := a.Detect()
		if err != nil {
			t.Fatalf("detect: %v", err)
		}
		if !p.Detected || p.ProbeOnly {
			t.Errorf("detected=%v probe_only=%v", p.Detected, p.ProbeOnly)
		}
		if p.GlobalSkills != skills {
			t.Errorf("global skills = %q, want %q", p.GlobalSkills, skills)
		}
		if p.ConfigFormat != "json" || p.ConfigSection != "mcpServers" {
			t.Errorf("config spec = %s/%s", p.ConfigFormat, p.ConfigSection)
		}
		// 用户级 MCP 配置尚不存在：ConfigTarget 返回声明路径（安装时按需创建）
		if p.ConfigPath != "" {
			t.Errorf("config_path should be empty when file missing, got %q", p.ConfigPath)
		}
		got, err := a.ConfigTarget("global", "")
		if err != nil {
			t.Fatalf("config target: %v", err)
		}
		want := filepath.Join(home, ".workbuddy", "mcp.json")
		if got != want {
			t.Errorf("config target = %q, want %q", got, want)
		}
		root, _, err := a.PlanInstall("skill-x", "global", "")
		if err != nil || root != skills {
			t.Errorf("PlanInstall = %q, %v", root, err)
		}
	})

	t.Run("trae-cn-appdata", func(t *testing.T) {
		home := t.TempDir()
		os.MkdirAll(filepath.Join(home, ".trae-cn", "skills", "ui-ux-pro-max"), 0o755)
		appdata := filepath.Join(t.TempDir(), "AppData", "Roaming")
		cfg := filepath.Join(appdata, "Trae CN", "User", "mcp.json")
		os.MkdirAll(filepath.Dir(cfg), 0o755)
		os.WriteFile(cfg, []byte(`{"mcpServers":{}}`), 0o644)
		t.Setenv("AGENTHUB_TRAE_CN_HOME_OVERRIDE", home)
		t.Setenv("APPDATA", appdata)

		a := Get("trae-cn")
		p, err := a.Detect()
		if err != nil {
			t.Fatalf("detect: %v", err)
		}
		if p.GlobalSkills != filepath.Join(home, ".trae-cn", "skills") {
			t.Errorf("global skills = %q", p.GlobalSkills)
		}
		if p.ConfigPath != cfg {
			t.Errorf("config path = %q, want %q", p.ConfigPath, cfg)
		}
		if p.ConfigSection != "mcpServers" {
			t.Errorf("section = %q", p.ConfigSection)
		}
		// 项目级技能目录两版共用 .trae/skills
		proj := t.TempDir()
		root, _, err := a.PlanInstall("x", "project", proj)
		if err != nil || root != filepath.Join(proj, ".trae", "skills") {
			t.Errorf("project root = %q, %v", root, err)
		}
	})

	t.Run("trae-appdata", func(t *testing.T) {
		home := t.TempDir()
		os.MkdirAll(filepath.Join(home, ".trae", "skills", "ui-ux-pro-max"), 0o755)
		appdata := filepath.Join(t.TempDir(), "AppData", "Roaming")
		cfg := filepath.Join(appdata, "Trae", "User", "mcp.json")
		os.MkdirAll(filepath.Dir(cfg), 0o755)
		os.WriteFile(cfg, []byte(`{"mcpServers":{}}`), 0o644)
		t.Setenv("AGENTHUB_TRAE_HOME_OVERRIDE", home)
		t.Setenv("APPDATA", appdata)

		a := Get("trae")
		p, err := a.Detect()
		if err != nil {
			t.Fatalf("detect: %v", err)
		}
		if p.GlobalSkills != filepath.Join(home, ".trae", "skills") {
			t.Errorf("global skills = %q", p.GlobalSkills)
		}
		if p.ConfigPath != cfg {
			t.Errorf("config path = %q, want %q", p.ConfigPath, cfg)
		}
		if p.ConfigSection != "mcpServers" {
			t.Errorf("section = %q", p.ConfigSection)
		}
	})

	t.Run("codebuddy", func(t *testing.T) {
		home := t.TempDir()
		os.MkdirAll(filepath.Join(home, ".codebuddy", "skills", "321"), 0o755)
		legacy := filepath.Join(home, ".codebuddy", "mcp.json")
		os.WriteFile(legacy, []byte(`{"mcpServers":{}}`), 0o644)
		t.Setenv("AGENTHUB_CODEBUDDY_HOME_OVERRIDE", home)

		p, err := Get("codebuddy").Detect()
		if err != nil {
			t.Fatalf("detect: %v", err)
		}
		if !p.Detected || p.GlobalSkills != filepath.Join(home, ".codebuddy", "skills") || p.ConfigPath != legacy {
			t.Errorf("paths = %+v", p)
		}
	})

	t.Run("codebuddy-candidate-priority", func(t *testing.T) {
		home := t.TempDir()
		os.MkdirAll(filepath.Join(home, ".codebuddy"), 0o755)
		legacy := filepath.Join(home, ".codebuddy", "mcp.json")
		recommended := filepath.Join(home, ".codebuddy", ".mcp.json")
		os.WriteFile(legacy, []byte(`{"mcpServers":{}}`), 0o644)
		t.Setenv("AGENTHUB_CODEBUDDY_HOME_OVERRIDE", home)
		a := Get("codebuddy")
		// 只有废弃文件 mcp.json 时，读它（与客户端一致）
		p, err := a.Detect()
		if err != nil {
			t.Fatalf("detect: %v", err)
		}
		if p.ConfigPath != legacy {
			t.Errorf("config path = %q, want legacy %q", p.ConfigPath, legacy)
		}
		// 推荐文件 .mcp.json 出现后优先读它
		os.WriteFile(recommended, []byte(`{"mcpServers":{}}`), 0o644)
		p, err = a.Detect()
		if err != nil {
			t.Fatalf("detect: %v", err)
		}
		if p.ConfigPath != recommended {
			t.Errorf("config path = %q, want recommended %q", p.ConfigPath, recommended)
		}
		// 都不存在时安装写入推荐路径 .mcp.json
		home2 := t.TempDir()
		os.MkdirAll(filepath.Join(home2, ".codebuddy"), 0o755)
		t.Setenv("AGENTHUB_CODEBUDDY_HOME_OVERRIDE", home2)
		got, err := Get("codebuddy").ConfigTarget("global", "")
		if err != nil {
			t.Fatalf("config target: %v", err)
		}
		if want := filepath.Join(home2, ".codebuddy", ".mcp.json"); got != want {
			t.Errorf("config target = %q, want %q", got, want)
		}
	})

	t.Run("codebuddy-project-config-candidates", func(t *testing.T) {
		home := t.TempDir()
		os.MkdirAll(filepath.Join(home, ".codebuddy"), 0o755)
		t.Setenv("AGENTHUB_CODEBUDDY_HOME_OVERRIDE", home)
		a := Get("codebuddy")
		proj := t.TempDir()
		// 都不存在：写入项目根 .mcp.json（官方推荐，而非 .codebuddy/mcp.json）
		got, err := a.ConfigTarget("project", proj)
		if err != nil {
			t.Fatalf("project config target: %v", err)
		}
		if want := filepath.Join(proj, ".mcp.json"); got != want {
			t.Errorf("project config target = %q, want %q", got, want)
		}
		// 只有废弃的 mcp.json 时写它
		legacy := filepath.Join(proj, "mcp.json")
		os.WriteFile(legacy, []byte(`{"mcpServers":{}}`), 0o644)
		got, err = a.ConfigTarget("project", proj)
		if err != nil || got != legacy {
			t.Errorf("project config target = %q, %v; want %q", got, err, legacy)
		}
		// 推荐文件出现后优先 .mcp.json
		os.WriteFile(filepath.Join(proj, ".mcp.json"), []byte(`{"mcpServers":{}}`), 0o644)
		got, err = a.ConfigTarget("project", proj)
		if err != nil || got != filepath.Join(proj, ".mcp.json") {
			t.Errorf("project config target = %q, %v", got, err)
		}
	})

	t.Run("dsh-skill-layout", func(t *testing.T) {
		home := t.TempDir()
		os.MkdirAll(filepath.Join(home, ".dsh"), 0o755)
		t.Setenv("AGENTHUB_DSH_HOME_OVERRIDE", home)

		a := Get("dsh")
		p, err := a.Detect()
		if err != nil {
			t.Fatalf("dsh should be detected via ~/.dsh: %v", err)
		}
		if !p.Detected || p.ProbeOnly {
			t.Errorf("detected=%v probe_only=%v", p.Detected, p.ProbeOnly)
		}
		// 技能目录尚未创建时，期望落点为 ~/.dsh/skills（安装时按需创建）
		root, _, err := a.PlanInstall("skill-x", "global", "")
		if err != nil {
			t.Fatalf("TargetRoot: %v", err)
		}
		if want := filepath.Join(home, ".dsh", "skills"); root != want {
			t.Errorf("dsh skill root = %q, want %q", root, want)
		}
		// MCP 不走配置文件合并：ConfigTarget 返回 ENV_UNAVAILABLE 并提示 bundle 机制
		if _, err := a.ConfigTarget("global", ""); err == nil {
			t.Error("dsh must reject ConfigTarget")
		} else {
			var ae *apierrors.Error
			if !stdErrors.As(err, &ae) || ae.Code != apierrors.CodeEnvUnavailable {
				t.Errorf("ConfigTarget err = %v, want ENV_UNAVAILABLE", err)
			}
		}
		// 已存在 ~/.dsh/skills 时直接用它
		os.MkdirAll(filepath.Join(home, ".dsh", "skills"), 0o755)
		p2, err := Get("dsh").Detect()
		if err != nil || p2.GlobalSkills != filepath.Join(home, ".dsh", "skills") {
			t.Errorf("dsh global skills = %q, %v", p2.GlobalSkills, err)
		}
	})

	t.Run("not-detected", func(t *testing.T) {
		t.Setenv("AGENTHUB_WORKBUDDY_HOME_OVERRIDE", t.TempDir())
		_, err := Get("workbuddy").Detect()
		if err == nil {
			t.Fatal("expected ENV_UNAVAILABLE when layout absent")
		}
		var ae *apierrors.Error
		if !stdErrors.As(err, &ae) || ae.Code != apierrors.CodeEnvUnavailable {
			t.Errorf("err = %v, want ENV_UNAVAILABLE", err)
		}
	})
}

// TestCodexSkillsOverrideCompatibility 验证旧的 AGENTHUB_CODEX_SKILLS_OVERRIDE 注入仍生效。
func TestCodexSkillsOverrideCompatibility(t *testing.T) {
	ov := t.TempDir()
	t.Setenv("AGENTHUB_CODEX_SKILLS_OVERRIDE", ov)
	a := Get("codex")
	p, err := a.Detect()
	if err != nil {
		t.Fatalf("detect: %v", err)
	}
	if p.GlobalSkills != ov || p.ConfigPath != filepath.Join(ov, "config.toml") {
		t.Errorf("override paths = %+v", p)
	}
	if p.ConfigFormat != "toml" || p.ConfigSection != "mcp_servers" {
		t.Errorf("config spec = %s/%s", p.ConfigFormat, p.ConfigSection)
	}
	if !strings.EqualFold(p.Agent, "codex") {
		t.Errorf("agent = %q", p.Agent)
	}
}
