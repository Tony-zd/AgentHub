package cli

import (
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// TestEnvCommandsPersistEnvironmentSnapshots：env list / inspect 把探测结果 upsert 到 environments 表。
func TestEnvCommandsPersistEnvironmentSnapshots(t *testing.T) {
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
	if out, code := runCLI(t, cfgPath, "--output", "json", "env", "list"); code != 0 {
		t.Fatalf("env list: exit=%d out=%s", code, out)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "agenthub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM environments`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 6 {
		t.Errorf("environments rows = %d, want 6", count)
	}
	var detected int
	if err := db.QueryRow(`SELECT detected FROM environments WHERE agent='workbuddy'`).Scan(&detected); err != nil {
		t.Fatal(err)
	}
	if detected != 1 {
		t.Errorf("workbuddy detected = %d, want 1", detected)
	}
	var snap string
	if err := db.QueryRow(`SELECT snapshot FROM environments WHERE agent='dsh'`).Scan(&snap); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(snap), &m); err != nil {
		t.Fatalf("snapshot json: %v", err)
	}
	if m["probe_only"] == true {
		t.Errorf("dsh should no longer be probe_only after skill file_tree support: %v", m["probe_only"])
	}
	// env inspect 走 upsert，不产生重复行
	if out, code := runCLI(t, cfgPath, "--output", "json", "env", "inspect", "trae"); code != 0 {
		t.Fatalf("env inspect: exit=%d out=%s", code, out)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM environments`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 6 {
		t.Errorf("environments rows after inspect = %d, want 6 (upsert)", count)
	}
}

// TestGovernanceCheckAgentEnvironment：活跃安装的目标平台做可用性检查；未知平台报失败。
func TestGovernanceCheckAgentEnvironment(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	wb := filepath.Join(dir, "wb-skills")
	os.MkdirAll(wb, 0o755)
	t.Setenv("AGENTHUB_WORKBUDDY_SKILLS_OVERRIDE", wb)
	cfgPath := prepareWorkspace(t, dir)
	if out, code := runCLI(t, cfgPath, "--output", "json", "asset", "install", "skill-alpha",
		"--source", "src-a", "--target", "workbuddy", "--scope", "global"); code != 0 {
		t.Fatalf("install to workbuddy: exit=%d out=%s", code, out)
	}
	checks := runGovernanceChecks(t, cfgPath)
	c, ok := checks["agent_env_workbuddy"]
	if !ok || !c.OK {
		t.Errorf("agent_env_workbuddy should pass: %+v", c)
	}
	// 把安装记录指到未知平台：治理检查应明确失败并说明 unknown agent
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "agenthub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE installations SET target_agent='bogus-platform'`); err != nil {
		t.Fatal(err)
	}
	checks = runGovernanceChecks(t, cfgPath)
	c, ok = checks["agent_env_bogus-platform"]
	if !ok || c.OK || !strings.Contains(c.Detail, "unknown agent") {
		t.Errorf("agent_env_bogus-platform should fail with unknown agent: %+v", c)
	}
}
