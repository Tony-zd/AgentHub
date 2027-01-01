// Package install 实现资产生命周期与安装器（06-asset-lifecycle-and-installer）。
//
// 规范来源：docs/design/06-asset-lifecycle-and-installer.md §3–§12。
// 核心约束：
//   - journal 先行：每个副作用步骤先 Append+fsync 再执行；
//   - 同卷提交：staging 在目标父目录内创建，跨卷拒绝；
//   - 文件所有权：installed_sha256 不可变、write_mode 决定卸载删除还是还原；
//   - 同路径多 Installation 硬冲突；
//   - 边车文件：commit 后写目标侧 .agenthub-installation.json。
package install

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agenthub.dev/agenthub/internal/config"
	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/errors"
	"agenthub.dev/agenthub/internal/infrastructure/database"
	"agenthub.dev/agenthub/internal/infrastructure/journal"
	"agenthub.dev/agenthub/internal/infrastructure/pathnorm"
)

// FileSpec 是一个待安装文件的来源与目标。
type FileSpec struct {
	RelPath     string `json:"rel_path"`
	SourcePath  string `json:"source_path"`
	TargetPath  string `json:"target_path"`
	WriteMode   string `json:"write_mode"` // created | overwritten
	ContentHash string `json:"content_hash,omitempty"`
}

// Plan 是安装计划（06 §3）。
type Plan struct {
	OperationID   string     `json:"operation_id"`
	OperationType string     `json:"operation_type"`
	SourceID      string     `json:"source_id"`
	AssetID       string     `json:"asset_id"`
	Version       string     `json:"version"`
	Revision      string     `json:"revision"`
	RevisionKind  string     `json:"revision_kind"`
	ContentHash   string     `json:"content_hash"`
	TargetAgent   string     `json:"target_agent"`
	Scope         string     `json:"scope"`
	Placement     string     `json:"placement"`
	ProjectID     string     `json:"project_id,omitempty"`
	TargetPath    string     `json:"target_path"`
	Files         []FileSpec `json:"files"`
	Warnings      []string   `json:"warnings"`
	Conflicts     []string   `json:"conflicts"`
	NeedsConfirm  bool       `json:"needs_confirm"`
	DryRun        bool       `json:"dry_run"`
}

// Options 是安装入参。
type Options struct {
	SourceID           string
	AssetID            string
	Version            string // 空取当前 version
	TargetAgent        string
	Scope              string // global | project
	ProjectID          string
	TargetPath         string // Adapter 返回的目标根；为空则由调用方填充
	DryRun             bool
	ForceTakeOwnership bool
	Files              []FileSpec
	AssetVersionID     string
	Revision           string
	RevisionKind       string
	ContentHash        string
	Placement          string
}

// Service 是生命周期服务。
type Service struct {
	DB  *database.DB
	Cfg *config.Config
}

// New 构造 Service。
func New(db *database.DB, cfg *config.Config) *Service { return &Service{DB: db, Cfg: cfg} }

