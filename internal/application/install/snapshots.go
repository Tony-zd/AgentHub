package install

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/infrastructure/pathnorm"
)

// SnapshotFile 是安装快照中单个文件的不可变记录。
type SnapshotFile struct {
	RelPath    string `json:"rel_path"`
	TargetPath string `json:"target_path"`
	SHA256     string `json:"sha256"`
	WriteMode  string `json:"write_mode"`
	BackupRef  string `json:"backup_ref,omitempty"`
}

// SnapshotManifest 是每次成功 commit（install/update/rollback）后的不可变安装快照清单。
// 存于 <backups>/snapshots/<opID>.json，用于：
//   - 回滚寻址（--to-operation / --to-version / 无参数默认上一快照）；
//   - 快照与备份的联动保护（清理备份前判断是否被可回滚快照引用）。
//
// 文件内容不落在清单里：回滚时按 Revision（Git commit）从来源仓库物化，
// 避免依赖只保存“被覆盖旧文件”的增量备份目录。
type SnapshotManifest struct {
	OperationID    string         `json:"operation_id"`
	OperationType  string         `json:"operation_type"`
	InstallationID string         `json:"installation_id"`
	WorkspaceID    string         `json:"workspace_id"`
	AssetID        string         `json:"asset_id"`
	SourceID       string         `json:"source_id"`
	TargetAgent    string         `json:"target_agent"`
	Scope          string         `json:"scope"`
	ProjectID      string         `json:"project_id,omitempty"`
	TargetPath     string         `json:"target_path"`
	Version        string         `json:"version"`
	Revision       string         `json:"revision"`
	RevisionKind   string         `json:"revision_kind"`
	ContentHash    string         `json:"content_hash"`
	CommittedAt    string         `json:"committed_at"`
	Files          []SnapshotFile `json:"files"`
	BackupRefs     []string       `json:"backup_refs,omitempty"`
}

func snapshotDir(backupsRoot string) string {
	return filepath.Join(backupsRoot, "snapshots")
}

// writeSnapshotManifest 写入不可变快照清单（<backups>/snapshots/<opID>.json）。
func writeSnapshotManifest(backupsRoot string, m *SnapshotManifest) error {
	dir := snapshotDir(backupsRoot)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, m.OperationID+".json"), mustJSON(m), 0o644)
}

// readSnapshotManifest 读取指定操作的快照清单。
func readSnapshotManifest(backupsRoot, opID string) (*SnapshotManifest, error) {
	b, err := os.ReadFile(filepath.Join(snapshotDir(backupsRoot), opID+".json"))
	if err != nil {
		return nil, err
	}
	var m SnapshotManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// ListSnapshots 返回某资产在某目标路径下的全部快照（按提交时间倒序，同时间按操作 ID 倒序）。
// targetPath 为空时不过滤目标路径。
func (s *Service) ListSnapshots(assetID, targetPath string) []*SnapshotManifest {
	return listAssetSnapshots(s.Cfg.ResolvedPaths().Backups, s.Cfg.Workspace.ID, assetID, targetPath)
}

func listAssetSnapshots(backupsRoot, workspaceID, assetID, targetPath string) []*SnapshotManifest {
	dir := snapshotDir(backupsRoot)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	want := ""
	if targetPath != "" {
		want = mustCasefold(targetPath)
	}
	var out []*SnapshotManifest
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rerr != nil {
			continue
		}
		var m SnapshotManifest
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		if m.AssetID != assetID || m.WorkspaceID != workspaceID {
			continue
		}
		if want != "" && mustCasefold(m.TargetPath) != want {
			continue
		}
		out = append(out, &m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CommittedAt != out[j].CommittedAt {
			return out[i].CommittedAt > out[j].CommittedAt
		}
		return out[i].OperationID > out[j].OperationID
	})
	return out
}

// snapshotFromOperation 历史兼容：无快照清单时从 operations.input_snapshot（Plan JSON）还原目标快照。
func (s *Service) snapshotFromOperation(assetID, opID string) *SnapshotManifest {
	var raw, opType string
	if err := s.DB.QueryRow(`SELECT COALESCE(input_snapshot,''), operation_type FROM operations WHERE id=? AND workspace_id=?`, opID, s.Cfg.Workspace.ID).Scan(&raw, &opType); err != nil {
		return nil
	}
	if opType != string(domain.OpTypeInstall) && opType != string(domain.OpTypeUpdate) {
		return nil
	}
	var p Plan
	if json.Unmarshal([]byte(raw), &p) != nil || p.AssetID != assetID || p.Version == "" || p.Revision == "" {
		return nil
	}
	return &SnapshotManifest{
		OperationID: opID, OperationType: opType, AssetID: p.AssetID, SourceID: p.SourceID,
		TargetAgent: p.TargetAgent, Scope: p.Scope, ProjectID: p.ProjectID, TargetPath: p.TargetPath,
		Version: p.Version, Revision: p.Revision, RevisionKind: p.RevisionKind, ContentHash: p.ContentHash,
	}
}

