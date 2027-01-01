package install

import (
	stdErrors "errors"
	"os"
	"path/filepath"
	"testing"

	"agenthub.dev/agenthub/internal/config"
	"agenthub.dev/agenthub/internal/errors"
	"agenthub.dev/agenthub/internal/infrastructure/database"
)

// setupPlanService 构造带一个已索引资产的隔离服务（s1 / demo / 1.0.0）。
func setupPlanService(t *testing.T) (*Service, *database.DB, string) {
	t.Helper()
	home := t.TempDir()
	cfg := config.DefaultConfig(home)
	db, err := database.OpenAndMigrate(cfg.ResolvedPaths().Database, "")
	if err != nil {
		t.Fatal(err)
	}
	ws := cfg.Workspace.ID
	if err := db.EnsureWorkspace(ws, cfg.Workspace.Name, cfg.Workspace.Root, home); err != nil {
		t.Fatal(err)
	}
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("exec %s: %v", q, err)
		}
	}
	mustExec(`INSERT INTO asset_sources (id, workspace_id, name, provider_type, url, branch, local_path, trust) VALUES ('s1',?,'S','git','https://x/y.git','main','/tmp/s1','trusted')`, ws)
	mustExec(`INSERT INTO assets (id, workspace_id, source_id, name, type, description, relative_path, tags, status) VALUES ('demo',?, 's1','Demo','skill','d','skills/demo','[]','available')`, ws)
	mustExec(`INSERT INTO asset_versions (id, workspace_id, source_id, asset_id, version, revision, revision_kind, content_hash, created_at) VALUES ('v1',?, 's1','demo','1.0.0','abc','git_commit','hash','now')`, ws)
	return New(db, cfg), db, home
}

func TestBuildInstallPlanCasefoldCollision(t *testing.T) {
	svc, db, home := setupPlanService(t)
	defer db.Close()
	target := filepath.Join(home, "skills")
	os.MkdirAll(target, 0o755)
	src := filepath.Join(home, "src.txt")
	os.WriteFile(src, []byte("x"), 0o644)

	_, err := svc.BuildInstallPlan(Options{
		SourceID: "s1", AssetID: "demo", TargetAgent: "workbuddy", Scope: "global", TargetPath: target,
		Files: []FileSpec{
			{RelPath: "demo/Skill.md", SourcePath: src},
			{RelPath: "demo/skill.md", SourcePath: src},
		},
	})
	if err == nil {
		t.Fatal("expected casefold collision error")
	}
	var ae *errors.Error
	if !stdErrors.As(err, &ae) || ae.Code != errors.CodePathCasefoldCollision {
		t.Errorf("err = %v, want PATH_CASEFOLD_COLLISION", err)
	}
}

func TestBuildInstallPlanPathEscape(t *testing.T) {
	svc, db, home := setupPlanService(t)
	defer db.Close()
	target := filepath.Join(home, "skills")
	os.MkdirAll(target, 0o755)
	src := filepath.Join(home, "src.txt")
	os.WriteFile(src, []byte("x"), 0o644)

	_, err := svc.BuildInstallPlan(Options{
		SourceID: "s1", AssetID: "demo", TargetAgent: "workbuddy", Scope: "global", TargetPath: target,
		Files: []FileSpec{{RelPath: "../../evil.md", SourcePath: src}},
	})
	if err == nil {
		t.Fatal("expected path escape error")
	}
	var ae *errors.Error
	if !stdErrors.As(err, &ae) || ae.Code != errors.CodePathEscapeDetected {
		t.Errorf("err = %v, want PATH_ESCAPE_DETECTED", err)
	}
}

