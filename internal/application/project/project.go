// Package project 实现 Project Registry 应用服务。
//
// 规范来源：docs/design/04-workspace-project-config-spec.md §3–§7、PRD §5.2。
package project

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/errors"
	"agenthub.dev/agenthub/internal/infrastructure/database"
	"agenthub.dev/agenthub/internal/infrastructure/pathnorm"
)

// Project 是注册项目的视图模型。
type Project struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	Type        string   `json:"type"`
	Description string   `json:"description"`
	GitRemote   string   `json:"git_remote,omitempty"`
	GitBranch   string   `json:"git_branch,omitempty"`
	GitDirty    *bool    `json:"git_dirty,omitempty"`
	Status      string   `json:"status"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
	Tags        []string `json:"tags,omitempty"`
}

// Service 提供项目注册与查询。
type Service struct {
	DB          *database.DB
	WorkspaceID string
}

// New 构造 Service。
func New(db *database.DB, workspaceID string) *Service {
	return &Service{DB: db, WorkspaceID: workspaceID}
}

// AddOptions 是 project add 的入参。
type AddOptions struct {
	Path        string
	Name        string
	Type        string
	Description string
	Tags        []string
}

// Add 注册一个本地项目目录（PRJ-001：可注册任意本地目录，非 Git 允许）。
func (s *Service) Add(opt AddOptions) (*Project, error) {
	if strings.TrimSpace(opt.Path) == "" {
		return nil, errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "path", "value": opt.Path})
	}
	abs, err := pathnorm.Canonical(opt.Path)
	if err != nil {
		return nil, errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "path", "value": opt.Path})
	}
	st, err := os.Stat(abs)
	if err != nil || !st.IsDir() {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "path", "value": opt.Path}, "project path does not exist or is not a directory")
	}
	// 重复注册判定：casefold 后相等即同一路径（04 §7、ODR-008）
	var existingID string
	if err := s.DB.QueryRow(`SELECT id FROM projects WHERE workspace_id=? AND lower(path)=lower(?)`, s.WorkspaceID, abs).Scan(&existingID); err == nil {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "path", "value": opt.Path}, "project already registered as %s", existingID)
	}
	p := &Project{
		ID:          deriveID(opt.Name, abs),
		Name:        firstNonEmpty(opt.Name, baseName(abs)),
		Path:        abs,
		Type:        firstNonEmpty(opt.Type, "other"),
		Description: opt.Description,
		Status:      string(domain.ProjectActive),
		Tags:        opt.Tags,
	}
	if err := validateProjectType(p.Type); err != nil {
		return nil, err
	}
	// Git 信息（PRJ-003）
	remote, branch, dirty := inspectGit(abs)
	p.GitRemote, p.GitBranch, p.GitDirty = remote, branch, dirty
	now := time.Now().UTC().Format(time.RFC3339)
	p.CreatedAt, p.UpdatedAt = now, now

	_, err = s.DB.Exec(`INSERT INTO projects
		(id, workspace_id, name, path, type, description, git_remote, git_branch, git_dirty, status, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		p.ID, s.WorkspaceID, p.Name, p.Path, p.Type, p.Description,
		nullStr(p.GitRemote), nullStr(p.GitBranch), nullBool(p.GitDirty),
		p.Status, p.CreatedAt, p.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("insert project: %w", err)
	}
	// 解析项目声明（04 §3）：存在 agenthub.yaml 且 kind: project 时读取声明
	if decl, err := ReadProjectDeclaration(p.Path); err == nil && decl != nil {
		s.PersistDeclarations(p.ID, decl)
	}
	return p, nil
}

