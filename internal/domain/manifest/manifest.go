// Package manifest 实现 AI Asset Manifest（agenthub.yaml）的解析与校验。
//
// 规范来源：docs/design/03-asset-manifest-spec.md。
package manifest

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/errors"
)

// Manifest 是资产 Manifest 的结构（03 §3）。
type Manifest struct {
	SchemaVersion int      `yaml:"schema_version"`
	Kind          string   `yaml:"kind"`
	ID            string   `yaml:"id"`
	Name          string   `yaml:"name"`
	Version       string   `yaml:"version"`
	Type          string   `yaml:"type"`
	Description   string   `yaml:"description"`
	Tags          []string `yaml:"tags"`
	Compatibility struct {
		Agents []struct {
			ID      string `yaml:"id"`
			Version string `yaml:"version"`
		} `yaml:"agents"`
		Platforms []string `yaml:"platforms"`
	} `yaml:"compatibility"`
	Entrypoints  map[string]string `yaml:"entrypoints"`
	Dependencies []Dependency      `yaml:"dependencies"`
	License      string            `yaml:"license"`
	Authors      []string          `yaml:"authors"`
	Homepage     string            `yaml:"homepage"`
	Security     struct {
		ExecutesScripts     bool     `yaml:"executes_scripts"`
		NetworkAccess       bool     `yaml:"network_access"`
		RequiredPermissions []string `yaml:"required_permissions"`
	} `yaml:"security"`
	Install map[string]any `yaml:"install"`
	// Executor / Requirements 仅 workflow 类型资产使用（WF-001/002，07 §6）。
	Executor     string   `yaml:"executor"`
	Requirements []string `yaml:"requirements"`
	// MCP 仅 type: mcp 资产使用：声明要登记到 Agent 配置中的 Server 定义（07 §5）。
	MCP *MCPConfig `yaml:"mcp"`

	// Raw 保留原始映射，供未知字段 warning 使用。
	Raw map[string]any `yaml:"-"`
	// Warnings 记录解析期的非致命问题。
	Warnings []string `yaml:"-"`
	// Legacy 表示来自 v0.1.0 无 kind 的推断。
	Legacy bool `yaml:"-"`
}

// MCPConfig 是 type: mcp 资产的 Server 定义（写入 Agent 配置的 mcp_servers.<server>）。
// Env 中的值保持原文（如 "${GITHUB_TOKEN}" 引用），不展开、不落日志（07 §5）。
type MCPConfig struct {
	Server  string            `yaml:"server"`
	Command string            `yaml:"command"`
	Args    []string          `yaml:"args"`
	Env     map[string]string `yaml:"env"`
}

// Dependency 是资产依赖条目（03 §5）。
type Dependency struct {
	ID       string `yaml:"id"`
	Source   string `yaml:"source"`
	Version  string `yaml:"version"`
	Optional bool   `yaml:"optional"`
}

