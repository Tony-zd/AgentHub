package install

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/errors"
	"agenthub.dev/agenthub/internal/infrastructure/journal"
	"agenthub.dev/agenthub/internal/infrastructure/lockfile"
	"agenthub.dev/agenthub/internal/infrastructure/pathnorm"
)

// ActiveInstallation 返回资产当前处于 installed 状态的安装（用于 update / uninstall 寻址）。
func (s *Service) ActiveInstallation(assetID string) (*InstallationView, error) {
	var v InstallationView
	err := s.DB.QueryRow(`SELECT id, asset_id, source_id, version, revision, target_agent, scope,
			IFNULL(project_id,''), target_path, status, installed_at
		FROM installations WHERE asset_id=? AND workspace_id=? AND status='installed'
		ORDER BY installed_at DESC, rowid DESC LIMIT 1`, assetID, s.Cfg.Workspace.ID).
		Scan(&v.ID, &v.AssetID, &v.SourceID, &v.Version, &v.Revision, &v.TargetAgent, &v.Scope, &v.ProjectID, &v.TargetPath, &v.Status, &v.InstalledAt)
	if err != nil {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": assetID},
			"no installed installation for asset %q", assetID)
	}
	return &v, nil
}

// UpdateOptions 是 asset update 入参（06 §7）。
type UpdateOptions struct {
	AssetID  string
	SourceID string
	Version  string // 空 = 该来源当前最新版本
	Files    []FileSpec
	DryRun   bool
	Confirm  bool // 允许覆盖用户已修改的托管文件（06 §7 漂移检查）
}

// UpdateResult 是 update 结果视图。
type UpdateResult struct {
	AssetID        string   `json:"asset_id"`
	FromVersion    string   `json:"from_version"`
	ToVersion      string   `json:"to_version"`
	FromRevision   string   `json:"from_revision"`
	ToRevision     string   `json:"to_revision"`
	InstallationID string   `json:"installation_id,omitempty"`
	OperationID    string   `json:"operation_id,omitempty"`
	State          string   `json:"state"`
	Changed        []string `json:"changed"`
	Added          []string `json:"added"`
	Removed        []string `json:"removed"`
	Drift          []string `json:"drift"`
	Warnings       []string `json:"warnings"`
	DryRun         bool     `json:"dry_run"`
}

type oldFileRow struct {
	rel, target, installed, writeMode, backupRef, own string
}