// Get 按 id 查项目。
func (s *Service) Get(id string) (*Project, error) {
	row := s.DB.QueryRow(`SELECT id,name,path,type,description,COALESCE(git_remote,''),COALESCE(git_branch,''),git_dirty,status,created_at,updated_at FROM projects WHERE id=? AND workspace_id=?`, id, s.WorkspaceID)
	p, err := scanProject(row)
	if err == sql.ErrNoRows {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": id}, "project %q not found", id)
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}

// List 列出项目。
func (s *Service) List() ([]*Project, error) {
	rows, err := s.DB.Query(`SELECT id,name,path,type,description,COALESCE(git_remote,''),COALESCE(git_branch,''),git_dirty,status,created_at,updated_at FROM projects WHERE workspace_id=? ORDER BY id`, s.WorkspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Update 修改类型/描述/标签（PRJ-004）。
func (s *Service) Update(id, typ, desc string, tags []string) (*Project, error) {
	p, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	if typ != "" {
		if err := validateProjectType(typ); err != nil {
			return nil, err
		}
		p.Type = typ
	}
	if desc != "" {
		p.Description = desc
	}
	p.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if _, err := s.DB.Exec(`UPDATE projects SET type=?, description=?, updated_at=? WHERE id=?`, p.Type, p.Description, p.UpdatedAt, id); err != nil {
		return nil, err
	}
	return p, nil
}

// Relocate 移动项目路径（PRJ-006：路径变化后显式重新定位）。
func (s *Service) Relocate(id, newPath string) (*Project, error) {
	if _, err := s.Get(id); err != nil {
		return nil, err
	}
	abs, err := pathnorm.Canonical(newPath)
	if err != nil {
		return nil, errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "path", "value": newPath})
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "path", "value": newPath}, "new path does not exist")
	}
	// 冲突检测
	var other string
	if err := s.DB.QueryRow(`SELECT id FROM projects WHERE workspace_id=? AND lower(path)=lower(?) AND id<>?`, s.WorkspaceID, abs, id).Scan(&other); err == nil {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "path", "value": newPath}, "path already registered by another project (%s)", other)
	}
	remote, branch, dirty := inspectGit(abs)
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.DB.Exec(`UPDATE projects SET path=?, git_remote=?, git_branch=?, git_dirty=?, updated_at=? WHERE id=?`,
		abs, nullStr(remote), nullStr(branch), nullBool(dirty), now, id); err != nil {
		return nil, err
	}
	return s.Get(id)
}

// Remove 取消注册：只删除索引，不删除项目目录（04 §5）。
func (s *Service) Remove(id string) error {
	if _, err := s.Get(id); err != nil {
		return err
	}
	_, err := s.DB.Exec(`DELETE FROM projects WHERE id=?`, id)
	return err
}

// Doctor 检查项目登记信息、路径有效性与 Git 状态（PRJ-006）。
func (s *Service) Doctor(id string) (map[string]any, error) {
	p, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	issues := []string{}
	_, statErr := os.Stat(p.Path)
	exists := statErr == nil
	if !exists {
		issues = append(issues, "path does not exist")
	}
	if strings.EqualFold(p.Type, "software") && exists && p.GitRemote == "" {
		// 不强制要求 Git，仅提示
		issues = append(issues, "project is software but has no git remote")
	}
	return map[string]any{
		"project_id": p.ID,
		"path":       p.Path,
		"exists":     exists,
		"git_remote": p.GitRemote,
		"git_branch": p.GitBranch,
		"git_dirty":  p.GitDirty,
		"issues":     issues,
		"ok":         !exists == false && len(issues) == 0,
	}, nil
}

func scanProject(sc interface{ Scan(...any) error }) (*Project, error) {
	p := &Project{}
	var gitDirty sql.NullBool
	err := sc.Scan(&p.ID, &p.Name, &p.Path, &p.Type, &p.Description, &p.GitRemote, &p.GitBranch, &gitDirty, &p.Status, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if gitDirty.Valid {
		v := gitDirty.Bool
		p.GitDirty = &v
	}
	return p, nil
}

// inspectGit 识别 git remote、branch、dirty（PRJ-003）；非 Git 目录返回空。
func inspectGit(dir string) (remote, branch string, dirty *bool) {
	if !isGitRepo(dir) {
		return "", "", nil
	}
	remote = gitOut(dir, "remote", "get-url", "origin")
	branch = gitOut(dir, "rev-parse", "--abbrev-ref", "HEAD")
	status := gitOut(dir, "status", "--porcelain")
	d := status != ""
	return remote, branch, &d
}

func isGitRepo(dir string) bool {
	return fileExists(dir + string(os.PathSeparator) + ".git")
}

func gitOut(dir string, args ...string) string {
	args = append([]string{"-C", dir}, args...)
	cmd := exec.Command("git", args...)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func baseName(p string) string {
	// 取最后一个路径分隔符之后的片段
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '\\' || p[i] == '/' {
			return p[i+1:]
		}
	}
	return p
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullBool(b *bool) any {
	if b == nil {
		return nil
	}
	return *b
}

func validateProjectType(t string) error {
	switch t {
	case "software", "documentation", "knowledge", "automation", "research", "other":
		return nil
	}
	return errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "type", "value": t}, "invalid project type %q", t)
}

// deriveID 由名称/路径派生一个稳定的 kebab-case 项目 ID。
func deriveID(name, abs string) string {
	base := strings.ToLower(strings.TrimSpace(name))
	if base == "" {
		base = strings.ToLower(baseName(abs))
	}
	var b strings.Builder
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '_' || r == '-' || r == '.' || r == '\\' || r == '/':
			b.WriteByte('-')
		default:
			b.WriteRune(r)
		}
	}
	id := strings.Trim(b.String(), "-")
	if id == "" {
		id = "project"
	}
	return id
}

// tagsJSON 仅用于序列化占位。
func tagsJSON(tags []string) string {
	b, _ := json.Marshal(tags)
	return string(b)
}
