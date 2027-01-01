// Package agent 实现多平台 Agent Adapter 与注册表（07 §3）。
//
// 设计约束（与 07 §2 一致）：
//   - 探测顺序确定化；探测不到返回 ENV_UNAVAILABLE（退出码 7），绝不猜测路径；
//   - 每个平台的路径规则与配置形态集中在 Spec（specs.go），不散落硬编码；
//   - 探测结果写入 environments 快照表；测试通过环境变量注入覆盖。
//
// 平台优先级（自动探测顺序）：workbuddy > trae-cn > trae > codebuddy > codex > dsh。
// 国内平台（WorkBuddy / Trae 国内版 / Trae 国际版 / CodeBuddy）为一等目标，
// Codex 为兼容适配器；DSH 支持技能文件式接入（MCP 需 Cordis bundle，暂为 config_merge 拒绝）。
package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"

	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/errors"
)

// Spec 是平台声明（路径与配置形态集中在此）。
type Spec struct {
	// ID 是平台标识（也用于 CLI --target 与 DB target_agent）。
	ID string
	// DisplayName 是展示名。
	DisplayName string
	// ExeNames 是 PATH 中可执行文件的候选名（仅用于版本/存在性探测）。
	ExeNames []string
	// UserSkillDirs 是用户级技能目录候选（相对 HOME，按顺序取第一个存在者）。
	UserSkillDirs []string
	// ProjectSkillDir 是项目级技能目录（相对项目根）。空表示平台未声明。
	ProjectSkillDir string
	// ConfigCandidates 是用户级 MCP 配置文件候选（相对 HOME，或含 %APPDATA% 占位）。
	// 规则与客户端一致：按顺序取第一个已存在的文件写入；都不存在时写入第一个（最高优先级）。
	ConfigCandidates []string
	// ProjectConfigCandidates 是项目级 MCP 配置文件候选（相对项目根，按优先级）。
	// 空表示平台未声明项目级 MCP 配置。
	ProjectConfigCandidates []string
	// ConfigFormat 是 MCP 配置文件格式：toml | json。"": 不支持 config_merge。
	ConfigFormat string
	// ConfigSection 是 MCP Server 表的顶层键：mcp_servers（Codex）或 mcpServers（JSON 平台）。
	ConfigSection string
	// ProbeDirs 是探测型平台的安装痕迹（相对 HOME，存在即视为已安装）。
	ProbeDirs []string
	// ProbeOnly 表示该平台尚无已验证的文件式资产落点（只探测、不提供安装）。
	ProbeOnly bool
}

// Paths 是环境探测结果快照（同时用作 tests 的 Override 载体）。
type Paths struct {
	Agent         string   `json:"agent"`
	DisplayName   string   `json:"display_name,omitempty"`
	Executable    string   `json:"executable,omitempty"`
	Version       string   `json:"version,omitempty"`
	GlobalSkills  string   `json:"global_skills,omitempty"`
	ConfigPath    string   `json:"config_path,omitempty"`
	ConfigFormat  string   `json:"config_format,omitempty"`
	ConfigSection string   `json:"config_section,omitempty"`
	Detected      bool     `json:"detected"`
	ProbeOnly     bool     `json:"probe_only,omitempty"`
	CheckedPaths  []string `json:"checked_paths"`
}

// Adapter 是某平台的适配器实例（每次 Get/All 都新建，避免 Paths 跨操作互染）。
type Adapter struct {
	spec Spec
	// Paths 是最近一次探测结果；为空时由 Detect 填充。
	Paths Paths
	// Override 供测试注入（非空时跳过自动探测）。
	Override *Paths
}

// New 按 Spec 构造适配器。
func New(spec Spec) *Adapter { return &Adapter{spec: spec} }

// ID 返回平台标识。
func (a *Adapter) ID() string { return a.spec.ID }

// DisplayName 返回平台展示名。
func (a *Adapter) DisplayName() string { return a.spec.DisplayName }

// Spec 返回平台声明（只读副本用途）。
func (a *Adapter) Spec() Spec { return a.spec }

// MCPConfigFormat 返回平台声明的 MCP 配置形态（format, section）；不支持时返回空串。
func (a *Adapter) MCPConfigFormat() (format, section string) {
	return a.spec.ConfigFormat, a.spec.ConfigSection
}

