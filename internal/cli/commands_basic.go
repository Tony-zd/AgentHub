package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"agenthub.dev/agenthub/internal/application/governance"
	"agenthub.dev/agenthub/internal/config"
	"agenthub.dev/agenthub/internal/errors"
	"agenthub.dev/agenthub/internal/infrastructure/database"
)

// Version 是应用版本（与 schema 版本独立，09 §6）。
const Version = "0.1.0"

func newVersionCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		RunE: func(cmd *cobra.Command, args []string) error {
			data := map[string]any{
				"version":        Version,
				"schema_version": 1,
				"go":             runtime.Version(),
				"os":             runtime.GOOS,
				"arch":           runtime.GOARCH,
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("version", data))
			}
			app.Printer.Text("agenthub %s (schema v%d, %s/%s, %s)", Version, 1, runtime.GOOS, runtime.GOARCH, runtime.Version())
			return nil
		},
	}
}

func newInitCmd(app *App) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Initialize the AgentHub workspace and configuration",
		RunE: func(cmd *cobra.Command, args []string) error {
			// 01 §7 部署目录；配置路径与其它命令共用同一解析顺序（flag > env > local > default）
			cfgPath, cfgSource := resolveConfigPath(app.Flags.Config)
			if cfgPath == "" {
				home, herr := config.HomeDir()
				if herr != nil {
					return herr
				}
				cfgPath = filepath.Join(home, ".agenthub", "config.yaml")
				cfgSource = "default"
			}
			if abs, aerr := filepath.Abs(cfgPath); aerr == nil {
				cfgPath = abs
			}
			dir := filepath.Dir(cfgPath)
			app.ConfigSource = cfgSource
			app.ConfigPath = cfgPath
			// 已存在且非 --force：保持幂等，不破坏配置（PRD §8 验收）
			existed := false
			if _, err := os.Stat(cfgPath); err == nil {
				if !force {
					existed = true
				}
			}
			cfg := config.DefaultConfig(dir)
			if existed {
				// 重新加载已有配置，保留用户改动
				loaded, err := config.Load(cfgPath)
				if err != nil {
					return errors.Wrap(errors.CodeConfigInvalid, map[string]any{"path": cfgPath, "reason": err.Error()}, err)
				}
				cfg = loaded
			}
			// 建目录
			for _, p := range []string{
				dir,
				config.Expand(cfg.Paths.SourceCache),
				config.Expand(cfg.Paths.Backups),
				config.Expand(cfg.Paths.Staging),
				config.Expand(cfg.Paths.Logs),
				config.Expand(cfg.Paths.Operations),
				filepath.Join(config.Expand(cfg.Paths.Backups), "installations"),
			} {
				if err := os.MkdirAll(p, 0o755); err != nil {
					return err
				}
			}
			if !existed || force {
				if err := cfg.Save(cfgPath); err != nil {
					return err
				}
			}
			// 初始化数据库（含迁移）
			dbPath := config.Expand(cfg.Paths.Database)
			db, err := app.openDBAt(dbPath, config.Expand(cfg.Paths.Backups))
			if err != nil {
				return err
			}
			defer db.Close()
			if err := db.EnsureWorkspace(cfg.Workspace.ID, cfg.Workspace.Name, cfg.Workspace.Root, cfgPath); err != nil {
				return err
			}

			data := map[string]any{
				"config_path": cfgPath,
				"workspace":   cfg.Workspace.ID,
				"root":        cfg.Workspace.Root,
				"database":    dbPath,
				"created":     !existed,
				"timestamp":   time.Now().Format(time.RFC3339),
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("init", data))
			}
			if existed {
				app.Printer.Text("AgentHub workspace already initialized: %s", cfgPath)
			} else {
				app.Printer.Text("AgentHub workspace initialized: %s", cfgPath)
			}
			app.Printer.Text("workspace root: %s", cfg.Workspace.Root)
			app.Printer.Text("database: %s", dbPath)
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "rewrite config.yaml even if it already exists")
	return cmd
}

