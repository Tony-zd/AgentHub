package install

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"agenthub.dev/agenthub/internal/domain"
)

// 备份目录收口布局（<backups> = cfg.ResolvedPaths().Backups）：
//
//	<backups>/ops/<opID>/            文件树覆盖/删除前旧文件备份（新位置；兼容旧位置 <backups>/<opID>/）
//	<backups>/config/<opID>.<ext>    config_merge 写入前完整配置备份（新位置；兼容旧 <configDir>/.agenthub-backups/）
//	<backups>/db/                    DB 迁移备份 agenthub-backup-*.db 与 restore 前安全副本 pre-restore-*.db
//	<backups>/snapshots/<opID>.json  不可变安装快照清单（回滚寻址，不参与轮转清理）
//	<backups>/installations/         边车镜像

// opsBackupDir 返回 op 的文件备份目录（新布局 backups/ops/<opID>）。
func (s *Service) opsBackupDir(opID string) string {
	return filepath.Join(s.Cfg.ResolvedPaths().Backups, "ops", opID)
}

// resolveOpsBackupDir 返回 op 实际存在的备份目录：新布局优先，其次旧布局 backups/<opID>。
func (s *Service) resolveOpsBackupDir(opID string) string {
	root := s.Cfg.ResolvedPaths().Backups
	if p := filepath.Join(root, "ops", opID); dirExists(p) {
		return p
	}
	if p := filepath.Join(root, opID); dirExists(p) {
		return p
	}
	return filepath.Join(root, "ops", opID)
}

// configBackupPath 返回 config_merge 备份的新位置（backups/config/<opID><ext>）。
func (s *Service) configBackupPath(opID, ext string) string {
	return filepath.Join(s.Cfg.ResolvedPaths().Backups, "config", opID+ext)
}

// findConfigBackupPath 查找 config_merge 写入前备份：新位置优先，其次旧位置 <configDir>/.agenthub-backups/。
func (s *Service) findConfigBackupPath(cfgPath, opID, ext string) string {
	if p := s.configBackupPath(opID, ext); fileExists(p) {
		return p
	}
	legacy := filepath.Join(filepath.Dir(cfgPath), ".agenthub-backups", opID+ext)
	if fileExists(legacy) {
		return legacy
	}
	return ""
}

// resolveConfigBackupRef 按 installation_files.backup_ref 解析配置备份文件：
// 新约定 "config/<opID><ext>"；旧约定 ".agenthub-backups/<opID><ext>"（相对配置目录）。
func (s *Service) resolveConfigBackupRef(cfgPath, backupRef, ext string) string {
	ref := filepath.ToSlash(backupRef)
	if strings.HasPrefix(ref, "config/") {
		if p := filepath.Join(s.Cfg.ResolvedPaths().Backups, filepath.FromSlash(ref)); fileExists(p) {
			return p
		}
	}
	legacy := filepath.Join(filepath.Dir(cfgPath), filepath.FromSlash(ref))
	if fileExists(legacy) {
		return legacy
	}
	// 兜底：从 ref 提取 opID 查新位置
	base := filepath.Base(ref)
	opID := strings.TrimSuffix(base, ext)
	if opID == "" {
		return ""
	}
	return s.findConfigBackupPath(cfgPath, opID, ext)
}