// Capabilities 返回能力声明（含版本适用范围，07 §2）。
func (a *Adapter) Capabilities() []map[string]any {
	if a.spec.ProbeOnly {
		return []map[string]any{}
	}
	caps := []map[string]any{
		{"id": "file_tree", "versions": ">=0.1.0", "scope": []string{"global", "project"}},
	}
	if a.spec.ConfigFormat != "" {
		caps = append(caps, map[string]any{
			"id": "config_merge", "versions": ">=0.1.0",
			"scope":  []string{"global", "project"},
			"format": a.spec.ConfigFormat, "section": a.spec.ConfigSection,
		})
	}
	return caps
}

// Detect 按确定顺序探测平台环境（07 §2 探测契约）。
func (a *Adapter) Detect() (Paths, error) {
	base := Paths{
		Agent: a.spec.ID, DisplayName: a.spec.DisplayName,
		ConfigFormat: a.spec.ConfigFormat, ConfigSection: a.spec.ConfigSection,
	}
	if a.Override != nil {
		p := *a.Override
		if p.Agent == "" {
			p.Agent = a.spec.ID
		}
		if p.DisplayName == "" {
			p.DisplayName = a.spec.DisplayName
		}
		if p.ConfigFormat == "" {
			p.ConfigFormat = a.spec.ConfigFormat
		}
		if p.ConfigSection == "" {
			p.ConfigSection = a.spec.ConfigSection
		}
		if a.spec.ProbeOnly {
			p.ProbeOnly = true
		}
		a.Paths = p
		return p, nil
	}

	p := base
	var checked []string
	home, _ := os.UserHomeDir()
	if ov := os.Getenv(envKey(a.spec.ID, "HOME_OVERRIDE")); ov != "" {
		home = ov
		checked = append(checked, "HOME_OVERRIDE:"+ov)
	}

	// 测试/显式注入：SKILLS_OVERRIDE / CONFIG_OVERRIDE 直接给定路径，跳过自动探测。
	if ov := os.Getenv(envKey(a.spec.ID, "SKILLS_OVERRIDE")); ov != "" {
		p.GlobalSkills = ov
		p.Executable = ov
		p.Version = "test"
		p.Detected = true
		if a.spec.ConfigFormat != "" {
			p.ConfigPath = filepath.Join(ov, a.defaultConfigBase())
		}
		checked = append(checked, "SKILLS_OVERRIDE:"+ov)
	}
	if ov := os.Getenv(envKey(a.spec.ID, "CONFIG_OVERRIDE")); ov != "" {
		p.ConfigPath = ov
		checked = append(checked, "CONFIG_OVERRIDE:"+ov)
	}

	// 1) 可执行文件：PATH 查找（仅作候选，不猜测最终路径）
	if p.Executable == "" {
		for _, name := range a.spec.ExeNames {
			checked = append(checked, "PATH:"+name)
			if exe, err := exec.LookPath(name); err == nil {
				p.Executable = exe
				break
			}
		}
	}
	// 2) 用户级技能目录（仅当目录存在时才认定）
	if p.GlobalSkills == "" {
		for _, rel := range a.spec.UserSkillDirs {
			cand := filepath.Join(home, filepath.FromSlash(rel))
			checked = append(checked, cand)
			if st, err := os.Stat(cand); err == nil && st.IsDir() {
				p.GlobalSkills = cand
				break
			}
		}
	}
	// 3) 用户级 MCP 配置文件（仅当文件存在时才认定；不存在的期望路径由 ConfigTarget 给出）
	if p.ConfigPath == "" {
		for _, c := range a.spec.ConfigCandidates {
			cand, ok := resolveCandidate(c, home)
			if !ok {
				continue
			}
			checked = append(checked, cand)
			if _, err := os.Stat(cand); err == nil {
				p.ConfigPath = cand
				break
			}
		}
	}
	// 4) 探测型线索：安装痕迹目录存在即视为已安装（如 ~/.dsh、~/.trae-cn）。
	//    注意：不再据此置 probe-only；probe-only 只由 Spec.ProbeOnly 显式声明。
	if p.GlobalSkills == "" && p.ConfigPath == "" && p.Executable == "" {
		for _, rel := range a.spec.ProbeDirs {
			cand := filepath.Join(home, filepath.FromSlash(rel))
			checked = append(checked, cand)
			if st, err := os.Stat(cand); err == nil && st.IsDir() {
				p.Detected = true
				break
			}
		}
	}
	p.CheckedPaths = checked

	// 5) 版本探测（仅在真实可执行文件存在时）
	if p.Executable != "" && p.Version == "" {
		if out, err := exec.Command(p.Executable, "--version").Output(); err == nil {
			v := strings.TrimSpace(string(out))
			// 有些平台（如 Trae）--version 输出多行（Electron/架构信息），只取首行
			if i := strings.IndexAny(v, "\r\n"); i >= 0 {
				v = strings.TrimSpace(v[:i])
			}
			p.Version = v
		}
	}
	// 6) 判定：三类线索全无 → ENV_UNAVAILABLE
	if p.Executable == "" && p.GlobalSkills == "" && p.ConfigPath == "" && !p.Detected {
		a.Paths = p
		return p, errors.New(errors.CodeEnvUnavailable, map[string]any{"agent": a.spec.ID, "checked_paths": checked})
	}
	p.Detected = true
	if a.spec.ProbeOnly {
		p.ProbeOnly = true
	}
	a.Paths = p
	return p, nil
}

