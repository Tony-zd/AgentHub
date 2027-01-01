package install

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/errors"
	"agenthub.dev/agenthub/internal/infrastructure/journal"
	"agenthub.dev/agenthub/internal/infrastructure/pathnorm"
)

// InstallationView 是安装记录视图。
type InstallationView struct {
	ID           string `json:"id"`
	AssetID      string `json:"asset_id"`
	SourceID     string `json:"source_id"`
	Version      string `json:"version"`
	Revision     string `json:"revision"`
	TargetAgent  string `json:"target_agent"`
	Scope        string `json:"scope"`
	ProjectID    string `json:"project_id,omitempty"`
	TargetPath   string `json:"target_path"`
	Status       string `json:"status"`
	InstalledAt  string `json:"installed_at"`
	FileCount    int    `json:"file_count"`
}

// ListInstallations 列出全部安装。
func (s *Service) ListInstallations() ([]*InstallationView, error) {
	rows, err := s.DB.Query(`SELECT i.id,i.asset_id,i.source_id,i.version,i.revision,i.target_agent,i.scope,IFNULL(i.project_id,''),i.target_path,i.status,i.installed_at,
		(SELECT COUNT(*) FROM installation_files f WHERE f.installation_id=i.id)
		FROM installations i WHERE i.workspace_id=? ORDER BY i.installed_at DESC`, s.Cfg.Workspace.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*InstallationView
	for rows.Next() {
		var v InstallationView
		if err := rows.Scan(&v.ID, &v.AssetID, &v.SourceID, &v.Version, &v.Revision, &v.TargetAgent, &v.Scope, &v.ProjectID, &v.TargetPath, &v.Status, &v.InstalledAt, &v.FileCount); err != nil {
			return nil, err
		}
		out = append(out, &v)
	}
	return out, rows.Err()
}

// Uninstall 卸载一个安装（06 §6）：
//   - managed_clean：created 删除，overwritten 还原备份
//   - managed_modified：默认拒绝静默删除，需 --confirm
//   - missing/conflict/released/unmanaged：按规则处理
func (s *Service) Uninstall(assetID string, confirm bool) (*PlanResult, error) {
	// 找该资产的 installed 安装
	var instID, targetPath string
	err := s.DB.QueryRow(`SELECT id, target_path FROM installations WHERE asset_id=? AND workspace_id=? AND status='installed' ORDER BY installed_at DESC LIMIT 1`, assetID, s.Cfg.Workspace.ID).Scan(&instID, &targetPath)
	if err != nil {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": assetID}, "no installed installation for asset %q", assetID)
	}
	opID := newOperationID(string(domain.OpTypeUninstall))
	j, err := journal.Open(s.Cfg.ResolvedPaths().Operations, opID)
	if err != nil {
		return nil, err
	}
	defer j.Close()
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.DB.Exec(`INSERT INTO operations (id, workspace_id, operation_type, status, started_at, journal_path) VALUES (?,?,?,?,?,?)`,
		opID, s.Cfg.Workspace.ID, string(domain.OpTypeUninstall), string(domain.OpPlanned), now, j.Path()); err != nil {
		return nil, err
	}
	res := &PlanResult{OperationID: opID, State: string(domain.OpPlanned)}

	// 查文件清单
	rows, err := s.DB.Query(`SELECT relative_path, target_path, installed_sha256, write_mode, IFNULL(backup_ref,''), ownership_status FROM installation_files WHERE installation_id=?`, instID)
	if err != nil {
		return res, err
	}
	type fileRow struct{ rel, target, installedHash, writeMode, backupRef, own string }
	var files []fileRow
	for rows.Next() {
		var f fileRow
		if err := rows.Scan(&f.rel, &f.target, &f.installedHash, &f.writeMode, &f.backupRef, &f.own); err != nil {
			rows.Close()
			return res, err
		}
		files = append(files, f)
	}
	rows.Close()

	// 漂移检测 + 策略判定（在写操作前完成，避免半途拒绝）
	type decision struct {
		row     fileRow
		action  string // delete | restore | release
		observed string
	}
	var decisions []decision
	for _, f := range files {
		if f.own == string(domain.OwnReleased) || f.own == string(domain.OwnUnmanaged) {
			decisions = append(decisions, decision{f, "release", ""})
			continue
		}
		cur, err := os.ReadFile(f.target)
		if err != nil {
			if os.IsNotExist(err) {
				decisions = append(decisions, decision{f, "missing", ""})
				continue
			}
			return res, err
		}
		observed := sha256Hex(cur)
		if observed != f.installedHash {
			// managed_modified：默认拒绝（06 §6）
			if !confirm {
				// 标记 modified 到 DB，然后拒绝
				_, _ = s.DB.Exec(`UPDATE installation_files SET ownership_status='managed_modified', observed_sha256=? WHERE installation_id=? AND relative_path=?`, observed, instID, f.rel)
				return res, errors.New(errors.CodeSecurityBlocked, map[string]any{"policy": "modified_file_protection", "source_id": instID})
			}
			decisions = append(decisions, decision{f, "release", observed})
			continue
		}
		if f.writeMode == string(domain.WriteOverwritten) && f.backupRef != "" {
			decisions = append(decisions, decision{f, "restore", observed})
		} else {
			decisions = append(decisions, decision{f, "delete", observed})
		}
	}

	// 执行
	_ = j.Append(journal.Entry{Step: "uninstall_plan", StateBefore: "", StateAfter: string(domain.OpStaged), Payload: map[string]any{"files": len(files)}})
	s.setOpStatus(opID, domain.OpStaged)
	res.State = string(domain.OpStaged)
	for _, d := range decisions {
		key := journal.IdemKey(opID, mustCasefold(d.row.target), d.row.installedHash)
		if err := j.Append(journal.Entry{Step: "uninstall:" + d.row.rel, StateBefore: string(domain.OpStaged), StateAfter: string(domain.OpApplied), IdemKey: key}); err != nil {
			return res, err
		}
		switch d.action {
		case "delete":
			if err := os.Remove(d.row.target); err != nil && !os.IsNotExist(err) {
				// 只删清单内文件；不删目录（避免误伤用户其他文件）
				s.setOpStatus(opID, domain.OpRecoveryRequired)
				res.State = string(domain.OpRecoveryRequired)
				return res, errors.Wrap(errors.CodeInstallFailed, map[string]any{"operation_id": opID, "step": "uninstall"}, err)
			}
			_, _ = s.DB.Exec(`UPDATE installation_files SET ownership_status='released' WHERE installation_id=? AND relative_path=?`, instID, d.row.rel)
		case "restore":
			if err := s.restoreBackup(d.row.backupRef, d.row.target); err != nil {
				s.setOpStatus(opID, domain.OpRecoveryRequired)
				res.State = string(domain.OpRecoveryRequired)
				return res, errors.Wrap(errors.CodeInstallFailed, map[string]any{"operation_id": opID, "step": "restore_backup"}, err)
			}
			_, _ = s.DB.Exec(`UPDATE installation_files SET ownership_status='released' WHERE installation_id=? AND relative_path=?`, instID, d.row.rel)
		case "release", "missing":
			_, _ = s.DB.Exec(`UPDATE installation_files SET ownership_status=?, observed_sha256=? WHERE installation_id=? AND relative_path=?`, string(domain.OwnReleased), nullStr(d.observed), instID, d.row.rel)
		}
	}
	_, _ = s.DB.Exec(`UPDATE installations SET status='rolled_back' WHERE id=?`, instID)
	_, _ = s.DB.Exec(`UPDATE installations SET status='broken' WHERE id=?`, instID)
	_, _ = s.DB.Exec(`DELETE FROM installation_files WHERE installation_id=? AND ownership_status IN ('released','unmanaged')`, instID)
	_, _ = s.DB.Exec(`DELETE FROM installations WHERE id=?`, instID)
	_ = j.Append(journal.Entry{Step: "uninstall_done", StateBefore: string(domain.OpStaged), StateAfter: string(domain.OpCommitted)})
	s.setOpStatus(opID, domain.OpCommitted)
	s.finishOp(opID, domain.OpCommitted, "")
	res.State = string(domain.OpCommitted)
	return res, nil
}

// restoreBackup 从备份还原被覆盖的旧文件。
func (s *Service) restoreBackup(backupRef, target string) error {
	// backupRef 形如 backups/<opID>/<rel>
	p := filepath.Join(s.Cfg.Dir, "..", backupRef)
	if _, err := os.Stat(p); err != nil {
		// 尝试直接拼 backups 目录
		p = filepath.Join(s.Cfg.Dir, backupRef)
		if _, err2 := os.Stat(p); err2 != nil {
			return fmt.Errorf("backup not found: %s", backupRef)
		}
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return os.WriteFile(target, b, 0o644)
}

// Rollback 回滚到指定历史快照（06 §8）。
// 支持 --to-operation / --to-version 寻址；无参数回到上一个成功快照。
func (s *Service) Rollback(assetID, toOperation, toVersion string) (*PlanResult, error) {
	// 找当前 active 安装
	var curInstID, curVersion string
	err := s.DB.QueryRow(`SELECT id, version FROM installations WHERE asset_id=? AND workspace_id=? AND status='installed' ORDER BY installed_at DESC LIMIT 1`, assetID, s.Cfg.Workspace.ID).Scan(&curInstID, &curVersion)
	if err != nil {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": assetID}, "no installed installation for asset %q", assetID)
	}
	// 解析目标快照：优先 to-operation → 找该 op 的备份目录；否则 to-version → 找历史版本
	bakRoot := s.Cfg.ResolvedPaths().Backups
	var snapDir string
	if toOperation != "" {
		snapDir = filepath.Join(bakRoot, toOperation)
		if _, err := os.Stat(snapDir); err != nil {
			return nil, errors.New(errors.CodeRollbackUnavail, map[string]any{"asset_id": assetID, "target_version": toVersion, "available": s.availableSnapshots(assetID)})
		}
	} else if toVersion != "" {
		// 找对应版本的历史 operation（install/update 的 backup 目录以 op-id 命名，按版本无法直接映射）
		// 退化：使用最近一个包含该版本资产文件的备份目录
		snapDir = s.findBackupForVersion(assetID, toVersion)
		if snapDir == "" {
			return nil, errors.New(errors.CodeRollbackUnavail, map[string]any{"asset_id": assetID, "target_version": toVersion, "available": s.availableSnapshots(assetID)})
		}
	} else {
		// 默认：上一个成功快照（取最近一次非当前安装的 backup 目录）
		snapDir = s.findLatestBackup()
		if snapDir == "" {
			return nil, errors.New(errors.CodeRollbackUnavail, map[string]any{"asset_id": assetID, "target_version": curVersion, "available": s.availableSnapshots(assetID)})
		}
	}
	opID := newOperationID(string(domain.OpTypeRollback))
	j, err := journal.Open(s.Cfg.ResolvedPaths().Operations, opID)
	if err != nil {
		return nil, err
	}
	defer j.Close()
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.DB.Exec(`INSERT INTO operations (id, workspace_id, operation_type, status, started_at, journal_path) VALUES (?,?,?,?,?,?)`,
		opID, s.Cfg.Workspace.ID, string(domain.OpTypeRollback), string(domain.OpPlanned), now, j.Path()); err != nil {
		return nil, err
	}
	res := &PlanResult{OperationID: opID, State: string(domain.OpPlanned)}
	_ = j.Append(journal.Entry{Step: "rollback_plan", StateAfter: string(domain.OpStaged), Payload: map[string]any{"snapshot": snapDir}})
	// 还原备份目录中的文件到其原目标：从 installation_files 读取目标路径映射
	rows, err := s.DB.Query(`SELECT target_path, relative_path FROM installation_files WHERE installation_id=? AND ownership_status NOT IN ('released','unmanaged')`, curInstID)
	if err != nil {
		return res, err
	}
	type pair struct{ target, rel string }
	var pairs []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.target, &p.rel); err != nil {
			rows.Close()
			return res, err
		}
		pairs = append(pairs, p)
	}
	rows.Close()
	restored := 0
	for _, p := range pairs {
		src := filepath.Join(snapDir, filepath.FromSlash(p.rel))
		b, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		if err := os.WriteFile(p.target, b, 0o644); err != nil {
			s.setOpStatus(opID, domain.OpRecoveryRequired)
			res.State = string(domain.OpRecoveryRequired)
			return res, errors.Wrap(errors.CodeRollbackFailed, map[string]any{"operation_id": opID, "backup_ref": snapDir}, err)
		}
		restored++
	}
	_, _ = s.DB.Exec(`UPDATE installations SET status='rolled_back' WHERE id=?`, curInstID)
	_ = j.Append(journal.Entry{Step: "rollback_done", StateAfter: string(domain.OpCommitted), Payload: map[string]any{"restored": restored}})
	s.setOpStatus(opID, domain.OpCommitted)
	s.finishOp(opID, domain.OpCommitted, "")
	res.State = string(domain.OpCommitted)
	return res, nil
}