// Update 把已安装资产升级到目标版本（06 §7）：
//  1. 漂移检查（托管文件被用户修改 → 需 --confirm，否则 SECURITY_BLOCKED）；
//  2. 计算新旧文件差异（changed / added / removed）；
//  3. 备份将被覆盖/删除的旧文件；
//  4. 同卷 staging → apply → post-validate；
//  5. 更新 Installation/InstallationFile（保留原 write_mode/backup_ref 语义）并重写边车文件；
//  6. 失败时恢复旧文件与旧 Installation 状态。
func (s *Service) Update(opt UpdateOptions) (*UpdateResult, error) {
	cur, err := s.ActiveInstallation(opt.AssetID)
	if err != nil {
		return nil, err
	}
	sourceID := opt.SourceID
	if sourceID == "" {
		sourceID = cur.SourceID
	}
	if err := s.checkTrustForWrite(sourceID); err != nil {
		return nil, err
	}
	_, newVer, newRev, newKind, newHash, err := s.resolveVersion(Options{SourceID: sourceID, AssetID: opt.AssetID, Version: opt.Version})
	if err != nil {
		return nil, err
	}
	res := &UpdateResult{
		AssetID: opt.AssetID, FromVersion: cur.Version, ToVersion: newVer,
		FromRevision: cur.Revision, ToRevision: newRev,
		InstallationID: cur.ID, DryRun: opt.DryRun,
		Changed: []string{}, Added: []string{}, Removed: []string{}, Drift: []string{},
		Warnings: s.compatWarnings(sourceID),
	}

	// 目标根：沿用现有安装的 target_path（不允许静默改根）
	targetRoot, err := pathnorm.Canonical(cur.TargetPath)
	if err != nil {
		return nil, errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "target", "value": cur.TargetPath})
	}

	// 读现有文件清单
	rows, err := s.DB.Query(`SELECT relative_path, target_path, installed_sha256, write_mode, IFNULL(backup_ref,''), ownership_status
		FROM installation_files WHERE installation_id=?`, cur.ID)
	if err != nil {
		return nil, err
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
		cf, _ := pathnorm.Casefold(f.target)
		oldByTarget[cf] = f
	}
	rows.Close()

	// 1) 漂移检查（06 §7）
	for _, f := range oldRows {
		if f.own == string(domain.OwnReleased) || f.own == string(domain.OwnUnmanaged) {
			continue
		}
		b, err := os.ReadFile(f.target)
		if err != nil {
			continue // missing：不视为漂移
		}
		if sha256Hex(b) != f.installed {
			res.Drift = append(res.Drift, f.rel)
		}
	}
	if len(res.Drift) > 0 && !opt.Confirm {
		return res, errors.New(errors.CodeSecurityBlocked, map[string]any{"policy": "modified_file_protection", "source_id": cur.ID})
	}

	// 已是最新（同 version 同 revision）→ 无操作
	if newVer == cur.Version && newRev == cur.Revision {
		res.State = "up_to_date"
		return res, nil
	}

	// 2) 准备新文件清单（规范化 + 折叠冲突 + 写模式继承）
	newFiles := make([]FileSpec, 0, len(opt.Files))
	seen := map[string]string{}
	for _, f := range opt.Files {
		tp, cerr := pathnorm.Canonical(filepath.Join(targetRoot, f.RelPath))
		if cerr != nil || !pathnorm.Contains(targetRoot, tp) {
			return nil, errors.New(errors.CodePathEscapeDetected, map[string]any{"target_path": f.TargetPath, "allowed_root": targetRoot})
		}
		if msg := pathnorm.ValidateLexical(tp); msg != "" {
			return nil, errors.Newf(errors.CodePathEscapeDetected, map[string]any{"target_path": tp, "allowed_root": targetRoot}, "invalid target path: %s", msg)
		}
		cf, _ := pathnorm.Casefold(tp)
		if prev, ok := seen[cf]; ok {
			return nil, errors.New(errors.CodePathCasefoldCollision, map[string]any{"paths": []string{prev, tp}})
		}
		seen[cf] = tp
		// 同路径被其他 Installation 占用（硬冲突）
		if owner, oerr := s.targetOwner(tp, opt.AssetID, sourceID); oerr == nil && owner != "" && owner != cur.ID {
			return nil, errors.New(errors.CodeTargetOwnedByOther, map[string]any{"target_path": tp, "owner_installation_id": owner})
		}
		f.TargetPath = tp
		// 写模式继承：旧记录存在则保留原语义（created 仍为 created），否则按磁盘现状判定
		if old, ok := oldByTarget[cf]; ok {
			f.WriteMode = old.writeMode
		} else if _, serr := os.Stat(tp); serr == nil {
			f.WriteMode = string(domain.WriteOverwritten)
		} else {
			f.WriteMode = string(domain.WriteCreated)
		}
		// 差异分析
		old, inOld := oldByTarget[cf]
		if !inOld {
			res.Added = append(res.Added, filepath.ToSlash(f.RelPath))
		} else {
			src, rerr := os.ReadFile(f.SourcePath)
			if rerr != nil {
				return nil, rerr
			}
			if sha256Hex(src) != old.installed {
				res.Changed = append(res.Changed, filepath.ToSlash(f.RelPath))
			}
		}
		newFiles = append(newFiles, f)
	}
	// removed：旧记录中不在新清单里的（跳过 released/unmanaged）
	var removed []oldFileRow
	for _, f := range oldRows {
		if f.own == string(domain.OwnReleased) || f.own == string(domain.OwnUnmanaged) {
			continue
		}
		cf, _ := pathnorm.Casefold(f.target)
		if _, ok := seen[cf]; !ok {
			removed = append(removed, f)
			res.Removed = append(res.Removed, f.rel)
		}
	}

	if opt.DryRun {
		res.State = "planned"
		return res, nil
	}

	// 3-6) 事务执行（与 install 相同的 10 阶段，commit 改为更新既有 Installation）
	return s.executeUpdate(res, cur, newFiles, removed, oldByTarget, targetRoot, sourceID, newVer, newRev, newKind, newHash, opt, string(domain.OpTypeUpdate))
}

