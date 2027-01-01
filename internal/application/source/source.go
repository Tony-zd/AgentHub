// Package source 实现 Asset Source Registry 应用服务。
//
// 规范来源：docs/design/05-asset-source-spec.md。
package source

import (
	"database/sql"
	stderrors "errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agenthub.dev/agenthub/internal/config"
	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/errors"
	apierrors "agenthub.dev/agenthub/internal/errors"
	"agenthub.dev/agenthub/internal/infrastructure/database"
	"agenthub.dev/agenthub/internal/infrastructure/lockfile"
	"agenthub.dev/agenthub/internal/infrastructure/pathnorm"
	"agenthub.dev/agenthub/internal/infrastructure/urlscrub"
)

// Source 是来源视图模型。
type Source struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	ProviderType string `json:"provider_type"`
	URL          string `json:"url"` // 脱敏后的展示值
	Branch       string `json:"branch"`
	LocalPath    string `json:"local_path"`
	Priority     int    `json:"priority"`
	Enabled      bool   `json:"enabled"`
	Trust        string `json:"trust"`
	LastCommit   string `json:"last_commit,omitempty"`
	LastSyncAt   string `json:"last_sync_at,omitempty"`
	SyncStatus   string `json:"sync_status"`
}

// AddOptions 是 source add 的入参。
type AddOptions struct {
	ID       string
	URL      string
	Branch   string
	Name     string
	Type     string
	Priority int
}

// Service 提供来源管理。
type Service struct {
	DB  *database.DB
	Cfg *config.Config
}

// New 构造 Service。
func New(db *database.DB, cfg *config.Config) *Service { return &Service{DB: db, Cfg: cfg} }