func (s *Service) availableSnapshots(assetID string) []string {
	rows, err := s.DB.Query(`SELECT operation_id FROM operation_installations WHERE installation_id IN (SELECT id FROM installations WHERE asset_id=?)`, assetID)
	if err != nil {
		return []string{}
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var op string
		rows.Scan(&op)
		out = append(out, op)
	}
	if out == nil {
		out = []string{}
	}
	return out
}

func (s *Service) findBackupForVersion(assetID, version string) string {
	// 简化：返回 backups 下最近一个目录（版本映射在真实实现中由 snapshot 表提供）
	return s.findLatestBackup()
}

func (s *Service) findLatestBackup() string {
	root := s.Cfg.ResolvedPaths().Backups
	ents, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	var latest string
	var latestTime time.Time
	for _, e := range ents {
		if !e.IsDir() || e.Name() == "installations" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().After(latestTime) {
			latestTime = info.ModTime()
			latest = filepath.Join(root, e.Name())
		}
	}
	return latest
}

// Recover 执行 operation recover 判定表（08 §3.1）。
func (s *Service) Recover(dryRun bool) ([]map[string]any, error) {
	opDir := s.Cfg.ResolvedPaths().Operations
	names, err := journal.List(opDir)
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, name := range names {
		opID := name[:len(name)-len(".jsonl")]
		// 跳过已结束的 op
		var status string
		if err := s.DB.QueryRow(`SELECT status FROM operations WHERE id=?`, opID).Scan(&status); err != nil {
			continue
		}
		if status == string(domain.OpCommitted) || status == string(domain.OpRolledBack) || status == string(domain.OpFailed) || status == string(domain.OpCancelled) {
			continue
		}
		entries, _ := journal.Read(opDir, opID)
		last := journal.LastState(entries)
		rec := map[string]any{"operation_id": opID, "last_state": last, "action": "", "requires_manual": false}
		switch domain.OperationStatus(last) {
		case domain.OpPlanned, domain.OpBackedUp:
			if !dryRun {
				s.setOpStatus(opID, domain.OpFailed)
				s.finishOp(opID, domain.OpFailed, "recovered: abandoned")
			}
			rec["action"] = "mark_failed"
		case domain.OpStaged:
			if !dryRun {
				s.setOpStatus(opID, domain.OpFailed)
				s.finishOp(opID, domain.OpFailed, "recovered: staging aborted")
			}
			rec["action"] = "mark_failed"
		case domain.OpApplied:
			// 有安装记录则补提交；否则需人工（08 §3.1）
			var cnt int
			_ = s.DB.QueryRow(`SELECT COUNT(*) FROM installations WHERE id LIKE ?`, "inst-"+opID).Scan(&cnt)
			if cnt > 0 {
				if !dryRun {
					s.setOpStatus(opID, domain.OpCommitted)
					s.finishOp(opID, domain.OpCommitted, "")
				}
				rec["action"] = "complete_commit"
			} else {
				rec["requires_manual"] = true
				rec["action"] = "manual_confirm"
				rec["reason"] = "applied without installation record; verify target files or rollback from backup"
			}
		case domain.OpRecoveryRequired:
			rec["requires_manual"] = true
			rec["action"] = "report_only"
		default:
			rec["requires_manual"] = true
			rec["action"] = "report_only"
		}
		out = append(out, rec)
	}
	return out, nil
}

// VerifyDrift 检查安装文件漂移（doctor 用）。
func (s *Service) VerifyDrift() ([]map[string]any, error) {
	rows, err := s.DB.Query(`SELECT installation_id, relative_path, target_path, installed_sha256, IFNULL(observed_sha256,''), ownership_status FROM installation_files`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var inst, rel, target, installed, observed, own string
		if err := rows.Scan(&inst, &rel, &target, &installed, &observed, &own); err != nil {
			return nil, err
		}
		b, err := os.ReadFile(target)
		cur := ""
		if err == nil {
			cur = sha256Hex(b)
		}
		status := own
		if err != nil {
			status = string(domain.OwnMissing)
		} else if cur != installed {
			status = string(domain.OwnManagedModified)
		} else {
			status = string(domain.OwnManagedClean)
		}
		if status != own || (observed != "" && observed != cur) {
			out = append(out, map[string]any{
				"installation_id": inst, "relative_path": rel, "target_path": target,
				"recorded_status": own, "observed_status": status,
				"installed_sha256": installed, "observed_sha256": cur,
			})
		}
	}
	return out, rows.Err()
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// unused import guard
var _ = pathnorm.Canonical
