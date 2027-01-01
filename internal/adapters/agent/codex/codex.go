// Package codex 实现 Codex Agent Adapter（07 §3）。
//
// 设计约束：
//   - 探测顺序确定化；探测不到返回 ENV_UNAVAILABLE（退出码 7），绝不猜测路径；
//   - 探测结果（版本、目录、配置路径）写入 environments 快照表；
//   - 路径规则集中配置，测试可注入覆盖，不把未核实的路径写成跨版本保证。
package codex

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/errors"
)

// Adapter 是 Codex 适配器。
type Adapter struct {
	// Paths 是探测到的环境；为空时由 Detect 填充。
	Paths Paths
	// Override 供测试注入（非空时跳过自动探测）。
	Override *Paths
}

// Paths 是 Codex 环境的关键路径快照。
type Paths struct {
	Executable    string   `json:"executable"`
	Version       string   `json:"version"`
	GlobalSkills  string   `json:"global_skills"`
	ProjectSkills string   `json:"project_skills_prefix"`
	ConfigPath    string   `json:"config_path"`
	Detected      bool     `json:"detected"`
	CheckedPaths  []string `json:"checked_paths"`
}

// ID 返回适配器标识。
func (a *Adapter) ID() string { return "codex" }

// Detect 按确定顺序探测 Codex 环境（07 §2 探测契约）。
func (a *Adapter) Detect() (Paths, error) {
	if a.Override != nil {
		a.Paths = *a.Override
		return a.Paths, nil
	}
	home, _ := os.UserHomeDir()
	var checked []string
	p := Paths{}
	// 1) 可执行文件：PATH 查找，再查常见安装位置（仅作候选，不猜测最终路径）
	if exe, err := exec.LookPath("codex"); err == nil {
		p.Executable = exe
		checked = append(checked, "PATH:codex")
	} else {
		checked = append(checked, "PATH:codex")
	}
	// 2) 用户级 Skills 目录（仅当目录存在时才认定）
	global := filepath.Join(home, ".codex", "skills")
	if st, err := os.Stat(global); err == nil && st.IsDir() {
		p.GlobalSkills = global
	}
	checked = append(checked, global)
	// 3) 配置文件
	cfg := filepath.Join(home, ".codex", "config.toml")
	if _, err := os.Stat(cfg); err == nil {
		p.ConfigPath = cfg
	}
	checked = append(checked, cfg)
	p.CheckedPaths = checked
	// 4) 版本探测
	if p.Executable != "" {
		if out, err := exec.Command(p.Executable, "--version").Output(); err == nil {
			p.Version = strings.TrimSpace(string(out))
		}
	}
	// 判定：可执行缺失或 skills 目录缺失 → ENV_UNAVAILABLE
	if p.Executable == "" && p.GlobalSkills == "" && p.ConfigPath == "" {
		a.Paths = p
		return p, errors.New(errors.CodeEnvUnavailable, map[string]any{"agent": "codex", "checked_paths": checked})
	}
	p.Detected = true
	a.Paths = p
	return p, nil
}

// TargetRoot 返回指定 scope/project 的安装目标根目录。
// 注意：路径来自探测结果，不得在 Asset Service 中硬编码（06 §2）。
func (a *Adapter) TargetRoot(scope string, projectPath string) (string, error) {
	if a.Override != nil {
		a.Paths = *a.Override
	}
	if a.Paths.GlobalSkills == "" {
		return "", errors.New(errors.CodeEnvUnavailable, map[string]any{"agent": "codex", "checked_paths": a.Paths.CheckedPaths})
	}
	switch domain.Scope(scope) {
	case domain.ScopeGlobal:
		return a.Paths.GlobalSkills, nil
	case domain.ScopeProject:
		if projectPath == "" {
			return "", errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "project", "value": ""})
		}
		// 项目级 Skills 目录：<project>/.codex/skills（约定，需实测确认）
		return filepath.Join(projectPath, ".codex", "skills"), nil
	}
	return "", errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "scope", "value": scope}, "invalid scope %q", scope)
}

// Capabilities 返回能力声明（含版本适用范围）。
func (a *Adapter) Capabilities() []map[string]any {
	return []map[string]any{
		{"id": "file_tree", "versions": ">=0.1.0", "scope": []string{"global", "project"}},
		{"id": "config_merge", "versions": ">=0.1.0", "scope": []string{"global", "project"}, "format": "toml", "section": "mcp_servers"},
	}
}

// PlanInstall 返回目标根与放置方式（由 LifecycleService 生成具体文件计划）。
func (a *Adapter) PlanInstall(assetID, scope, projectPath string) (root string, placement string, err error) {
	root, err = a.TargetRoot(scope, projectPath)
	if err != nil {
		return "", "", err
	}
	return root, string(domain.PlacementFileTree), nil
}

// ConfigTarget 返回 placement=config_merge 的目标配置文件路径（07 §5）。
// 全局：~/.codex/config.toml；项目：<project>/.codex/config.toml。
// 文件不存在时返回期望路径（安装时按需创建）；目录不存在不自动猜测其它位置。
func (a *Adapter) ConfigTarget(scope string, projectPath string) (string, error) {
	if a.Override != nil {
		a.Paths = *a.Override
	}
	switch domain.Scope(scope) {
	case domain.ScopeGlobal:
		if a.Paths.ConfigPath == "" {
			return "", errors.New(errors.CodeEnvUnavailable, map[string]any{"agent": "codex", "checked_paths": a.Paths.CheckedPaths})
		}
		return a.Paths.ConfigPath, nil
	case domain.ScopeProject:
		if projectPath == "" {
			return "", errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "project", "value": ""})
		}
		return filepath.Join(projectPath, ".codex", "config.toml"), nil
	}
	return "", errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "scope", "value": scope}, "invalid scope %q", scope)
}

// ValidateInstall 检查安装结果是否仍可被 Codex 发现（简化：目标根存在）。
func (a *Adapter) ValidateInstall(targetRoot string) error {
	if _, err := os.Stat(targetRoot); err != nil {
		return errors.New(errors.CodeEnvUnavailable, map[string]any{"agent": "codex", "checked_paths": []string{targetRoot}})
	}
	return nil
}
