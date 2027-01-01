package database

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestMigrateAndSchema(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	applied, err := Migrate(db, dir)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if len(applied) != 3 || applied[0] != 1 || applied[1] != 2 || applied[2] != 3 {
		t.Fatalf("applied = %v, want [1 2 3]", applied)
	}
	// 幂等：再跑一次不应重复应用
	applied2, err := Migrate(db, dir)
	if err != nil {
		t.Fatalf("migrate again: %v", err)
	}
	if len(applied2) != 0 {
		t.Fatalf("second migrate applied %v, want []", applied2)
	}
}

func TestEnumChecksEnforced(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := Migrate(db, dir); err != nil {
		t.Fatal(err)
	}

	// 伪造一个 workspace 以便外键
	if _, err := db.Exec(`INSERT INTO workspaces (id,name,root_path,config_path,created_at,updated_at) VALUES ('w1','W','D:/x','D:/x/cfg','now','now')`); err != nil {
		t.Fatal(err)
	}
	// 非法 trust 必须被 CHECK 拒绝
	_, err = db.Exec(`INSERT INTO asset_sources (id,workspace_id,name,provider_type,url,branch,local_path,trust) VALUES ('s1','w1','S','git','https://x/y.git','main','D:/cache/s1','bogus')`)
	if err == nil {
		t.Fatal("expected CHECK constraint failure for invalid trust")
	}
	// 合法 trust 通过
	if _, err := db.Exec(`INSERT INTO asset_sources (id,workspace_id,name,provider_type,url,branch,local_path,trust) VALUES ('s1','w1','S','git','https://x/y.git','main','D:/cache/s1','unknown')`); err != nil {
		t.Fatal(err)
	}
}

func TestPartialUniqueIndexOnInstallations(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := Migrate(db, dir); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO workspaces (id,name,root_path,config_path,created_at,updated_at) VALUES ('w1','W','D:/x','D:/x/cfg','now','now')`)
	mustExec(t, db, `INSERT INTO asset_sources (id,workspace_id,name,provider_type,url,branch,local_path) VALUES ('s1','w1','S','git','https://x/y.git','main','D:/cache/s1')`)
	mustExec(t, db, `INSERT INTO asset_versions (id,workspace_id,source_id,asset_id,version,revision,revision_kind,content_hash,created_at) VALUES ('v1','w1','s1','a1','1.0.0','abc','git_commit','h','now')`)
	mustExec(t, db, `INSERT INTO installations (id,workspace_id,source_id,asset_id,asset_version_id,version,revision,revision_kind,content_hash,target_agent,scope,target_path,status,installed_at) VALUES ('i1','w1','s1','a1','v1','1.0.0','abc','git_commit','h','codex','global','D:/t/a1','installed','now')`)
	// 同目标同 scope 再来一个 installed 必须失败
	_, err = db.Exec(`INSERT INTO installations (id,workspace_id,source_id,asset_id,asset_version_id,version,revision,revision_kind,content_hash,target_agent,scope,target_path,status,installed_at) VALUES ('i2','w1','s1','a1','v1','1.0.0','abc','git_commit','h','codex','global','D:/t/a1','installed','now')`)
	if err == nil {
		t.Fatal("expected partial unique index violation for duplicate active installation")
	}
	// 但 rolled_back 状态不占名额
	if _, err := db.Exec(`INSERT INTO installations (id,workspace_id,source_id,asset_id,asset_version_id,version,revision,revision_kind,content_hash,target_agent,scope,target_path,status,installed_at) VALUES ('i3','w1','s1','a1','v1','1.0.0','abc','git_commit','h','codex','global','D:/t/a1','rolled_back','now')`); err != nil {
		t.Fatalf("rolled_back should not conflict: %v", err)
	}
}

func TestVersionImmutableIndex(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := Migrate(db, dir); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO workspaces (id,name,root_path,config_path,created_at,updated_at) VALUES ('w1','W','D:/x','D:/x/cfg','now','now')`)
	mustExec(t, db, `INSERT INTO asset_sources (id,workspace_id,name,provider_type,url,branch,local_path) VALUES ('s1','w1','S','git','https://x/y.git','main','D:/cache/s1')`)
	mustExec(t, db, `INSERT INTO asset_versions (id,workspace_id,source_id,asset_id,version,revision,revision_kind,content_hash,created_at) VALUES ('v1','w1','s1','a1','1.0.0','abc','git_commit','h','now')`)
	// 同 version 不同 revision 必须被不可变唯一索引拒绝（09 §3）
	_, err = db.Exec(`INSERT INTO asset_versions (id,workspace_id,source_id,asset_id,version,revision,revision_kind,content_hash,created_at) VALUES ('v2','w1','s1','a1','1.0.0','def','git_commit','h','now')`)
	if err == nil {
		t.Fatal("expected immutable version violation")
	}
}

func TestForeignKeyEnforced(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := Migrate(db, dir); err != nil {
		t.Fatal(err)
	}
	// 外键：projects.workspace_id 指向不存在的 workspace
	_, err = db.Exec(`INSERT INTO projects (id,workspace_id,name,path,type,created_at,updated_at) VALUES ('p1','nope','P','D:/p','software','now','now')`)
	if err == nil {
		t.Fatal("expected FK violation")
	}
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("exec %q: %v", q, err)
	}
}

func TestBackupCreatesFile(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := Migrate(db, dir); err != nil {
		t.Fatal(err)
	}
	target, err := Backup(db, dir)
	if err != nil {
		t.Fatalf("backup: %v", err)
	}
	if fi, err := os.Stat(target); err != nil || fi.Size() == 0 {
		t.Fatalf("backup file missing or empty: %s (%v)", target, err)
	}
	// 备份是一致性快照：可独立打开并读到迁移记录
	raw, err := sql.Open("sqlite", "file:"+target)
	if err != nil {
		t.Fatalf("open backup: %v", err)
	}
	defer raw.Close()
	var n int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil {
		t.Fatalf("query backup schema_migrations: %v", err)
	}
	if n == 0 {
		t.Error("backup snapshot has no schema_migrations rows")
	}
	// 同目录再备份不得因文件名冲突失败（多条迁移连续执行）
	second, err := Backup(db, dir)
	if err != nil {
		t.Fatalf("second backup: %v", err)
	}
	if second == target {
		t.Errorf("second backup reused file name %s", target)
	}
}
