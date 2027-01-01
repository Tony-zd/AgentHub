// Package database 实现 SQLite 存储层：连接、WAL 设置、迁移、降级模式。
//
// 规范来源：docs/design/09-storage-and-database.md §2–§7。
package database

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Migration 描述一个 schema 版本的迁移。
type Migration struct {
	Version int
	Name    string
	SQL     string
}

// migrations 是有序迁移列表（09 §6：每个版本提供有序 migration）。
var migrations = []Migration{
	{Version: 1, Name: "initial_schema", SQL: schemaV1},
	{Version: 2, Name: "workflow_run_operation", SQL: schemaV2},
	{Version: 3, Name: "asset_version_eol_policy", SQL: schemaV3},
}

// SchemaVersion 返回当前代码期望的 schema 版本。
func SchemaVersion() int {
	if len(migrations) == 0 {
		return 0
	}
	return migrations[len(migrations)-1].Version
}

// Open 打开数据库并配置 09 §4 要求的 pragma。
func Open(path string) (*sql.DB, error) {
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		db.Close()
		return nil, fmt.Errorf("pragma foreign_keys: %w", err)
	}
	if _, err := db.Exec(`PRAGMA journal_mode = WAL`); err != nil {
		db.Close()
		return nil, fmt.Errorf("pragma journal_mode: %w", err)
	}
	if _, err := db.Exec(`PRAGMA synchronous = FULL`); err != nil {
		db.Close()
		return nil, fmt.Errorf("pragma synchronous: %w", err)
	}
	if _, err := db.Exec(`PRAGMA busy_timeout = 5000`); err != nil {
		db.Close()
		return nil, fmt.Errorf("pragma busy_timeout: %w", err)
	}
	return db, nil
}

// Migrate 应用所有未执行的迁移；迁移前用 VACUUM INTO 备份（09 §6）。
// 返回执行过的迁移版本列表。
func Migrate(db *sql.DB, backupDir string) ([]int, error) {
	if err := ensureMigrationsTable(db); err != nil {
		return nil, err
	}
	current, err := currentVersion(db)
	if err != nil {
		return nil, err
	}
	var applied []int
	for _, m := range migrations {
		if m.Version <= current {
			continue
		}
		if backupDir != "" && current > 0 {
			// 备份统一收口到 <backups>/db/（与文件备份 / 快照清单分目录）
			dbBackupDir := filepath.Join(backupDir, "db")
			if err := os.MkdirAll(dbBackupDir, 0o755); err != nil {
				return applied, err
			}
			if _, err := Backup(db, dbBackupDir); err != nil {
				return applied, err
			}
		}
		// 含表重建（PRAGMA foreign_keys=OFF）的迁移：在关闭外键的状态下执行，
		// 结束后必须恢复 foreign_keys=ON（PRAGMA 在事务外生效）。
		if strings.Contains(m.SQL, "foreign_keys=OFF") {
			if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
				return applied, fmt.Errorf("migration %d disable fk: %w", m.Version, err)
			}
			if _, err := db.Exec(m.SQL); err != nil {
				_, _ = db.Exec(`PRAGMA foreign_keys = ON`)
				return applied, fmt.Errorf("migration %d (%s): %w", m.Version, m.Name, err)
			}
			if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
				return applied, fmt.Errorf("migration %d restore fk: %w", m.Version, err)
			}
		} else {
			if _, err := db.Exec(m.SQL); err != nil {
				return applied, fmt.Errorf("migration %d (%s): %w", m.Version, m.Name, err)
			}
		}
		if _, err := db.Exec(`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, datetime('now'))`, m.Version, m.Name); err != nil {
			return applied, err
		}
		applied = append(applied, m.Version)
	}
	return applied, nil
}

// Backup 使用 VACUUM INTO 生成数据库快照（09 §4：不得直接拷贝 .db 漏掉 -wal）。
func Backup(db *sql.DB, dir string) (string, error) {
	// 调用方保证 dir 存在。文件名带纳秒时间戳：同一次进程内连续升级多个版本时
	// VACUUM INTO 不会因目标文件已存在而失败（每个待执行迁移各备份一次）。
	target := filepath.Join(dir, "agenthub-backup-"+time.Now().UTC().Format("20060102T150405.000000000")+".db")
	if _, err := db.Exec(`VACUUM INTO ?`, target); err != nil {
		return "", fmt.Errorf("vacuum into %s: %w", target, err)
	}
	return target, nil
}

