package database

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// DB 是对 *sql.DB 的薄封装，供应用层使用。
type DB struct {
	*sql.DB
	Path string
	// Degraded 为 true 表示迁移失败后进入降级模式：读可用、写阻断（09 §7）。
	Degraded bool
	// MigrationError 记录降级原因。
	MigrationError error
}

// OpenAndMigrate 打开数据库并执行迁移；迁移失败时返回降级 DB 与错误。
func OpenAndMigrate(path, backupDir string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	raw, err := Open(path)
	if err != nil {
		return nil, err
	}
	d := &DB{DB: raw, Path: path}
	// schema_migrations 可能不存在；Migrate 内部会创建
	applied, err := Migrate(raw, backupDir)
	if err != nil {
		d.Degraded = true
		d.MigrationError = err
		return d, err
	}
	_ = applied
	return d, nil
}

// Close 关闭数据库。
func (d *DB) Close() error {
	if d == nil || d.DB == nil {
		return nil
	}
	return d.DB.Close()
}

// CheckWritable 在降级模式下拒绝写操作。
func (d *DB) CheckWritable() error {
	if d.Degraded {
		return fmt.Errorf("database is in degraded mode: %v", d.MigrationError)
	}
	return nil
}

// EnsureWorkspace 确保 workspaces 表中存在该 workspace 行（幂等）。
// 所有带 workspace_id 外键的子表都依赖它，必须在写业务数据前调用。
func (d *DB) EnsureWorkspace(id, name, rootPath, configPath string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := d.Exec(`INSERT INTO workspaces (id, name, root_path, config_path, created_at, updated_at)
		VALUES (?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, root_path=excluded.root_path, config_path=excluded.config_path, updated_at=excluded.updated_at`,
		id, name, rootPath, configPath, now, now)
	return err
}