// executeUpdate 是 update 与 rollback 共用的版本切换执行引擎：
// 备份当前被覆盖/删除文件 → 同卷 staging → apply（含幂等键）→ post-validate → 更新既有 Installation（保持 active）。
// opType 决定 Operation 类型（update | rollback）。
func (s *Service) executeUpdate(res *UpdateResult, cur *InstallationView, files []FileSpec, removed []oldFileRow,
	oldByTarget map[string]oldFileRow, targetRoot, sourceID, newVer, newRev, newKind, newHash string, opt UpdateOptions, opType string) (*UpdateResult, error) {

	opID := newOperationID(opType)
	res.OperationID = opID
	// 跨进程写互斥（06 §10）：按目标根加 OS 句柄锁，进程退出由内核释放
	lockRelease, lerr := s.acquireLocks([]string{targetRoot}, opID)
	if lerr != nil {
		return res, lerr
	}
	defer lockRelease()
	j, err := journal.Open(s.Cfg.ResolvedPaths().Operations, opID)
	if err != nil {
		return res, err
	}
	defer j.Close()
	ws := s.Cfg.Workspace.ID
	now := time.Now().UTC().Format(time.RFC3339)

	plan := &Plan{
		OperationID: opID, OperationType: opType,
		SourceID: sourceID, AssetID: res.AssetID,
		Version: newVer, Revision: newRev, RevisionKind: newKind, ContentHash: newHash,
		TargetAgent: cur.TargetAgent, Scope: cur.Scope, ProjectID: cur.ProjectID, TargetPath: targetRoot,
		Files: files, Warnings: res.Warnings, DryRun: false,
	}
	if _, err := s.DB.Exec(`INSERT INTO operations (id, workspace_id, operation_type, status, started_at, input_snapshot, journal_path)
		VALUES (?,?,?,?,?,?,?)`, opID, ws, opType, string(domain.OpPlanned), now, mustJSON(plan), j.Path()); err != nil {
		return res, err
	}
	if err := j.Append(journal.Entry{Step: "plan", StateAfter: string(domain.OpPlanned), Payload: map[string]any{
		"asset_id": res.AssetID, "from": res.FromVersion, "to": res.ToVersion, "target": targetRoot}}); err != nil {
		return res, err
	}
	res.State = string(domain.OpPlanned)
	// 标记 Installation 为 updating（02 §4.3）
	s.setInstStatus(cur.ID, domain.InstUpdating)

	// 4) Backup：备份将被覆盖的新文件目标 + 将被删除的旧文件（新布局 backups/ops/<opID>/）
	bakDir := s.opsBackupDir(opID)
	if err := os.MkdirAll(bakDir, 0o755); err != nil {
		s.revertUpdateInst(cur.ID)
		return res, err
	}
	backedUp := map[string]bool{} // 备份过的 target（casefold）
	backupOne := func(rel, target string) {
		if b, rerr := os.ReadFile(target); rerr == nil {
			dst := filepath.Join(bakDir, filepath.FromSlash(filepath.ToSlash(rel)))
			_ = os.MkdirAll(filepath.Dir(dst), 0o755)
			_ = os.WriteFile(dst, b, 0o644)
			cf, _ := pathnorm.Casefold(target)
			backedUp[cf] = true
		}
	}
	for _, f := range files {
		backupOne(f.RelPath, f.TargetPath)
	}
	for _, r := range removed {
		backupOne(r.rel, r.target)
	}
	if err := j.Append(journal.Entry{Step: "backup", StateBefore: string(domain.OpPlanned), StateAfter: string(domain.OpBackedUp),
		Payload: map[string]any{"backup_dir": bakDir, "backed_up": len(backedUp)}}); err != nil {
		s.revertUpdateInst(cur.ID)
		return res, err
	}
	s.setOpStatus(opID, domain.OpBackedUp)
	res.State = string(domain.OpBackedUp)

	// 5-6) Stage + Verify（同卷临时文件）
	staged := map[string]string{}
	for i, f := range files {
		if err := s.stageSameVolume(f, staged, opID, i); err != nil {
			s.rollbackUpdate(cur.ID, opID, j, res, bakDir, backedUp, files, removed, err)
			return res, err
		}
	}
	if err := j.Append(journal.Entry{Step: "stage", StateBefore: string(domain.OpBackedUp), StateAfter: string(domain.OpStaged),
		Payload: map[string]any{"staged_count": len(staged)}}); err != nil {
		s.revertUpdateInst(cur.ID)
		return res, err
	}
	s.setOpStatus(opID, domain.OpStaged)
	res.State = string(domain.OpStaged)

	// 7) Apply
	for _, f := range files {
		key := journal.IdemKey(opID, mustCasefold(f.TargetPath), "")
		if err := j.Append(journal.Entry{Step: "apply:" + filepath.ToSlash(f.RelPath), StateBefore: string(domain.OpStaged),
			StateAfter: string(domain.OpApplied), IdemKey: key, Payload: map[string]any{"target": f.TargetPath}}); err != nil {
			s.rollbackUpdate(cur.ID, opID, j, res, bakDir, backedUp, files, removed, err)
			return res, err
		}
		if err := s.applyOne(f, staged[f.TargetPath]); err != nil {
			s.rollbackUpdate(cur.ID, opID, j, res, bakDir, backedUp, files, removed, err)
			return res, err
		}
	}
	// 7b) 删除新版本中已不存在的旧文件（若原为 overwritten 且有备份，则还原用户原文件）
	for _, r := range removed {
		cf, _ := pathnorm.Casefold(r.target)
		if backedUp[cf] && r.writeMode == string(domain.WriteOverwritten) && r.backupRef != "" {
			if err := s.restoreBackupRef(r.backupRef, r.target); err == nil {
				continue
			}
		}
		if err := os.Remove(r.target); err != nil && !os.IsNotExist(err) {
			s.rollbackUpdate(cur.ID, opID, j, res, bakDir, backedUp, files, removed, err)
			return res, err
		}
		pruneEmptyDirs(r.target, targetRoot)
	}
	if err := j.Append(journal.Entry{Step: "apply_done", StateBefore: string(domain.OpStaged), StateAfter: string(domain.OpApplied)}); err != nil {
		s.revertUpdateInst(cur.ID)
		return res, err
	}
	s.setOpStatus(opID, domain.OpApplied)
	res.State = string(domain.OpApplied)

	// 8) Post-Validate
	if err := s.postValidate(plan); err != nil {
		s.rollbackUpdate(cur.ID, opID, j, res, bakDir, backedUp, files, removed, err)
		return res, err
	}
	// 9) Commit：更新既有 Installation + 替换文件清单 + 重写边车
	if err := s.commitUpdate(cur, plan, opID, oldByTarget, bakDir); err != nil {
		// Commit 失败：保留证据，置 recovery_required，禁止 Cleanup（06 §4）
		s.setOpStatus(opID, domain.OpRecoveryRequired)
		res.State = string(domain.OpRecoveryRequired)
		return res, errors.Wrap(errors.CodeInstallFailed, map[string]any{"operation_id": opID, "step": "commit"}, err)
	}
	if err := j.Append(journal.Entry{Step: "commit", StateBefore: string(domain.OpApplied), StateAfter: string(domain.OpCommitted),
		Payload: map[string]any{"installation_id": cur.ID, "version": newVer}}); err != nil {
		return res, err
	}
	s.setOpStatus(opID, domain.OpCommitted)
	s.finishOp(opID, domain.OpCommitted, "")
	for _, tmp := range staged {
		_ = os.Remove(tmp)
	}
	res.State = string(domain.OpCommitted)
	return res, nil
}