var (
	idRe        = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{2,63}$`)
	semverRe    = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
	mcpServerRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	knownKeys   = map[string]bool{
		"schema_version": true, "kind": true, "id": true, "name": true, "version": true,
		"type": true, "description": true, "tags": true, "compatibility": true,
		"entrypoints": true, "dependencies": true, "license": true, "authors": true,
		"homepage": true, "security": true, "install": true,
		"executor": true, "requirements": true, "mcp": true,
	}
)

// Load 读取并校验资产根目录的 agenthub.yaml。
func Load(assetDir string) (*Manifest, error) {
	p := filepath.Join(assetDir, "agenthub.yaml")
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	return Parse(b, p)
}

// Parse 解析 Manifest 字节。
// kind 非 asset 时返回 MANIFEST_KIND_INVALID（03 §3.1）。
func Parse(b []byte, path string) (*Manifest, error) {
	var raw map[string]any
	if err := yaml.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	kind, _ := raw["kind"].(string)
	if kind == "" {
		// 兼容 v0.1.0：缺 kind 时按 id 存在且无 project 顶层键推断为 asset，并 warning
		if _, hasID := raw["id"]; hasID {
			if _, hasProject := raw["project"]; !hasProject {
				kind = "asset"
			}
		}
	}
	if kind != "asset" {
		return nil, errors.New(errors.CodeManifestKindInvalid, map[string]any{"path": path})
	}
	var m Manifest
	if err := yaml.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	m.Raw = raw
	m.Legacy = raw["kind"] == nil
	return &m, nil
}

// Validate 按 03 §9 校验 Manifest 与资产目录结构。
// 返回：错误（阻断）与 warnings（非致命）。
func (m *Manifest) Validate(assetDir string) (warnings []string, err error) {
	if m.SchemaVersion == 0 {
		return nil, fmt.Errorf("manifest: schema_version is required")
	}
	if m.SchemaVersion != 1 {
		return nil, fmt.Errorf("manifest: unsupported schema_version %d", m.SchemaVersion)
	}
	if m.Legacy {
		warnings = append(warnings, "manifest has no kind field (inferred asset, v0.1.0 compatibility)")
	}
	if m.ID == "" || !idRe.MatchString(m.ID) {
		return warnings, fmt.Errorf("manifest: invalid id %q (lowercase kebab-case 3-64 chars)", m.ID)
	}
	if m.Version == "" || !semverRe.MatchString(m.Version) {
		return warnings, fmt.Errorf("manifest: invalid version %q (SemVer required)", m.Version)
	}
	if m.Type == "" {
		return warnings, fmt.Errorf("manifest: type is required")
	}
	if !ValidAssetType(m.Type) {
		// 未知类型允许索引为 unknown（02 §5），不阻断
		warnings = append(warnings, fmt.Sprintf("unknown asset type %q indexed as unknown", m.Type))
	}
	if m.Name == "" {
		return warnings, fmt.Errorf("manifest: name is required")
	}
	// 入口文件存在性（若声明）
	for k, rel := range m.Entrypoints {
		if rel == "" {
			continue
		}
		full := filepath.Join(assetDir, rel)
		if !within(assetDir, full) {
			return warnings, fmt.Errorf("manifest: entrypoint %q escapes asset root", k)
		}
		if _, err := os.Stat(full); err != nil {
			return warnings, fmt.Errorf("manifest: entrypoint %q missing: %s", k, rel)
		}
	}
	// 未知字段 warning（允许扩展字段）
	for k := range m.Raw {
		if !knownKeys[k] {
			warnings = append(warnings, fmt.Sprintf("unknown manifest field %q", k))
		}
	}
	// MCP 资产必须声明 mcp 段（07 §5）
	if domain.AssetType(m.Type) == domain.TypeMCP {
		if m.MCP == nil || strings.TrimSpace(m.MCP.Server) == "" || strings.TrimSpace(m.MCP.Command) == "" {
			return warnings, fmt.Errorf("manifest: type mcp requires an mcp section with server and command")
		}
		if !mcpServerRe.MatchString(m.MCP.Server) {
			return warnings, fmt.Errorf("manifest: invalid mcp server name %q", m.MCP.Server)
		}
	}
	// 依赖引用
	for _, d := range m.Dependencies {
		if d.ID == "" {
			return warnings, fmt.Errorf("manifest: dependency with empty id")
		}
	}
	return warnings, nil
}

// ValidAssetType 判断是否属于 02 §5 的资产类型枚举（含 unknown）。
func ValidAssetType(t string) bool {
	switch domain.AssetType(t) {
	case domain.TypeSkill, domain.TypeMCP, domain.TypeRule, domain.TypePrompt,
		domain.TypeAgentProfile, domain.TypeWorkflow, domain.TypeTemplate, domain.TypeScript, domain.TypeUnknown:
		return true
	}
	return false
}

// NormalizedType 返回枚举化后的类型（未知类型归为 unknown）。
func NormalizedType(t string) string {
	if !ValidAssetType(t) {
		return string(domain.TypeUnknown)
	}
	return t
}

// within 判断目标是否位于根内（简单前缀检查）。
func within(root, target string) bool {
	r := filepath.Clean(root)
	t := filepath.Clean(target)
	rel, err := filepath.Rel(r, t)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