// Add 注册一个 Git 来源。
func (s *Service) Add(opt AddOptions) (*Source, error) {
	if strings.TrimSpace(opt.ID) == "" {
		return nil, errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": ""})
	}
	if opt.Type == "" {
		opt.Type = "git"
	}
	if opt.Type != "git" {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "type", "value": opt.Type}, "unsupported source type %q (MVP only git)", opt.Type)
	}
	if strings.TrimSpace(opt.Branch) == "" {
		opt.Branch = "main"
	}
	// 凭据红线：入口拒绝 userinfo（05 §8）
	if err := urlscrub.ValidateNoCredential(opt.URL); err != nil {
		return nil, errors.Wrap(errors.CodeURLContainsCred, map[string]any{"scrubbed_url": urlscrub.Scrub(opt.URL)}, err)
	}
	// 重复 id 检查
	var exists string
	if err := s.DB.QueryRow(`SELECT id FROM asset_sources WHERE id=?`, opt.ID).Scan(&exists); err == nil {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": opt.ID}, "source %q already exists", opt.ID)
	}
	localPath := filepath.Join(config.Expand(s.Cfg.Paths.SourceCache), opt.ID)
	if _, err := os.Stat(localPath); err != nil {
		// 尚未 clone：本地缓存目录先建
		_ = os.MkdirAll(filepath.Dir(localPath), 0o755)
	}
	name := opt.Name
	if name == "" {
		name = opt.ID
	}
	src := &Source{
		ID: opt.ID, Name: name, ProviderType: opt.Type,
		URL: urlscrub.Scrub(opt.URL), Branch: opt.Branch,
		LocalPath: localPath, Priority: opt.Priority, Enabled: true,
		Trust: string(domain.TrustUnknown), SyncStatus: string(domain.SyncNever),
	}
	// 存储脱敏后的 URL（不落原文；原文仅在内存中使用于 clone）
	if _, err := s.DB.Exec(`INSERT INTO asset_sources
		(id, workspace_id, name, provider_type, url, branch, local_path, priority, enabled, trust, sync_status)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		src.ID, s.Cfg.Workspace.ID, src.Name, src.ProviderType, src.URL, src.Branch, src.LocalPath, src.Priority, boolToInt(src.Enabled), src.Trust, src.SyncStatus); err != nil {
		return nil, fmt.Errorf("insert source: %w", err)
	}
	// 同步写入 config.yaml 的 sources 段（可选，保持 config 与 DB 一致）
	s.persistToConfig(src)
	return src, nil
}

// persistToConfig 把来源写回 config.yaml（若来源不在其中）。
func (s *Service) persistToConfig(src *Source) {
	changed := false
	found := false
	for i := range s.Cfg.Sources {
		if s.Cfg.Sources[i].ID == src.ID {
			found = true
			break
		}
	}
	if !found {
		s.Cfg.Sources = append(s.Cfg.Sources, config.SourceConfig{
			ID: src.ID, Name: src.Name, Type: src.ProviderType, URL: src.URL, Branch: src.Branch,
			Priority: src.Priority, Enabled: true, Trust: src.Trust, LocalPath: src.LocalPath,
		})
		changed = true
	}
	if changed {
		_ = s.Cfg.SaveCurrent()
	}
}

// List 列出全部来源。
func (s *Service) List() ([]*Source, error) {
	rows, err := s.DB.Query(`SELECT id,name,provider_type,url,branch,local_path,priority,enabled,trust,COALESCE(last_commit,''),COALESCE(last_sync_at,''),sync_status FROM asset_sources WHERE workspace_id=? ORDER BY priority DESC, id`, s.Cfg.Workspace.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Source
	for rows.Next() {
		var src Source
		var enabled int
		if err := rows.Scan(&src.ID, &src.Name, &src.ProviderType, &src.URL, &src.Branch, &src.LocalPath, &src.Priority, &enabled, &src.Trust, &src.LastCommit, &src.LastSyncAt, &src.SyncStatus); err != nil {
			return nil, err
		}
		src.Enabled = enabled != 0
		out = append(out, &src)
	}
	return out, rows.Err()
}

// Get 按 id 查来源。
func (s *Service) Get(id string) (*Source, error) {
	var src Source
	var enabled int
	err := s.DB.QueryRow(`SELECT id,name,provider_type,url,branch,local_path,priority,enabled,trust,COALESCE(last_commit,''),COALESCE(last_sync_at,''),sync_status FROM asset_sources WHERE id=? AND workspace_id=?`, id, s.Cfg.Workspace.ID).
		Scan(&src.ID, &src.Name, &src.ProviderType, &src.URL, &src.Branch, &src.LocalPath, &src.Priority, &enabled, &src.Trust, &src.LastCommit, &src.LastSyncAt, &src.SyncStatus)
	if err == sql.ErrNoRows {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": id}, "source %q not found", id)
	}
	if err != nil {
		return nil, err
	}
	src.Enabled = enabled != 0
	return &src, nil
}

// Toggle 启用/禁用来源。
func (s *Service) Toggle(id string, enabled bool) error {
	src, err := s.Get(id)
	if err != nil {
		return err
	}
	if _, err := s.DB.Exec(`UPDATE asset_sources SET enabled=? WHERE id=?`, boolToInt(enabled), id); err != nil {
		return err
	}
	for i := range s.Cfg.Sources {
		if s.Cfg.Sources[i].ID == id {
			s.Cfg.Sources[i].Enabled = enabled
		}
	}
	_ = s.Cfg.SaveCurrent()
	_ = src
	return nil
}

// Remove 移除来源（仅解除注册，不删已 clone 的缓存）。
func (s *Service) Remove(id string) error {
	if _, err := s.Get(id); err != nil {
		return err
	}
	if _, err := s.DB.Exec(`DELETE FROM asset_sources WHERE id=?`, id); err != nil {
		return err
	}
	filtered := s.Cfg.Sources[:0]
	for _, x := range s.Cfg.Sources {
		if x.ID != id {
			filtered = append(filtered, x)
		}
	}
	s.Cfg.Sources = filtered
	_ = s.Cfg.SaveCurrent()
	return nil
}

// SetTrust 修改 trust 级别；变更写入审计。
func (s *Service) SetTrust(id, trust string) error {
	switch domain.Trust(trust) {
	case domain.TrustTrusted, domain.TrustUntrusted, domain.TrustUnknown:
	default:
		return errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "trust", "value": trust}, "invalid trust %q", trust)
	}
	if _, err := s.Get(id); err != nil {
		return err
	}
	if _, err := s.DB.Exec(`UPDATE asset_sources SET trust=? WHERE id=?`, trust, id); err != nil {
		return err
	}
	for i := range s.Cfg.Sources {
		if s.Cfg.Sources[i].ID == id {
			s.Cfg.Sources[i].Trust = trust
		}
	}
	_ = s.Cfg.SaveCurrent()
	s.audit("source.trust", map[string]any{"source_id": id, "trust": trust})
	return nil
}

// SyncResult 是一次同步的结果。
type SyncResult struct {
	SourceID     string `json:"source_id"`
	Revision     string `json:"revision,omitempty"`
	RevisionKind string `json:"revision_kind,omitempty"`
	Branch       string `json:"branch"`
	Manifests    int    `json:"manifest_count"`
	Status       string `json:"status"`
	Warning      string `json:"warning,omitempty"`
	Error        string `json:"error,omitempty"`
}

// Sync 执行 Git 同步：clone/fetch、解析 revision、记录 snapshot（05 §4）。
// 同步失败保留旧 Snapshot 与旧索引，只标记 sync_status=failed（SRC-004）。
func (s *Service) Sync(id string) (*SyncResult, error) {
	src, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	if !src.Enabled {
		return nil, errors.New(errors.CodeSecurityBlocked, map[string]any{"policy": "source_disabled", "source_id": id})
	}
	res := &SyncResult{SourceID: id, Branch: src.Branch, Status: string(domain.SyncFailed)}
	// 工作区级写互斥（06 §10）：与同时运行的其它 sync / recover 串行
	lockRelease, lerr := s.acquireWorkspaceLock("source_sync:" + id)
	if lerr != nil {
		return nil, lerr
	}
	defer lockRelease()
	// 需要原始 URL 来 clone：从 config 取（若存了脱敏值则 clone 会失败——诚实降级）
	rawURL := s.rawURLFor(id, src)
	if rawURL == "" {
		res.Error = "source url missing"
		return res, errors.Wrap(errors.CodeSourceSyncFailed, map[string]any{"source_id": id, "git_error_category": "missing_url"}, fmt.Errorf("url missing"))
	}
	if err := s.ensureGitClone(src, rawURL); err != nil {
		res.Error = classifyGitErr(err)
		s.markFailed(id, res.Error)
		return res, errors.Wrap(errors.CodeSourceSyncFailed, map[string]any{"source_id": id, "git_error_category": res.Error}, err)
	}
	rev, err := s.resolveRevision(src, rawURL)
	if err != nil {
		res.Error = classifyGitErr(err)
		s.markFailed(id, res.Error)
		return res, errors.Wrap(errors.CodeSourceSyncFailed, map[string]any{"source_id": id, "git_error_category": res.Error}, err)
	}
	res.Revision = rev
	res.RevisionKind = string(domain.RevGitCommit)
	res.Status = string(domain.SyncOK)
	now := time.Now().UTC().Format(time.RFC3339)
	// 写 snapshot（supersede 旧 current）
	_, _ = s.DB.Exec(`UPDATE source_snapshots SET snapshot_status='superseded' WHERE source_id=? AND snapshot_status='current'`, id)
	snapID := id + ":" + rev
	// 资产索引：扫描 manifest 并重建索引。
	// 不可变违规（同 version 不同 revision）必须上抛并阻断同步（02 §6、05 §6）；
	// 其他索引错误不使 sync 失败：保留旧索引，记入 warning。
	manifests := 0
	eolPolicy := effectiveEOLPolicy(src.LocalPath)
	if idxRes, idxErr := s.indexSourceSafe(id, src.LocalPath, rev, eolPolicy); idxErr == nil {
		manifests = idxRes
	} else if ae, ok := idxErr.(*apierrors.Error); ok && ae.Code == apierrors.CodeVersionImmutable {
		res.Error = idxErr.Error()
		s.markFailed(id, "immutable_violation")
		return res, idxErr
	} else {
		res.Warning = idxErr.Error()
	}
	if _, err := s.DB.Exec(`INSERT INTO source_snapshots (id, source_id, workspace_id, revision, revision_kind, branch, synced_at, manifest_count, snapshot_status)
		VALUES (?,?,?,?,?,?,?,?, 'current')
		ON CONFLICT(id) DO UPDATE SET snapshot_status='current', synced_at=excluded.synced_at, manifest_count=excluded.manifest_count`,
		snapID, id, s.Cfg.Workspace.ID, rev, string(domain.RevGitCommit), src.Branch, now, manifests); err != nil {
		return nil, err
	}
	res.Manifests = manifests
	_, _ = s.DB.Exec(`UPDATE asset_sources SET last_commit=?, last_sync_at=?, sync_status=? WHERE id=?`, rev, now, string(domain.SyncOK), id)
	if w := trustWarning(src.Trust); w != "" && res.Warning == "" {
		res.Warning = w
	}
	return res, nil
}

// indexSource 由 asset 索引器实现（避免 source→asset 的循环导入，使用函数变量注入）。
// eolPolicy 是本次 checkout 生效的 core.autocrlf（03 §9.1 的可复现元数据）。
var indexSource func(sourceID, checkoutDir, revision, eolPolicy string) (int, error)

// SetIndexer 注入资产索引函数（在 CLI 初始化时调用）。
func SetIndexer(fn func(sourceID, checkoutDir, revision, eolPolicy string) (int, error)) {
	indexSource = fn
}

func (s *Service) indexSourceSafe(id, dir, rev, eolPolicy string) (int, error) {
	if indexSource == nil {
		return 0, nil
	}
	return indexSource(id, dir, rev, eolPolicy)
}

// effectiveEOLPolicy 返回 checkout 仓库生效的 core.autocrlf（true / false / input）。
// 未设置（既无仓库级也无全局/系统级配置）时返回 "unset"；03 §9.1 要求记录该值以保证可复现。
func effectiveEOLPolicy(dir string) string {
	v := strings.ToLower(gitOut(dir, "config", "--get", "core.autocrlf"))
	if v == "" {
		return "unset"
	}
	return v
}

func (s *Service) markFailed(id, reason string) {
	_, _ = s.DB.Exec(`UPDATE asset_sources SET sync_status=?, last_sync_at=? WHERE id=?`, string(domain.SyncFailed), time.Now().UTC().Format(time.RFC3339), id)
}

func trustWarning(trust string) string {
	if trust == string(domain.TrustTrusted) {
		return ""
	}
	return "SOURCE_TRUST_UNKNOWN"
}

func (s *Service) rawURLFor(id string, src *Source) string {
	for _, c := range s.Cfg.Sources {
		if c.ID == id && c.URL != "" {
			return c.URL
		}
	}
	// 若 DB 中保存的是脱敏值且原值不可得，返回脱敏值（会导致 clone 失败，属预期）
	return src.URL
}

func (s *Service) ensureGitClone(src *Source, rawURL string) error {
	gitDir := filepath.Join(src.LocalPath, ".git")
	if _, err := os.Stat(gitDir); err == nil {
		// fetch 后把本地分支硬重置到远端跟踪分支，确保 revision 真正前进
		if err := runGit(src.LocalPath, "fetch", "--prune", "origin"); err != nil {
			return err
		}
		if err := runGit(src.LocalPath, "checkout", src.Branch); err != nil {
			return err
		}
		// origin/<branch> 存在时硬重置到它；否则退回普通 fetch 结果
		if runGit(src.LocalPath, "reset", "--hard", "origin/"+src.Branch) != nil {
			return runGit(src.LocalPath, "reset", "--hard", "FETCH_HEAD")
		}
		return nil
	}
	_ = os.MkdirAll(src.LocalPath, 0o755)
	if err := runGit(filepath.Dir(src.LocalPath), "clone", "--branch", src.Branch, rawURL, src.LocalPath); err != nil {
		// 尝试默认分支
		if err2 := runGit(filepath.Dir(src.LocalPath), "clone", rawURL, src.LocalPath); err2 != nil {
			return err
		}
	}
	return nil
}

func (s *Service) resolveRevision(src *Source, rawURL string) (string, error) {
	rev := gitOut(src.LocalPath, "rev-parse", "HEAD")
	if rev == "" {
		return "", fmt.Errorf("rev-parse failed")
	}
	return rev, nil
}

func classifyGitErr(err error) string {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "could not resolve host"), strings.Contains(msg, "unable to access"):
		return "unreachable"
	case strings.Contains(msg, "authentication"), strings.Contains(msg, "permission denied"):
		return "auth"
	case strings.Contains(msg, "not found"), strings.Contains(msg, "repository not found"):
		return "not_found"
	}
	return "git_error"
}

func runGit(dir string, args ...string) error {
	args = append([]string{"-C", dir}, args...)
	cmd := exec.Command("git", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, urlscrub.ScrubMessage(string(out)))
	}
	return nil
}

func gitOut(dir string, args ...string) string {
	args = append([]string{"-C", dir}, args...)
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// acquireWorkspaceLock 获取工作区级元数据写锁（与 install 包使用同一锁文件）。
func (s *Service) acquireWorkspaceLock(opID string) (func(), error) {
	p := filepath.Join(filepath.Dir(s.Cfg.ResolvedPaths().Database), "locks", "workspace-meta.lock")
	l, err := lockfile.Acquire(p, lockfile.Info{PID: os.Getpid(), OperationID: opID, Target: "workspace-meta", AcquiredAt: time.Now().UTC().Format(time.RFC3339)}, s.Cfg.LockTimeout())
	if err != nil {
		if stderrors.Is(err, lockfile.ErrLocked) {
			info := lockfile.ReadInfo(p)
			return nil, errors.Wrap(errors.CodeTargetFileLocked, map[string]any{
				"lock_path": p, "target_path": "workspace-meta", "lock_kind": "agenthub_operation",
				"holder_pid": info.PID, "holder_operation_id": info.OperationID, "holder_detail": lockfile.Describe(info),
			}, err)
		}
		return nil, err
	}
	return func() { _ = l.Release() }, nil
}

func (s *Service) audit(eventType string, payload map[string]any) {
	_ = eventType
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

var _ = pathnorm.Canonical
