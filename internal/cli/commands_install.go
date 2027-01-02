package cli

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"agenthub.dev/agenthub/internal/adapters/agent"
	"agenthub.dev/agenthub/internal/application/install"
	"agenthub.dev/agenthub/internal/config"
	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/errors"
	"agenthub.dev/agenthub/internal/infrastructure/database"
	"agenthub.dev/agenthub/internal/infrastructure/pathnorm"
)

// newAssetInstallCommands 返回 install/uninstall/rollback/update 命令（替换 stub）。
func newAssetInstallCommands(app *App) []*cobra.Command {
	var instSource, instTarget, instScope, instProject, instVersion string
	var instDryRun, instYes, instForce bool
	installCmd := &cobra.Command{
		Use:   "install <asset-id>",
		Short: "Install an asset (dry-run with --dry-run)",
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
			assetID := args[0]

			// trust 判定（10 §4.1）：写操作前检查
			if err := checkTrust(app, cfg, db, instSource, assetID); err != nil {
				return err
			}

			// 目标平台解析：--target 显式指定，否则按配置默认或环境自动探测（不硬编码平台）
			adapter, targetID, err := resolveTarget(cfg, instTarget)
			if err != nil {
				return err
			}
			instTarget = targetID
			projectPath := instProject
			// scope=project：把 --project 解析为已登记项目 ID（installations.project_id 引用 projects.id）
			projectID := ""
			if instScope == string(domain.ScopeProject) {
				pid, perr := resolveProjectID(db.DB, instProject)
				if perr != nil {
					return perr
				}
				projectID = pid
			}

			// MCP 资产：placement=config_merge（07 §5），合并写入 Agent 配置文件
			typ, terr := assetTypeOf(db.DB, assetID, instSource)
			if terr != nil {
				return terr
			}
			if typ == "mcp" {
				mcpFormat, mcpSection := adapter.MCPConfigFormat()
				cfgPath, cerr := adapter.ConfigTarget(instScope, projectPath)
				if cerr != nil {
					return cerr
				}
				if p, _ := cmd.Flags().GetString("config-path"); p != "" {
					cfgPath = p
				}
				res, ierr := svc.InstallConfig(install.ConfigInstallOptions{
					SourceID: instSource, AssetID: assetID, Version: instVersion,
					TargetAgent: instTarget, Scope: instScope, ProjectID: projectID,
					ConfigPath: cfgPath, ConfigFormat: mcpFormat, ConfigSection: mcpSection,
					DryRun: instDryRun,
				})
				if ierr != nil {
					return ierr
				}
				if app.Printer.JSON {
					return app.Printer.PrintJSON(NewEnvelope("asset.install", res))
				}
				if instDryRun {
					app.Printer.Text("DRY RUN: merge %s.%s -> %s (%s, write_mode=%s, changed=%v)", res.Section, res.Server, res.ConfigPath, res.Format, res.WriteMode, res.Changed)
					return nil
				}
				app.Printer.Text("installed %s (merge %s.%s -> %s, op %s, state %s)", assetID, res.Section, res.Server, res.ConfigPath, res.OperationID, res.State)
				return nil
			}

			skillsRoot, _, err := adapter.PlanInstall(assetID, instScope, projectPath)
			if err != nil {
				return err
			}
			// 测试/自定义：--target-path 显式覆盖平台技能根
			if p, _ := cmd.Flags().GetString("target-path"); p != "" {
				skillsRoot = p
			}
			// installations.target_path 语义 = 该资产的安装根目录（<技能根>/<assetID>）：
			// 避免同一平台根下多个资产安装时命中 ux_installation_active 唯一索引，也让锁/边车按资产隔离。
			targetRoot := filepath.Join(skillsRoot, assetID)
			files, err := collectAssetFiles(db.DB, assetID, instSource, targetRoot)
			if err != nil {
				return err
			}
			opt := install.Options{
				SourceID: instSource, AssetID: assetID, Version: instVersion,
				TargetAgent: instTarget, Scope: instScope, ProjectID: projectID,
				TargetPath: targetRoot, DryRun: instDryRun,
				ForceTakeOwnership: instForce, Files: files,
			}
			plan, err := svc.BuildInstallPlan(opt)
			if err != nil {
				return err
			}
			if instDryRun {
				if app.Printer.JSON {
					return app.Printer.PrintJSON(NewEnvelope("asset.install", plan))
				}
				app.Printer.Text("DRY RUN: install %s -> %s (%d files)", assetID, targetRoot, len(plan.Files))
				for _, f := range plan.Files {
					app.Printer.Text("  [%s] %s", f.WriteMode, f.RelPath)
				}
				for _, w := range plan.Warnings {
					app.Printer.Text("  warning: %s", w)
				}
				return nil
			}
			res, err := svc.Execute(plan, opt)
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("asset.install", res))
			}
			app.Printer.Text("installed %s (op %s, state %s)", assetID, res.OperationID, res.State)
			return nil
		},
	}
	installCmd.Flags().StringVar(&instSource, "source", "", "asset source id (required when ambiguous)")
	installCmd.Flags().StringVar(&instTarget, "target", "", "target agent id (workbuddy|trae-cn|trae|codebuddy|codex|dsh); empty = auto-detect")
	installCmd.Flags().StringVar(&instScope, "scope", "global", "installation scope: global|project")
	installCmd.Flags().StringVar(&instProject, "project", "", "project path (for scope=project)")
	installCmd.Flags().StringVar(&instVersion, "version", "", "asset version (default: latest)")
	installCmd.Flags().BoolVar(&instDryRun, "dry-run", false, "only produce plan, skip writes")
	installCmd.Flags().BoolVar(&instYes, "yes", false, "skip interactive confirmation")
	installCmd.Flags().BoolVar(&instForce, "force-take-ownership", false, "take over target path owned by another installation")
	installCmd.Flags().String("target-path", "", "override target root (tests / explicit user choice)")
	installCmd.Flags().String("config-path", "", "override agent config file for config_merge placement (tests / explicit user choice)")

	uninstallCmd := &cobra.Command{
		Use:   "uninstall <asset-id>",
		Short: "Uninstall an asset (protected: modified files require --confirm)",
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
			confirm, _ := cmd.Flags().GetBool("confirm")
			placement, _ := activePlacement(db.DB, args[0])
			if placement == "config_merge" {
				cres, cerr := svc.UninstallConfig(args[0], confirm)
				if cerr != nil {
					return cerr
				}
				if app.Printer.JSON {
					return app.Printer.PrintJSON(NewEnvelope("asset.uninstall", cres))
				}
				app.Printer.Text("uninstalled %s (removed %s.%s from %s, state %s)", args[0], cres.Section, cres.Server, cres.ConfigPath, cres.State)
				return nil
			}
			res, err := svc.Uninstall(args[0], confirm)
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("asset.uninstall", res))
			}
			app.Printer.Text("uninstalled %s (op %s, state %s)", args[0], res.OperationID, res.State)
			return nil
		},
	}
	uninstallCmd.Flags().Bool("confirm", false, "confirm removal of user-modified managed files")

	var rbOp, rbVer string
	var rbConfirm bool
	rollbackCmd := &cobra.Command{
		Use:   "rollback <asset-id>",
		Short: "Rollback to a historical snapshot (--to-operation / --to-version)",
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
			// config_merge 安装走配置回滚分支（恢复托管键，其它 server 与自定义字段不动）
			if placement, _ := activePlacement(db.DB, args[0]); placement == "config_merge" {
				cres, cerr := svc.RollbackConfig(args[0], rbOp, rbVer)
				if cerr != nil {
					return cerr
				}
				if app.Printer.JSON {
					return app.Printer.PrintJSON(NewEnvelope("asset.rollback", cres))
				}
				app.Printer.Text("rolled back %s (merge %s.%s, op %s, state %s)", args[0], cres.Section, cres.Server, cres.OperationID, cres.State)
				return nil
			}
			res, err := svc.Rollback(args[0], rbOp, rbVer, rbConfirm)
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("asset.rollback", res))
			}
			app.Printer.Text("rolled back %s (op %s, state %s)", args[0], res.OperationID, res.State)
			return nil
		},
	}
	rollbackCmd.Flags().StringVar(&rbOp, "to-operation", "", "rollback to the state after this operation (snapshot manifest)")
	rollbackCmd.Flags().StringVar(&rbVer, "to-version", "", "rollback to a specific installed version")
	rollbackCmd.Flags().BoolVar(&rbConfirm, "confirm", false, "confirm overwriting user-modified managed files during rollback")

	var updSource, updVersion string
	var updDryRun, updConfirm bool
	updateCmd := &cobra.Command{
		Use:   "update <asset-id>",
		Short: "Update an installed asset to a newer version",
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
			assetID := args[0]

			cur, err := svc.ActiveInstallation(assetID)
			if err != nil {
				return err
			}
			srcID := updSource
			if srcID == "" {
				srcID = cur.SourceID
			}
			if err := checkTrust(app, cfg, db, srcID, assetID); err != nil {
				return err
			}
			// config_merge 安装走配置合并更新分支
			if placement, _ := activePlacement(db.DB, assetID); placement == "config_merge" {
				cres, cerr := svc.UpdateConfig(assetID, updVersion, updConfirm, updDryRun)
				if cerr != nil {
					return cerr
				}
				if app.Printer.JSON {
					return app.Printer.PrintJSON(NewEnvelope("asset.update", cres))
				}
				app.Printer.Text("updated %s %s -> %s (merge %s.%s, state %s)", assetID, cres.FromVersion, cres.ToVersion, cres.Section, cres.Server, cres.State)
				return nil
			}
			// 目标根沿用现安装的 target_path
			files, err := collectAssetFiles(db.DB, assetID, srcID, cur.TargetPath)
			if err != nil {
				return err
			}
			res, err := svc.Update(install.UpdateOptions{
				AssetID: assetID, SourceID: srcID, Version: updVersion, Files: files,
				DryRun: updDryRun, Confirm: updConfirm,
			})
			if err != nil {
				return err
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("asset.update", res))
			}
			if res.DryRun || res.State == "up_to_date" {
				app.Printer.Text("%s: %s -> %s (%d changed, %d added, %d removed)",
					assetID, res.FromVersion, res.ToVersion, len(res.Changed), len(res.Added), len(res.Removed))
				return nil
			}
			app.Printer.Text("updated %s %s -> %s (op %s, state %s)", assetID, res.FromVersion, res.ToVersion, res.OperationID, res.State)
			return nil
		},
	}
	updateCmd.Flags().StringVar(&updSource, "source", "", "asset source id (defaults to installed source)")
	updateCmd.Flags().StringVar(&updVersion, "version", "", "target version (default: latest)")
	updateCmd.Flags().BoolVar(&updDryRun, "dry-run", false, "only compute and print the change plan")
	updateCmd.Flags().BoolVar(&updConfirm, "confirm", false, "confirm overwriting user-modified managed files")

	return []*cobra.Command{installCmd, uninstallCmd, rollbackCmd, updateCmd}
}

