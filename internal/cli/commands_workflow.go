package cli

import (
	"strings"

	"github.com/spf13/cobra"

	"agenthub.dev/agenthub/internal/application/workflow"
	"agenthub.dev/agenthub/internal/errors"
)

// newWorkflowCmd 构建 workflow 命令树（08 §3：workflow list / info / run）。
func newWorkflowCmd(app *App) *cobra.Command {
	c := &cobra.Command{Use: "workflow", Short: "Workflow registry and execution"}

	c.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List registered workflows",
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
			svc := workflow.New(db, cfg)
			wfs, err := svc.List()
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("workflow.list", wfs))
			}
			if len(wfs) == 0 {
				app.Printer.Text("no workflows registered")
				return nil
			}
			for _, w := range wfs {
				app.Printer.Text("%-28s %-10s executor=%-12s entry=%s", w.ID, w.Version, w.Executor, w.Entrypoint)
			}
			return nil
		},
	})

	c.AddCommand(&cobra.Command{
		Use:   "info <id>",
		Short: "Show workflow details (description, dependencies, entrypoint)",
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
			svc := workflow.New(db, cfg)
			w, err := svc.Get(args[0])
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("workflow.info", w))
			}
			app.Printer.Text("id:           %s", w.ID)
			app.Printer.Text("name:         %s", w.Name)
			app.Printer.Text("version:      %s", w.Version)
			app.Printer.Text("executor:     %s", w.Executor)
			app.Printer.Text("entrypoint:   %s", w.Entrypoint)
			app.Printer.Text("asset_dir:    %s", w.AssetDir)
			app.Printer.Text("requirements: %v", w.Requirements)
			if w.LastRunAt != "" {
				app.Printer.Text("last_run:     %s (%s)", w.LastRunAt, w.LastRunStatus)
			}
			return nil
		},
	})

	var runArgs []string
	var runDryRun, runAuthorize bool
	var runDigest string
	runCmd := &cobra.Command{
		Use:   "run <id>",
		Short: "Run a registered workflow (requires one-time execute authorization)",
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
			svc := workflow.New(db, cfg)

			// 未授权时只做"计划展示"（07 §8 / 10 §2）：
			// 必须看到 command / workdir / command_digest，然后用 --authorize --digest <digest> 单次授权执行。
			w, err := svc.Get(args[0])
			if err != nil {
				return err
			}
			cmdArgs, workDir, digest, err := svc.BuildCommand(w, runArgs)
			if err != nil {
				return err
			}
			authorized := runAuthorize
			if runAuthorize && strings.TrimSpace(runDigest) != digest {
				return errors.Newf(errors.CodeExecuteAuthRequired,
					map[string]any{"operation_id": "", "command_digest": digest},
					"authorization digest mismatch (expected command_digest=%s)", digest)
			}

			// 未授权（或 dry-run）：仅展示计划，不执行外部命令（10 §2 / 07 §8）
			if runDryRun || !authorized {
				plan := map[string]any{
					"workflow_id":        w.ID,
					"command":            cmdArgs,
					"work_dir":           workDir,
					"command_digest":     digest,
					"requires_authorize": true, // 执行始终需要单次授权（dry-run 也提示）
				}
				if runDryRun {
					if app.Printer.JSON {
						return app.Printer.PrintJSON(NewEnvelope("workflow.run", plan))
					}
					app.Printer.Text("workflow: %s", w.ID)
					app.Printer.Text("command:  %s", strings.Join(cmdArgs, " "))
					app.Printer.Text("work_dir: %s", workDir)
					app.Printer.Text("digest:   %s", digest)
					return nil
				}
				// 未授权：文本模式先打印计划，再以 EXECUTE_AUTH_REQUIRED（退出码 8）结束
				if !app.Printer.JSON {
					app.Printer.Text("workflow: %s", w.ID)
					app.Printer.Text("command:  %s", strings.Join(cmdArgs, " "))
					app.Printer.Text("work_dir: %s", workDir)
				}
				return errors.New(errors.CodeExecuteAuthRequired, map[string]any{
					"operation_id": "", "command_digest": digest,
					"command": cmdArgs, "work_dir": workDir,
				})
			}

			res, err := svc.Run(workflow.RunOptions{
				WorkflowID: args[0], Args: runArgs, Authorized: true, CommandDigest: digest,
			})
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("workflow.run", res))
			}
			app.Printer.Text("workflow %s exited with code %d (op %s)", args[0], res.ExitCode, res.OperationID)
			if res.Stdout != "" {
				app.Printer.Text("stdout: %s", res.Stdout)
			}
			if res.Stderr != "" {
				app.Printer.Text("stderr: %s", res.Stderr)
			}
			return nil
		},
	}
	runCmd.Flags().StringArrayVar(&runArgs, "arg", nil, "argument to pass to the workflow executor (repeatable)")
	runCmd.Flags().BoolVar(&runDryRun, "dry-run", false, "show resolved command and digest without executing")
	runCmd.Flags().BoolVar(&runAuthorize, "authorize", false, "single-use execute authorization (must be paired with --digest)")
	runCmd.Flags().StringVar(&runDigest, "digest", "", "command digest printed by a previous (dry-run) invocation")
	c.AddCommand(runCmd)

	return c
}
