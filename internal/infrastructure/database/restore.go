package database

import (
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// ValidateBackup 只读校验备份文件是合法的 AgentHub SQLite 快照，返回其 schema 版本。
func ValidateBackup(path string) (int, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	if fi.IsDir() {
		return 0, fmt.Errorf("backup path is a directory: %s", path)
	}
	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro")
	if err != nil {
		return 0, err
	}
	defer raw.Close()
	var v int
	if err := raw.QueryRow(`SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&v); err != nil {
		return 0, fmt.Errorf("not an agenthub backup: %w", err)
	}
	if v == 0 {
		return 0, fmt.Errorf("backup has no schema_migrations rows")
	}
	if v > SchemaVersion() {
		return v, fmt.Errorf("backup schema v%d is newer than supported v%d", v, SchemaVersion())
	}
	return v, nil
}

// RestoreBackup 用备份替换当前数据库（09 §6/§7 恢复入口）：
// 校验备份 → 当前库另存安全副本 → 清理 WAL/SHM → 同卷原子替换 → 打开并迁移验证。
// 返回替换前当前库的安全副本路径（当前库不存在时为空）。
func RestoreBackup(dbPath, backupPath string) (string, error) {
	if _, err := ValidateBackup(backupPath); err != nil {
		return "", err
	}
	prev := ""
	if _, err := os.Stat(dbPath); err == nil {
		// 恢复前安全副本统一收口到 <backups>/db/pre-restore-<ts>.db
		safetyDir := filepath.Join(filepath.Dir(dbPath), "backups", "db")
		if err := os.MkdirAll(safetyDir, 0o755); err != nil {
			return "", err
		}
		prev = filepath.Join(safetyDir, "pre-restore-"+time.Now().UTC().Format("20060102T150405")+".db")
		if err := copyFile(dbPath, prev); err != nil {
			return "", err
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return "", err
	}
	tmp := filepath.Join(filepath.Dir(dbPath), fmt.Sprintf(".restore.%d.db", time.Now().UnixNano()))
	if err := copyFile(backupPath, tmp); err != nil {
		return prev, err
	}
	// 旧 WAL/SHM 必须清理，否则可能覆盖恢复结果
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")
	if err := os.Rename(tmp, dbPath); err != nil {
		_ = os.Remove(tmp)
		return prev, err
	}
	db, err := Open(dbPath)
	if err != nil {
		return prev, err
	}
	defer db.Close()
	if _, err := Migrate(db, ""); err != nil {
		return prev, err
	}
	return prev, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
