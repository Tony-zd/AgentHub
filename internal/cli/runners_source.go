package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"agenthub.dev/agenthub/internal/application/asset"
	"agenthub.dev/agenthub/internal/application/source"
	"agenthub.dev/agenthub/internal/errors"
)

func runSourceList(app *App) error {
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
	ss, err := svc.List()
	if err != nil {
		return err
	}
	if app.Printer.JSON {
		return app.Printer.PrintJSON(NewEnvelope("asset.source.list", ss))
	}
	if len(ss) == 0 {
		app.Printer.Text("no sources registered")
		return nil
	}
	for _, s := range ss {
		app.Printer.Text("%-24s %-8s %-10s %s", s.ID, s.SyncStatus, s.Trust, s.URL)
	}
	return nil
}

func runSourceInfo(app *App, id string) error {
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
	s, err := svc.Get(id)
	if err != nil {
		return err
	}
	if app.Printer.JSON {
		return app.Printer.PrintJSON(NewEnvelope("asset.source.info", s))
	}
	app.Printer.Text("id:         %s", s.ID)
	app.Printer.Text("name:       %s", s.Name)
	app.Printer.Text("url:        %s", s.URL)
	app.Printer.Text("branch:     %s", s.Branch)
	app.Printer.Text("trust:      %s", s.Trust)
	app.Printer.Text("sync:       %s (last commit %s)", s.SyncStatus, s.LastCommit)
	app.Printer.Text("local_path: %s", s.LocalPath)
	return nil
}

func runSourceSync(app *App, id string, all bool) error {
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
	// 注入资产索引器：sync 成功后扫描 manifest 并建索引（Task 6）
	indexHolder = func(sourceID, checkoutDir, revision, eolPolicy string) (int, error) {
		asvc := asset.New(db, cfg)
		res, err := asvc.IndexSource(sourceID, checkoutDir, revision, eolPolicy)
		if err != nil {
			return 0, err
		}
		return res.Indexed, nil
	}
	if all {
		ss, err := svc.List()
		if err != nil {
			return err
		}
		results := []*source.SyncResult{}
		var firstErr error
		for _, s := range ss {
			if !s.Enabled {
				continue
			}
			r, e := svc.Sync(s.ID)
			if r != nil {
				results = append(results, r)
			}
			if e != nil && firstErr == nil {
				firstErr = e
			}
		}
		if app.Printer.JSON {
			_ = app.Printer.PrintJSON(NewEnvelope("asset.source.sync", results))
			if firstErr != nil {
				return firstErr
			}
			return nil
		}
		for _, r := range results {
			app.Printer.Text("%s: %s (%s)", r.SourceID, r.Status, r.Revision)
		}
		return firstErr
	}
	if id == "" {
		return errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": ""})
	}
	r, err := svc.Sync(id)
	if app.Printer.JSON && r != nil {
		_ = app.Printer.PrintJSON(NewEnvelope("asset.source.sync", r))
	} else if r != nil {
		app.Printer.Text("%s: %s (%s)", r.SourceID, r.Status, r.Revision)
	}
	return err
}

func runSourceToggle(app *App, id string, enable bool) error {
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
	if err := svc.Toggle(id, enable); err != nil {
		return err
	}
	verb := "disabled"
	if enable {
		verb = "enabled"
	}
	if app.Printer.JSON {
		return app.Printer.PrintJSON(NewEnvelope("asset.source."+verb, map[string]any{"id": id, "enabled": enable}))
	}
	app.Printer.Text("%s source %s", verb, id)
	return nil
}

func runSourceRemove(app *App, id string) error {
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
	if err := svc.Remove(id); err != nil {
		return err
	}
	if app.Printer.JSON {
		return app.Printer.PrintJSON(NewEnvelope("asset.source.remove", map[string]any{"id": id, "removed": true}))
	}
	app.Printer.Text("removed source %s", id)
	return nil
}

func runSourceTrust(app *App, id, trust string) error {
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
	if err := svc.SetTrust(id, trust); err != nil {
		return err
	}
	if app.Printer.JSON {
		return app.Printer.PrintJSON(NewEnvelope("asset.source.trust", map[string]any{"id": id, "trust": trust}))
	}
	app.Printer.Text("trust for %s set to %s", id, trust)
	return nil
}

// runAssetList / runAssetInfo / runAssetValidate 在 Task 6 实现；当前返回占位错误。
var implAssetList func(app *App, query string) error
var implAssetInfo func(app *App, id string) error
var implAssetValidate func(app *App) error

func runAssetList(app *App, query string) error {
	if implAssetList != nil {
		return implAssetList(app, query)
	}
	return notImplemented("asset list")
}
func runAssetInfo(app *App, id string) error {
	if implAssetInfo != nil {
		return implAssetInfo(app, id)
	}
	return notImplemented("asset info")
}
func runAssetValidate(app *App) error {
	if implAssetValidate != nil {
		return implAssetValidate(app)
	}
	return notImplemented("asset validate")
}

// newAssetSimpleCmd 创建无实际逻辑的占位命令。
func newAssetSimpleCmd(app *App, use, short string, fn func(*App, any, any) error) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		RunE: func(cmd *cobra.Command, args []string) error {
			return notImplemented("asset " + use)
		},
	}
}

var _ = fmt.Sprintf
