package database

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// TestMigrateV1ToV2PreservesData 验证 v1 数据库升级到 v2：
// - operations 表重建后数据保留、CHECK 允许 workflow_run、旧值仍合法；
// - 外键恢复到 ON（operations 被 operation_steps 引用）。
func TestMigrateV1ToV2PreservesData(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 只应用 v1（模拟旧版本）
	if err := ensureMigrationsTable(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schemaV1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO schema_migrations (version, name, applied_at) VALUES (1, 'initial_schema', datetime('now'))`); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO workspaces (id,name,root_path,config_path,created_at,updated_at) VALUES ('w1','W','D:/x','D:/x/cfg','now','now')`)
	mustExec(t, db, `INSERT INTO operations (id, workspace_id, operation_type, status, started_at, journal_path) VALUES ('op1','w1','install','committed','now','D:/x/op1.jsonl')`)
	mustExec(t, db, `INSERT INTO operation_steps (operation_id, seq, step, state_before, state_after, ts, fsynced_at) VALUES ('op1',1,'plan','','planned','now','now')`)

	// 升级到 v2
	applied, err := Migrate(db, dir)
	if err != nil {
		t.Fatalf("migrate v2: %v", err)
	}
	if len(applied) != 2 || applied[0] != 2 || applied[1] != 3 {
		t.Fatalf("applied = %v, want [2 3]", applied)
	}
	// 数据保留
	var opType, opStatus string
	if err := db.QueryRow(`SELECT operation_type, status FROM operations WHERE id='op1'`).Scan(&opType, &opStatus); err != nil {
		t.Fatalf("query operations after migrate: %v", err)
	}
	if opType != "install" || opStatus != "committed" {
		t.Errorf("data lost/changed: %s %s", opType, opStatus)
	}
	// operation_steps 仍在（未因 DROP TABLE 被级联删除）
	var steps int
	if err := db.QueryRow(`SELECT COUNT(*) FROM operation_steps WHERE operation_id='op1'`).Scan(&steps); err != nil {
		t.Fatalf("query operation_steps: %v", err)
	}
	if steps != 1 {
		t.Errorf("operation_steps = %d, want 1 (must not be cascade-deleted)", steps)
	}
	// 新枚举 workflow_run 可写入
	if _, err := db.Exec(`INSERT INTO operations (id, workspace_id, operation_type, status, started_at, journal_path) VALUES ('op2','w1','workflow_run','committed','now','D:/x/op2.jsonl')`); err != nil {
		t.Errorf("workflow_run not accepted after migration: %v", err)
	}
	// 非法枚举仍被拒绝
	if _, err := db.Exec(`INSERT INTO operations (id, workspace_id, operation_type, status, started_at, journal_path) VALUES ('op3','w1','bogus','committed','now','D:/x/op3.jsonl')`); err == nil {
		t.Error("bogus operation_type accepted")
	}
	// 外键仍生效（插入带不存在外键的 operation_steps → 应失败）
	if _, err := db.Exec(`INSERT INTO operation_steps (operation_id, seq, step, state_before, state_after, ts, fsynced_at) VALUES ('nope',1,'x','','','now','now')`); err == nil {
		t.Error("foreign key not enforced after migration")
	}
	// 重复迁移幂等
	again, err := Migrate(db, dir)
	if err != nil || len(again) != 0 {
		t.Errorf("second migrate = %v, %v", again, err)
	}
}

var _ = sql.ErrNoRows