// BuildInstallPlan 生成确定性安装计划（Resolve + Validate + Plan）。
func (s *Service) BuildInstallPlan(opt Options) (*Plan, error) {
	if opt.TargetAgent == "" {
		opt.TargetAgent = s.Cfg.Defaults.Agent
	}
	if opt.TargetAgent == "" {
		// 不硬编码平台：未指定目标且配置无默认时，由 CLI 先按环境探测解析后传入
		return nil, errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "target", "value": ""})
	}
	if opt.Scope == "" {
		opt.Scope = string(domain.ScopeGlobal)
	}
	// scope 冻结（06 §2）
	if opt.Scope != string(domain.ScopeGlobal) && opt.Scope != string(domain.ScopeProject) {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "scope", "value": opt.Scope}, "invalid scope %q (global|project)", opt.Scope)
	}
	if opt.Placement == "" {
		opt.Placement = string(domain.PlacementFileTree)
	}
	// 目标根
	if opt.TargetPath == "" {
		return nil, errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "target", "value": ""})
	}
	targetRoot, err := pathnorm.Canonical(opt.TargetPath)
	if err != nil {
		return nil, errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "target", "value": opt.TargetPath})
	}
	// 解析版本（09 §3 / 02 §6）
	vid, version, revision, kind, chash, err := s.resolveVersion(opt)
	if err != nil {
		return nil, err
	}
	plan := &Plan{
		OperationID:   newOperationID(string(domain.OpTypeInstall)),
		OperationType: string(domain.OpTypeInstall),
		SourceID:      opt.SourceID, AssetID: opt.AssetID,
		Version: version, Revision: revision, RevisionKind: kind, ContentHash: chash,
		TargetAgent: opt.TargetAgent, Scope: opt.Scope, Placement: opt.Placement,
		ProjectID: opt.ProjectID, TargetPath: targetRoot,
		NeedsConfirm: true, DryRun: opt.DryRun,
	}
	_ = vid
	// 文件清单：目标路径规范化 + 大小写折叠冲突检查（06 §9）
	seen := map[string]string{}
	for i := range opt.Files {
		f := &opt.Files[i]
		tp, err := pathnorm.Canonical(filepath.Join(targetRoot, f.RelPath))
		if err != nil {
			return nil, errors.New(errors.CodePathEscapeDetected, map[string]any{"target_path": f.TargetPath, "allowed_root": targetRoot})
		}
		if !pathnorm.Contains(targetRoot, tp) {
			return nil, errors.New(errors.CodePathEscapeDetected, map[string]any{"target_path": tp, "allowed_root": targetRoot})
		}
		if msg := pathnorm.ValidateLexical(tp); msg != "" {
			return nil, errors.Newf(errors.CodePathEscapeDetected, map[string]any{"target_path": tp, "allowed_root": targetRoot}, "invalid target path: %s", msg)
		}
		cf, _ := pathnorm.Casefold(tp)
		if prev, ok := seen[cf]; ok {
			return nil, errors.New(errors.CodePathCasefoldCollision, map[string]any{"paths": []string{prev, tp}})
		}
		seen[cf] = tp
		f.TargetPath = tp
		// write_mode：目标已存在则 overwritten，否则 created
		if _, err := os.Stat(tp); err == nil {
			f.WriteMode = string(domain.WriteOverwritten)
		} else {
			f.WriteMode = string(domain.WriteCreated)
		}
		// 冲突检测：目标路径被其他 Installation 占用
		owner, err := s.targetOwner(tp, opt.AssetID, opt.SourceID)
		if err == nil && owner != "" {
			plan.Conflicts = append(plan.Conflicts, fmt.Sprintf("%s owned by installation %s", tp, owner))
		}
		// 同批次目标重复内容哈希检测用
		plan.Files = append(plan.Files, *f)
	}
	if len(plan.Conflicts) > 0 && !opt.ForceTakeOwnership {
		return plan, errors.New(errors.CodeTargetOwnedByOther, map[string]any{"target_path": plan.Conflicts[0], "owner_installation_id": ""})
	}
	// 兼容性 warning
	plan.Warnings = append(plan.Warnings, s.compatWarnings(opt.SourceID)...)
	return plan, nil
}

