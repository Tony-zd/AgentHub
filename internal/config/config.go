// Package config 负责 AgentHub 配置（config.yaml）的加载、默认值、路径展开与校验。
//
// 规范来源：docs/design/04-workspace-project-config-spec.md §1–§2。
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"agenthub.dev/agenthub/internal/domain"
)

// SupportedSchemaVersions 是支持的 config schema 版本。
var SupportedSchemaVersions = []int{1}

// Config 是 config.yaml 的结构。
type Config struct {
	SchemaVersion int             `yaml:"schema_version"`
	Workspace     WorkspaceConfig `yaml:"workspace"`
	Defaults      DefaultsConfig  `yaml:"defaults"`
	Paths         PathsConfig     `yaml:"paths"`
	Sources       []SourceConfig  `yaml:"sources"`
	Agents        AgentsConfig    `yaml:"agents"`
	Security      SecurityConfig  `yaml:"security"`
	Sync          SyncConfig      `yaml:"sync,omitempty"`

	// Dir 是配置目录（即 config.yaml 所在目录），运行时注入，不参与 YAML 序列化。
	Dir string `yaml:"-"`
	// LoadedPath 是本次加载 config 的真实文件路径，Save 写回此处。
	LoadedPath string `yaml:"-"`
}

type WorkspaceConfig struct {
	ID   string `yaml:"id"`
	Name string `yaml:"name"`
	Root string `yaml:"root"`
}

type DefaultsConfig struct {
	AssetSource string `yaml:"asset_source"`
	Agent       string `yaml:"agent"`
}

type PathsConfig struct {
	Database    string `yaml:"database"`
	SourceCache string `yaml:"source_cache"`
	Backups     string `yaml:"backups"`
	Staging     string `yaml:"staging"`
	Logs        string `yaml:"logs"`
	Operations  string `yaml:"operations"`
}

type SourceConfig struct {
	ID        string `yaml:"id"`
	Name      string `yaml:"name"`
	Type      string `yaml:"type"`
	URL       string `yaml:"url"`
	Branch    string `yaml:"branch"`
	Priority  int    `yaml:"priority"`
	Enabled   bool   `yaml:"enabled"`
	Trust     string `yaml:"trust"`
	LocalPath string `yaml:"local_path"`
}

type AgentsConfig struct {
	Enabled []string `yaml:"enabled"`
}

type SecurityConfig struct {
	ConfirmWrites         bool   `yaml:"confirm_writes"`
	ExecuteScripts        bool   `yaml:"execute_scripts"`
	AllowUntrustedSources bool   `yaml:"allow_untrusted_sources"`
	RejectPathEscape      bool   `yaml:"reject_path_escape"`
	ProtectModifiedFiles  bool   `yaml:"protect_modified_files"`
	BackupMaxCount        *int   `yaml:"backup_max_count,omitempty"`
	BackupMaxBytes        *int64 `yaml:"backup_max_bytes,omitempty"`
	// BackupProtectGlobs 是相对 <backups> 的 slash 路径通配（path.Match 语义），命中即不参与轮转清理（ODR-007）。
	BackupProtectGlobs []string `yaml:"backup_protect_globs,omitempty"`
	// BackupDBKeep 是数据库迁移备份（agenthub-backup-*.db）保留份数，默认 5。
	BackupDBKeep *int `yaml:"backup_db_keep,omitempty"`
	// BackupPreRestoreKeep 是 workspace restore 前安全副本（pre-restore-*.db）保留份数，默认 3。
	BackupPreRestoreKeep *int `yaml:"backup_pre_restore_keep,omitempty"`
	// LockTimeoutMs 是跨进程写锁等待超时（毫秒），默认 5000（06 §10）。
	LockTimeoutMs *int `yaml:"lock_timeout_ms,omitempty"`
}

