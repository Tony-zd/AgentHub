package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"agenthub.dev/agenthub/internal/config"
	"agenthub.dev/agenthub/internal/errors"
	"agenthub.dev/agenthub/internal/infrastructure/database"
)

// GlobalFlags 是 08 §2 的全局参数。
type GlobalFlags struct {
	Config    string
	Workspace string
	Output    string
	NoColor   bool
	Verbose   bool
	Yes       bool
}

// App 是 CLI 运行的上下文容器。
type App struct {
	Flags        GlobalFlags
	Printer      *Printer
	Cfg          *config.Config
	ConfigSource string // flag | env | local | default
	ConfigPath   string
}

// NewRootCmd 构建 agenthub 根命令（08 §3 命令树）。
func NewRootCmd() *cobra.Command {
	app := &App{}
	root := &cobra.Command{
		Use:           "agenthub",
		Short:         "AgentHub — Personal AI Workspace Manager",
		Long:          "AgentHub 管理个人项目、AI 资产来源与受控的资产安装生命周期。\n\nQuick commands (intent):\n  add <id|url>     register/trust/sync as needed and install in one step\n  ls               list installed assets (--all: all indexed assets)\n  search [query]   search assets (auto-syncs stale trusted sources)\n  update [id]      update one installed asset (--all for every installed asset)\n  remove <id>      uninstall an asset\n  status           installations, operations and governance summary\n  doctor           workspace / environment health check\n\nPlumbing commands (scripts & CI): asset, installation, operation, env, project, workflow, workspace, governance.",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			app.Printer = NewPrinter(app.Flags.Output == "json")
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			// 无参数入口：未初始化 → 3 步引导；已初始化 → 状态总览与下一步建议
			return runNoArgView(app)
		},
	}
	pf := root.PersistentFlags()
	pf.StringVar(&app.Flags.Config, "config", "", "path to config.yaml")
	pf.StringVar(&app.Flags.Workspace, "workspace", "", "workspace root path override")
	pf.StringVar(&app.Flags.Output, "output", "text", "output format: text|json")
	pf.BoolVar(&app.Flags.NoColor, "no-color", false, "disable colored output")
	pf.BoolVar(&app.Flags.Verbose, "verbose", false, "verbose diagnostics to stderr")
	pf.BoolVar(&app.Flags.Yes, "yes", false, "skip interactive confirmation (never skips safety checks)")

	cmds := []*cobra.Command{
		newInitCmd(app),
		newVersionCmd(app),
		newWorkspaceCmd(app),
		newDoctorCmd(app),
		newProjectCmd(app),
		newAssetCmd(app),
		newInstallationCmd(app),
		newOperationCmd(app),
		newEnvCmd(app),
		newGovernanceCmd(app),
	}
	cmds = append(cmds, newIntentCommands(app)...)
	cmds = append(cmds, newWorkflowCmd(app))
	root.AddCommand(cmds...)
	return root
}

// Execute 是 main() 的唯一入口：统一把 error 映射为进程退出码（ADR-011）。
func Execute() int {
	root := NewRootCmd()
	if err := root.ExecuteContext(context.Background()); err != nil {
		ae := errors.From(err)
		// 报错自带下一步建议（CLI 层按错误码与 details 生成，不改变错误码与退出码）
		ae.Hints = hintsFor(ae, nonFlagArgs(os.Args[1:]))
		// JSON 模式：把错误信封写到 stdout，便于脚本解析
		if isJSONMode(root) {
			// 尝试拿命令名
			cmdName := ""
			if c, _, e := root.Find(os.Args[1:]); e == nil && c != nil {
				cmdName = c.Name()
			}
			env := NewErrorEnvelope(cmdName, ae)
			_ = WriteJSON(os.Stdout, env)
		} else {
			fmt.Fprintf(os.Stderr, "error: %s\n", ae.Error())
			if len(ae.Details) > 0 {
				fmt.Fprintf(os.Stderr, "details: %v\n", ae.Details)
			}
			for _, h := range ae.Hints {
				fmt.Fprintf(os.Stderr, "hint: %s\n", h)
			}
		}
		return int(ae.ExitCode())
	}
	return int(errors.ExitOK)
}

func isJSONMode(root *cobra.Command) bool {
	out, err := root.Flags().GetString("output")
	return err == nil && out == "json"
}

// nonFlagArgs 提取命令行里的非 flag 参数（跳过全局 flag 及其值），供 hints 判断当前命令。
func nonFlagArgs(args []string) []string {
	valueFlags := map[string]bool{"--config": true, "--workspace": true, "--output": true}
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if valueFlags[a] {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		out = append(out, a)
	}
	return out
}

// resolveConfigPath 解析配置路径与来源：--config(flag) > AGENTHUB_CONFIG(env) >
// 向上查找 .agenthub/config.yaml(local，可用 AGENTHUB_NO_LOCAL_CONFIG=1 关闭) > 默认路径(default)。
func resolveConfigPath(flagPath string) (path, source string) {
	if strings.TrimSpace(flagPath) != "" {
		return flagPath, "flag"
	}
	if e := strings.TrimSpace(os.Getenv("AGENTHUB_CONFIG")); e != "" {
		return e, "env"
	}
	if p := findLocalConfig(); p != "" {
		return p, "local"
	}
	p, err := config.DefaultConfigPath()
	if err != nil {
		return "", "default"
	}
	return p, "default"
}

// findLocalConfig 从当前目录向上查找最近的 .agenthub/config.yaml（类似 git 找 .git）。
func findLocalConfig() string {
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("AGENTHUB_NO_LOCAL_CONFIG"))); v == "1" || v == "true" || v == "yes" {
		return ""
	}
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for i := 0; i < 64; i++ {
		cand := filepath.Join(dir, ".agenthub", "config.yaml")
		if st, serr := os.Stat(cand); serr == nil && !st.IsDir() {
			return cand
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
	return ""
}

// loadConfig 按 --config / AGENTHUB_CONFIG / 就近 .agenthub / 默认路径加载配置；未初始化时返回错误。
func (a *App) loadConfig() (*config.Config, error) {
	path, source := resolveConfigPath(a.Flags.Config)
	a.ConfigSource = source
	a.ConfigPath = path
	if path == "" {
		return nil, errors.Wrap(errors.CodeConfigInvalid, map[string]any{"path": "", "reason": "cannot resolve config path"}, nil)
	}
	c, err := config.Load(path)
	if err != nil {
		return nil, errors.Wrap(errors.CodeConfigInvalid, map[string]any{"path": path, "reason": err.Error()}, err)
	}
	a.Cfg = c
	return c, nil
}

// openDB 打开并迁移数据库（供各命令复用）。
func (a *App) openDB(c *config.Config) (*database.DB, error) {
	paths := c.ResolvedPaths()
	db, err := database.OpenAndMigrate(paths.Database, paths.Backups)
	if err != nil {
		return nil, errors.Wrap(errors.CodeDBMigrationFailed, map[string]any{"version": database.SchemaVersion(), "backup_path": paths.Backups}, err)
	}
	if err := db.EnsureWorkspace(c.Workspace.ID, c.Workspace.Name, a.resolveWorkspaceRoot(c), c.Dir); err != nil {
		return nil, err
	}
	return db, nil
}

// resolveWorkspaceRoot 解析 workspace root（--workspace 覆盖 config）。
func (a *App) resolveWorkspaceRoot(c *config.Config) string {
	if a.Flags.Workspace != "" {
		if abs, err := filepath.Abs(a.Flags.Workspace); err == nil {
			return abs
		}
	}
	return config.Expand(c.Workspace.Root)
}