// Inspect 返回环境信息（与 Detect 相同，保留 07 §2 接口名）。
func (a *Adapter) Inspect() (Paths, error) { return a.Detect() }

// ensureDetected 在未探测过时先执行 Detect（install 路径不要求调用方预先探测）。
func (a *Adapter) ensureDetected() error {
	if a.Override != nil || a.Paths.Detected {
		return nil
	}
	_, err := a.Detect()
	return err
}

// TargetRoot 返回指定 scope/project 的安装目标根目录（file_tree placement）。
func (a *Adapter) TargetRoot(scope string, projectPath string) (string, error) {
	if a.spec.ProbeOnly {
		return "", errors.Newf(errors.CodeEnvUnavailable,
			map[string]any{"agent": a.spec.ID, "reason": "probe_only"},
			"agent %q has no verified asset layout yet (probe-only adapter)", a.spec.ID)
	}
	if err := a.ensureDetected(); err != nil {
		return "", err
	}
	switch domain.Scope(scope) {
	case domain.ScopeGlobal:
		if a.Paths.GlobalSkills != "" {
			return a.Paths.GlobalSkills, nil
		}
		// 平台已探测到（可执行文件或安装痕迹目录存在），但技能目录尚未创建：
		// 使用声明的用户级技能目录首个候选作为期望落点（安装时按需创建）。
		if exp := a.expectedSkillDir(); exp != "" {
			return exp, nil
		}
		return "", errors.New(errors.CodeEnvUnavailable, map[string]any{"agent": a.spec.ID, "checked_paths": a.Paths.CheckedPaths})
	case domain.ScopeProject:
		if projectPath == "" {
			return "", errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "project", "value": ""})
		}
		if a.spec.ProjectSkillDir == "" {
			return "", errors.Newf(errors.CodeEnvUnavailable,
				map[string]any{"agent": a.spec.ID, "reason": "no_project_skill_dir"},
				"agent %q does not declare a project-level skill directory", a.spec.ID)
		}
		return filepath.Join(projectPath, filepath.FromSlash(a.spec.ProjectSkillDir)), nil
	}
	return "", errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "scope", "value": scope}, "invalid scope %q", scope)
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
// 多候选平台（如 CodeBuddy）的规则与客户端一致：按优先级取第一个已存在的文件；
// 都不存在时返回最高优先级候选（安装时按需创建）；不猜测其它位置。
func (a *Adapter) ConfigTarget(scope string, projectPath string) (string, error) {
	if a.spec.ConfigFormat == "" {
		reason := "no_mcp_config"
		msg := "agent %q does not declare an MCP config file"
		if a.spec.ID == "dsh" {
			reason = "mcp_via_bundle"
			msg = "agent %q manages MCP via Cordis bundles (@deepseek-ai/dsh-mcp-client), not a JSON/TOML config file; bundle placement is not implemented yet"
		}
		return "", errors.Newf(errors.CodeEnvUnavailable,
			map[string]any{"agent": a.spec.ID, "reason": reason}, msg, a.spec.ID)
	}
	if err := a.ensureDetected(); err != nil {
		return "", err
	}
	switch domain.Scope(scope) {
	case domain.ScopeGlobal:
		if a.Paths.ConfigPath != "" {
			return a.Paths.ConfigPath, nil
		}
		if cand := a.expectedConfigPath(); cand != "" {
			return cand, nil
		}
		return "", errors.New(errors.CodeEnvUnavailable, map[string]any{"agent": a.spec.ID, "checked_paths": a.Paths.CheckedPaths})
	case domain.ScopeProject:
		if projectPath == "" {
			return "", errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "project", "value": ""})
		}
		if len(a.spec.ProjectConfigCandidates) == 0 {
			return "", errors.Newf(errors.CodeEnvUnavailable,
				map[string]any{"agent": a.spec.ID, "reason": "no_project_config"},
				"agent %q does not declare a project-level MCP config", a.spec.ID)
		}
		if cand := a.projectConfigPath(projectPath); cand != "" {
			return cand, nil
		}
		return "", errors.New(errors.CodeEnvUnavailable, map[string]any{"agent": a.spec.ID, "checked_paths": []string{projectPath}})
	}
	return "", errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "scope", "value": scope}, "invalid scope %q", scope)
}

