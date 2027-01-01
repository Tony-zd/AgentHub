package agent

// specs 是平台注册表（顺序即自动探测优先级）。
//
// 已核实（本机实测，2027-01-01）：
//   - WorkBuddy：~/.workbuddy/skills/<id>/SKILL.md（YAML frontmatter: name/description）；
//     MCP 约定 ~/.workbuddy/mcp.json（JSON，本机尚无该文件）。
//   - Trae：~/.trae/skills/<id>/SKILL.md；MCP 位于 %APPDATA%/Trae CN/User/mcp.json，
//     顶层 mcpServers（条目含 command/args/env/fromGalleryId）。Trae 与 Trae CN 为两个通道目录。
//   - CodeBuddy：~/.codebuddy/skills/<id>/SKILL.md；MCP ~/.codebuddy/mcp.json（顶层 mcpServers）。
//   - Codex：~/.codex/skills/<id>；MCP ~/.codex/config.toml（TOML，mcp_servers）。
//
// 待实测（先按约定声明，标注在注释中，不写成跨版本保证）：
//   - WorkBuddy/Trae/CodeBuddy 的项目级技能目录与项目级 MCP 配置路径；
//   - Trae international（%APPDATA%/Trae）通道的本机未核实 mcp.json 位置；
//   - DSH（DeepSeek Harness）：~/.dsh 已装，但只发现 cordis 插件层（profiles/desktop/cordis*.yml）、
//     settings.yaml（模型供应商）与 community_market 插件市场，未发现文件式 skill / MCP 约定，
//     因此仅提供探测（probe-only），锚定资产落点后再接入。
var specs = []Spec{
	{
		ID: "workbuddy", DisplayName: "WorkBuddy",
		ExeNames:          []string{"workbuddy"},
		UserSkillDirs:     []string{".workbuddy/skills"},
		ProjectSkillDir:   ".workbuddy/skills",
		ConfigCandidates:  []string{".workbuddy/mcp.json"},
		ProjectConfigPath: ".workbuddy/mcp.json",
		ConfigFormat:      "json",
		ConfigSection:     "mcpServers",
	},
	{
		ID: "trae", DisplayName: "Trae",
		ExeNames:        []string{"trae"},
		UserSkillDirs:   []string{".trae/skills"},
		ProjectSkillDir: ".trae/skills",
		// Trae CN 与 Trae 两个通道；macOS 位置一并列入（待实测）
		ConfigCandidates: []string{
			"%APPDATA%/Trae CN/User/mcp.json",
			"%APPDATA%/Trae/User/mcp.json",
			"Library/Application Support/Trae CN/User/mcp.json",
		},
		ProjectConfigPath: ".trae/mcp.json",
		ConfigFormat:      "json",
		ConfigSection:     "mcpServers",
	},
	{
		ID: "codebuddy", DisplayName: "CodeBuddy",
		ExeNames:          []string{"codebuddy"},
		UserSkillDirs:     []string{".codebuddy/skills"},
		ProjectSkillDir:   ".codebuddy/skills",
		ConfigCandidates:  []string{".codebuddy/mcp.json"},
		ProjectConfigPath: ".codebuddy/mcp.json",
		ConfigFormat:      "json",
		ConfigSection:     "mcpServers",
	},
	{
		ID: "codex", DisplayName: "Codex（兼容适配器）",
		ExeNames:          []string{"codex"},
		UserSkillDirs:     []string{".codex/skills"},
		ProjectSkillDir:   ".codex/skills",
		ConfigCandidates:  []string{".codex/config.toml"},
		ProjectConfigPath: ".codex/config.toml",
		ConfigFormat:      "toml",
		ConfigSection:     "mcp_servers",
	},
	{
		ID: "dsh", DisplayName: "DSH（DeepSeek Harness）",
		ProbeOnly: true,
		ProbeDirs: []string{".dsh"},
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
