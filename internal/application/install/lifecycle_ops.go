package install

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/errors"
	"agenthub.dev/agenthub/internal/infrastructure/journal"
	"agenthub.dev/agenthub/internal/infrastructure/pathnorm"
)

// InstallationView 是安装记录视图。
type InstallationView struct {
	ID          string `json:"id"`
	AssetID     string `json:"asset_id"`
	SourceID    string `json:"source_id"`
	Version     string `json:"version"`
	Revision    string `json:"revision"`
	TargetAgent string `json:"target_agent"`
	Scope       string `json:"scope"`
	ProjectID   string `json:"project_id,omitempty"`
	TargetPath  string `json:"target_path"`
	Status      string `json:"status"`
	InstalledAt string `json:"installed_at"`
	FileCount   int    `json:"file_count"`
	// Snapshots 仅 installation info 填充：可回滚快照与可用性标注（06 §8）。
	Snapshots []SnapshotView `json:"snapshots,omitempty"`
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
//
// 安全检查（漂移判定）在建 Operation 之前完成：被安全策略拒绝时直接返回 SECURITY_BLOCKED，
// 不留下 status=planned 的残留 Operation。
func (s *Service) Uninstall(assetID string, confirm bool) (*PlanResult, error) {
	// 找该资产的 installed 安装
	var instID, targetPath string
	err := s.DB.QueryRow(`SELECT id, target_path FROM installations WHERE asset_id=? AND workspace_id=? AND status='installed' ORDER BY installed_at DESC, rowid DESC LIMIT 1`, assetID, s.Cfg.Workspace.ID).Scan(&instID, &targetPath)
	if err != nil {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": assetID}, "no installed installation for asset %q", assetID)
	}
	opID := newOperationID(string(domain.OpTypeUninstall))
	lockRelease, lerr := s.acquireLocks([]string{targetPath}, opID)
	if lerr != nil {
		return nil, lerr
	}
	defer lockRelease()

	// 查文件清单（只读）
	rows, err := s.DB.Query(`SELECT relative_path, target_path, installed_sha256, write_mode, IFNULL(backup_ref,''), ownership_status FROM installation_files WHERE installation_id=?`, instID)
	if err != nil {
		return nil, err
	}
	type fileRow struct{ rel, target, installedHash, writeMode, backupRef, own string }
	var files []fileRow
	for rows.Next() {
		var f fileRow
		if err := rows.Scan(&f.rel, &f.target, &f.installedHash, &f.writeMode, &f.backupRef, &f.own); err != nil {
			rows.Close()
			return nil, err
		}
		files = append(files, f)
	}
	rows.Close()

	// 漂移检测 + 策略判定（写操作前完成，避免半途拒绝/残留未完成 Operation）
	type decision struct {
		row      fileRow
		action   string // delete | restore | release
		observed string
	}
	var decisions []decision
	for _, f := range files {
		if f.own == string(domain.OwnReleased) || f.own == string(domain.OwnUnmanaged) {
			decisions = append(decisions, decision{f, "release", ""})
			continue
		}
		cur, rerr := os.ReadFile(f.target)
		if rerr != nil {
			if os.IsNotExist(rerr) {
				decisions = append(decisions, decision{f, "missing", ""})
				continue
			}
			return nil, rerr
		}
		observed := sha256Hex(cur)
		if observed != f.installedHash {
			// managed_modified：默认拒绝（06 §6）；拒绝时不创建 Operation
			if !confirm {
				_, _ = s.DB.Exec(`UPDATE installation_files SET ownership_status='managed_modified', observed_sha256=? WHERE installation_id=? AND relative_path=?`, observed, instID, f.rel)
				return nil, errors.New(errors.CodeSecurityBlocked, map[string]any{"policy": "modified_file_protection", "source_id": instID})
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

	// 决策完成后再落库 Operation 与 journal
	j, err := journal.Open(s.Cfg.ResolvedPaths().Operations, opID)
	if err != nil {
		return nil, err
	}
	defer j.Close()
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.DB.Exec(`INSERT INTO operations (id, workspace_id, operation_type, status, started_at, input_snapshot, journal_path) VALUES (?,?,?,?,?,?,?)`,
		opID, s.Cfg.Workspace.ID, string(domain.OpTypeUninstall), string(domain.OpPlanned), now,
		mustJSON(map[string]any{"asset_id": assetID, "target_path": targetPath}), j.Path()); err != nil {
		return nil, err
	}
	res := &PlanResult{OperationID: opID, State: string(domain.OpPlanned)}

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
				s.setOpStatus(opID, domain.OpRecoveryRequired)
				res.State = string(domain.OpRecoveryRequired)
				return res, errors.Wrap(errors.CodeInstallFailed, map[string]any{"operation_id": opID, "step": "uninstall"}, err)
			}
			pruneEmptyDirs(d.row.target, targetPath)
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
	// 清理本安装的边车（file_tree 边车位于安装文件公共目录；只删属于本 installation 的边车）
	targets := make([]string, 0, len(files))
	for _, f := range files {
		targets = append(targets, f.target)
	}
	sidecarPath := SidecarPathForFiles(targetPath, targets)
	removeSidecarForInstallation(sidecarPath, instID)
	// 边车删除后再清理空的资产目录（止于其父级技能根，不删技能根）
	pruneEmptyDirs(sidecarPath, filepath.Dir(targetPath))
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

// removeSidecarForInstallation 删除属于指定 installation 的边车文件（先解除只读属性；内容不属于本安装则保留）。
func removeSidecarForInstallation(sidecarPath, instID string) {
	b, err := os.ReadFile(sidecarPath)
	if err != nil {
		return
	}
	var m map[string]any
	if json.Unmarshal(b, &m) == nil {
		if id, _ := m["installation_id"].(string); id != "" && id != instID {
			return
		}
	}
	_ = os.Chmod(sidecarPath, 0o644)
	_ = os.Remove(sidecarPath)
}

// restoreBackup 从备份还原被覆盖的旧文件（新 ops/<op>/<rel> 与旧 backups/<op>/<rel> 均兼容）。
func (s *Service) restoreBackup(backupRef, target string) error {
	p, rerr := s.resolveBackupRef(backupRef)
	if rerr != nil {
		return rerr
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
//
// 寻址语义：
//   - --to-operation <op>：回到该操作提交完成后的目标状态（从不可变快照清单取版本与 revision；
//     历史无清单时从 operations.input_snapshot 的 Plan 还原）；
//   - --to-version <ver> ：回到该资产曾安装过的指定版本快照；
//   - 缺省               ：回到当前安装之前的上一个成功快照（排除当前 version+revision）。
//
// 执行复用 Update 引擎：按目标 Git commit 物化完整文件集（含新增/删除文件差异），
// 备份当前被覆盖/删除文件、同卷 staging、post-validate、更新既有 Installation（保持 installed 状态）
// 并重写边车与快照清单。回滚前检查漂移；当前托管文件被修改且未传 confirm → SECURITY_BLOCKED。
// 目标快照不可物化（如 Git 对象已不存在）→ ROLLBACK_SNAPSHOT_UNAVAILABLE 并列出可用快照。
func (s *Service) Rollback(assetID, toOperation, toVersion string, confirm bool) (*PlanResult, error) {
	cur, err := s.ActiveInstallation(assetID)
	if err != nil {
		return nil, err
	}
	var placement string
	if err := s.DB.QueryRow(`SELECT placement FROM installations WHERE id=?`, cur.ID).Scan(&placement); err != nil {
		return nil, err
	}
	if placement != string(domain.PlacementFileTree) {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": assetID}, "asset %q is not a file_tree installation", assetID)
	}
	targetRoot, err := pathnorm.Canonical(cur.TargetPath)
	if err != nil {
		return nil, errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "target", "value": cur.TargetPath})
	}
	snaps := listAssetSnapshots(s.Cfg.ResolvedPaths().Backups, s.Cfg.Workspace.ID, assetID, cur.TargetPath)
	available := func() []string {
		ids := make([]string, 0, len(snaps))
		for _, sn := range snaps {
			ids = append(ids, sn.OperationID)
		}
		return ids
	}
	unavail := func() error {
		return errors.New(errors.CodeRollbackUnavail, map[string]any{
			"asset_id": assetID, "target_version": toVersion, "to_operation": toOperation, "available": available(),
		})
	}
	var target *SnapshotManifest
	switch {
	case strings.TrimSpace(toOperation) != "":
		for _, sn := range snaps {
			if sn.OperationID == toOperation {
				target = sn
				break
			}
		}
		if target == nil {
			target = s.snapshotFromOperation(assetID, toOperation)
		}
		if target == nil {
			return nil, unavail()
		}
	case strings.TrimSpace(toVersion) != "":
		for _, sn := range snaps {
			if sn.Version == toVersion {
				target = sn
				break
			}
		}
		if target == nil {
			return nil, unavail()
		}
	default:
		for _, sn := range snaps {
			if sn.Version == cur.Version && sn.Revision == cur.Revision {
				continue // 跳过当前态，回到上一个成功快照
			}
			target = sn
			break
		}
		if target == nil {
			return nil, unavail()
		}
	}
	if target.Version == cur.Version && target.Revision == cur.Revision {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "version", "value": target.Version},
			"asset %q is already at version %s", assetID, target.Version)
	}
	if target.RevisionKind == "" {
		target.RevisionKind = string(domain.RevGitCommit)
	}

	// 当前文件清单
	rows, qerr := s.DB.Query(`SELECT relative_path, target_path, installed_sha256, write_mode, IFNULL(backup_ref,''), ownership_status
		FROM installation_files WHERE installation_id=?`, cur.ID)
	if qerr != nil {
		return nil, qerr
	}
	oldByTarget := map[string]oldFileRow{}
	var oldRows []oldFileRow
	for rows.Next() {
		var f oldFileRow
		if err := rows.Scan(&f.rel, &f.target, &f.installed, &f.writeMode, &f.backupRef, &f.own); err != nil {
			rows.Close()
			return nil, err
		}
		oldRows = append(oldRows, f)
		oldByTarget[mustCasefold(f.target)] = f
	}
	rows.Close()

	// 漂移检查（06 §8）
	var drift []string
	for _, f := range oldRows {
		if f.own == string(domain.OwnReleased) || f.own == string(domain.OwnUnmanaged) {
			continue
		}
		b, rerr := os.ReadFile(f.target)
		if rerr != nil {
			continue // missing 不算漂移
		}
		if sha256Hex(b) != f.installed {
			drift = append(drift, f.rel)
		}
	}
	if len(drift) > 0 && !confirm {
		return nil, errors.New(errors.CodeSecurityBlocked, map[string]any{"policy": "modified_file_protection", "source_id": cur.ID})
	}

	// 从来源仓库目标 commit 物化完整文件集
	mFiles, cleanup, merr := s.materializeVersionFiles(cur.SourceID, assetID, target.Version, target.Revision, targetRoot)
	if merr != nil {
		return nil, errors.New(errors.CodeRollbackUnavail, map[string]any{
			"asset_id": assetID, "target_version": target.Version, "to_operation": toOperation,
			"available": available(), "reason": merr.Error(),
		})
	}
	defer cleanup()

	newFiles := make([]FileSpec, 0, len(mFiles))
	seen := map[string]string{}
	changed, added, removedRel := []string{}, []string{}, []string{}
	for _, f := range mFiles {
		tp, cerr := pathnorm.Canonical(filepath.Join(targetRoot, f.RelPath))
		if cerr != nil || !pathnorm.Contains(targetRoot, tp) {
			return nil, errors.New(errors.CodePathEscapeDetected, map[string]any{"target_path": f.TargetPath, "allowed_root": targetRoot})
		}
		if msg := pathnorm.ValidateLexical(tp); msg != "" {
			return nil, errors.Newf(errors.CodePathEscapeDetected, map[string]any{"target_path": tp, "allowed_root": targetRoot}, "invalid target path: %s", msg)
		}
		cf := mustCasefold(tp)
		if prev, ok := seen[cf]; ok {
			return nil, errors.New(errors.CodePathCasefoldCollision, map[string]any{"paths": []string{prev, tp}})
		}
		seen[cf] = tp
		if owner, oerr := s.targetOwner(tp, assetID, cur.SourceID); oerr == nil && owner != "" && owner != cur.ID {
			return nil, errors.New(errors.CodeTargetOwnedByOther, map[string]any{"target_path": tp, "owner_installation_id": owner})
		}
		f.TargetPath = tp
		old, inOld := oldByTarget[cf]
		if inOld {
			f.WriteMode = old.writeMode
			src, rerr := os.ReadFile(f.SourcePath)
			if rerr != nil {
				return nil, rerr
			}
			if sha256Hex(src) != old.installed {
				changed = append(changed, filepath.ToSlash(f.RelPath))
			}
		} else {
			if _, serr := os.Stat(tp); serr == nil {
				f.WriteMode = string(domain.WriteOverwritten)
			} else {
				f.WriteMode = string(domain.WriteCreated)
			}
			added = append(added, filepath.ToSlash(f.RelPath))
		}
		newFiles = append(newFiles, f)
	}
	var removed []oldFileRow
	for _, f := range oldRows {
		if f.own == string(domain.OwnReleased) || f.own == string(domain.OwnUnmanaged) {
			continue
		}
		if _, ok := seen[mustCasefold(f.target)]; !ok {
			removed = append(removed, f)
			removedRel = append(removedRel, f.rel)
		}
	}

	res := &UpdateResult{
		AssetID: assetID, FromVersion: cur.Version, ToVersion: target.Version,
		FromRevision: cur.Revision, ToRevision: target.Revision,
		InstallationID: cur.ID, Changed: changed, Added: added, Removed: removedRel,
		Drift: drift, Warnings: s.compatWarnings(cur.SourceID),
	}
	ures, uerr := s.executeUpdate(res, cur, newFiles, removed, oldByTarget, targetRoot, cur.SourceID,
		target.Version, target.Revision, target.RevisionKind, target.ContentHash,
		UpdateOptions{AssetID: assetID, SourceID: cur.SourceID, Confirm: confirm}, string(domain.OpTypeRollback))
	if uerr != nil {
		return nil, uerr
	}
	out := &PlanResult{OperationID: ures.OperationID, InstallationID: cur.ID, State: ures.State}
	if out.State == "" {
		out.State = string(domain.OpCommitted)
	}
	return out, nil
}

// VerifyDrift 检查安装文件漂移（doctor 用）。
func (s *Service) VerifyDrift() ([]map[string]any, error) {
	rows, err := s.DB.Query(`SELECT f.installation_id, f.relative_path, f.target_path, f.installed_sha256, IFNULL(f.observed_sha256,''), f.ownership_status, f.file_type, IFNULL(i.target_agent,'')
		FROM installation_files f LEFT JOIN installations i ON i.id = f.installation_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var inst, rel, target, installed, observed, own, fileType, targetAgent string
		if err := rows.Scan(&inst, &rel, &target, &installed, &observed, &own, &fileType, &targetAgent); err != nil {
			return nil, err
		}
		var cur string
		missing := false
		if fileType == "config_entry" {
			// config_merge 条目的 installed_sha256 是托管键（command/args/env）规范化 JSON 的哈希，
			// 不是整份配置文件的哈希；漂移检查必须按平台格式读回条目后比较托管键哈希。
			if _, rerr := os.ReadFile(target); rerr != nil {
				missing = true
			} else {
				spec := specForAgent(targetAgent)
				if doc, _, perr := readConfigDoc(target, spec.Format); perr == nil {
					server := strings.TrimPrefix(rel, spec.Section+".")
					if entry, ok := getMCPServer(doc, spec.Section, server); ok {
						cur = hashManagedValue(entry)
					}
				}
			}
		} else {
			if b, rerr := os.ReadFile(target); rerr != nil {
				missing = true
			} else {
				cur = sha256Hex(b)
			}
		}
		status := own
		if missing {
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