// resolveTarget 解析目标平台：显式 --target / 配置默认 / 按优先级自动探测。
func resolveTarget(cfg *config.Config, target string) (*agent.Adapter, string, error) {
	if target == "" && cfg != nil {
		target = cfg.Defaults.Agent
	}
	if target != "" {
		a := agent.Get(target)
		if a == nil {
			return nil, "", errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "target", "value": target},
				"unknown target agent %q (supported: %s)", target, strings.Join(agent.IDs(), ", "))
		}
		return a, target, nil
	}
	var notes []string
	for _, a := range agent.All() {
		p, derr := a.Detect()
		if derr == nil && p.Detected && !p.ProbeOnly {
			return a, a.ID(), nil
		}
		switch {
		case derr != nil:
			notes = append(notes, a.ID()+": not detected")
		case p.Detected && p.ProbeOnly:
			notes = append(notes, a.ID()+": probe-only (no verified asset layout)")
		default:
			notes = append(notes, a.ID()+": not detected")
		}
	}
	return nil, "", errors.New(errors.CodeEnvUnavailable, map[string]any{"agent": "auto", "checked_agents": notes})
}

// resolveProjectID 把 --project（项目路径或已登记项目 ID）解析为 projects.id。
// installations.project_id 的语义是已登记项目 ID（治理的 project_declaration 检查按它关联）；
// 未登记时明确报错并给出 project add 提示，而不是把路径写进 project_id。
func resolveProjectID(db *sql.DB, projectRef string) (string, error) {
	ref := strings.TrimSpace(projectRef)
	if ref == "" {
		return "", errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "project", "value": ""})
	}
	var pid string
	if err := db.QueryRow(`SELECT id FROM projects WHERE id=?`, ref).Scan(&pid); err == nil {
		return pid, nil
	}
	canon := ref
	if c, cerr := pathnorm.Canonical(ref); cerr == nil {
		canon = c
	}
	want, _ := pathnorm.Casefold(canon)
	rows, err := db.Query(`SELECT id, path FROM projects`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var id, p string
		if rows.Scan(&id, &p) != nil {
			continue
		}
		pc := p
		if c, cerr := pathnorm.Canonical(p); cerr == nil {
			pc = c
		}
		k, _ := pathnorm.Casefold(pc)
		if k == want || strings.EqualFold(strings.TrimRight(p, `\/`), strings.TrimRight(canon, `\/`)) {
			return id, nil
		}
	}
	return "", errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "project", "value": projectRef},
		"project %q is not registered; run 'agenthub project add %s' first", projectRef, projectRef)
}