func ensureMigrationsTable(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version    INTEGER PRIMARY KEY,
		name       TEXT NOT NULL,
		applied_at TEXT NOT NULL
	)`)
	return err
}

func currentVersion(db *sql.DB) (int, error) {
	var v sql.NullInt64
	if err := db.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&v); err != nil {
		return 0, err
	}
	if !v.Valid {
		return 0, nil
	}
	return int(v.Int64), nil
}

// schemaV1 是 09 §3 的 v1 全量 schema。
// CHECK 约束与 02 §4.1 枚举字典逐条对应；唯一键与索引按 09 §3 的 DDL 片段落地。
const schemaV1 = `
CREATE TABLE workspaces (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL,
    root_path     TEXT NOT NULL,
    config_path   TEXT NOT NULL,
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL
);

CREATE TABLE projects (
    id            TEXT PRIMARY KEY,
    workspace_id  TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name          TEXT NOT NULL,
    path          TEXT NOT NULL,
    type          TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    git_remote    TEXT,
    git_branch    TEXT,
    git_dirty     INTEGER,
    status        TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','missing')),
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL,
    UNIQUE (workspace_id, path)
);

CREATE TABLE asset_sources (
    id            TEXT PRIMARY KEY,
    workspace_id  TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name          TEXT NOT NULL,
    provider_type TEXT NOT NULL,
    url           TEXT NOT NULL,
    branch        TEXT NOT NULL,
    local_path    TEXT NOT NULL,
    priority      INTEGER NOT NULL DEFAULT 0,
    enabled       INTEGER NOT NULL DEFAULT 1,
    trust         TEXT NOT NULL DEFAULT 'unknown' CHECK (trust IN ('trusted','untrusted','unknown')),
    last_commit   TEXT,
    last_sync_at  TEXT,
    sync_status   TEXT NOT NULL DEFAULT 'never' CHECK (sync_status IN ('never','ok','failed','stale'))
);

CREATE TABLE source_snapshots (
    id             TEXT PRIMARY KEY,
    source_id      TEXT NOT NULL REFERENCES asset_sources(id) ON DELETE CASCADE,
    workspace_id   TEXT NOT NULL,
    revision       TEXT NOT NULL,
    revision_kind  TEXT NOT NULL CHECK (revision_kind IN ('git_commit','dir_hash','archive_digest','registry_digest')),
    branch         TEXT NOT NULL,
    synced_at      TEXT NOT NULL,
    manifest_count INTEGER NOT NULL DEFAULT 0,
    snapshot_status TEXT NOT NULL DEFAULT 'current' CHECK (snapshot_status IN ('current','superseded','invalid'))
);

CREATE TABLE assets (
    id            TEXT NOT NULL,
    workspace_id  TEXT NOT NULL,
    source_id     TEXT NOT NULL REFERENCES asset_sources(id) ON DELETE CASCADE,
    name          TEXT NOT NULL,
    type          TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    relative_path TEXT NOT NULL,
    tags          TEXT NOT NULL DEFAULT '[]',
    status        TEXT NOT NULL DEFAULT 'available' CHECK (status IN ('available','deprecated','invalid')),
    PRIMARY KEY (source_id, id)
);

CREATE TABLE asset_versions (
    id                TEXT PRIMARY KEY,
    workspace_id      TEXT NOT NULL,
    source_id         TEXT NOT NULL,
    asset_id          TEXT NOT NULL,
    version           TEXT NOT NULL,
    revision          TEXT NOT NULL,
    revision_kind     TEXT NOT NULL CHECK (revision_kind IN ('git_commit','dir_hash','archive_digest','registry_digest')),
    commit_sha        TEXT,
    content_hash      TEXT NOT NULL,
    hash_algo_version TEXT NOT NULL DEFAULT 'v1',
    manifest_hash     TEXT NOT NULL DEFAULT '',
    compatibility     TEXT NOT NULL DEFAULT '{}',
    created_at        TEXT NOT NULL,
    UNIQUE (source_id, asset_id, version, revision)
);