// gitCmd 执行 git 命令并返回 stdout（不 trim，保证二进制内容原样）。
func gitCmd(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// materializeVersionFiles 按指定 Git 版本从来源仓库物化完整资产文件集：
// 用临时 worktree（git worktree add --detach）检出目标 commit（与正常 checkout 行尾策略一致），
// 收集资产目录内文件，生成指向目标根的 FileSpec 列表。调用方必须在执行完成后调用 cleanup。
func (s *Service) materializeVersionFiles(sourceID, assetID, version, revision, targetRoot string) ([]FileSpec, func(), error) {
	noop := func() {}
	var localPath, assetRel, revKind string
	err := s.DB.QueryRow(`SELECT s.local_path, COALESCE(a.relative_path,''), v.revision_kind
		FROM asset_sources s
		JOIN assets a ON a.source_id = s.id AND a.id = ?
		JOIN asset_versions v ON v.source_id = s.id AND v.asset_id = a.id AND v.version = ?
		WHERE s.id = ?`, assetID, version, sourceID).Scan(&localPath, &assetRel, &revKind)
	if err != nil {
		return nil, noop, fmt.Errorf("resolve source for rollback: %w", err)
	}
	if revKind != "" && revKind != string(domain.RevGitCommit) {
		return nil, noop, fmt.Errorf("unsupported revision kind %q for rollback materialization", revKind)
	}
	if _, serr := os.Stat(filepath.Join(localPath, ".git")); serr != nil {
		return nil, noop, fmt.Errorf("source cache is not a git repository: %s", localPath)
	}
	if assetRel == "" {
		return nil, noop, fmt.Errorf("asset %q has empty relative_path", assetID)
	}
	parent, terr := os.MkdirTemp("", "agenthub-rb-")
	if terr != nil {
		return nil, noop, terr
	}
	wt := filepath.Join(parent, "wt")
	cleanup := func() {
		_, _ = gitCmd(localPath, "worktree", "remove", "--force", wt)
		_ = os.RemoveAll(parent)
	}
	if _, werr := gitCmd(localPath, "worktree", "add", "--detach", "--force", wt, revision); werr != nil {
		cleanup()
		return nil, noop, fmt.Errorf("git worktree add failed for %s: %w", revision, werr)
	}
	assetDir := filepath.Join(wt, filepath.FromSlash(assetRel))
	var files []FileSpec
	walkErr := filepath.Walk(assetDir, func(p string, info os.FileInfo, werr error) error {
		if werr != nil {
			return werr
		}
		if info.IsDir() {
			if info.Name() == ".git" || info.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		rel, rerr := filepath.Rel(assetDir, p)
		if rerr != nil {
			return rerr
		}
		relSlash := filepath.ToSlash(filepath.Join(assetID, rel))
		files = append(files, FileSpec{
			RelPath:    relSlash,
			SourcePath: p,
			TargetPath: filepath.Join(targetRoot, filepath.FromSlash(relSlash)),
		})
		return nil
	})
	if walkErr != nil {
		cleanup()
		return nil, noop, fmt.Errorf("walk asset at revision %s: %w", revision, walkErr)
	}
	if len(files) == 0 {
		cleanup()
		return nil, noop, fmt.Errorf("asset %q at revision %s contains no files", assetID, revision)
	}
	return files, cleanup, nil
}

// buildSnapshotManifest 由安装计划生成快照清单（文件哈希取自来源文件）。
func buildSnapshotManifest(ws, instID, opID string, plan *Plan, oldByTarget map[string]oldFileRow) *SnapshotManifest {
	m := &SnapshotManifest{
		OperationID: opID, OperationType: plan.OperationType, InstallationID: instID,
		WorkspaceID: ws, AssetID: plan.AssetID, SourceID: plan.SourceID,
		TargetAgent: plan.TargetAgent, Scope: plan.Scope, ProjectID: plan.ProjectID,
		TargetPath: plan.TargetPath, Version: plan.Version, Revision: plan.Revision,
		RevisionKind: plan.RevisionKind, ContentHash: plan.ContentHash,
		CommittedAt: time.Now().UTC().Format(time.RFC3339),
	}
	seenRef := map[string]bool{}
	for _, f := range plan.Files {
		hash := ""
		if b, err := os.ReadFile(f.SourcePath); err == nil {
			hash = sha256Hex(b)
		}
		cf := mustCasefold(f.TargetPath)
		wm := f.WriteMode
		ref := ""
		if old, ok := oldByTarget[cf]; ok {
			wm = old.writeMode
			ref = old.backupRef
		} else if wm == string(domain.WriteOverwritten) && f.WriteMode != "" {
			// 首次安装：备份引用即 backups/<opID>/<rel>（与 commit 写入 DB 的语义一致）
			ref = "backups/" + opID + "/" + filepath.ToSlash(f.RelPath)
		}
		m.Files = append(m.Files, SnapshotFile{
			RelPath: filepath.ToSlash(f.RelPath), TargetPath: f.TargetPath,
			SHA256: hash, WriteMode: wm, BackupRef: ref,
		})
		if ref != "" && !seenRef[ref] {
			seenRef[ref] = true
			m.BackupRefs = append(m.BackupRefs, ref)
		}
	}
	return m
}

var _ = pathnorm.Casefold
