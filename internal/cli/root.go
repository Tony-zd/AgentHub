package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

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
	Flags   GlobalFlags
	Printer *Printer
	Cfg     *config.Config
}

// NewRootCmd 构建 agenthub 根命令（08 §3 命令树）。
func NewRootCmd() *cobra.Command {
	app := &App{}
	root := &cobra.Command{
		Use:           "agenthub",
		Short:         "AgentHub — Personal AI Workspace Manager",
		Long:          "AgentHub 管理个人项目、AI 资产来源与受控的资产安装生命周期。",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			app.Printer = NewPrinter(app.Flags.Output == "json")
			return nil
		},
	}
	pf := root.PersistentFlags()
	pf.StringVar(&app.Flags.Config, "config", "", "path to config.yaml")
	pf.StringVar(&app.Flags.Workspace, "workspace", "", "workspace root path override")
	pf.StringVar(&app.Flags.Output, "output", "text", "output format: text|json")
	pf.BoolVar(&app.Flags.NoColor, "no-color", false, "disable colored output")
	pf.BoolVar(&app.Flags.Verbose, "verbose", false, "verbose diagnostics to stderr")
	pf.BoolVar(&app.Flags.Yes, "yes", false, "skip interactive confirmation (never skips safety checks)")

	root.AddCommand(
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
		newWorkflowCmd(app),
	)
	return root
}

// Execute 是 main() 的唯一入口：统一把 error 映射为进程退出码（ADR-011）。
func Execute() int {
	root := NewRootCmd()
	if err := root.ExecuteContext(context.Background()); err != nil {
		ae := errors.From(err)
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
		}
		return int(ae.ExitCode())
	}
	return int(errors.ExitOK)
}

func isJSONMode(root *cobra.Command) bool {
	out, err := root.Flags().GetString("output")
	return err == nil && out == "json"
}

// loadConfig 按 --config / 默认路径加载配置；未初始化时返回错误。
func (a *App) loadConfig() (*config.Config, error) {
	path := a.Flags.Config
	if path == "" {
		p, err := config.DefaultConfigPath()
		if err != nil {
			return nil, errors.Wrap(errors.CodeConfigInvalid, map[string]any{"path": "", "reason": err.Error()}, err)
		}
		path = p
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