-- 不可变约束：同 (source_id, asset_id, version) 只允许绑定一个 revision（02 §6、09 §3）
CREATE UNIQUE INDEX ux_asset_version_immutable
  ON asset_versions (source_id, asset_id, version);

CREATE TABLE asset_dependencies (
    id            TEXT PRIMARY KEY,
    workspace_id  TEXT NOT NULL,
    source_id     TEXT NOT NULL,
    asset_id      TEXT NOT NULL,
    dep_id        TEXT NOT NULL,
    dep_source    TEXT,
    version_constraint TEXT NOT NULL DEFAULT '',
    optional      INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE project_asset_declarations (
    id            TEXT PRIMARY KEY,
    workspace_id  TEXT NOT NULL,
    project_id    TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    asset_id      TEXT NOT NULL,
    source        TEXT,
    version       TEXT NOT NULL DEFAULT '',
    scope         TEXT NOT NULL DEFAULT 'project' CHECK (scope IN ('global','project')),
    target        TEXT NOT NULL DEFAULT ''
);

CREATE TABLE installations (
    id               TEXT PRIMARY KEY,
    workspace_id     TEXT NOT NULL,
    source_id        TEXT NOT NULL,
    asset_id         TEXT NOT NULL,
    asset_version_id TEXT NOT NULL REFERENCES asset_versions(id),
    version          TEXT NOT NULL,
    revision         TEXT NOT NULL,
    revision_kind    TEXT NOT NULL,
    commit_sha       TEXT,
    content_hash     TEXT NOT NULL,
    target_agent     TEXT NOT NULL,
    scope            TEXT NOT NULL CHECK (scope IN ('global','project')),
    placement        TEXT NOT NULL DEFAULT 'file_tree' CHECK (placement IN ('file_tree','config_merge')),
    project_id       TEXT,
    target_path      TEXT NOT NULL,
    status           TEXT NOT NULL CHECK (status IN ('installed','updating','removing','rolled_back','broken','recovery_required')),
    installed_at     TEXT NOT NULL
);

-- 同一目标范围内避免重复有效 Installation（部分唯一索引，09 §3）
CREATE UNIQUE INDEX ux_installation_active
  ON installations (workspace_id, target_agent, scope, IFNULL(project_id,''), target_path)
  WHERE status IN ('installed','updating','removing','recovery_required');

CREATE TABLE installation_files (
    installation_id  TEXT NOT NULL REFERENCES installations(id) ON DELETE CASCADE,
    workspace_id     TEXT NOT NULL,
    relative_path    TEXT NOT NULL,
    target_path      TEXT NOT NULL,
    norm_target_path TEXT NOT NULL,
    installed_sha256 TEXT NOT NULL,
    observed_sha256  TEXT,
    write_mode       TEXT NOT NULL CHECK (write_mode IN ('created','overwritten')),
    backup_ref       TEXT,
    file_type        TEXT NOT NULL DEFAULT 'regular',
    ownership_status TEXT NOT NULL CHECK (ownership_status IN ('managed_clean','managed_modified','missing','conflict','released','unmanaged')),
    last_verified_at TEXT,
    PRIMARY KEY (installation_id, relative_path)
);

CREATE UNIQUE INDEX ux_installation_file_target
  ON installation_files (installation_id, norm_target_path);

CREATE TABLE operations (
    id             TEXT PRIMARY KEY,
    workspace_id   TEXT NOT NULL,
    operation_type TEXT NOT NULL CHECK (operation_type IN ('install','update','uninstall','rollback','recover','source_sync','config_write')),
    status         TEXT NOT NULL CHECK (status IN ('planned','backed_up','staged','applied','committed','rolling_back','rolled_back','recovery_required','failed','cancelled')),
    started_at     TEXT NOT NULL,
    finished_at    TEXT,
    input_snapshot TEXT,
    result_summary TEXT,
    error_code     TEXT,
    journal_path   TEXT NOT NULL
);

CREATE TABLE operation_steps (
    operation_id  TEXT NOT NULL REFERENCES operations(id) ON DELETE CASCADE,
    seq           INTEGER NOT NULL,
    step          TEXT NOT NULL,
    state_before  TEXT NOT NULL,
    state_after   TEXT NOT NULL,
    payload_digest TEXT NOT NULL DEFAULT '',
    ts            TEXT NOT NULL,
    fsynced_at    TEXT NOT NULL,
    PRIMARY KEY (operation_id, seq)
);

CREATE TABLE operation_installations (
    operation_id    TEXT NOT NULL REFERENCES operations(id) ON DELETE CASCADE,
    installation_id TEXT NOT NULL,
    PRIMARY KEY (operation_id, installation_id)
);

CREATE TABLE environments (
    id            TEXT PRIMARY KEY,
    workspace_id  TEXT NOT NULL,
    agent         TEXT NOT NULL,
    detected      INTEGER NOT NULL DEFAULT 0,
    version       TEXT,
    snapshot      TEXT NOT NULL DEFAULT '{}',
    checked_at    TEXT NOT NULL,
    UNIQUE (workspace_id, agent)
);

CREATE TABLE workflows (
    id            TEXT PRIMARY KEY,
    workspace_id  TEXT NOT NULL,
    source_id     TEXT NOT NULL DEFAULT '',
    asset_id      TEXT NOT NULL DEFAULT '',
    name          TEXT NOT NULL,
    version       TEXT NOT NULL DEFAULT '',
    entrypoint    TEXT NOT NULL DEFAULT '',
    executor      TEXT NOT NULL DEFAULT '',
    requirements  TEXT NOT NULL DEFAULT '{}'
);

CREATE TABLE audit_events (
    id          TEXT PRIMARY KEY,
    workspace_id TEXT NOT NULL,
    operation_id TEXT,
    event_type  TEXT NOT NULL,
    payload     TEXT NOT NULL DEFAULT '{}',
    created_at  TEXT NOT NULL
);

CREATE INDEX ix_audit_created ON audit_events (created_at);
CREATE INDEX ix_installations_asset ON installations (asset_id, source_id);
`

// schemaV2 扩展 operations.operation_type 枚举，加入 workflow_run（Workflow Registry 执行记录）。
// SQLite 不支持原地修改 CHECK 约束，故采用重建表 + 复制数据的方式；
// 重建期间由调用方关闭 foreign_keys（见 Migrate）。
const schemaV2 = `
PRAGMA foreign_keys=OFF;

CREATE TABLE operations_new (
    id             TEXT PRIMARY KEY,
    workspace_id   TEXT NOT NULL,
    operation_type TEXT NOT NULL CHECK (operation_type IN ('install','update','uninstall','rollback','recover','source_sync','config_write','workflow_run')),
    status         TEXT NOT NULL CHECK (status IN ('planned','backed_up','staged','applied','committed','rolling_back','rolled_back','recovery_required','failed','cancelled')),
    started_at     TEXT NOT NULL,
    finished_at    TEXT,
    input_snapshot TEXT,
    result_summary TEXT,
    error_code     TEXT,
    journal_path   TEXT NOT NULL
);

INSERT INTO operations_new (id, workspace_id, operation_type, status, started_at, finished_at, input_snapshot, result_summary, error_code, journal_path)
SELECT id, workspace_id, operation_type, status, started_at, finished_at, input_snapshot, result_summary, error_code, journal_path FROM operations;

DROP TABLE operations;
ALTER TABLE operations_new RENAME TO operations;

PRAGMA foreign_keys=ON;
`

// schemaV3 为 asset_versions 增加 eol_policy：记录建立版本索引时 checkout 生效的
// core.autocrlf（true / false / input / unset）。content_hash 按原始字节计算、不做
// 换行归一（03 §9.1），因此必须记录 eol 策略才能复现同一哈希。
const schemaV3 = `
ALTER TABLE asset_versions ADD COLUMN eol_policy TEXT NOT NULL DEFAULT '';
`
