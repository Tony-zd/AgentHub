// Package asset 实现 Asset Registry 应用服务。
//
// 规范来源：docs/design/03-asset-manifest-spec.md、05-asset-source-spec.md。
package asset

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"agenthub.dev/agenthub/internal/application/workflow"
	"agenthub.dev/agenthub/internal/config"
	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/domain/manifest"
	"agenthub.dev/agenthub/internal/errors"
	"agenthub.dev/agenthub/internal/infrastructure/database"
)

// Record 是资产视图模型。
type Record struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description"`
	SourceID    string `json:"source_id"`
	Version     string `json:"version,omitempty"`
	Revision    string `json:"revision,omitempty"`
	ContentHash string `json:"content_hash,omitempty"`
	// EOLPolicy 是建立该版本索引时 checkout 生效的 core.autocrlf（true/false/input/unset）。
	// 03 §9.1：单文件哈希按原始字节计算、不做换行归一，因此必须记录 eol 策略用于复现。
	EOLPolicy    string   `json:"eol_policy,omitempty"`
	RelativePath string   `json:"relative_path,omitempty"`
	Tags         []string `json:"tags"`
	Status       string   `json:"status"`
	// Conflict 标记跨来源同 ID 冲突（SRC-006）。
	Conflict bool `json:"conflict"`
}

// Service 提供资产索引与查询。
type Service struct {
	DB  *database.DB
	Cfg *config.Config
}

// New 构造 Service。
func New(db *database.DB, cfg *config.Config) *Service { return &Service{DB: db, Cfg: cfg} }

// SyncResult 是资产索引的同步结果。
type SyncResult struct {
	SourceID       string   `json:"source_id"`
	Revision       string   `json:"revision"`
	Indexed        int      `json:"indexed"`
	Invalid        []string `json:"invalid"`
	SkippedProject []string `json:"skipped_project"`
}