// TestBuildInstallPlanDryRunNoWrites 验证 plan 与 dry-run 不产生副作用。
func TestBuildInstallPlanDryRunNoWrites(t *testing.T) {
	svc, db, home := setupPlanService(t)
	defer db.Close()
	target := filepath.Join(home, "skills")
	os.MkdirAll(target, 0o755)
	src := filepath.Join(home, "src.txt")
	os.WriteFile(src, []byte("hello"), 0o644)

	opt := Options{
		SourceID: "s1", AssetID: "demo", TargetAgent: "workbuddy", Scope: "global", TargetPath: target, DryRun: true,
		Files: []FileSpec{{RelPath: "demo/SKILL.md", SourcePath: src}},
	}
	plan, err := svc.BuildInstallPlan(opt)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if plan.Version != "1.0.0" || len(plan.Files) != 1 || plan.Files[0].WriteMode != "created" {
		t.Errorf("unexpected plan: %+v", plan)
	}
	res, err := svc.Execute(plan, opt)
	if err != nil || !res.DryRun {
		t.Fatalf("Execute dry-run = %+v, %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(target, "demo", "SKILL.md")); err == nil {
		t.Error("dry-run must not write target files")
	}
	var n int
	db.QueryRow(`SELECT COUNT(*) FROM operations`).Scan(&n)
	if n != 0 {
		t.Errorf("dry-run created %d operations", n)
	}
}

// TestResolveLatestVersionTieBreak 回归：同秒写入的多个版本 created_at 相同，
// 默认（不指定 --version）必须取最后插入（rowid 最大）的版本，而不是任选一行。
func TestResolveLatestVersionTieBreak(t *testing.T) {
	svc, db, home := setupPlanService(t)
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO asset_versions (id, workspace_id, source_id, asset_id, version, revision, revision_kind, content_hash, created_at) VALUES ('v2', ?, 's1', 'demo', '1.1.0', 'def', 'git_commit', 'hash2', 'now')`, svc.Cfg.Workspace.ID); err != nil {
		t.Fatal(err)
	}
	// 强制两行 created_at 完全相同，复现同秒竞态
	if _, err := db.Exec(`UPDATE asset_versions SET created_at='same'`); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "skills")
	os.MkdirAll(target, 0o755)
	src := filepath.Join(home, "src.txt")
	os.WriteFile(src, []byte("x"), 0o644)
	plan, err := svc.BuildInstallPlan(Options{
		SourceID: "s1", AssetID: "demo", TargetAgent: "workbuddy", Scope: "global", TargetPath: target,
		Files: []FileSpec{{RelPath: "demo/SKILL.md", SourcePath: src}},
	})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if plan.Version != "1.1.0" {
		t.Errorf("latest version = %q, want 1.1.0 (rowid tie-break)", plan.Version)
	}
}

// TestStageSameVolumeUniqueTempPerFile 回归：同一 operation 连续 stage 多个文件
// 不得因时间戳粒度产生同名临时文件（Windows CI 曾因此 rename 找不到文件）。
func TestStageSameVolumeUniqueTempPerFile(t *testing.T) {
	svc, db, home := setupPlanService(t)
	defer db.Close()
	target := filepath.Join(home, "target", "demo")
	os.MkdirAll(target, 0o755)
	src1 := filepath.Join(home, "a.yaml")
	src2 := filepath.Join(home, "b.md")
	os.WriteFile(src1, []byte("a"), 0o644)
	os.WriteFile(src2, []byte("b"), 0o644)
	f1 := FileSpec{RelPath: "demo/agenthub.yaml", SourcePath: src1, TargetPath: filepath.Join(target, "agenthub.yaml")}
	f2 := FileSpec{RelPath: "demo/SKILL.md", SourcePath: src2, TargetPath: filepath.Join(target, "SKILL.md")}
	staged := map[string]string{}
	if err := svc.stageSameVolume(f1, staged, "op-x", 0); err != nil {
		t.Fatal(err)
	}
	if err := svc.stageSameVolume(f2, staged, "op-x", 1); err != nil {
		t.Fatal(err)
	}
	if staged[f1.TargetPath] == staged[f2.TargetPath] {
		t.Errorf("staged temp paths collide: %s", staged[f1.TargetPath])
	}
	for _, p := range []string{staged[f1.TargetPath], staged[f2.TargetPath]} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("staged temp missing: %s (%v)", p, err)
		}
	}
}