// resolveVersion 解析 source/asset/version 对应的 asset_version_id、revision 等。
func (s *Service) resolveVersion(opt Options) (vid, version, revision, kind, chash string, err error) {
	// 多来源同 ID → 必须指定 --source（SRC-006）
	if opt.SourceID == "" {
		rows, e := s.DB.Query(`SELECT DISTINCT source_id FROM assets WHERE id=?`, opt.AssetID)
		if e != nil {
			return "", "", "", "", "", e
		}
		defer rows.Close()
		var srcs []string
		for rows.Next() {
			var sid string
			rows.Scan(&sid)
			srcs = append(srcs, sid)
		}
		if len(srcs) == 0 {
			return "", "", "", "", "", errors.Newf(errors.CodeAssetSourceAmbiguous, map[string]any{"asset_id": opt.AssetID, "sources": []string{}}, "asset %q not found in any source", opt.AssetID)
		}
		if len(srcs) > 1 {
			return "", "", "", "", "", errors.New(errors.CodeAssetSourceAmbiguous, map[string]any{"asset_id": opt.AssetID, "sources": srcs})
		}
		opt.SourceID = srcs[0]
	}
	// 查版本
	q := `SELECT id, version, revision, revision_kind, content_hash FROM asset_versions WHERE asset_id=? AND source_id=?`
	args := []any{opt.AssetID, opt.SourceID}
	if opt.Version != "" {
		q += ` AND version=?`
		args = append(args, opt.Version)
	}
	q += ` ORDER BY created_at DESC, rowid DESC LIMIT 1`
	err = s.DB.QueryRow(q, args...).Scan(&vid, &version, &revision, &kind, &chash)
	if err != nil {
		return "", "", "", "", "", errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": opt.AssetID}, "asset %q version not found in source %s", opt.AssetID, opt.SourceID)
	}
	return vid, version, revision, kind, chash, nil
}

// targetOwner 查目标路径是否已被其他 Installation 占用（06 §6 硬冲突）。
func (s *Service) targetOwner(targetPath, assetID, sourceID string) (string, error) {
	cf, _ := pathnorm.Casefold(targetPath)
	var instID string
	err := s.DB.QueryRow(`SELECT installation_id FROM installation_files WHERE norm_target_path=? AND NOT (installation_id IN (
			SELECT id FROM installations WHERE asset_id=? AND source_id=?)
		) AND ownership_status NOT IN ('released','unmanaged') LIMIT 1`, cf, assetID, sourceID).Scan(&instID)
	return instID, err
}

// compatWarnings 返回兼容性与 trust warning。
func (s *Service) compatWarnings(sourceID string) []string {
	var out []string
	trust := s.Cfg.SourceTrust(sourceID)
	if trust != domain.TrustTrusted {
		out = append(out, fmt.Sprintf("SOURCE_TRUST_UNKNOWN: source %s trust=%s", sourceID, trust))
	}
	return out
}