func newWorkspaceCmd(app *App) *cobra.Command {
	w := &cobra.Command{Use: "workspace", Short: "Inspect and validate the workspace"}
	w.AddCommand(&cobra.Command{
		Use:   "info",
		Short: "Show workspace configuration and paths",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.loadConfig()
			if err != nil {
				return err
			}
			paths := c.ResolvedPaths()
			data := map[string]any{
				"workspace_id":  c.Workspace.ID,
				"name":          c.Workspace.Name,
				"root":          app.resolveWorkspaceRoot(c),
				"config_dir":    c.Dir,
				"config_path":   app.ConfigPath,
				"config_source": app.ConfigSource,
				"paths": map[string]string{
					"database":     paths.Database,
					"source_cache": paths.SourceCache,
					"backups":      paths.Backups,
					"staging":      paths.Staging,
					"logs":         paths.Logs,
					"operations":   paths.Operations,
				},
				"sources": len(c.Sources),
				"agents":  c.Agents.Enabled,
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("workspace.info", data))
			}
			app.Printer.Text("Workspace: %s (%s)", c.Workspace.Name, c.Workspace.ID)
			app.Printer.Text("root: %s", app.resolveWorkspaceRoot(c))
			app.Printer.Text("config directory: %s", c.Dir)
			app.Printer.Text("config source: %s (%s)", app.ConfigSource, app.ConfigPath)
			app.Printer.Text("database: %s", paths.Database)
			app.Printer.Text("sources: %d, agents: %v", len(c.Sources), c.Agents.Enabled)
			return nil
		},
	})
	w.AddCommand(&cobra.Command{
		Use:   "validate",
		Short: "Validate config and database availability",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.loadConfig()
			if err != nil {
				return err
			}
			paths := c.ResolvedPaths()
			issues := []string{}
			if err := os.MkdirAll(filepath.Dir(paths.Database), 0o755); err == nil {
				if db, err := app.openDBAt(paths.Database, paths.Backups); err != nil {
					issues = append(issues, "database: "+err.Error())
				} else {
					db.Close()
				}
			}
			for _, p := range []string{paths.SourceCache, paths.Backups, paths.Staging, paths.Logs, paths.Operations} {
				if _, err := os.Stat(p); err == nil {
					_ = os.MkdirAll(p, 0o755)
				}
			}
			data := map[string]any{"valid": len(issues) == 0, "issues": issues}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("workspace.validate", data))
			}
			if len(issues) > 0 {
				app.Printer.Text("workspace invalid:")
				for _, i := range issues {
					app.Printer.Text("  - %s", i)
				}
				return errors.New(errors.CodeConfigInvalid, map[string]any{"path": paths.Database, "reason": issues[0]})
			}
			app.Printer.Text("workspace valid")
			return nil
		},
	})
	var restoreFrom string
	restore := &cobra.Command{
		Use:   "restore",
		Short: "Restore the workspace database from a backup file (--from <backup>)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(restoreFrom) == "" {
				return errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "from", "value": ""})
			}
			c, err := app.loadConfig()
			if err != nil {
				return err
			}
			paths := c.ResolvedPaths()
			if _, statErr := os.Stat(restoreFrom); statErr != nil {
				return errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "from", "value": restoreFrom}, "backup file not found: %s", restoreFrom)
			}
			prev, rerr := database.RestoreBackup(paths.Database, restoreFrom)
			if rerr != nil {
				return errors.Wrap(errors.CodeDBMigrationFailed, map[string]any{
					"version": database.SchemaVersion(), "backup_path": restoreFrom, "previous_backup": prev,
				}, rerr)
			}
			// 重开并确保 workspace 行存在（恢复的是旧快照时补齐）
			db, oerr := app.openDB(c)
			if oerr != nil {
				return oerr
			}
			db.Close()
			data := map[string]any{"restored_from": restoreFrom, "database": paths.Database, "previous_backup": prev}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("workspace.restore", data))
			}
			app.Printer.Text("restored %s from %s", paths.Database, restoreFrom)
			if prev != "" {
				app.Printer.Text("previous database saved at %s", prev)
			}
			return nil
		},
	}
	restore.Flags().StringVar(&restoreFrom, "from", "", "backup file to restore (VACUUM INTO snapshot from backups/)")
	w.AddCommand(restore)
	return w
}

func newDoctorCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check configuration, directories, database and environment",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := app.loadConfig()
			if err != nil {
				return err
			}
			paths := c.ResolvedPaths()
			checks := []map[string]any{}
			add := func(name string, ok bool, detail string) {
				checks = append(checks, map[string]any{"check": name, "ok": ok, "detail": detail})
			}
			add("config_schema", true, fmt.Sprintf("schema_version=%d", c.SchemaVersion))
			// 目录
			for name, p := range map[string]string{"backups": paths.Backups, "logs": paths.Logs, "operations": paths.Operations} {
				_, statErr := os.Stat(p)
				add("dir_"+name, statErr == nil, p)
			}
			// 数据库
			db, err := app.openDBAt(paths.Database, paths.Backups)
			if err != nil {
				add("database", false, err.Error())
			} else {
				add("database", true, paths.Database)
				// 治理检查（10 §7）：未完成 Operation、文件漂移、边车缺失
				if db2, e2 := app.openDB(c); e2 == nil {
					gov := governance.New(db2, c)
					if rep, ge := gov.Check(); ge == nil {
						for _, gc := range rep.Checks {
							checks = append(checks, map[string]any{"check": "gov_" + gc.Name, "ok": gc.OK, "detail": gc.Detail})
						}
					}
					db2.Close()
				}
				db.Close()
			}
			// 来源 trust
			for _, s := range c.Sources {
				t := s.Trust
				if t == "" {
					t = "unknown"
				}
				add("source_trust_"+s.ID, t == "trusted", fmt.Sprintf("trust=%s", t))
			}
			okAll := true
			for _, ch := range checks {
				if ok, _ := ch["ok"].(bool); !ok {
					okAll = false
				}
			}
			data := map[string]any{"ok": okAll, "checks": checks}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("doctor", data))
			}
			for _, ch := range checks {
				ok, _ := ch["ok"].(bool)
				mark := "OK  "
				if !ok {
					mark = "FAIL"
				}
				app.Printer.Text("[%s] %v: %v", mark, ch["check"], ch["detail"])
			}
			if !okAll {
				return errors.New(errors.CodeConfigInvalid, map[string]any{"path": paths.Database, "reason": "doctor found failing checks"})
			}
			return nil
		},
	}
}