// DefaultConfig 返回 init 时写入的默认配置（04 §2 示例 + 06 §11 备份默认值）。
//
// cfgDir 是 config.yaml 所在目录；所有运行时目录都落在它下面，保证
// “配置目录与 Workspace 根目录分离”且 `--config` 指定的实例彼此隔离（04 §1）。
func DefaultConfig(cfgDir string) *Config {
	if cfgDir == "" {
		if h, err := HomeDir(); err == nil {
			cfgDir = filepath.Join(h, ".agenthub")
		}
	}
	root := filepath.Join(cfgDir, "workspace")
	c := &Config{
		SchemaVersion: 1,
		Workspace: WorkspaceConfig{
			ID:   "personal",
			Name: "Personal AI Workspace",
			Root: root,
		},
		Defaults: DefaultsConfig{
			AssetSource: "personal-ai-assets",
			// Agent 留空 = 自动探测（按 workbuddy > trae > codebuddy > codex 顺序）；显式填写则固定平台
			Agent: "",
		},
		Paths: PathsConfig{
			Database:    filepath.Join(cfgDir, "agenthub.db"),
			SourceCache: filepath.Join(cfgDir, "cache", "sources"),
			Backups:     filepath.Join(cfgDir, "backups"),
			Staging:     filepath.Join(cfgDir, "staging"),
			Logs:        filepath.Join(cfgDir, "logs"),
			Operations:  filepath.Join(cfgDir, "operations"),
		},
		Agents: AgentsConfig{Enabled: []string{"codex"}},
		Security: SecurityConfig{
			ConfirmWrites:         true,
			ExecuteScripts:        false,
			AllowUntrustedSources: false,
			RejectPathEscape:      true,
			ProtectModifiedFiles:  true,
			BackupMaxCount:        intPtr(10),
			BackupMaxBytes:        int64Ptr(2 * 1024 * 1024 * 1024),
		},
	}
	return c
}

func intPtr(v int) *int       { return &v }
func int64Ptr(v int64) *int64 { return &v }

// HomeDir 返回用户目录。
func HomeDir() (string, error) {
	h, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	return h, nil
}

// DefaultConfigPath 返回默认 config.yaml 路径。
func DefaultConfigPath() (string, error) {
	h, err := HomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".agenthub", "config.yaml"), nil
}

// Expand 展开 `%ENVVAR%` 与 `~` 前缀。
func Expand(p string) string {
	if p == "" {
		return p
	}
	if strings.HasPrefix(p, "~") {
		if h, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(h, p[1:])
		}
	}
	// %VAR% 展开
	var b strings.Builder
	for i := 0; i < len(p); {
		if p[i] == '%' {
			j := strings.IndexByte(p[i+1:], '%')
			if j > 0 {
				name := p[i+1 : i+1+j]
				if v := os.Getenv(name); v != "" {
					b.WriteString(v)
					i = i + 1 + j + 1
					continue
				}
			}
		}
		b.WriteByte(p[i])
		i++
	}
	return b.String()
}

// Load 读取并校验 config.yaml。
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	c.Dir = filepath.Dir(path)
	c.LoadedPath = path
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// Validate 校验必填字段与枚举取值（04 §2、05 §3）。
func (c *Config) Validate() error {
	if c.SchemaVersion == 0 {
		return fmt.Errorf("config: schema_version is required")
	}
	ok := false
	for _, v := range SupportedSchemaVersions {
		if c.SchemaVersion == v {
			ok = true
		}
	}
	if !ok {
		return fmt.Errorf("config: unsupported schema_version %d", c.SchemaVersion)
	}
	if c.Workspace.ID == "" {
		return fmt.Errorf("config: workspace.id is required")
	}
	if c.Workspace.Root == "" {
		return fmt.Errorf("config: workspace.root is required")
	}
	for _, s := range c.Sources {
		if s.ID == "" || s.URL == "" || s.Branch == "" {
			return fmt.Errorf("config: source requires id, url, branch: %+v", s)
		}
		if s.Type != "" && s.Type != "git" {
			return fmt.Errorf("config: unsupported source type %q (MVP only git)", s.Type)
		}
		if s.Trust != "" {
			switch domain.Trust(s.Trust) {
			case domain.TrustTrusted, domain.TrustUntrusted, domain.TrustUnknown:
			default:
				return fmt.Errorf("config: invalid trust %q", s.Trust)
			}
		}
	}
	return nil
}

