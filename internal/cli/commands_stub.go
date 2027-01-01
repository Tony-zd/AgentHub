package cli

import (
	"github.com/spf13/cobra"

	"agenthub.dev/agenthub/internal/application/governance"
	"agenthub.dev/agenthub/internal/application/install"
	"agenthub.dev/agenthub/internal/errors"
	"agenthub.dev/agenthub/internal/infrastructure/database"
)

// openDBAt 按路径打开并迁移数据库。
func (a *App) openDBAt(dbPath, backupDir string) (*database.DB, error) {
	return database.OpenAndMigrate(dbPath, backupDir)
}

// notImplemented 返回统一的结构化错误（待实现命令占位）。
func notImplemented(cmd string) error {
	return errors.Newf(errors.CodeGeneric, map[string]any{"cause": "not implemented: " + cmd}, "command %s is not implemented yet", cmd)
}

// newProjectCmd 构建 project 命令树（08 §3）。
func newProjectCmd(app *App) *cobra.Command {
	c := &cobra.Command{Use: "project", Short: "Manage registered projects"}
	registerProjectSubcommands(c, app)
	return c
}

// newAssetCmd 构建 asset 命令树。
func newAssetCmd(app *App) *cobra.Command {
	c := &cobra.Command{Use: "asset", Short: "Manage asset sources and assets"}
	registerAssetSubcommands(c, app)
	return c
}

// newInstallationCmd 构建 installation 命令树。
func newInstallationCmd(app *App) *cobra.Command {
	c := &cobra.Command{Use: "installation", Short: "Inspect managed installations"}
	c.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List installations",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := app.loadConfig()
			if err != nil {
				return err
			}
			db, err := app.openDB(cfg)
			if err != nil {
				return err
			}
			defer db.Close()
			svc := install.New(db, cfg)
			views, err := svc.ListInstallations()
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("installation.list", views))
			}
			if len(views) == 0 {
				app.Printer.Text("no installations")
				return nil
			}
			for _, v := range views {
				app.Printer.Text("%-40s %-16s %-8s %s", v.ID, v.AssetID, v.Scope, v.Status)
			}
			return nil
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "info <id>",
		Short: "Show installation details",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := app.loadConfig()
			if err != nil {
				return err
			}
			db, err := app.openDB(cfg)
			if err != nil {
				return err
			}
			defer db.Close()
			svc := install.New(db, cfg)
			views, err := svc.ListInstallations()
			if err != nil {
				return err
			}
			for _, v := range views {
				if v.ID == args[0] || v.AssetID == args[0] {
					if app.Printer.JSON {
						return app.Printer.PrintJSON(NewEnvelope("installation.info", v))
					}
					app.Printer.Text("id: %s\nasset: %s\nversion: %s\nscope: %s\ntarget: %s\nstatus: %s",
						v.ID, v.AssetID, v.Version, v.Scope, v.TargetPath, v.Status)
					return nil
				}
			}
			return errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": args[0]}, "installation %q not found", args[0])
		},
	})
	return c
}

// newOperationCmd 构建 operation 命令树。
func newOperationCmd(app *App) *cobra.Command {
	c := &cobra.Command{Use: "operation", Short: "Inspect and recover operations"}
	c.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List operations",
		RunE: func(cmd *cobra.Command, args []string) error { return notImplemented("operation list") },
	})
	c.AddCommand(&cobra.Command{
		Use:   "info <id>",
		Short: "Show operation details",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return notImplemented("operation info") },
	})
	c.AddCommand(&cobra.Command{
		Use:   "recover",
		Short: "Recover unfinished operations using the journal",
		RunE: func(cmd *cobra.Command, args []string) error { return notImplemented("operation recover") },
	})
	return c
}

// newEnvCmd 构建 env 命令树。
func newEnvCmd(app *App) *cobra.Command {
	c := &cobra.Command{Use: "env", Short: "Inspect agent environments"}
	c.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List known agent environments",
		RunE: func(cmd *cobra.Command, args []string) error {
			views, err := envView()
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("env.list", views))
			}
			for _, v := range views {
				app.Printer.Text("%v detected=%v version=%v", v["agent"], v["detected"], v["version"])
			}
			return nil
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "inspect <agent>",
		Short: "Inspect an agent environment",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if args[0] != "codex" {
				return errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "agent", "value": args[0]}, "unsupported agent %q (MVP: codex)", args[0])
			}
			views, err := envView()
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("env.inspect", views))
			}
			for _, v := range views {
				app.Printer.Text("agent: %v detected=%v", v["agent"], v["detected"])
				app.Printer.Text("  version: %v", v["version"])
				app.Printer.Text("  global_skills: %v", v["global_skills"])
				app.Printer.Text("  checked_paths: %v", v["checked_paths"])
				if e, _ := v["error"].(string); e != "" {
					app.Printer.Text("  error: %s", e)
				}
			}
			return nil
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "doctor",
		Short: "Check agent environment status",
		RunE: func(cmd *cobra.Command, args []string) error {
			views, err := envView()
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("env.doctor", views))
			}
			for _, v := range views {
				app.Printer.Text("agent %v detected=%v error=%v", v["agent"], v["detected"], v["error"])
			}
			return nil
		},
	})
	return c
}

// newGovernanceCmd 构建 governance 命令树。
func newGovernanceCmd(app *App) *cobra.Command {
	c := &cobra.Command{Use: "governance", Short: "Run governance checks and reports"}
	runCheck := func(cmd *cobra.Command, args []string) error {
		cfg, err := app.loadConfig()
		if err != nil {
			return err
		}
		db, err := app.openDB(cfg)
		if err != nil {
			return err
		}
		defer db.Close()
		svc := governance.New(db, cfg)
		rep, err := svc.Check()
		if err != nil {
			return err
		}
		if app.Printer.JSON {
			return app.Printer.PrintJSON(NewEnvelope("governance.check", rep))
		}
		for _, c := range rep.Checks {
			mark := "OK  "
			if !c.OK {
				mark = "FAIL"
			}
			app.Printer.Text("[%s] %s: %s", mark, c.Name, c.Detail)
		}
		return nil
	}
	c.AddCommand(&cobra.Command{Use: "check", Short: "Run governance checks", RunE: runCheck})
	c.AddCommand(&cobra.Command{Use: "report", Short: "Print governance report", RunE: runCheck})
	return c
}

// newWorkflowCmd 构建 workflow 命令树。
func newWorkflowCmd(app *App) *cobra.Command {
	c := &cobra.Command{Use: "workflow", Short: "Workflow registry and execution"}
	c.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List workflows",
		RunE: func(cmd *cobra.Command, args []string) error { return notImplemented("workflow list") },
	})
	c.AddCommand(&cobra.Command{
		Use:   "info <id>",
		Short: "Show workflow details",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return notImplemented("workflow info") },
	})
	c.AddCommand(&cobra.Command{
		Use:   "run <id>",
		Short: "Run a registered workflow (requires one-time execute authorization)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return notImplemented("workflow run") },
	})
	return c
}