// checkTrust 实施 trust 判定表（10 §4.1）：解析 asset 所在 source，检查 trust。
func checkTrust(app *App, cfg *config.Config, db *database.DB, sourceID, assetID string) error {
	// 若未指定 source，从资产索引里查该资产的所有来源
	if sourceID == "" {
		rows, err := db.Query(`SELECT DISTINCT source_id FROM assets WHERE id=?`, assetID)
		if err == nil {
			defer rows.Close()
			var srcs []string
			for rows.Next() {
				var s string
				rows.Scan(&s)
				srcs = append(srcs, s)
			}
			if len(srcs) == 1 {
				sourceID = srcs[0]
			} else if len(srcs) > 1 {
				// 多源歧义在 BuildInstallPlan 中再报 ASSET_SOURCE_AMBIGUOUS；此处不做 trust 拦截
				return nil
			}
		}
	}
	if sourceID == "" {
		return nil
	}
	trust := cfg.SourceTrust(sourceID)
	if trust == domain.TrustTrusted || cfg.Security.AllowUntrustedSources {
		return nil
	}
	return errors.New(errors.CodeSecurityBlocked, map[string]any{"policy": "allow_untrusted_sources", "source_id": sourceID})
}

// collectAssetFiles 把资产源目录中的文件映射为目标 FileSpec。
func collectAssetFiles(db *sql.DB, assetID, sourceID, targetRoot string) ([]install.FileSpec, error) {
	// 查资产来源与其 checkout 路径
	var srcID, relPath string
	err := db.QueryRow(`SELECT source_id, relative_path FROM assets WHERE id=? AND (?='' OR source_id=?) LIMIT 1`, assetID, sourceID, sourceID).Scan(&srcID, &relPath)
	if err != nil {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": assetID}, "asset %q not indexed (run 'asset source sync' first)", assetID)
	}
	var localPath string
	if err := db.QueryRow(`SELECT local_path FROM asset_sources WHERE id=?`, srcID).Scan(&localPath); err != nil {
		return nil, err
	}
	assetDir := filepath.Join(localPath, filepath.FromSlash(relPath))
	var files []install.FileSpec
	// 只安装资产目录内的普通文件（忽略 .git / node_modules 等）
	walkErr := filepath.Walk(assetDir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if info.Name() == ".git" || info.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(assetDir, p)
		if err != nil {
			return nil
		}
		// 目标相对路径 = 资产内相对路径（targetRoot 已是该资产的安装根 <skillsRoot>/<assetID>）
		relSlash := filepath.ToSlash(rel)
		files = append(files, install.FileSpec{
			RelPath:    relSlash,
			SourcePath: p,
			TargetPath: filepath.Join(targetRoot, filepath.FromSlash(relSlash)),
		})
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	return files, nil
}

// envView 返回全部平台的环境探测快照（env 命令用）。
func envView() ([]map[string]any, error) {
	views := []map[string]any{}
	for _, a := range agent.All() {
		p, derr := a.Detect()
		views = append(views, envMap(a, p, derr))
	}
	return views, nil
}

// envMap 把单个平台的探测结果扁平化为 JSON 可输出结构。
func envMap(a *agent.Adapter, p agent.Paths, err error) map[string]any {
	return map[string]any{
		"agent": a.ID(), "display_name": a.DisplayName(),
		"detected": p.Detected, "probe_only": p.ProbeOnly,
		"version": p.Version, "global_skills": p.GlobalSkills,
		"config_path": p.ConfigPath, "config_format": p.ConfigFormat, "config_section": p.ConfigSection,
		"capabilities":  a.Capabilities(),
		"checked_paths": p.CheckedPaths, "error": errToString(err),
	}
}

func errToString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// assetTypeOf 查询资产类型（用于决定 placement）。
func assetTypeOf(db *sql.DB, assetID, sourceID string) (string, error) {
	var typ string
	err := db.QueryRow(`SELECT type FROM assets WHERE id=? AND (?='' OR source_id=?) LIMIT 1`, assetID, sourceID, sourceID).Scan(&typ)
	if err != nil {
		return "", errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": assetID}, "asset %q not indexed (run 'asset source sync' first)", assetID)
	}
	return typ, nil
}

// activePlacement 返回资产当前 active 安装的 placement（无安装返回空串）。
func activePlacement(db *sql.DB, assetID string) (string, error) {
	var p string
	err := db.QueryRow(`SELECT placement FROM installations WHERE asset_id=? AND status='installed' ORDER BY installed_at DESC, rowid DESC LIMIT 1`, assetID).Scan(&p)
	if err != nil {
		return "", nil
	}
	return p, nil
}