// SaveCurrent 写回 LoadedPath（未设置时退回默认路径）。
func (c *Config) SaveCurrent() error {
	if c.LoadedPath != "" {
		return c.Save(c.LoadedPath)
	}
	p, err := DefaultConfigPath()
	if err != nil {
		return err
	}
	return c.Save(p)
}

// Save 写回 config.yaml（保留字段顺序由 yaml 序列化决定）。
func (c *Config) Save(path string) error {
	b, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// ResolvedPaths 返回展开后的运行时路径（均已 Expand）。
func (c *Config) ResolvedPaths() PathsConfig {
	return PathsConfig{
		Database:    Expand(c.Paths.Database),
		SourceCache: Expand(c.Paths.SourceCache),
		Backups:     Expand(c.Paths.Backups),
		Staging:     Expand(c.Paths.Staging),
		Logs:        Expand(c.Paths.Logs),
		Operations:  Expand(c.Paths.Operations),
	}
}

// SourceTrust 返回指定来源的 trust；未知来源返回 unknown。
func (c *Config) SourceTrust(sourceID string) domain.Trust {
	for _, s := range c.Sources {
		if s.ID == sourceID {
			if s.Trust == "" {
				return domain.TrustUnknown
			}
			return domain.Trust(s.Trust)
		}
	}
	return domain.TrustUnknown
}

// BackupMaxCount 返回备份保留数量默认值 10。
func (c *Config) BackupMaxCount() int {
	if c.Security.BackupMaxCount != nil {
		return *c.Security.BackupMaxCount
	}
	return 10
}

// BackupMaxBytes 返回备份空间上限默认值 2GiB。
func (c *Config) BackupMaxBytes() int64 {
	if c.Security.BackupMaxBytes != nil {
		return *c.Security.BackupMaxBytes
	}
	return 2 * 1024 * 1024 * 1024
}

// BackupDBKeep 返回数据库迁移备份保留份数（默认 5）。
func (c *Config) BackupDBKeep() int {
	if c.Security.BackupDBKeep != nil && *c.Security.BackupDBKeep > 0 {
		return *c.Security.BackupDBKeep
	}
	return 5
}

// BackupPreRestoreKeep 返回 restore 前安全副本保留份数（默认 3）。
func (c *Config) BackupPreRestoreKeep() int {
	if c.Security.BackupPreRestoreKeep != nil && *c.Security.BackupPreRestoreKeep > 0 {
		return *c.Security.BackupPreRestoreKeep
	}
	return 3
}

// SyncConfig 控制读命令/意图命令的自动同步行为。
type SyncConfig struct {
	// Auto 为 true（默认）时，search / ls --all 与 add 解析失败会自动同步过期或未知状态的已信任来源。
	Auto *bool `yaml:"auto,omitempty"`
	// TTLHours 是自动同步的过期阈值（小时），默认 24。
	TTLHours *int `yaml:"ttl_hours,omitempty"`
}

// SyncAuto 返回是否启用自动同步（默认 true）。
func (c *Config) SyncAuto() bool {
	if c != nil && c.Sync.Auto != nil {
		return *c.Sync.Auto
	}
	return true
}

// SyncTTL 返回自动同步的过期阈值（默认 24h）。
func (c *Config) SyncTTL() time.Duration {
	if c != nil && c.Sync.TTLHours != nil && *c.Sync.TTLHours > 0 {
		return time.Duration(*c.Sync.TTLHours) * time.Hour
	}
	return 24 * time.Hour
}

// LockTimeout 返回跨进程写锁等待超时：配置 lock_timeout_ms 优先，环境变量 AGENTHUB_LOCK_TIMEOUT_MS 可覆盖（便于测试），默认 5s。
func (c *Config) LockTimeout() time.Duration {
	if v := strings.TrimSpace(os.Getenv("AGENTHUB_LOCK_TIMEOUT_MS")); v != "" {
		if ms, err := strconv.Atoi(v); err == nil && ms > 0 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	if c != nil && c.Security.LockTimeoutMs != nil && *c.Security.LockTimeoutMs > 0 {
		return time.Duration(*c.Security.LockTimeoutMs) * time.Millisecond
	}
	return 5 * time.Second
}