// resolveBackupRef 解析文件树备份引用为实际文件路径：
// 新约定 "ops/<opID>/<rel>"；旧约定 "backups/<opID>/<rel>"（兼容旧物理位置）。
func (s *Service) resolveBackupRef(backupRef string) (string, error) {
	root := s.Cfg.ResolvedPaths().Backups
	ref := filepath.ToSlash(backupRef)
	if strings.HasPrefix(ref, "ops/") {
		p := filepath.Join(root, filepath.FromSlash(ref))
		if fileExists(p) {
			return p, nil
		}
		return "", fmt.Errorf("backup not found: %s", backupRef)
	}
	if strings.HasPrefix(ref, "backups/") {
		rest := strings.TrimPrefix(ref, "backups/")
		if p := filepath.Join(root, "ops", filepath.FromSlash(rest)); fileExists(p) {
			return p, nil
		}
		if p := filepath.Join(s.Cfg.Dir, filepath.FromSlash(ref)); fileExists(p) {
			return p, nil
		}
		if p := filepath.Join(root, filepath.FromSlash(rest)); fileExists(p) {
			return p, nil
		}
		return "", fmt.Errorf("backup not found: %s", backupRef)
	}
	if p := filepath.Join(root, filepath.FromSlash(ref)); fileExists(p) {
		return p, nil
	}
	return "", fmt.Errorf("backup not found: %s", backupRef)
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// opIDFromBackupRef 从 backup_ref 字符串提取关联的 operation id。
func opIDFromBackupRef(ref string) string {
	r := filepath.ToSlash(strings.TrimSpace(ref))
	if r == "" {
		return ""
	}
	for _, prefix := range []string{"backups/", "ops/", "config/", ".agenthub-backups/"} {
		r = strings.TrimPrefix(r, prefix)
	}
	if i := strings.Index(r, "/"); i >= 0 {
		r = r[:i]
	} else if i := strings.Index(r, "."); i >= 0 {
		r = r[:i]
	}
	return r
}

var auditSeq uint64

// recordAudit 写入一条审计事件（audit_events）。
func (s *Service) recordAudit(eventType, operationID string, payload map[string]any) {
	seq := atomic.AddUint64(&auditSeq, 1)
	id := fmt.Sprintf("audit-%d-%d", time.Now().UnixNano(), seq)
	_, _ = s.DB.Exec(`INSERT INTO audit_events (id, workspace_id, operation_id, event_type, payload, created_at) VALUES (?,?,?,?,?,?)`,
		id, s.Cfg.Workspace.ID, nullStr(operationID), eventType, string(mustJSON(payload)), time.Now().UTC().Format(time.RFC3339))
}

// matchesProtectGlobs 判断相对 <backups> 的路径是否命中用户保护通配（path.Match 语义）。
func matchesProtectGlobs(globs []string, rels ...string) bool {
	for _, g := range globs {
		if strings.TrimSpace(g) == "" {
			continue
		}
		for _, rel := range rels {
			if ok, err := path.Match(g, rel); err == nil && ok {
				return true
			}
		}
	}
	return false
}

// SnapshotView 是 installation info 中展示的快照可回滚标注。
type SnapshotView struct {
	OperationID       string `json:"operation_id"`
	OperationType     string `json:"operation_type,omitempty"`
	Version           string `json:"version"`
	Revision          string `json:"revision,omitempty"`
	CommittedAt       string `json:"committed_at,omitempty"`
	RollbackAvailable bool   `json:"rollback_available"`
	Reason            string `json:"reason,omitempty"`
}

// InstallationSnapshots 返回某安装记录可寻址的快照及其是否可回滚（06 §8：不可回滚必须标注），
// 与 Rollback 共用同一份快照清单与同一条判定规则。
func (s *Service) InstallationSnapshots(v *InstallationView) []SnapshotView {
	out := []SnapshotView{}
	if v == nil || v.TargetPath == "" {
		return out
	}
	for _, sn := range s.ListSnapshots(v.AssetID, v.TargetPath) {
		sv := SnapshotView{
			OperationID: sn.OperationID, OperationType: sn.OperationType,
			Version: sn.Version, Revision: sn.Revision, CommittedAt: sn.CommittedAt,
			RollbackAvailable: true,
		}
		if sn.Version == v.Version && sn.Revision == v.Revision {
			sv.RollbackAvailable = false
			sv.Reason = "already at current snapshot"
		} else if sn.Version == "" || sn.Revision == "" {
			sv.RollbackAvailable = false
			sv.Reason = "snapshot missing version/revision"
		}
		out = append(out, sv)
	}
	return out
}

var _ = domain.PlacementFileTree
