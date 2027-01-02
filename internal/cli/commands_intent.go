package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"agenthub.dev/agenthub/internal/application/asset"
	"agenthub.dev/agenthub/internal/application/governance"
	"agenthub.dev/agenthub/internal/application/install"
	"agenthub.dev/agenthub/internal/application/source"
	"agenthub.dev/agenthub/internal/config"
	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/errors"
	"agenthub.dev/agenthub/internal/infrastructure/database"
)

// intentEnv 聚合意图命令（add/ls/search/update/remove/status）需要的服务。
type intentEnv struct {
	app    *App
	cfg    *config.Config
	db     *database.DB
	src    *source.Service
	assets *asset.Service
	inst   *install.Service
}

func openIntentEnv(app *App) (*intentEnv, error) {
	cfg, err := app.loadConfig()
	if err != nil {
		return nil, err
	}
	db, err := app.openDB(cfg)
	if err != nil {
		return nil, err
	}
	env := &intentEnv{
		app: app, cfg: cfg, db: db,
		src:    source.New(db, cfg),
		assets: asset.New(db, cfg),
		inst:   install.New(db, cfg),
	}
	// 注入资产索引器：意图命令内触发的 source sync 必须真正重建资产索引
	indexHolder = func(sourceID, checkoutDir, revision, eolPolicy string) (int, error) {
		res, ierr := env.assets.IndexSource(sourceID, checkoutDir, revision, eolPolicy)
		if ierr != nil {
			return 0, ierr
		}
		return res.Indexed, nil
	}
	return env, nil
}

func newIntentCommands(app *App) []*cobra.Command {
	return []*cobra.Command{
		newAddCmd(app), newRemoveCmd(app), newUpdateCmd(app),
		newStatusCmd(app), newLsCmd(app), newSearchCmd(app),
	}
}

func fileExistsCLI(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// runNoArgView 处理 `agenthub` 无参数入口：未初始化给 3 步引导，已初始化输出状态总览。
func runNoArgView(app *App) error {
	path, src := resolveConfigPath(app.Flags.Config)
	if path == "" || !fileExistsCLI(path) {
		steps := []string{"agenthub init", "agenthub env list", "agenthub add <asset-id | git-url>", "agenthub status"}
		if app.Printer.JSON {
			return app.Printer.PrintJSON(NewEnvelope("guide", map[string]any{
				"initialized": false, "config_source": src, "next_steps": steps,
			}))
		}
		app.Printer.Text("AgentHub is not initialized here (config source: %s).", src)
		app.Printer.Text("Next steps:")
		for i, s := range steps {
			app.Printer.Text("  %d. %s", i+1, s)
		}
		return nil
	}
	app.ConfigPath = path
	app.ConfigSource = src
	return runStatus(app)
}

// autoSyncStale 自动同步已启用的已信任来源：force=true 时忽略 TTL（如 add 解析失败重试）。
// 同步失败只返回 warning，不覆盖旧索引、不让读命令失败。
func (e *intentEnv) autoSyncStale(force bool) (synced []string, warnings []string) {
	if !force && !e.cfg.SyncAuto() {
		return nil, nil
	}
	srcs, err := e.src.List()
	if err != nil {
		return nil, []string{"list sources failed: " + err.Error()}
	}
	now := time.Now()
	ttl := e.cfg.SyncTTL()
	for _, s := range srcs {
		if !s.Enabled || s.Trust != string(domain.TrustTrusted) {
			continue
		}
		stale := force || s.LastSyncAt == "" || s.LastCommit == ""
		if !stale {
			if t, perr := time.Parse(time.RFC3339, s.LastSyncAt); perr != nil || now.Sub(t) >= ttl {
				stale = true
			}
		}
		if !stale {
			continue
		}
		if _, serr := e.src.Sync(s.ID); serr != nil {
			warnings = append(warnings, fmt.Sprintf("auto-sync %s failed: %v", s.ID, serr))
			continue
		}
		synced = append(synced, s.ID)
	}
	return synced, warnings
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// ---------------------------------------------------------------------------
// status
// ---------------------------------------------------------------------------

type statusData struct {
	Installations     []*install.InstallationView `json:"installations"`
	OperationsSummary map[string]any              `json:"operations_summary"`
	Governance        *governance.Report          `json:"governance"`
}

func (e *intentEnv) collectStatus() (*statusData, error) {
	insts, err := e.inst.ListInstallations()
	if err != nil {
		return nil, err
	}
	if insts == nil {
		insts = []*install.InstallationView{}
	}
	ops, err := e.inst.ListOperations()
	if err != nil {
		return nil, err
	}
	byStatus := map[string]int{}
	failed := []string{}
	open := []string{}
	for _, o := range ops {
		byStatus[o.Status]++
		switch domain.OperationStatus(o.Status) {
		case domain.OpFailed:
			failed = append(failed, o.ID)
		case domain.OpCommitted, domain.OpRolledBack, domain.OpCancelled:
		default:
			open = append(open, o.ID)
		}
	}
	rep, gerr := governance.New(e.db, e.cfg).Check()
	if gerr != nil {
		return nil, gerr
	}
	return &statusData{
		Installations: insts,
		OperationsSummary: map[string]any{
			"total": len(ops), "by_status": byStatus, "failed": failed, "open": open,
		},
		Governance: rep,
	}, nil
}

func runStatus(app *App) error {
	env, err := openIntentEnv(app)
	if err != nil {
		return err
	}
	defer env.db.Close()
	data, err := env.collectStatus()
	if err != nil {
		return err
	}
	if app.Printer.JSON {
		return app.Printer.PrintJSON(NewEnvelope("status", data))
	}
	app.Printer.Text("Installed (%d)", len(data.Installations))
	for _, v := range data.Installations {
		app.Printer.Text("  %-32s %-10s %s/%s  %s", v.AssetID, v.Version, v.TargetAgent, v.Scope, v.Status)
	}
	os := data.OperationsSummary
	app.Printer.Text("Operations (%v)  failed=%d open=%d   hint: agenthub operation list", os["total"], len(stringSlice(os["failed"])), len(stringSlice(os["open"])))
	var fails []string
	for _, c := range data.Governance.Checks {
		if !c.OK {
			fails = append(fails, c.Name)
		}
	}
	if len(fails) == 0 {
		app.Printer.Text("Governance  OK (%d checks)", len(data.Governance.Checks))
	} else {
		app.Printer.Text("Governance  FAIL: %s   hint: agenthub governance check", strings.Join(fails, ", "))
	}
	return nil
}

func newStatusCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show installations, operations summary and governance result",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runStatus(app)
		},
	}
}