// home 返回平台用户主目录（尊重 HOME_OVERRIDE 测试注入）。
func (a *Adapter) home() string {
	home, _ := os.UserHomeDir()
	if ov := os.Getenv(envKey(a.spec.ID, "HOME_OVERRIDE")); ov != "" {
		home = ov
	}
	return home
}

// expectedSkillDir 返回平台声明的用户级技能目录首个候选（可能尚未创建）。
func (a *Adapter) expectedSkillDir() string {
	if len(a.spec.UserSkillDirs) == 0 {
		return ""
	}
	return filepath.Join(a.home(), filepath.FromSlash(a.spec.UserSkillDirs[0]))
}

// projectConfigPath 解析项目级 MCP 配置：按优先级取第一个已存在的候选，都不存在返回首个候选。
func (a *Adapter) projectConfigPath(projectPath string) string {
	var first string
	for _, c := range a.spec.ProjectConfigCandidates {
		cand, ok := resolveCandidate(c, projectPath)
		if !ok {
			continue
		}
		if first == "" {
			first = cand
		}
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	return first
}

// expectedConfigPath 返回平台声明的（可能尚未创建的）用户级 MCP 配置路径（最高优先级候选）。
func (a *Adapter) expectedConfigPath() string {
	if len(a.spec.ConfigCandidates) == 0 {
		return ""
	}
	home := a.home()
	for _, c := range a.spec.ConfigCandidates {
		if cand, ok := resolveCandidate(c, home); ok {
			return cand
		}
	}
	return ""
}

// defaultConfigBase 返回 SKILLS_OVERRIDE 注入时配置文件在覆盖目录内的默认文件名。
func (a *Adapter) defaultConfigBase() string {
	for _, c := range a.spec.ConfigCandidates {
		base := filepath.Base(filepath.FromSlash(c))
		if base != "" && base != "." && base != string(filepath.Separator) {
			return base
		}
	}
	if a.spec.ConfigFormat == "json" {
		return "mcp.json"
	}
	return "config.toml"
}

// ValidateInstall 检查安装结果仍可被发现（简化：目标根存在）。
func (a *Adapter) ValidateInstall(targetRoot string) error {
	if _, err := os.Stat(targetRoot); err != nil {
		return errors.New(errors.CodeEnvUnavailable, map[string]any{"agent": a.spec.ID, "checked_paths": []string{targetRoot}})
	}
	return nil
}

// resolveCandidate 解析候选路径：支持 Windows 的 %VAR% 与 Go 的 $VAR 两种占位；
// 引用的环境变量缺失时视为该候选不可用（跳过，不猜测路径）。
func resolveCandidate(c, home string) (string, bool) {
	for {
		i := strings.Index(c, "%")
		if i < 0 {
			break
		}
		j := strings.Index(c[i+1:], "%")
		if j < 0 {
			break
		}
		name := c[i+1 : i+1+j]
		val := os.Getenv(name)
		if val == "" {
			return "", false
		}
		c = c[:i] + val + c[i+1+j+1:]
	}
	c = os.ExpandEnv(c)
	if filepath.IsAbs(c) {
		return filepath.Clean(c), true
	}
	return filepath.Join(home, filepath.FromSlash(c)), true
}

// envKey 生成平台级覆盖环境变量名：AGENTHUB_<ID>_<SUFFIX>（ID 非字母数字转下划线并大写）。
func envKey(id, suffix string) string {
	var b strings.Builder
	b.WriteString("AGENTHUB_")
	for _, r := range strings.ToUpper(id) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	b.WriteString("_")
	b.WriteString(suffix)
	return b.String()
}