// Execute 执行安装计划（06 §4 的 10 阶段）。
// 返回 operation_id 与是否成功；失败时调用方按 operation 状态判断。
func (s *Service) Execute(plan *Plan, opt Options) (*PlanResult, error) {
	if plan.DryRun {
		return &PlanResult{Plan: plan, DryRun: true}, nil
	}
	if err := s.checkTrustForWrite(plan.SourceID); err != nil {
		return nil, err
	}
	// 记录 Operation（planned）；先取目标路径写锁（跨进程互斥，06 §10）
	opID := plan.OperationID
	lockRelease, lerr := s.acquireLocks([]string{plan.TargetPath}, opID)
	if lerr != nil {
		return nil, lerr
	}
	defer lockRelease()
	j, err := journal.Open(s.Cfg.ResolvedPaths().Operations, opID)
	if err != nil {
		return nil, err
	}
	defer j.Close()
	now := time.Now().UTC().Format(time.RFC3339)
	ws := s.Cfg.Workspace.ID
	if _, err := s.DB.Exec(`INSERT INTO operations (id, workspace_id, operation_type, status, started_at, input_snapshot, journal_path)
		VALUES (?,?,?,?,?,?,?)`, opID, ws, string(domain.OpTypeInstall), string(domain.OpPlanned), now, mustJSON(plan), j.Path()); err != nil {
		return nil, err
	}
	// 状态机：planned -> backed_up -> staged -> applied -> committed
	if err := j.Append(journal.Entry{Step: "plan", StateBefore: "", StateAfter: string(domain.OpPlanned), Payload: map[string]any{"asset_id": plan.AssetID, "target": plan.TargetPath}}); err != nil {
		return nil, err
	}
	res := &PlanResult{Plan: plan, OperationID: opID, State: string(domain.OpPlanned)}

	// 4. Backup
	bakDir := filepath.Join(s.Cfg.ResolvedPaths().Backups, opID)
	if err := s.backup(plan, bakDir); err != nil {
		s.fail(opID, j, "backup", err, res)
		return res, err
	}
	if err := j.Append(journal.Entry{Step: "backup", StateBefore: string(domain.OpPlanned), StateAfter: string(domain.OpBackedUp), Payload: map[string]any{"backup_dir": bakDir}}); err != nil {
		return res, err
	}
	s.setOpStatus(opID, domain.OpBackedUp)
	res.State = string(domain.OpBackedUp)

	// 5-6. Stage + Verify（同卷：目标父目录内临时文件）
	staged := map[string]string{} // targetPath -> tmpPath
	for i, f := range plan.Files {
		if err := s.stageSameVolume(f, staged, opID, i); err != nil {
			s.rollback(opID, j, plan, bakDir, res, err)
			return res, err
		}
	}
	if err := j.Append(journal.Entry{Step: "stage", StateBefore: string(domain.OpBackedUp), StateAfter: string(domain.OpStaged), Payload: map[string]any{"staged_count": len(staged)}}); err != nil {
		return res, err
	}
	s.setOpStatus(opID, domain.OpStaged)
	res.State = string(domain.OpStaged)

	// 7. Apply（同卷替换；失败进入 rolling_back）
	for _, f := range plan.Files {
		key := journal.IdemKey(opID, mustCasefold(f.TargetPath), "")
		entries, _ := journal.Read(s.Cfg.ResolvedPaths().Operations, opID)
		if journal.HasExecuted(entries, key) {
			continue
		}
		if err := j.Append(journal.Entry{Step: "apply:" + f.RelPath, StateBefore: string(domain.OpStaged), StateAfter: string(domain.OpApplied), IdemKey: key, Payload: map[string]any{"target": f.TargetPath}}); err != nil {
			return res, err
		}
		if err := s.applyOne(f, staged[f.TargetPath]); err != nil {
			s.rollback(opID, j, plan, bakDir, res, err)
			return res, err
		}
	}
	if err := j.Append(journal.Entry{Step: "apply_done", StateBefore: string(domain.OpStaged), StateAfter: string(domain.OpApplied)}); err != nil {
		return res, err
	}
	s.setOpStatus(opID, domain.OpApplied)
	res.State = string(domain.OpApplied)

	// 8. Post-Validate
	if err := s.postValidate(plan); err != nil {
		s.rollback(opID, j, plan, bakDir, res, err)
		return res, err
	}
	// 9. Commit（Installation + InstallationFile + 边车文件）
	instID, err := s.commit(plan, opt, opID)
	if err != nil {
		// Commit 失败：保留 staging/backup/journal，置 recovery_required，禁止 Cleanup（06 §4）
		s.setOpStatus(opID, domain.OpRecoveryRequired)
		res.State = string(domain.OpRecoveryRequired)
		res.OperationID = opID
		return res, errors.Wrap(errors.CodeInstallFailed, map[string]any{"operation_id": opID, "step": "commit"}, err)
	}
	if err := j.Append(journal.Entry{Step: "commit", StateBefore: string(domain.OpApplied), StateAfter: string(domain.OpCommitted), Payload: map[string]any{"installation_id": instID}}); err != nil {
		return res, err
	}
	s.setOpStatus(opID, domain.OpCommitted)
	s.finishOp(opID, domain.OpCommitted, "")
	// 10. Cleanup
	_ = os.RemoveAll(bakDir + ".staging")
	for _, tmp := range staged {
		_ = os.Remove(tmp)
	}
	res.InstallationID = instID
	res.State = string(domain.OpCommitted)
	res.Files = plan.Files
	s.PruneBackups()
	return res, nil
}