// ---------------------------------------------------------------------------
// ls / search
// ---------------------------------------------------------------------------

func newLsCmd(app *App) *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List installed assets (--all: list all indexed assets)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			env, err := openIntentEnv(app)
			if err != nil {
				return err
			}
			defer env.db.Close()
			if !all {
				insts, err := env.inst.ListInstallations()
				if err != nil {
					return err
				}
				if insts == nil {
					insts = []*install.InstallationView{}
				}
				if app.Printer.JSON {
					return app.Printer.PrintJSON(NewEnvelope("ls", map[string]any{"installations": insts}))
				}
				if len(insts) == 0 {
					app.Printer.Text("no installed assets (hint: agenthub add <asset-id>)")
					return nil
				}
				for _, v := range insts {
					app.Printer.Text("%-32s %-10s %s/%s  %s", v.AssetID, v.Version, v.TargetAgent, v.Scope, v.Status)
				}
				return nil
			}
			synced, warns := env.autoSyncStale(false)
			recs, err := env.assets.List("")
			if err != nil {
				return err
			}
			for _, w := range warns {
				app.Printer.Text("warning: %s", w)
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("ls", map[string]any{
					"assets": recs, "synced": nonNilStrings(synced), "sync_warnings": nonNilStrings(warns),
				}))
			}
			printAssetRecords(app, recs)
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "list all indexed assets instead of installed assets")
	return cmd
}

func printAssetRecords(app *App, recs []*asset.Record) {
	for _, r := range recs {
		conf := ""
		if r.Conflict {
			conf = " [CONFLICT]"
		}
		app.Printer.Text("%-32s %-10s %-24s %s%s", r.ID, r.Type, r.SourceID, r.Version, conf)
	}
}

func newSearchCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "search [query]",
		Short: "Search indexed assets (auto-syncs stale trusted sources)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			query := ""
			if len(args) > 0 {
				query = args[0]
			}
			env, err := openIntentEnv(app)
			if err != nil {
				return err
			}
			defer env.db.Close()
			synced, warns := env.autoSyncStale(false)
			recs, err := env.assets.List(query)
			if err != nil {
				return err
			}
			for _, w := range warns {
				app.Printer.Text("warning: %s", w)
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("search", map[string]any{
					"assets": recs, "synced": nonNilStrings(synced), "sync_warnings": nonNilStrings(warns),
				}))
			}
			printAssetRecords(app, recs)
			return nil
		},
	}
}

// ---------------------------------------------------------------------------
// update
// ---------------------------------------------------------------------------

type updatePlanItem struct {
	AssetID   string              `json:"asset_id"`
	From      string              `json:"from_version"`
	To        string              `json:"to_version"`
	Placement string              `json:"placement"`
	UpToDate  bool                `json:"up_to_date"`
	PlanView  any                 `json:"plan,omitempty"`
	Apply     func() (any, error) `json:"-"`
}

// buildUpdatePlan 对单个已安装资产生成 dry-run 更新计划（mcp 与 file_tree 两种 placement）。
func buildUpdatePlan(env *intentEnv, assetID, sourceID, version string, confirm bool) (*updatePlanItem, error) {
	cur, err := env.inst.ActiveInstallation(assetID)
	if err != nil {
		return nil, err
	}
	placement, _ := activePlacement(env.db.DB, assetID)
	srcID := sourceID
	if srcID == "" {
		srcID = cur.SourceID
	}
	// 目标版本与 revision（用于判断已是最新）
	q := `SELECT version, revision FROM asset_versions WHERE source_id=? AND asset_id=?`
	args := []any{srcID, assetID}
	if version != "" {
		q += ` AND version=?`
		args = append(args, version)
	}
	q += ` ORDER BY created_at DESC, rowid DESC LIMIT 1`
	var targetVer, targetRev string
	if qerr := env.db.QueryRow(q, args...).Scan(&targetVer, &targetRev); qerr != nil {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "version", "value": version}, "no such version for asset %q", assetID)
	}
	if placement == "" {
		placement = string(domain.PlacementFileTree)
	}
	item := &updatePlanItem{AssetID: assetID, From: cur.Version, To: targetVer, Placement: placement}
	if cur.Version == targetVer && cur.Revision == targetRev {
		item.UpToDate = true
		return item, nil
	}
	if err := checkTrust(env.app, env.cfg, env.db, srcID, assetID); err != nil {
		return nil, err
	}
	switch placement {
	case string(domain.PlacementConfigMerge):
		planRes, perr := env.inst.UpdateConfig(assetID, version, confirm, true)
		if perr != nil {
			return nil, perr
		}
		item.To = planRes.ToVersion
		item.PlanView = planRes
		item.Apply = func() (any, error) { return env.inst.UpdateConfig(assetID, version, confirm, false) }
	default:
		files, ferr := collectAssetFiles(env.db.DB, assetID, srcID, cur.TargetPath)
		if ferr != nil {
			return nil, ferr
		}
		opt := install.UpdateOptions{AssetID: assetID, SourceID: srcID, Version: version, Files: files, DryRun: true, Confirm: confirm}
		planRes, perr := env.inst.Update(opt)
		if perr != nil {
			return nil, perr
		}
		if planRes.State == "up_to_date" {
			item.UpToDate = true
			return item, nil
		}
		item.To = planRes.ToVersion
		item.PlanView = planRes
		item.Apply = func() (any, error) {
			opt2 := opt
			opt2.DryRun = false
			return env.inst.Update(opt2)
		}
	}
	return item, nil
}

func printUpdatePlan(app *App, it *updatePlanItem) {
	if it.UpToDate {
		app.Printer.Text("up to date: %s %s", it.AssetID, it.From)
		return
	}
	switch v := it.PlanView.(type) {
	case *install.UpdateResult:
		app.Printer.Text("Plan: update %s %s -> %s (%d changed, %d added, %d removed)", it.AssetID, it.From, it.To, len(v.Changed), len(v.Added), len(v.Removed))
	case *install.ConfigResult:
		app.Printer.Text("Plan: update %s %s -> %s (merge %s.%s -> %s)", it.AssetID, it.From, it.To, v.Section, v.Server, v.ConfigPath)
	default:
		app.Printer.Text("Plan: update %s %s -> %s", it.AssetID, it.From, it.To)
	}
}