func (s *Service) commitUpdate(cur *InstallationView, plan *Plan, opID string, oldByTarget map[string]oldFileRow, bakDir string) error {
	ws := s.Cfg.Workspace.ID
	now := time.Now().UTC().Format(time.RFC3339)
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var avID string
	if err := tx.QueryRow(`SELECT id FROM asset_versions WHERE source_id=? AND asset_id=? AND version=?`, plan.SourceID, plan.AssetID, plan.Version).Scan(&avID); err != nil {
		return fmt.Errorf("resolve asset_version_id: %w", err)
	}
	if _, err := tx.Exec(`UPDATE installations SET asset_version_id=?, version=?, revision=?, revision_kind=?, commit_sha=?, content_hash=?, status=?, installed_at=?
		WHERE id=?`, avID, plan.Version, plan.Revision, plan.RevisionKind, plan.Revision, plan.ContentHash, string(domain.InstInstalled), now, cur.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM installation_files WHERE installation_id=?`, cur.ID); err != nil {
		return err
	}
	for _, f := range plan.Files {
		src, err := os.ReadFile(f.SourcePath)
		if err != nil {
			return err
		}
		hash := sha256Hex(src)
		cf, _ := pathnorm.Casefold(f.TargetPath)
		writeMode := f.WriteMode
		var bakRef any
		if old, ok := oldByTarget[cf]; ok {
			// 继承旧记录语义：原本 overwritten 的保留原用户文件备份引用
			writeMode = old.writeMode
			if old.backupRef != "" {
				bakRef = old.backupRef
			} else if writeMode == string(domain.WriteOverwritten) {
				bakRef = "ops/" + opID + "/" + filepath.ToSlash(f.RelPath)
			}
		} else if writeMode == string(domain.WriteOverwritten) {
			bakRef = "ops/" + opID + "/" + filepath.ToSlash(f.RelPath)
		}
		if _, err := tx.Exec(`INSERT INTO installation_files
			(installation_id, workspace_id, relative_path, target_path, norm_target_path, installed_sha256, observed_sha256, write_mode, backup_ref, file_type, ownership_status, last_verified_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
			cur.ID, ws, filepath.ToSlash(f.RelPath), f.TargetPath, cf, hash, hash, writeMode, bakRef, "regular", string(domain.OwnManagedClean), now); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// 边车文件重写（06 §12）
	sidecar := map[string]any{
		"installation_id": cur.ID, "asset_id": plan.AssetID, "source_id": plan.SourceID,
		"revision": plan.Revision, "revision_kind": plan.RevisionKind,
		"scope": plan.Scope, "placement": plan.Placement, "target_agent": plan.TargetAgent,
		"files": plan.Files,
	}
	targets := make([]string, 0, len(plan.Files))
	for _, f := range plan.Files {
		targets = append(targets, f.TargetPath)
	}
	if err := writeSidecarFile(SidecarPathForFiles(plan.TargetPath, targets), sidecar); err != nil {
		// 边车失败不回滚已完成更新；doctor 会报 SIDECAR_MISSING
		_ = err
	}
	mirrorDir := filepath.Join(s.Cfg.ResolvedPaths().Backups, "installations")
	_ = os.MkdirAll(mirrorDir, 0o755)
	_ = os.WriteFile(filepath.Join(mirrorDir, cur.ID+".json"), mustJSON(sidecar), 0o644)
	// 不可变安装快照清单（Update 与 Rollback 共用此提交路径）
	_ = writeSnapshotManifest(s.Cfg.ResolvedPaths().Backups, buildSnapshotManifest(ws, cur.ID, opID, plan, oldByTarget))
	return nil
}

// rollbackUpdate 补偿：恢复更新前文件快照，并把 Installation 状态回退为 installed。
func (s *Service) rollbackUpdate(instID, opID string, j *journal.Journal, res *UpdateResult, bakDir string,
	backedUp map[string]bool, files []FileSpec, removed []oldFileRow, cause error) {
	_ = j.Append(journal.Entry{Step: "rollback_start", StateAfter: string(domain.OpRollingBack), Payload: map[string]any{"cause": cause.Error()}})
	s.setOpStatus(opID, domain.OpRollingBack)
	res.State = string(domain.OpRollingBack)
	ok := true
	// 1) 恢复被备份过的目标文件
	for _, f := range files {
		cf, _ := pathnorm.Casefold(f.TargetPath)
		if backedUp[cf] {
			src := filepath.Join(bakDir, filepath.FromSlash(filepath.ToSlash(f.RelPath)))
			if b, err := os.ReadFile(src); err == nil {
				if werr := os.WriteFile(f.TargetPath, b, 0o644); werr != nil {
					ok = false
				}
				continue
			}
		}
		// 新创建的文件：回滚时删除
		if f.WriteMode == string(domain.WriteCreated) {
			if rerr := os.Remove(f.TargetPath); rerr != nil && !os.IsNotExist(rerr) {
				ok = false
			}
		}
	}
	// 2) 恢复被删除的旧文件
	for _, r := range removed {
		src := filepath.Join(bakDir, filepath.FromSlash(filepath.ToSlash(r.rel)))
		if b, err := os.ReadFile(src); err == nil {
			_ = os.MkdirAll(filepath.Dir(r.target), 0o755)
			if werr := os.WriteFile(r.target, b, 0o644); werr != nil {
				ok = false
			}
		} else {
			ok = false
		}
	}
	s.revertUpdateInst(instID)
	if ok {
		s.setOpStatus(opID, domain.OpRolledBack)
		s.finishOp(opID, domain.OpRolledBack, "")
		res.State = string(domain.OpRolledBack)
		_ = j.Append(journal.Entry{Step: "rollback_done", StateAfter: string(domain.OpRolledBack)})
	} else {
		s.setOpStatus(opID, domain.OpRecoveryRequired)
		s.finishOp(opID, domain.OpRecoveryRequired, "")
		res.State = string(domain.OpRecoveryRequired)
		_ = j.Append(journal.Entry{Step: "rollback_failed", StateAfter: string(domain.OpRecoveryRequired)})
	}
}

func (s *Service) setInstStatus(instID string, st domain.InstallationStatus) {
	_, _ = s.DB.Exec(`UPDATE installations SET status=? WHERE id=?`, string(st), instID)
}

func (s *Service) revertUpdateInst(instID string) {
	s.setInstStatus(instID, domain.InstInstalled)
}

// restoreBackupRef 按 installation_files.backup_ref 的约定路径还原文件（新 ops/<op>/<rel> 与旧 backups/<op>/<rel> 均兼容）。
func (s *Service) restoreBackupRef(backupRef, target string) error {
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

// ---------------------------------------------------------------------------
// Operation 查询与恢复（08 §3.1、08 §3 operation list/info/recover）
// ---------------------------------------------------------------------------

// OperationView 是 operation 的视图。
type OperationView struct {
	ID          string `json:"id"`
	Type        string `json:"operation_type"`
	Status      string `json:"status"`
	StartedAt   string `json:"started_at"`
	FinishedAt  string `json:"finished_at,omitempty"`
	ErrorCode   string `json:"error_code,omitempty"`
	JournalPath string `json:"journal_path"`
	StepCount   int    `json:"step_count"`
	LastState   string `json:"last_state,omitempty"`
}

// ListOperations 列出全部操作（按开始时间倒序）。
func (s *Service) ListOperations() ([]*OperationView, error) {
	rows, err := s.DB.Query(`SELECT o.id, o.operation_type, o.status, o.started_at, COALESCE(o.finished_at,''), COALESCE(o.error_code,''), o.journal_path,
		(SELECT COUNT(*) FROM operation_steps st WHERE st.operation_id=o.id)
		FROM operations o WHERE o.workspace_id=? ORDER BY o.started_at DESC, o.id DESC`, s.Cfg.Workspace.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*OperationView
	for rows.Next() {
		var v OperationView
		if err := rows.Scan(&v.ID, &v.Type, &v.Status, &v.StartedAt, &v.FinishedAt, &v.ErrorCode, &v.JournalPath, &v.StepCount); err != nil {
			return nil, err
		}
		if entries, rerr := journal.Read(filepath.Dir(v.JournalPath), v.ID); rerr == nil {
			v.LastState = journal.LastState(entries)
		}
		out = append(out, &v)
	}
	return out, rows.Err()
}

// OperationDetail 包含操作详情与 journal 步骤。
type OperationDetail struct {
	*OperationView
	Journal []journal.Entry `json:"journal"`
}

// GetOperation 返回单个操作详情（含 journal 重放记录）。
func (s *Service) GetOperation(id string) (*OperationDetail, error) {
	var v OperationView
	err := s.DB.QueryRow(`SELECT o.id, o.operation_type, o.status, o.started_at, COALESCE(o.finished_at,''), COALESCE(o.error_code,''), o.journal_path,
			(SELECT COUNT(*) FROM operation_steps st WHERE st.operation_id=o.id)
		FROM operations o WHERE o.id=? AND o.workspace_id=?`, id, s.Cfg.Workspace.ID).
		Scan(&v.ID, &v.Type, &v.Status, &v.StartedAt, &v.FinishedAt, &v.ErrorCode, &v.JournalPath, &v.StepCount)
	if err != nil {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": id}, "operation %q not found", id)
	}
	entries, _ := journal.Read(filepath.Dir(v.JournalPath), id)
	v.LastState = journal.LastState(entries)
	if entries == nil {
		entries = []journal.Entry{}
	}
	return &OperationDetail{OperationView: &v, Journal: entries}, nil
}

// RecoverItem 是一条恢复判定结果（08 §3.1 判定表的机器可读形式）。
type RecoverItem struct {
	OperationID    string `json:"operation_id"`
	LastState      string `json:"last_state"`
	Action         string `json:"action"`
	RequiresManual bool   `json:"requires_manual"`
	Detail         string `json:"detail,omitempty"`
}

// Recover 按 08 §3.1 判定表扫描未完成 Operation 并执行安全恢复。
// dryRun=true 只报告动作，不改状态、不动文件。
func (s *Service) Recover(dryRun bool) ([]*RecoverItem, error) {
	// recover 与 source sync 等工作区级写操作互斥；进程退出由内核释放，无陈旧锁
	if rel, lerr := s.acquireWorkspaceLock("recover"); lerr != nil {
		return nil, lerr
	} else {
		defer rel()
	}
	opDir := s.Cfg.ResolvedPaths().Operations
	names, err := journal.List(opDir)
	if err != nil {
		return nil, err
	}
	var out []*RecoverItem
	for _, name := range names {
		opID := name[:len(name)-len(".jsonl")]
		var status, snapshot, journalPath string
		if err := s.DB.QueryRow(`SELECT status, COALESCE(input_snapshot,''), journal_path FROM operations WHERE id=?`, opID).
			Scan(&status, &snapshot, &journalPath); err != nil {
			continue // 无记录的孤儿 journal，不处理
		}
		st := domain.OperationStatus(status)
		if st.IsTerminal() {
			continue
		}
		// 目标锁保护：若仍有活跃进程持有该目标的写锁，说明该 Operation 正在别处执行，绝不能误补偿
		if targets := snapshotLockTargets(snapshot); len(targets) > 0 {
			rel, busy, holder, lerr := s.tryAcquireLocks(targets, "recover:"+opID)
			if lerr != nil {
				return nil, lerr
			}
			if busy {
				out = append(out, &RecoverItem{
					OperationID: opID, LastState: string(st), Action: "active_operation_running",
					Detail: "another process is writing this target: " + lockfile.Describe(holder),
				})
				continue
			}
			rel()
		}
		entries, _ := journal.Read(filepath.Dir(journalPath), opID)
		last := domain.OperationStatus(journal.LastState(entries))
		if last == "" {
			last = st
		}
		item := &RecoverItem{OperationID: opID, LastState: string(last)}
		switch last {
		case domain.OpPlanned, domain.OpBackedUp, domain.OpStaged:
			// 目标尚未被修改（或仅 staging 临时文件）：可直接标记失败（08 §3.1 第 1 行）
			item.Action = "mark_failed"
			item.Detail = "no target side effects; cleaned temp files and marked failed"
			if !dryRun {
				if err := s.cleanupTemps(opID, snapshot); err != nil {
					item.Detail = "cleanup temp files failed: " + err.Error()
				}
				s.setOpStatus(opID, domain.OpFailed)
				s.finishOp(opID, domain.OpFailed, "recovered: abandoned")
			}

		case domain.OpApplied, domain.OpRollingBack:
			// 检查是否已有安装记录（Commit 已执行但状态未落）
			if last == domain.OpApplied && s.hasInstallationForOp(opID) {
				item.Action = "complete_commit"
				item.Detail = "installation record present; marked committed"
				if !dryRun {
					s.setOpStatus(opID, domain.OpCommitted)
					s.finishOp(opID, domain.OpCommitted, "")
					s.appendRecoverJournal(opDir, opID, "recover_commit", domain.OpCommitted)
				}
				break
			}
			// 否则按 plan 反查目标文件：全部与计划一致 → 补写安装记录；不一致 → 尝试回滚到备份
			plan, perr := parsePlanSnapshot(snapshot)
			if perr == nil && s.targetsMatchPlan(plan) {
				item.Action = "complete_commit"
				item.Detail = "target files match plan; completed commit"
				if !dryRun {
					if _, cerr := s.commit(plan, Options{}, opID); cerr == nil {
						s.setOpStatus(opID, domain.OpCommitted)
						s.finishOp(opID, domain.OpCommitted, "")
						s.appendRecoverJournal(opDir, opID, "recover_commit", domain.OpCommitted)
					} else {
						item.RequiresManual = true
						item.Action = "recovery_required"
						item.Detail = "commit retry failed: " + cerr.Error()
						s.setOpStatus(opID, domain.OpRecoveryRequired)
						s.finishOp(opID, domain.OpRecoveryRequired, "recover commit failed")
					}
				}
				break
			}
			// 不一致 → 回滚到备份快照（若 plan 与备份可用）
			if perr == nil && s.rollbackFromPlan(plan, opID) == nil {
				item.Action = "rollback_from_backup"
				item.Detail = "target files differ from plan; restored pre-operation state"
				if !dryRun {
					s.setOpStatus(opID, domain.OpRolledBack)
					s.finishOp(opID, domain.OpRolledBack, "recovered: rolled back")
					s.appendRecoverJournal(opDir, opID, "recover_rollback", domain.OpRolledBack)
				}
				break
			}
			item.Action = "recovery_required"
			item.RequiresManual = true
			item.Detail = "cannot determine safe recovery (missing plan or backup); manual confirmation required"
			if !dryRun {
				s.setOpStatus(opID, domain.OpRecoveryRequired)
				s.finishOp(opID, domain.OpRecoveryRequired, "manual recovery required")
			}

		case domain.OpCommitted:
			// 已提交但边车缺失 → 补写边车（08 §3.1 第 5 行）
			if s.sidecarMissingForOp(opID) {
				item.Action = "write_sidecar"
				item.Detail = "operation committed but sidecar file missing"
				if !dryRun {
					s.writeSidecarForOp(opID)
				}
			} else {
				continue
			}

		case domain.OpRecoveryRequired:
			item.Action = "report_only"
			item.RequiresManual = true
			item.Detail = "operation is in recovery_required; inspect and resolve manually (operation info / asset rollback)"

		default:
			item.Action = "report_only"
			item.RequiresManual = true
			item.Detail = "unrecognized journal state: " + string(last)
		}
		out = append(out, item)
	}
	return out, nil
}

// snapshotLockTargets 从 operation 的 input_snapshot 提取写锁目标（Plan 的 target_path / 配置的 config_path）。
func snapshotLockTargets(snapshot string) []string {
	var m map[string]any
	if json.Unmarshal([]byte(snapshot), &m) != nil {
		return nil
	}
	var out []string
	for _, k := range []string{"target_path", "config_path"} {
		if v, _ := m[k].(string); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// hasInstallationForOp 判断该 operation 是否已留下 installation 记录（install: inst-<opID>）。
func (s *Service) hasInstallationForOp(opID string) bool {
	var id string
	err := s.DB.QueryRow(`SELECT id FROM installations WHERE id=?`, "inst-"+opID).Scan(&id)
	return err == nil
}

// parsePlanSnapshot 从 operations.input_snapshot 还原 install plan。
func parsePlanSnapshot(snapshot string) (*Plan, error) {
	if snapshot == "" {
		return nil, fmt.Errorf("empty plan snapshot")
	}
	var p Plan
	if err := json.Unmarshal([]byte(snapshot), &p); err != nil {
		return nil, err
	}
	if p.TargetPath == "" || len(p.Files) == 0 {
		return nil, fmt.Errorf("incomplete plan snapshot")
	}
	return &p, nil
}

// targetsMatchPlan 核对每个计划目标文件是否与来源文件字节一致（哈希一致即视为已 Apply）。
func (s *Service) targetsMatchPlan(plan *Plan) bool {
	if len(plan.Files) == 0 {
		return false
	}
	for _, f := range plan.Files {
		src, err := os.ReadFile(f.SourcePath)
		if err != nil {
			return false
		}
		dst, err := os.ReadFile(f.TargetPath)
		if err != nil {
			return false
		}
		if sha256Hex(src) != sha256Hex(dst) {
			return false
		}
	}
	return true
}

// rollbackFromPlan 按 plan 与备份目录恢复操作前状态（供 recover 使用）。
func (s *Service) rollbackFromPlan(plan *Plan, opID string) error {
	bakDir := s.resolveOpsBackupDir(opID)
	if _, err := os.Stat(bakDir); err != nil {
		return fmt.Errorf("backup dir missing: %s", bakDir)
	}
	for _, f := range plan.Files {
		if f.WriteMode == string(domain.WriteOverwritten) {
			b, err := os.ReadFile(filepath.Join(bakDir, filepath.FromSlash(filepath.ToSlash(f.RelPath))))
			if err != nil {
				return fmt.Errorf("backup missing for %s", f.RelPath)
			}
			if err := os.WriteFile(f.TargetPath, b, 0o644); err != nil {
				return err
			}
		} else {
			if err := os.Remove(f.TargetPath); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

// cleanupTemps 清理 staging 阶段遗留在目标父目录的临时文件（.agenthub.tmp.<opID>.*）。
func (s *Service) cleanupTemps(opID, snapshot string) error {
	plan, err := parsePlanSnapshot(snapshot)
	if err != nil {
		return nil
	}
	dirs := map[string]bool{}
	for _, f := range plan.Files {
		dirs[filepath.Dir(f.TargetPath)] = true
	}
	prefix := ".agenthub.tmp." + opID + "."
	for d := range dirs {
		ents, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !e.IsDir() && len(e.Name()) >= len(prefix) && e.Name()[:len(prefix)] == prefix {
				_ = os.Remove(filepath.Join(d, e.Name()))
			}
		}
	}
	return nil
}

// expectedSidecarPath 返回安装记录对应的边车文件路径：
// file_tree → <目标根>/.agenthub-installation.json；
// config_merge → <配置目录>/.agenthub-mcp-<server>.json（按 server 唯一，避免多 server 互相覆盖）。
func (s *Service) expectedSidecarPath(instID, targetPath, targetAgent, placement string) string {
	if placement == string(domain.PlacementConfigMerge) {
		var rel string
		_ = s.DB.QueryRow(`SELECT relative_path FROM installation_files WHERE installation_id=? LIMIT 1`, instID).Scan(&rel)
		section := specForAgent(targetAgent).Section
		server := strings.TrimPrefix(rel, section+".")
		return configSidecarPath(filepath.Dir(targetPath), server)
	}
	// file_tree：边车在安装文件目标路径的公共目录（按资产目录隔离）
	rows, qerr := s.DB.Query(`SELECT target_path FROM installation_files WHERE installation_id=?`, instID)
	var targets []string
	if qerr == nil {
		for rows.Next() {
			var t string
			if rows.Scan(&t) == nil {
				targets = append(targets, t)
			}
		}
		rows.Close()
	}
	return SidecarPathForFiles(targetPath, targets)
}

func (s *Service) sidecarMissingForOp(opID string) bool {
	var targetPath, targetAgent, placement string
	err := s.DB.QueryRow(`SELECT target_path, target_agent, placement FROM installations WHERE id=?`, "inst-"+opID).Scan(&targetPath, &targetAgent, &placement)
	if err != nil {
		return false
	}
	_, serr := os.Stat(s.expectedSidecarPath("inst-"+opID, targetPath, targetAgent, placement))
	return serr != nil
}

func (s *Service) writeSidecarForOp(opID string) {
	var targetPath, targetAgent, placement string
	if err := s.DB.QueryRow(`SELECT target_path, target_agent, placement FROM installations WHERE id=?`, "inst-"+opID).Scan(&targetPath, &targetAgent, &placement); err != nil {
		return
	}
	rows, err := s.DB.Query(`SELECT relative_path, target_path, installed_sha256, write_mode, IFNULL(backup_ref,''), file_type
		FROM installation_files WHERE installation_id=?`, "inst-"+opID)
	if err != nil {
		return
	}
	defer rows.Close()
	files := []map[string]any{}
	for rows.Next() {
		var rel, tp, hash, wm, br, ft string
		if err := rows.Scan(&rel, &tp, &hash, &wm, &br, &ft); err != nil {
			continue
		}
		files = append(files, map[string]any{"rel_path": rel, "target_path": tp, "write_mode": wm, "backup_ref": br, "file_type": ft})
	}
	sidecar := map[string]any{"installation_id": "inst-" + opID, "target_path": targetPath, "files": files}
	_ = writeSidecarFile(s.expectedSidecarPath("inst-"+opID, targetPath, targetAgent, placement), sidecar)
}

// appendRecoverJournal 在 journal 追加恢复动作记录（谨慎：仅在状态变更成功后）。
func (s *Service) appendRecoverJournal(opDir, opID, step string, st domain.OperationStatus) {
	j, err := journal.Open(opDir, opID)
	if err != nil {
		return
	}
	defer j.Close()
	_ = j.Append(journal.Entry{Step: step, StateAfter: string(st)})
}

var _ = hex.EncodeToString
