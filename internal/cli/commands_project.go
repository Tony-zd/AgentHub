package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"agenthub.dev/agenthub/internal/application/project"
	"agenthub.dev/agenthub/internal/errors"
)

// registerProjectSubcommands 注册 project 命令树（08 §3）。
func registerProjectSubcommands(c *cobra.Command, app *App) {
	var addName, addType, addDesc, addTags string
	add := &cobra.Command{
		Use:   "add <path>",
		Short: "Register a local project directory",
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
			svc := project.New(db, cfg.Workspace.ID)
			p, err := svc.Add(project.AddOptions{
				Path:        args[0],
				Name:        addName,
				Type:        addType,
				Description: addDesc,
				Tags:        splitTags(addTags),
			})
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("project.add", p))
			}
			app.Printer.Text("registered project %s (%s) at %s", p.ID, p.Type, p.Path)
			return nil
		},
	}
	add.Flags().StringVar(&addName, "name", "", "project display name")
	add.Flags().StringVar(&addType, "type", "other", "project type: software|documentation|knowledge|automation|research|other")
	add.Flags().StringVar(&addDesc, "description", "", "project description")
	add.Flags().StringVar(&addTags, "tags", "", "comma-separated tags")

	list := &cobra.Command{
		Use:   "list",
		Short: "List registered projects",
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
			svc := project.New(db, cfg.Workspace.ID)
			ps, err := svc.List()
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("project.list", ps))
			}
			if len(ps) == 0 {
				app.Printer.Text("no projects registered")
				return nil
			}
			for _, p := range ps {
				branch := p.GitBranch
				if branch == "" {
					branch = "-"
				}
				app.Printer.Text("%-20s %-12s %s (%s)", p.ID, p.Type, p.Path, branch)
			}
			return nil
		},
	}

	info := &cobra.Command{
		Use:   "info <id>",
		Short: "Show project details",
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
			svc := project.New(db, cfg.Workspace.ID)
			p, err := svc.Get(args[0])
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("project.info", p))
			}
			app.Printer.Text("id:          %s", p.ID)
			app.Printer.Text("name:        %s", p.Name)
			app.Printer.Text("path:        %s", p.Path)
			app.Printer.Text("type:        %s", p.Type)
			app.Printer.Text("description: %s", p.Description)
			app.Printer.Text("git remote:  %s", p.GitRemote)
			app.Printer.Text("git branch:  %s", p.GitBranch)
			if p.GitDirty != nil {
				app.Printer.Text("git dirty:   %v", *p.GitDirty)
			}
			return nil
		},
	}

	var updName, updType, updDesc string
	update := &cobra.Command{
		Use:   "update <id>",
		Short: "Update project type or description",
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
			svc := project.New(db, cfg.Workspace.ID)
			p, err := svc.Update(args[0], updType, updDesc, nil)
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("project.update", p))
			}
			app.Printer.Text("updated project %s", p.ID)
			return nil
		},
	}
	update.Flags().StringVar(&updName, "name", "", "new name")
	update.Flags().StringVar(&updType, "type", "", "new type")
	update.Flags().StringVar(&updDesc, "description", "", "new description")

	var relocPath string
	relocate := &cobra.Command{
		Use:   "relocate <id>",
		Short: "Relocate a project to a new path",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if relocPath == "" {
				return errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "path", "value": ""})
			}
			cfg, err := app.loadConfig()
			if err != nil {
				return err
			}
			db, err := app.openDB(cfg)
			if err != nil {
				return err
			}
			defer db.Close()
			svc := project.New(db, cfg.Workspace.ID)
			p, err := svc.Relocate(args[0], relocPath)
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("project.relocate", p))
			}
			app.Printer.Text("relocated project %s to %s", p.ID, p.Path)
			return nil
		},
	}
	relocate.Flags().StringVar(&relocPath, "path", "", "new project path")

	remove := &cobra.Command{
		Use:   "remove <id>",
		Short: "Unregister a project (does not delete files)",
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
			svc := project.New(db, cfg.Workspace.ID)
			if err := svc.Remove(args[0]); err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("project.remove", map[string]any{"id": args[0], "removed": true}))
			}
			app.Printer.Text("unregistered project %s (files untouched)", args[0])
			return nil
		},
	}

	doctor := &cobra.Command{
		Use:   "doctor <id>",
		Short: "Check project registration and Git state",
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
			svc := project.New(db, cfg.Workspace.ID)
			rep, err := svc.Doctor(args[0])
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("project.doctor", rep))
			}
			app.Printer.Text("project: %v", rep["project_id"])
			app.Printer.Text("path:    %v (exists=%v)", rep["path"], rep["exists"])
			if iss, ok := rep["issues"].([]string); ok && len(iss) > 0 {
				for _, i := range iss {
					app.Printer.Text("issue:   %s", i)
				}
			}
			return nil
		},
	}

	c.AddCommand(add, list, info, update, relocate, remove, doctor)
}

func splitTags(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

var _ = fmt.Sprintf