func planOnly(app *App, command, assetID string, plan any) error {
	if app.interactive() || app.Flags.Yes {
		// 交互/--yes 但传了 --dry-run 的场景
		if app.Printer.JSON {
			return app.Printer.PrintJSON(NewEnvelope(command, map[string]any{
				"planned": true, "applied": false, "asset_id": assetID, "plan": plan,
			}))
		}
		return nil
	}
	warn := "non-interactive or --dry-run: no changes applied (re-run with --yes to apply)"
	app.Printer.Text("warning: %s", warn)
	if app.Printer.JSON {
		return app.Printer.PrintJSON(NewEnvelope(command, map[string]any{
			"planned": true, "applied": false, "asset_id": assetID, "plan": plan, "warnings": []string{warn},
		}))
	}
	return nil
}

func printCancelled(app *App, command, assetID string) error {
	if app.Printer.JSON {
		return app.Printer.PrintJSON(NewEnvelope(command, map[string]any{
			"planned": false, "applied": false, "state": "cancelled", "asset_id": assetID,
		}))
	}
	app.Printer.Text("cancelled")
	return nil
}

func newUpdateCmd(app *App) *cobra.Command {
	var all, dryRun, confirm bool
	var sourceID, version string
	cmd := &cobra.Command{
		Use:   "update [asset-id]",
		Short: "Update an installed asset (use --all to update every installed asset)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			env, err := openIntentEnv(app)
			if err != nil {
				return err
			}
			defer env.db.Close()
			var targets []string
			if len(args) > 0 {
				targets = []string{args[0]}
			} else if all {
				insts, ierr := env.inst.ListInstallations()
				if ierr != nil {
					return ierr
				}
				seen := map[string]bool{}
				for _, v := range insts {
					if v.Status != string(domain.InstInstalled) || seen[v.AssetID] {
						continue
					}
					seen[v.AssetID] = true
					targets = append(targets, v.AssetID)
				}
				sortStrings(targets)
			} else {
				return errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": ""})
			}
			if len(targets) == 0 {
				if app.Printer.JSON {
					return app.Printer.PrintJSON(NewEnvelope("update", map[string]any{"planned": false, "applied": false, "updated": []any{}}))
				}
				app.Printer.Text("no installed assets to update")
				return nil
			}
			var items []*updatePlanItem
			for _, id := range targets {
				it, perr := buildUpdatePlan(env, id, sourceID, version, confirm)
				if perr != nil {
					return perr
				}
				items = append(items, it)
			}
			pending := 0
			for _, it := range items {
				printUpdatePlan(app, it)
				if !it.UpToDate {
					pending++
				}
			}
			interactive := app.interactive()
			if dryRun || (!interactive && !app.Flags.Yes) {
				warn := ""
				if !dryRun && !interactive && !app.Flags.Yes {
					warn = "non-interactive: no changes applied (re-run with --yes to apply)"
					app.Printer.Text("warning: %s", warn)
				}
				if app.Printer.JSON {
					return app.Printer.PrintJSON(NewEnvelope("update", map[string]any{
						"planned": true, "applied": false, "items": items, "warnings": nonNilStrings(splitWarn(warn)),
					}))
				}
				return nil
			}
			if pending == 0 {
				if app.Printer.JSON {
					return app.Printer.PrintJSON(NewEnvelope("update", map[string]any{"planned": false, "applied": false, "state": "up_to_date", "items": items}))
				}
				return nil
			}
			if !app.Flags.Yes && interactive {
				if !app.confirm(fmt.Sprintf("Update %d asset(s)?", pending)) {
					return printCancelled(app, "update", "")
				}
			}
			applied := make([]any, 0, pending)
			for _, it := range items {
				if it.UpToDate || it.Apply == nil {
					continue
				}
				res, aerr := it.Apply()
				if aerr != nil {
					return aerr
				}
				applied = append(applied, res)
				if !app.Printer.JSON {
					app.Printer.Text("updated %s %s -> %s", it.AssetID, it.From, it.To)
				}
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("update", map[string]any{"planned": false, "applied": true, "results": applied}))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "update all installed assets")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "only print the update plan")
	cmd.Flags().BoolVar(&confirm, "confirm", false, "confirm overwriting user-modified managed files")
	cmd.Flags().StringVar(&sourceID, "source", "", "asset source id (defaults to installed source)")
	cmd.Flags().StringVar(&version, "version", "", "target version (default: latest)")
	return cmd
}

