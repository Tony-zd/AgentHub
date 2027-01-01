package cli

import (
	"github.com/spf13/cobra"

	"agenthub.dev/agenthub/internal/application/source"
)

// registerAssetSubcommands 注册 asset 命令树（08 §3）。
func registerAssetSubcommands(c *cobra.Command, app *App) {
	c.AddCommand(newAssetSourceCmd(app))
	c.AddCommand(&cobra.Command{
		Use:   "sync",
		Short: "Sync all enabled asset sources",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSourceSync(app, "", true)
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List indexed assets",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAssetList(app, "")
		},
	})
	search := &cobra.Command{
		Use:   "search [query]",
		Short: "Search assets by id, name, tag",
		RunE: func(cmd *cobra.Command, args []string) error {
			q := ""
			if len(args) > 0 {
				q = args[0]
			}
			return runAssetList(app, q)
		},
	}
	c.AddCommand(search)
	c.AddCommand(&cobra.Command{
		Use:   "info <id>",
		Short: "Show asset details",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAssetInfo(app, args[0])
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "validate",
		Short: "Validate manifests in all enabled sources",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAssetValidate(app)
		},
	})
	// install / update / uninstall / rollback 由 Task 7 接入
	c.AddCommand(newAssetInstallCommands(app)...)
	_ = source.New
}

// newAssetSourceCmd 注册 asset source 子命令树（05 §9）。
func newAssetSourceCmd(app *App) *cobra.Command {
	src := &cobra.Command{Use: "source", Short: "Manage asset sources"}
	var addURL, addBranch, addName, addType string
	var addPriority int
	add := &cobra.Command{
		Use:   "add <id>",
		Short: "Register a git asset source",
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
			svc := source.New(db, cfg)
			s, err := svc.Add(source.AddOptions{
				ID: args[0], URL: addURL, Branch: addBranch, Name: addName, Type: addType, Priority: addPriority,
			})
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("asset.source.add", s))
			}
			app.Printer.Text("registered source %s (%s, trust=%s)", s.ID, s.URL, s.Trust)
			return nil
		},
	}
	add.Flags().StringVar(&addURL, "url", "", "git repository URL")
	add.Flags().StringVar(&addBranch, "branch", "main", "tracked branch")
	add.Flags().StringVar(&addName, "name", "", "display name")
	add.Flags().StringVar(&addType, "type", "git", "provider type (git)")
	add.Flags().IntVar(&addPriority, "priority", 0, "search ordering hint")

	src.AddCommand(add,
		&cobra.Command{
			Use:   "list",
			Short: "List asset sources",
			RunE:  func(cmd *cobra.Command, args []string) error { return runSourceList(app) },
		},
		&cobra.Command{
			Use:   "info <id>",
			Short: "Show source details",
			Args:  cobra.ExactArgs(1),
			RunE:  func(cmd *cobra.Command, args []string) error { return runSourceInfo(app, args[0]) },
		},
		&cobra.Command{
			Use:   "sync [id]",
			Short: "Sync one or all sources",
			RunE: func(cmd *cobra.Command, args []string) error {
				all, _ := cmd.Flags().GetBool("all")
				id := ""
				if len(args) > 0 {
					id = args[0]
				}
				return runSourceSync(app, id, all)
			},
		},
		&cobra.Command{
			Use:   "enable <id>",
			Short: "Enable a source",
			Args:  cobra.ExactArgs(1),
			RunE:  func(cmd *cobra.Command, args []string) error { return runSourceToggle(app, args[0], true) },
		},
		&cobra.Command{
			Use:   "disable <id>",
			Short: "Disable a source",
			Args:  cobra.ExactArgs(1),
			RunE:  func(cmd *cobra.Command, args []string) error { return runSourceToggle(app, args[0], false) },
		},
		&cobra.Command{
			Use:   "remove <id>",
			Short: "Remove a source",
			Args:  cobra.ExactArgs(1),
			RunE:  func(cmd *cobra.Command, args []string) error { return runSourceRemove(app, args[0]) },
		},
		&cobra.Command{
			Use:   "trust <id> <trusted|untrusted|unknown>",
			Short: "Set source trust level",
			Args:  cobra.ExactArgs(2),
			RunE:  func(cmd *cobra.Command, args []string) error { return runSourceTrust(app, args[0], args[1]) },
		},
	)
	// sync 需要 --all
	if syncCmd, err := findByUse(src, "sync"); err == nil && syncCmd != nil {
		syncCmd.Flags().Bool("all", false, "sync all enabled sources")
	}
	return src
}

// findByUse 在子命令中按 Use 前缀查找。
func findByUse(parent *cobra.Command, use string) (*cobra.Command, error) {
	for _, c := range parent.Commands() {
		if len(c.Use) >= len(use) && c.Use[:len(use)] == use {
			return c, nil
		}
	}
	return nil, nil
}