// IndexSource 扫描来源的 checkout 目录并重建资产索引（03 §8 / 09 §3）。
// 同步失败不影响旧索引（调用方在 source.Sync 成功后调用本方法）。
// eolPolicy 是本次 checkout 生效的 core.autocrlf，随版本记录（03 §9.1）。
func (s *Service) IndexSource(sourceID, checkoutDir, revision, eolPolicy string) (*SyncResult, error) {
	var workspaceID string
	if err := s.DB.QueryRow(`SELECT workspace_id FROM asset_sources WHERE id=?`, sourceID).Scan(&workspaceID); err != nil {
		return nil, err
	}
	res, err := manifest.Scan(checkoutDir)
	if err != nil {
		return nil, err
	}
	out := &SyncResult{SourceID: sourceID, Revision: revision}
	for _, ia := range res.Invalid {
		out.Invalid = append(out.Invalid, ia.Path+": "+ia.Error)
	}
	out.SkippedProject = append(out.SkippedProject, res.SkippedProject...)
	manifest.SortAssets(res.Assets)

	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// 按来源重建（保留其他来源）
	if _, err := tx.Exec(`DELETE FROM assets WHERE source_id=?`, sourceID); err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	for _, a := range res.Assets {
		m := a.Manifest
		rel := relPath(checkoutDir, a.Dir)
		tags, _ := json.Marshal(m.Tags)
		if _, err := tx.Exec(`INSERT OR REPLACE INTO assets
			(id, workspace_id, source_id, name, type, description, relative_path, tags, status)
			VALUES (?,?,?,?,?,?,?,?,?)`,
			m.ID, workspaceID, sourceID, m.Name, manifest.NormalizedType(m.Type), m.Description,
			rel, string(tags), string(domain.AssetAvailable)); err != nil {
			return nil, err
		}
		// 版本不可变检查：同 (source, asset, version) 的“内容”必须一致（按 content_hash + manifest_hash 比较）。
		// 仓库产生新提交时 revision 会变化，但资产内容未变的版本属于幂等同步（不触发不可变违规）；
		// 仅当内容变化时才返回 ASSET_VERSION_IMMUTABLE_VIOLATION。
		var existingRev, existingHash, existingManifestHash string
		err := tx.QueryRow(`SELECT revision, content_hash, COALESCE(manifest_hash,'') FROM asset_versions WHERE source_id=? AND asset_id=? AND version=?`, sourceID, m.ID, m.Version).Scan(&existingRev, &existingHash, &existingManifestHash)
		if err == nil {
			if existingHash != a.ContentHash || existingManifestHash != a.ManifestHash {
				tx.Rollback()
				return nil, errors.New(errors.CodeVersionImmutable, map[string]any{
					"asset_id": m.ID, "version": m.Version, "revisions": []string{existingRev, revision},
					"content_hash": []string{existingHash, a.ContentHash},
				})
			}
			// 内容一致：幂等成功；刷新 revision/commit_sha 指向最新提交，避免旧提交被 GC 后无法安装/物化。
			if existingRev != revision {
				if _, uerr := tx.Exec(`UPDATE asset_versions SET revision=?, commit_sha=?, eol_policy=? WHERE source_id=? AND asset_id=? AND version=?`,
					revision, revision, eolPolicy, sourceID, m.ID, m.Version); uerr != nil {
					tx.Rollback()
					return nil, uerr
				}
			}
		} else if err == sql.ErrNoRows {
			vid := fmt.Sprintf("%s:%s:%s", sourceID, m.ID, m.Version)
			comp, _ := json.Marshal(m.Compatibility)
			if _, err := tx.Exec(`INSERT INTO asset_versions
				(id, workspace_id, source_id, asset_id, version, revision, revision_kind, commit_sha, content_hash, hash_algo_version, eol_policy, manifest_hash, compatibility, created_at)
				VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				vid, workspaceID, sourceID, m.ID, m.Version, revision, string(domain.RevGitCommit), revision,
				a.ContentHash, manifest.HashAlgoVersion, eolPolicy, a.ManifestHash, string(comp), now); err != nil {
				return nil, err
			}
		} else if err != nil {
			return nil, err
		}
		// 依赖重建
		_, _ = tx.Exec(`DELETE FROM asset_dependencies WHERE source_id=? AND asset_id=?`, sourceID, m.ID)
		for i, d := range m.Dependencies {
			_, _ = tx.Exec(`INSERT INTO asset_dependencies (id, workspace_id, source_id, asset_id, dep_id, dep_source, version_constraint, optional)
				VALUES (?,?,?,?,?,?,?,?)`,
				fmt.Sprintf("%s:%s:%d", sourceID, m.ID, i), workspaceID, sourceID, m.ID, d.ID, d.Source, d.Version, boolInt(d.Optional))
		}
		out.Indexed++
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	// 登记 workflow 类型资产（WF-001，07 §6）
	if _, werr := workflow.New(s.DB, s.Cfg).RegisterFromAssets(); werr != nil {
		out.Invalid = append(out.Invalid, "workflow registration: "+werr.Error())
	}
	return out, nil
}

// List 列出资产；query 非空时按 id/name/描述/标签模糊匹配（AST-003）。
func (s *Service) List(query string) ([]*Record, error) {
	like := "%" + strings.ToLower(strings.TrimSpace(query)) + "%"
	rows, err := s.DB.Query(`SELECT a.id, a.name, a.type, a.description, a.source_id, a.relative_path, a.tags, a.status,
			COALESCE(v.version,''), COALESCE(v.revision,''), COALESCE(v.content_hash,''), COALESCE(v.eol_policy,'')
		FROM assets a
		LEFT JOIN asset_versions v ON v.source_id = a.source_id AND v.asset_id = a.id
			AND v.id = (SELECT v2.id FROM asset_versions v2 WHERE v2.source_id = a.source_id AND v2.asset_id = a.id
				ORDER BY v2.created_at DESC, v2.rowid DESC LIMIT 1)
		WHERE lower(a.id) LIKE ? OR lower(a.name) LIKE ? OR lower(a.description) LIKE ? OR lower(a.tags) LIKE ?
		ORDER BY a.id, a.source_id`, like, like, like, like)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Record
	for rows.Next() {
		var r Record
		var tags string
		if err := rows.Scan(&r.ID, &r.Name, &r.Type, &r.Description, &r.SourceID, &r.RelativePath, &tags, &r.Status, &r.Version, &r.Revision, &r.ContentHash, &r.EOLPolicy); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(tags), &r.Tags)
		if r.Tags == nil {
			r.Tags = []string{}
		}
		out = append(out, &r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// 跨来源同 ID 冲突标记（SRC-006）：同一 ID 出现在多个不同来源才算冲突（同来源多版本历史不算）
	sources := map[string]map[string]bool{}
	for _, r := range out {
		if sources[r.ID] == nil {
			sources[r.ID] = map[string]bool{}
		}
		sources[r.ID][r.SourceID] = true
	}
	for _, r := range out {
		r.Conflict = len(sources[r.ID]) > 1
	}
	return out, nil
}

// Get 按 id 查资产（可能多来源，返回全部）。
func (s *Service) Get(id string) ([]*Record, error) {
	rows, err := s.DB.Query(`SELECT a.id, a.name, a.type, a.description, a.source_id, a.relative_path, a.tags, a.status,
			COALESCE(v.version,''), COALESCE(v.revision,''), COALESCE(v.content_hash,''), COALESCE(v.eol_policy,'')
		FROM assets a
		LEFT JOIN asset_versions v ON v.source_id = a.source_id AND v.asset_id = a.id
			AND v.id = (SELECT v2.id FROM asset_versions v2 WHERE v2.source_id = a.source_id AND v2.asset_id = a.id
				ORDER BY v2.created_at DESC, v2.rowid DESC LIMIT 1)
		WHERE a.id = ? ORDER BY a.source_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var exact []*Record
	for rows.Next() {
		var r Record
		var tags string
		if err := rows.Scan(&r.ID, &r.Name, &r.Type, &r.Description, &r.SourceID, &r.RelativePath, &tags, &r.Status, &r.Version, &r.Revision, &r.ContentHash, &r.EOLPolicy); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(tags), &r.Tags)
		if r.Tags == nil {
			r.Tags = []string{}
		}
		r.Conflict = false
		exact = append(exact, &r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(exact) == 0 {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": id}, "asset %q not found", id)
	}
	if len(exact) > 1 {
		for _, r := range exact {
			r.Conflict = true
		}
	}
	return exact, nil
}

// ValidateAll 重新扫描全部启用来源，返回每个来源的校验结果（GOV-002）。
func (s *Service) ValidateAll() ([]*SyncResult, error) {
	rows, err := s.DB.Query(`SELECT id, local_path FROM asset_sources WHERE workspace_id=? AND enabled=1`, s.Cfg.Workspace.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type src struct{ id, path string }
	var srcs []src
	for rows.Next() {
		var x src
		if err := rows.Scan(&x.id, &x.path); err != nil {
			return nil, err
		}
		srcs = append(srcs, x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []*SyncResult
	for _, x := range srcs {
		var rev string
		_ = s.DB.QueryRow(`SELECT COALESCE(last_commit,'') FROM asset_sources WHERE id=?`, x.id).Scan(&rev)
		// 复用上次记录的 eol 策略（validate 不重新 checkout，无法重新探测）
		var eol string
		_ = s.DB.QueryRow(`SELECT COALESCE(eol_policy,'') FROM asset_versions WHERE source_id=? ORDER BY created_at DESC, rowid DESC LIMIT 1`, x.id).Scan(&eol)
		res, err := s.IndexSource(x.id, x.path, rev, eol)
		if err != nil {
			return out, err
		}
		out = append(out, res)
	}
	return out, nil
}

func relPath(root, p string) string {
	r := strings.TrimRight(root, `\/`)
	p = strings.TrimRight(p, `\/`)
	if len(p) > len(r) && strings.EqualFold(p[:len(r)], r) {
		return strings.TrimLeft(p[len(r):], `\/`)
	}
	return p
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