func splitWarn(w string) []string {
	if w == "" {
		return nil
	}
	return []string{w}
}

func sortStrings(in []string) {
	for i := 1; i < len(in); i++ {
		for j := i; j > 0 && in[j] < in[j-1]; j-- {
			in[j], in[j-1] = in[j-1], in[j]
		}
	}
}

// ---------------------------------------------------------------------------
// remove
// ---------------------------------------------------------------------------

func newRemoveCmd(app *App) *cobra.Command {
	var confirm, dryRun bool
	cmd := &cobra.Command{
		Use:   "remove <asset-id>",
		Short: "Uninstall an asset (modified files are kept unless handled explicitly)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			assetID := args[0]
			env, err := openIntentEnv(app)
			if err != nil {
				return err
			}
			defer env.db.Close()
			placement, _ := activePlacement(env.db.DB, assetID)
			if placement == "" {
				return errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": assetID}, "asset %q is not installed", assetID)
			}
			cur, err := env.inst.ActiveInstallation(assetID)
			if err != nil {
				return err
			}
			if !app.Printer.JSON {
				app.Printer.Text("Plan: remove %s %s (%s) from %s", cur.AssetID, cur.Version, placement, cur.TargetPath)
				if app.interactive() {
					app.Printer.Text("  note: files you modified will be kept on disk (released), not deleted")
				}
			}
			interactive := app.interactive()
			if dryRun || (!interactive && !app.Flags.Yes) {
				warn := ""
				if !dryRun && !interactive && !app.Flags.Yes {
					warn = "non-interactive: no changes applied (re-run with --yes to apply)"
					app.Printer.Text("warning: %s", warn)
				}
				if app.Printer.JSON {
					return app.Printer.PrintJSON(NewEnvelope("remove", map[string]any{
						"planned": true, "applied": false, "asset_id": assetID, "warnings": nonNilStrings(splitWarn(warn)),
					}))
				}
				return nil
			}
			if !app.Flags.Yes && interactive {
				if !app.confirm("Remove " + assetID + "?") {
					return printCancelled(app, "remove", assetID)
				}
			}
			runUninstall := func(withConfirm bool) (any, error) {
				if placement == string(domain.PlacementConfigMerge) {
					return env.inst.UninstallConfig(assetID, withConfirm)
				}
				return env.inst.Uninstall(assetID, withConfirm)
			}
			res, uerr := runUninstall(confirm)
			if uerr != nil {
				// 交互模式下遇到“文件被用户修改”可询问是否保留（release）并继续；非交互必须显式 --confirm
				if interactive && !confirm && !app.Flags.Yes && errorIsCode(uerr, errors.CodeSecurityBlocked) && errorPolicy(uerr) == "modified_file_protection" {
					if app.confirm("Modified files detected. Keep them on disk (release) and continue?") {
						res, uerr = runUninstall(true)
					} else {
						return printCancelled(app, "remove", assetID)
					}
				}
			}
			if uerr != nil {
				return uerr
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("remove", map[string]any{"planned": false, "applied": true, "result": res}))
			}
			app.Printer.Text("removed %s", assetID)
			return nil
		},
	}
	cmd.Flags().BoolVar(&confirm, "confirm", false, "release user-modified managed files (kept on disk) instead of blocking")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "only print the removal plan")
	return cmd
}

// IsCode 判断错误是否指定错误码（供意图命令区分可交互确认的安全拒绝）。
func errorIsCode(err error, code errors.Code) bool {
	return errors.From(err) != nil && errors.From(err).Code == code
}

func errorPolicy(err error) string {
	ae := errors.From(err)
	if ae == nil || ae.Details == nil {
		return ""
	}
	s, _ := ae.Details["policy"].(string)
	return s
}

// ---------------------------------------------------------------------------
// add
// ---------------------------------------------------------------------------

