package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type govCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

func runGovernanceChecks(t *testing.T, cfgPath string) map[string]govCheck {
	t.Helper()
	out, code := runCLI(t, cfgPath, "--output", "json", "governance", "check")
	if code != 0 {
		t.Fatalf("governance check exit=%d out=%s", code, out)
	}
	var env struct {
		Data struct {
			OK     bool       `json:"ok"`
			Checks []govCheck `json:"checks"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("parse governance output: %v (%s)", err, out)
	}
	m := map[string]govCheck{}
	for _, c := range env.Data.Checks {
		m[c.Name] = c
	}
	return m
}

// TestGovernanceChecksCoverage 验证 10 §7 新增检查项：真 config 校验、identity_conflict、
// 项目声明与安装状态不一致、备份占用。
func TestGovernanceChecksCoverage(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	runCLI(t, cfgPath, "init")

	// 两个来源同 ID → identity_conflict
	for _, x := range []struct{ src, repo string }{{"src-one", "repo-one"}, {"src-two", "repo-two"}} {
		url := makeAssetRepo(t, dir, x.repo, "dup-skill")
		if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "add", x.src, "--url", url, "--branch", "main"); code != 0 {
			t.Fatalf("source add %s: %s", x.src, out)
		}
		if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "source", "sync", x.src); code != 0 {
			t.Fatalf("source sync %s: %s", x.src, out)
		}
	}

	// 项目声明了未安装资产 → project_declaration_<id> 失败
	projDir := filepath.Join(dir, "proj-decl")
	os.MkdirAll(projDir, 0o755)
	os.WriteFile(filepath.Join(projDir, "agenthub.yaml"), []byte(`schema_version: 1
kind: project
project:
  id: proj-decl
  name: Decl Project
  type: software
assets:
  - id: skill-not-installed
    source: src-one
    version: "^1.0.0"
`), 0o644)
	if out, code := runCLI(t, cfgPath, "--output", "json", "project", "add", projDir, "--name", "Decl"); code != 0 {
		t.Fatalf("project add: %s", out)
	}

	checks := runGovernanceChecks(t, cfgPath)
	if c, ok := checks["config_schema"]; !ok || !c.OK {
		t.Errorf("config_schema check invalid: %+v", c)
	}
	if c, ok := checks["identity_conflict"]; !ok || c.OK || !strings.Contains(c.Detail, "dup-skill") {
		t.Errorf("identity_conflict should fail with dup-skill: %+v", c)
	}
	if c, ok := checks["backup_size"]; !ok || !c.OK {
		t.Errorf("backup_size check invalid: %+v", c)
	}
	foundDecl := false
	for name, c := range checks {
		if strings.HasPrefix(name, "project_declaration_") {
			foundDecl = true
			if c.OK || !strings.Contains(c.Detail, "skill-not-installed") {
				t.Errorf("project declaration drift not detected: %+v", c)
			}
		}
	}
	if !foundDecl {
		t.Error("missing project_declaration_* check for project with assets")
	}
}