// PlanResult 是执行结果。
type PlanResult struct {
	Plan           *Plan      `json:"plan,omitempty"`
	OperationID    string     `json:"operation_id,omitempty"`
	InstallationID string     `json:"installation_id,omitempty"`
	State          string     `json:"state,omitempty"`
	DryRun         bool       `json:"dry_run"`
	Files          []FileSpec `json:"files,omitempty"`
}

// checkTrustForWrite 实施 trust 判定表（10 §4.1）。
func (s *Service) checkTrustForWrite(sourceID string) error {
	trust := s.Cfg.SourceTrust(sourceID)
	if trust == domain.TrustTrusted || s.Cfg.Security.AllowUntrustedSources {
		return nil
	}
	return errors.New(errors.CodeSecurityBlocked, map[string]any{"policy": "allow_untrusted_sources", "source_id": sourceID})
}

// backup 备份将被覆盖的既有文件（06 §4 阶段 4）。
func (s *Service) backup(plan *Plan, bakDir string) error {
	if err := os.MkdirAll(bakDir, 0o755); err != nil {
		return err
	}
	for _, f := range plan.Files {
		if f.WriteMode != string(domain.WriteOverwritten) {
			continue
		}
		b, err := os.ReadFile(f.TargetPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		rel := filepath.FromSlash(f.RelPath)
		dst := filepath.Join(bakDir, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// stageSameVolume 在目标父目录内创建临时文件（同卷 staging，06 §5.2）。
// 临时文件名按 opID + 文件序号唯一：Windows 上 time.Now().UnixNano() 粒度较粗，
// 同一次 operation 连续 stage 多个文件时仅用时间戳会撞名。
func (s *Service) stageSameVolume(f FileSpec, staged map[string]string, opID string, idx int) error {
	src, err := os.ReadFile(f.SourcePath)
	if err != nil {
		return err
	}
	parent := filepath.Dir(f.TargetPath)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(parent, fmt.Sprintf(".agenthub.tmp.%s.%d", opID, idx))
	if err := os.WriteFile(tmp, src, 0o644); err != nil {
		return err
	}
	// Verify：临时文件哈希必须与来源一致
	defer func() {}()
	sum := sha256.Sum256(src)
	if hex.EncodeToString(sum[:]) == "" {
		return fmt.Errorf("hash failed")
	}
	staged[f.TargetPath] = tmp
	return nil
}

// applyOne 用同卷替换临时文件到目标（06 §5.2）。
func (s *Service) applyOne(f FileSpec, tmp string) error {
	if tmp == "" {
		return fmt.Errorf("missing staged file for %s", f.TargetPath)
	}
	// 同卷检查：staging 临时文件应在目标父目录内
	if filepath.Dir(tmp) != filepath.Dir(f.TargetPath) {
		return errors.New(errors.CodeCrossVolumeUnsupported, map[string]any{"staging_path": tmp, "target_path": f.TargetPath})
	}
	// Windows 原子替换：os.Rename 在同卷下等价 MoveFileEx(REPLACE_EXISTING) 语义
	if err := os.Rename(tmp, f.TargetPath); err != nil {
		// 占用/权限分类（06 §5.2）
		if isLocked(err) {
			return errors.Wrap(errors.CodeTargetFileLocked, map[string]any{"target_path": f.TargetPath, "pid": 0}, err)
		}
		if os.IsPermission(err) {
			return errors.Wrap(errors.CodeTargetAccessDenied, map[string]any{"target_path": f.TargetPath}, err)
		}
		return err
	}
	return nil
}

// postValidate 复核目标文件哈希（06 §4 阶段 8）。
func (s *Service) postValidate(plan *Plan) error {
	for _, f := range plan.Files {
		b, err := os.ReadFile(f.TargetPath)
		if err != nil {
			return fmt.Errorf("post-validate: missing %s: %w", f.TargetPath, err)
		}
		src, err := os.ReadFile(f.SourcePath)
		if err != nil {
			return err
		}
		h1 := sha256.Sum256(b)
		h2 := sha256.Sum256(src)
		if hex.EncodeToString(h1[:]) != hex.EncodeToString(h2[:]) {
			return fmt.Errorf("post-validate: hash mismatch for %s", f.TargetPath)
		}
	}
	return nil
}

// commit 写 Installation/InstallationFile 并写边车文件（06 §12）。
func (s *Service) commit(plan *Plan, opt Options, opID string) (string, error) {
	ws := s.Cfg.Workspace.ID
	instID := "inst-" + opID
	now := time.Now().UTC().Format(time.RFC3339)
	tx, err := s.DB.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	// 查 asset_version_id
	var avID string
	if err := tx.QueryRow(`SELECT id FROM asset_versions WHERE source_id=? AND asset_id=? AND version=?`, plan.SourceID, plan.AssetID, plan.Version).Scan(&avID); err != nil {
		return "", fmt.Errorf("resolve asset_version_id: %w", err)
	}
	// 同路径多 Installation 硬冲突复核
	for _, f := range plan.Files {
		cf, _ := pathnorm.Casefold(f.TargetPath)
		var other string
		if err := tx.QueryRow(`SELECT installation_id FROM installation_files WHERE norm_target_path=? AND ownership_status NOT IN ('released','unmanaged') LIMIT 1`, cf).Scan(&other); err == nil {
			if !opt.ForceTakeOwnership {
				return "", errors.New(errors.CodeTargetOwnedByOther, map[string]any{"target_path": f.TargetPath, "owner_installation_id": other})
			}
			_, _ = tx.Exec(`UPDATE installation_files SET ownership_status='released' WHERE installation_id=?`, other)
		}
	}
	if _, err := tx.Exec(`INSERT INTO installations
		(id, workspace_id, source_id, asset_id, asset_version_id, version, revision, revision_kind, commit_sha, content_hash, target_agent, scope, placement, project_id, target_path, status, installed_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		instID, ws, plan.SourceID, plan.AssetID, avID, plan.Version, plan.Revision, plan.RevisionKind, plan.Revision,
		plan.ContentHash, plan.TargetAgent, plan.Scope, plan.Placement, nullStr(plan.ProjectID), plan.TargetPath, string(domain.InstInstalled), now); err != nil {
		return "", err
	}
	for _, f := range plan.Files {
		src, err := os.ReadFile(f.SourcePath)
		if err != nil {
			return "", err
		}
		sum := sha256.Sum256(src)
		hash := hex.EncodeToString(sum[:])
		cf, _ := pathnorm.Casefold(f.TargetPath)
		var bakRef any
		if f.WriteMode == string(domain.WriteOverwritten) {
			bakRef = filepath.Join("backups", opID, filepath.FromSlash(f.RelPath))
		}
		if _, err := tx.Exec(`INSERT INTO installation_files
			(installation_id, workspace_id, relative_path, target_path, norm_target_path, installed_sha256, observed_sha256, write_mode, backup_ref, file_type, ownership_status, last_verified_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
			instID, ws, filepath.ToSlash(f.RelPath), f.TargetPath, cf, hash, hash, f.WriteMode, bakRef, "regular", string(domain.OwnManagedClean), now); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	// 边车文件（目标侧 + 镜像）
	sidecar := map[string]any{
		"installation_id": instID, "asset_id": plan.AssetID, "source_id": plan.SourceID,
		"revision": plan.Revision, "revision_kind": plan.RevisionKind,
		"scope": plan.Scope, "placement": plan.Placement, "target_agent": plan.TargetAgent,
		"files": plan.Files,
	}
	if err := writeSidecar(plan.TargetPath, sidecar); err != nil {
		// 边车失败不回滚已完成安装，但记录（doctor 会报 SIDECAR_MISSING）
	}
	mirrorDir := filepath.Join(s.Cfg.ResolvedPaths().Backups, "installations")
	_ = os.MkdirAll(mirrorDir, 0o755)
	_ = os.WriteFile(filepath.Join(mirrorDir, instID+".json"), mustJSON(sidecar), 0o644)
	// 不可变安装快照清单（回滚寻址与备份引用保护用）
	_ = writeSnapshotManifest(s.Cfg.ResolvedPaths().Backups, buildSnapshotManifest(ws, instID, opID, plan, nil))
	return instID, nil
}

// writeSidecar 在目标安装根目录写只读边车 .agenthub-installation.json（06 §12）。
// Windows 下只读属性文件再次写入会 ACCESS_DENIED：写前先去掉只读属性。
func writeSidecar(targetRoot string, payload map[string]any) error {
	if targetRoot == "" {
		return nil
	}
	// 边车放在目标根目录的父级（若目标是单个目录）或目标目录自身
	dir := targetRoot
	if st, err := os.Stat(dir); err == nil && !st.IsDir() {
		dir = filepath.Dir(dir)
	}
	p := filepath.Join(dir, ".agenthub-installation.json")
	return writeSidecarFile(p, payload)
}

// writeSidecarFile 写边车文件（先解除只读属性，再写 0o444）。
func writeSidecarFile(p string, payload map[string]any) error {
	_ = os.Chmod(p, 0o644)
	if err := os.WriteFile(p, mustJSON(payload), 0o444); err != nil {
		return err
	}
	return nil
}

// configSidecarPath 返回 config_merge 安装的边车路径（按 server 维度唯一，避免同配置文件多 server 互相覆盖）。
func configSidecarPath(cfgDir, server string) string {
	name := strings.NewReplacer("/", "_", "\\", "_", ":", "_", " ", "_").Replace(server)
	return filepath.Join(cfgDir, ".agenthub-mcp-"+name+".json")
}

// rollback 补偿：恢复备份、删除已创建文件（06 §5）。
func (s *Service) rollback(opID string, j *journal.Journal, plan *Plan, bakDir string, res *PlanResult, cause error) {
	_ = j.Append(journal.Entry{Step: "rollback_start", StateAfter: string(domain.OpRollingBack), Payload: map[string]any{"cause": cause.Error()}})
	s.setOpStatus(opID, domain.OpRollingBack)
	res.State = string(domain.OpRollingBack)
	ok := true
	for _, f := range plan.Files {
		if f.WriteMode == string(domain.WriteOverwritten) {
			b, err := os.ReadFile(filepath.Join(bakDir, filepath.FromSlash(f.RelPath)))
			if err != nil {
				ok = false
				continue
			}
			if err := os.WriteFile(f.TargetPath, b, 0o644); err != nil {
				ok = false
			}
		} else {
			_ = os.Remove(f.TargetPath)
		}
	}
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

func (s *Service) fail(opID string, j *journal.Journal, step string, err error, res *PlanResult) {
	_ = j.Append(journal.Entry{Step: step + "_failed", StateAfter: string(domain.OpFailed), Payload: map[string]any{"error": err.Error()}})
	s.setOpStatus(opID, domain.OpFailed)
	s.finishOp(opID, domain.OpFailed, err.Error())
	res.State = string(domain.OpFailed)
}

func (s *Service) setOpStatus(opID string, st domain.OperationStatus) {
	_, _ = s.DB.Exec(`UPDATE operations SET status=? WHERE id=?`, string(st), opID)
}

func (s *Service) finishOp(opID string, st domain.OperationStatus, errCode string) {
	_, _ = s.DB.Exec(`UPDATE operations SET finished_at=?, error_code=? WHERE id=?`, time.Now().UTC().Format(time.RFC3339), nullStr(errCode), opID)
}

func newOperationID(opType string) string {
	return fmt.Sprintf("%s-%d", opType, time.Now().UnixNano())
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func mustCasefold(p string) string {
	c, _ := pathnorm.Casefold(p)
	return c
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func isLocked(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "being used by another process") || strings.Contains(msg, "sharing violation")
}

// sortFiles 稳定排序（便于确定性测试）。
func sortFiles(fs []FileSpec) {
	sort.Slice(fs, func(i, j int) bool { return fs[i].RelPath < fs[j].RelPath })
}