func deriveSourceID(rawURL string) string {
	s := rawURL
	if i := strings.LastIndex(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.LastIndex(s, ":"); i >= 0 && !strings.Contains(s[:i], "/") && strings.Contains(s, "@") {
		s = s[i+1:]
	}
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	s = strings.TrimSuffix(s, ".git")
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	id := strings.Trim(b.String(), "-")
	if id == "" {
		id = "source"
	}
	return id
}

func uniqueSourceID(env *intentEnv, base string) string {
	if _, err := env.src.Get(base); err != nil {
		return base
	}
	for i := 2; i < 100; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if _, err := env.src.Get(cand); err != nil {
			return cand
		}
	}
	return fmt.Sprintf("%s-%d", base, time.Now().UnixNano())
}

func newAddCmd(app *App) *cobra.Command {
	var sourceID, target, scope, project, version, targetPath, configPath string
	var dryRun, trust, confirmDrift bool
	cmd := &cobra.Command{
		Use:   "add <asset-id | git-url>",
		Short: "Install an asset in one step (register/trust/sync as needed)",
		Long: "Install an asset in one step.\n\n" +
			"- <asset-id>: resolve from indexed sources; auto-syncs trusted sources when missing.\n" +
			"- <git-url>: register + sync the source, then install its only asset (if the repo has multiple assets, use 'agenthub add <asset-id> --source <id>').\n" +
			"- Trust is a security decision: interactively answered, or explicitly granted with --trust; --yes never grants trust.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			arg := strings.TrimSpace(args[0])
			env, err := openIntentEnv(app)
			if err != nil {
				return err
			}
			defer env.db.Close()
			interactive := app.interactive()
			isURL := strings.Contains(arg, "://") || strings.HasPrefix(arg, "git@")
			newlyCreated := false
			assetID := arg
			var targetAsset *asset.Record

			if isURL {
				if sourceID == "" {
					sourceID = uniqueSourceID(env, deriveSourceID(arg))
				}
				if _, gerr := env.src.Get(sourceID); gerr != nil {
					if _, aerr := env.src.Add(source.AddOptions{ID: sourceID, URL: arg, Branch: "main", Name: sourceID}); aerr != nil {
						return aerr
					}
					newlyCreated = true
				}
				// 先同步以展示真实 commit 再询问信任（sync 对未信任来源允许但带 warning）
				if _, serr := env.src.Sync(sourceID); serr != nil {
					if newlyCreated {
						_ = env.src.Remove(sourceID)
					}
					return serr
				}
				all, lerr := env.assets.List("")
				if lerr != nil {
					return lerr
				}
				var fromSrc []*asset.Record
				for _, r := range all {
					if r.SourceID == sourceID {
						fromSrc = append(fromSrc, r)
					}
				}
				switch len(fromSrc) {
				case 0:
					if newlyCreated {
						_ = env.src.Remove(sourceID)
					}
					return errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": arg}, "source %q contains no installable assets", sourceID)
				case 1:
					targetAsset = fromSrc[0]
					assetID = targetAsset.ID
				default:
					ids := make([]string, 0, len(fromSrc))
					for _, r := range fromSrc {
						ids = append(ids, r.ID)
					}
					return errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": arg, "assets": ids},
						"source %q contains multiple assets (%s); run 'agenthub add <asset-id> --source %s'", sourceID, strings.Join(ids, ", "), sourceID)
				}
			} else {
				recs, gerr := env.assets.Get(assetID)
				if gerr != nil {
					// 解析失败：强制自动同步已信任来源后再解析一次
					_, _ = env.autoSyncStale(true)
					recs, gerr = env.assets.Get(assetID)
					if gerr != nil {
						return gerr
					}
				}
				if sourceID != "" {
					var filtered []*asset.Record
					for _, r := range recs {
						if r.SourceID == sourceID {
							filtered = append(filtered, r)
						}
					}
					if len(filtered) == 0 {
						return errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "source", "value": sourceID}, "asset %q not found in source %s", assetID, sourceID)
					}
					recs = filtered
				}
				if len(recs) > 1 {
					srcs := make([]string, 0, len(recs))
					for _, r := range recs {
						srcs = append(srcs, r.SourceID)
					}
					return errors.New(errors.CodeAssetSourceAmbiguous, map[string]any{"asset_id": assetID, "sources": srcs})
				}
				targetAsset = recs[0]
				sourceID = targetAsset.SourceID
			}

			// 信任门禁：--yes 不授予信任；仅显式 --trust 或交互确认
			srcObj, serr := env.src.Get(sourceID)
			if serr != nil {
				return serr
			}
			if srcObj.Trust != string(domain.TrustTrusted) {
				trustedNow := false
				if trust {
					if terr := env.src.SetTrust(sourceID, string(domain.TrustTrusted)); terr != nil {
						return terr
					}
					trustedNow = true
				} else if interactive {
					app.Printer.Text("Source: %s (%s) commit=%s", sourceID, srcObj.URL, srcObj.LastCommit)
					if app.confirm("Trust this source?") {
						if terr := env.src.SetTrust(sourceID, string(domain.TrustTrusted)); terr != nil {
							return terr
						}
						trustedNow = true
					}
				}
				if !trustedNow {
					if newlyCreated {
						_ = env.src.Remove(sourceID)
					}
					if interactive {
						return printCancelled(app, "add", assetID)
					}
					return errors.New(errors.CodeSecurityBlocked, map[string]any{
						"policy": "allow_untrusted_sources", "source_id": sourceID,
					})
				}
			}

			// 已有安装 → 走更新语义
			if cur, cerr := env.inst.ActiveInstallation(assetID); cerr == nil {
				it, perr := buildUpdatePlan(env, assetID, sourceID, version, confirmDrift)
				if perr != nil {
					return perr
				}
				if it.UpToDate {
					if app.Printer.JSON {
						return app.Printer.PrintJSON(NewEnvelope("add", map[string]any{
							"planned": false, "applied": false, "state": "up_to_date", "asset_id": assetID, "version": cur.Version,
						}))
					}
					app.Printer.Text("already installed: %s %s (%s) — up to date", assetID, cur.Version, it.Placement)
					return nil
				}
				printUpdatePlan(app, it)
				if dryRun || (!interactive && !app.Flags.Yes) {
					warn := ""
					if !dryRun && !interactive && !app.Flags.Yes {
						warn = "non-interactive: no changes applied (re-run with --yes to apply)"
						app.Printer.Text("warning: %s", warn)
					}
					if app.Printer.JSON {
						return app.Printer.PrintJSON(NewEnvelope("add", map[string]any{
							"planned": true, "applied": false, "asset_id": assetID, "plan": it.PlanView, "warnings": nonNilStrings(splitWarn(warn)),
						}))
					}
					return nil
				}
				if !app.Flags.Yes && interactive {
					if !app.confirm("Proceed?") {
						return printCancelled(app, "add", assetID)
					}
				}
				res, aerr := it.Apply()
				if aerr != nil {
					return aerr
				}
				if app.Printer.JSON {
					return app.Printer.PrintJSON(NewEnvelope("add", map[string]any{"planned": false, "applied": true, "result": res}))
				}
				app.Printer.Text("updated %s %s -> %s", assetID, it.From, it.To)
				return nil
			}

			// 新安装：解析目标与 scope
			adapter, targetID, terr := resolveTarget(env.cfg, target)
			if terr != nil {
				return terr
			}
			if scope == "" {
				scope = "global"
			}
			if scope != string(domain.ScopeGlobal) && scope != string(domain.ScopeProject) {
				return errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "scope", "value": scope}, "invalid scope %q (global|project)", scope)
			}
			projectID := ""
			if scope == string(domain.ScopeProject) {
				pid, perr := resolveProjectID(env.db.DB, project)
				if perr != nil {
					return perr
				}
				projectID = pid
			}
			typ, terr := assetTypeOf(env.db.DB, assetID, sourceID)
			if terr != nil {
				return terr
			}

			if typ == "mcp" {
				mcpFormat, mcpSection := adapter.MCPConfigFormat()
				cfgPath, cerr := adapter.ConfigTarget(scope, project)
				if cerr != nil {
					return cerr
				}
				if configPath != "" {
					cfgPath = configPath
				}
				opts := install.ConfigInstallOptions{
					SourceID: sourceID, AssetID: assetID, Version: version,
					TargetAgent: targetID, Scope: scope, ProjectID: projectID,
					ConfigPath: cfgPath, ConfigFormat: mcpFormat, ConfigSection: mcpSection, DryRun: true,
				}
				planRes, ierr := env.inst.InstallConfig(opts)
				if ierr != nil {
					return ierr
				}
				app.Printer.Text("Plan: install %s (merge %s.%s -> %s, write_mode=%s)", assetID, planRes.Section, planRes.Server, planRes.ConfigPath, planRes.WriteMode)
				for _, w := range planRes.Warnings {
					app.Printer.Text("  warning: %s", w)
				}
				if dryRun || (!interactive && !app.Flags.Yes) {
					return planOnly(app, "add", assetID, planRes)
				}
				if !app.Flags.Yes && interactive {
					if !app.confirm("Proceed?") {
						return printCancelled(app, "add", assetID)
					}
				}
				opts.DryRun = false
				res, ierr := env.inst.InstallConfig(opts)
				if ierr != nil {
					return ierr
				}
				if app.Printer.JSON {
					return app.Printer.PrintJSON(NewEnvelope("add", map[string]any{"planned": false, "applied": true, "result": res}))
				}
				app.Printer.Text("installed %s (merge %s.%s -> %s, state %s)", assetID, res.Section, res.Server, res.ConfigPath, res.State)
				return nil
			}

			// file_tree
			skillsRoot, _, perr := adapter.PlanInstall(assetID, scope, project)
			if perr != nil {
				return perr
			}
			if targetPath != "" {
				skillsRoot = targetPath
			}
			assetRoot := filepath.Join(skillsRoot, assetID)
			files, ferr := collectAssetFiles(env.db.DB, assetID, sourceID, assetRoot)
			if ferr != nil {
				return ferr
			}
			opt := install.Options{
				SourceID: sourceID, AssetID: assetID, Version: version,
				TargetAgent: targetID, Scope: scope, ProjectID: projectID,
				TargetPath: assetRoot, DryRun: true, Files: files,
			}
			plan, perr := env.inst.BuildInstallPlan(opt)
			if perr != nil {
				return perr
			}
			app.Printer.Text("Plan: install %s %s (source %s) -> %s (%s, %d files)", assetID, plan.Version, sourceID, targetID, scope, len(plan.Files))
			for _, f := range plan.Files {
				app.Printer.Text("  + %s", f.TargetPath)
			}
			for _, w := range plan.Warnings {
				app.Printer.Text("  warning: %s", w)
			}
			if dryRun || (!interactive && !app.Flags.Yes) {
				return planOnly(app, "add", assetID, plan)
			}
			if !app.Flags.Yes && interactive {
				if !app.confirm("Proceed?") {
					return printCancelled(app, "add", assetID)
				}
			}
			plan.DryRun = false
			opt.DryRun = false
			res, eerr := env.inst.Execute(plan, opt)
			if eerr != nil {
				return eerr
			}
			if app.Printer.JSON {
				return app.Printer.PrintJSON(NewEnvelope("add", map[string]any{"planned": false, "applied": true, "result": res}))
			}
			app.Printer.Text("installed %s (op %s, state %s)", assetID, res.OperationID, res.State)
			return nil
		},
	}
	cmd.Flags().StringVar(&sourceID, "source", "", "asset source id (or auto-derived for a git URL)")
	cmd.Flags().StringVar(&target, "target", "", "target agent id (workbuddy|trae-cn|trae|codebuddy|codex|dsh); empty = auto-detect")
	cmd.Flags().StringVar(&scope, "scope", "global", "installation scope: global|project")
	cmd.Flags().StringVar(&project, "project", "", "project path or id (for scope=project; must be registered)")
	cmd.Flags().StringVar(&version, "version", "", "asset version (default: latest)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "only print the plan, never prompt or write")
	cmd.Flags().BoolVar(&trust, "trust", false, "explicitly trust a newly added/existing source (never implied by --yes)")
	cmd.Flags().BoolVar(&confirmDrift, "confirm", false, "confirm overwriting user-modified managed files when updating")
	cmd.Flags().StringVar(&targetPath, "target-path", "", "override skills root (tests / explicit user choice)")
	cmd.Flags().StringVar(&configPath, "config-path", "", "override agent config file for config_merge placement")
	return cmd
}
