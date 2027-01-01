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
	want := []string{"workbuddy", "trae", "codebuddy", "codex", "dsh"}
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
	for _, id := range []string{"workbuddy", "trae", "codebuddy"} {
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
	if a := Get("dsh"); len(a.Capabilities()) != 0 {
		t.Errorf("dsh capabilities = %v, want empty (probe-only)", a.Capabilities())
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

	t.Run("trae-appdata", func(t *testing.T) {
		home := t.TempDir()
		os.MkdirAll(filepath.Join(home, ".trae", "skills", "ui-ux-pro-max"), 0o755)
		appdata := filepath.Join(t.TempDir(), "AppData", "Roaming")
		cfg := filepath.Join(appdata, "Trae CN", "User", "mcp.json")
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
		cfg := filepath.Join(home, ".codebuddy", "mcp.json")
		os.WriteFile(cfg, []byte(`{"mcpServers":{}}`), 0o644)
		t.Setenv("AGENTHUB_CODEBUDDY_HOME_OVERRIDE", home)

		p, err := Get("codebuddy").Detect()
		if err != nil {
			t.Fatalf("detect: %v", err)
		}
		if !p.Detected || p.GlobalSkills != filepath.Join(home, ".codebuddy", "skills") || p.ConfigPath != cfg {
			t.Errorf("paths = %+v", p)
		}
	})

	t.Run("dsh-probe-only", func(t *testing.T) {
		home := t.TempDir()
		os.MkdirAll(filepath.Join(home, ".dsh"), 0o755)
		t.Setenv("AGENTHUB_DSH_HOME_OVERRIDE", home)

		a := Get("dsh")
		p, err := a.Detect()
		if err != nil {
			t.Fatalf("dsh should be detected via ~/.dsh: %v", err)
		}
		if !p.Detected || !p.ProbeOnly {
			t.Errorf("detected=%v probe_only=%v", p.Detected, p.ProbeOnly)
		}
		if _, err := a.TargetRoot("global", ""); err == nil {
			t.Error("probe-only adapter must reject TargetRoot")
		} else {
			var ae *apierrors.Error
			if !stdErrors.As(err, &ae) || ae.Code != apierrors.CodeEnvUnavailable {
				t.Errorf("TargetRoot err = %v, want ENV_UNAVAILABLE", err)
			}
		}
		if _, err := a.ConfigTarget("global", ""); err == nil {
			t.Error("probe-only adapter must reject ConfigTarget")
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
