package agent

// specs 是平台注册表（顺序即自动探测优先级）。
//
// 已核实（官方文档 + 本机实测，2027-01-02）：
//   - WorkBuddy：~/.workbuddy/skills/<id>/SKILL.md（YAML frontmatter: name/description）；
//     MCP 用户级 ~/.workbuddy/mcp.json、项目级 <项目目录>/.workbuddy/mcp.json
//     （来源：workbuddy.cn 官方《MCP》文档，JSON 顶层 mcpServers）。
//   - Trae 国内版（trae-cn）：全局技能 ~/.trae-cn/skills（官方 docs.trae.cn/work_skills）；
//     项目技能 <项目根>/.trae/skills；MCP 用户级 %APPDATA%/Trae CN/User/mcp.json。
//     项目级 MCP <项目根>/.trae/mcp.json 默认关闭，需用户在「设置 > MCP」手动开启。
//     项目技能禁用记录在 <项目根>/.trae/skill-config.json。
//   - Trae 国际版（trae）：全局技能 ~/.trae/skills（官方 docs.trae.ai/ide/skills）；
//     项目技能 <项目根>/.trae/skills；MCP 用户级 %APPDATA%/Trae/User/mcp.json。
//   - CodeBuddy：~/.codebuddy/skills 与项目级 .codebuddy/skills；
//     MCP 用户级优先级 ~/.codebuddy/.mcp.json（推荐）> ~/.codebuddy/mcp.json（已废弃）> ~/.codebuddy.json（旧版），
//     项目级优先级 <项目根>/.mcp.json（推荐）> <项目根>/mcp.json（已废弃）；
//     规则：不合并，只读第一个存在的文件；都不存在时创建最高优先级文件。
//     （来源：codebuddy.cn 官方《MCP 使用文档》与《Directory Structure of .codebuddy》）
//     LOCAL 作用域存于 ~/.codebuddy.json 的 projects.<workspace_path>.mcpServers，优先级 local > project > user。
//   - Codex：~/.codex/skills/<id>；MCP ~/.codex/config.toml（TOML，mcp_servers）。
//   - DSH（DeepSeek Harness）：技能文件式接入——用户级 ~/.dsh/skills/<id>/SKILL.md（及共享 ~/.agents/skills，
//     排除 .system 子目录），项目级 <项目根>/.dsh/skills 与 <项目根>/.agents/skills；
//     默认 watch=true 热监听 SKILL.md/单层 .md（来源：本机安装包 app.asar 内 @deepseek-ai/dsh-skill-filesystem 源码）。
//     MCP 不走 mcp.json，而是 Cordis configuration-only bundle（@deepseek-ai/dsh-mcp-client + plugin_manager），
//     因此 ConfigFormat 留空，config_merge 对其返回 ENV_UNAVAILABLE（尚未实现 bundle placement）。
//
// 待实测（先按约定声明，标注在注释中，不写成跨版本保证）：
//   - WorkBuddy 外部改 mcp.json 后是否需要重开会话/重载才生效；
//   - Trae settings.json 中「项目级 MCP」开关的确切键名（未确认前不代写、不猜键名）；
//   - Trae 国际版 macOS 下 mcp.json 位置（已按 %APPDATA%/Trae 与 Library/Application Support/Trae 列出候选）。
var specs = []Spec{
	{
		ID: "workbuddy", DisplayName: "WorkBuddy",
		ExeNames:                []string{"workbuddy"},
		UserSkillDirs:           []string{".workbuddy/skills"},
		ProjectSkillDir:         ".workbuddy/skills",
		ConfigCandidates:        []string{".workbuddy/mcp.json"},
		ProjectConfigCandidates: []string{".workbuddy/mcp.json"},
		ConfigFormat:            "json",
		ConfigSection:           "mcpServers",
		ProbeDirs:               []string{".workbuddy"},
	},
	{
		ID: "trae-cn", DisplayName: "Trae（国内版）",
		ExeNames:        []string{"trae-cn"},
		UserSkillDirs:   []string{".trae-cn/skills"},
		ProjectSkillDir: ".trae/skills",
		ConfigCandidates: []string{
			"%APPDATA%/Trae CN/User/mcp.json",
			"Library/Application Support/Trae CN/User/mcp.json",
		},
		ProjectConfigCandidates: []string{".trae/mcp.json"},
		ConfigFormat:            "json",
		ConfigSection:           "mcpServers",
		ProbeDirs:               []string{".trae-cn"},
	},
	{
		ID: "trae", DisplayName: "Trae（国际版）",
		ExeNames:        []string{"trae"},
		UserSkillDirs:   []string{".trae/skills"},
		ProjectSkillDir: ".trae/skills",
		ConfigCandidates: []string{
			"%APPDATA%/Trae/User/mcp.json",
			"Library/Application Support/Trae/User/mcp.json",
		},
		ProjectConfigCandidates: []string{".trae/mcp.json"},
		ConfigFormat:            "json",
		ConfigSection:           "mcpServers",
		ProbeDirs:               []string{".trae"},
	},
	{
		ID: "codebuddy", DisplayName: "CodeBuddy",
		ExeNames:                []string{"codebuddy"},
		UserSkillDirs:           []string{".codebuddy/skills"},
		ProjectSkillDir:         ".codebuddy/skills",
		ConfigCandidates:        []string{".codebuddy/.mcp.json", ".codebuddy/mcp.json", ".codebuddy.json"},
		ProjectConfigCandidates: []string{".mcp.json", "mcp.json"},
		ConfigFormat:            "json",
		ConfigSection:           "mcpServers",
		ProbeDirs:               []string{".codebuddy"},
	},
	{
		ID: "codex", DisplayName: "Codex（兼容适配器）",
		ExeNames:                []string{"codex"},
		UserSkillDirs:           []string{".codex/skills"},
		ProjectSkillDir:         ".codex/skills",
		ConfigCandidates:        []string{".codex/config.toml"},
		ProjectConfigCandidates: []string{".codex/config.toml"},
		ConfigFormat:            "toml",
		ConfigSection:           "mcp_servers",
		ProbeDirs:               []string{".codex"},
	},
	{
		ID: "dsh", DisplayName: "DSH（DeepSeek Harness）",
		UserSkillDirs:   []string{".dsh/skills"},
		ProjectSkillDir: ".dsh/skills",
		ProbeDirs:       []string{".dsh"},
	},
}

// All 返回全部平台适配器（按优先级，新实例）。
func All() []*Adapter {
	out := make([]*Adapter, 0, len(specs))
	for _, sp := range specs {
		out = append(out, New(sp))
	}
	return out
}

// Get 按平台标识返回新适配器；未知返回 nil。
func Get(id string) *Adapter {
	for _, sp := range specs {
		if sp.ID == id {
			return New(sp)
		}
	}
	return nil
}

// IDs 返回注册的平台标识（按优先级）。
func IDs() []string {
	out := make([]string, 0, len(specs))
	for _, sp := range specs {
		out = append(out, sp.ID)
	}
	return out
}

// MCPSpecOf 返回平台的 MCP 配置形态（format, section），供历史安装记录（config_merge）解析。
func MCPSpecOf(id string) (format, section string) {
	for _, sp := range specs {
		if sp.ID == id {
			return sp.ConfigFormat, sp.ConfigSection
		}
	}
	return "", ""
}
