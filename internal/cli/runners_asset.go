package cli

import (
	"agenthub.dev/agenthub/internal/application/asset"
	"agenthub.dev/agenthub/internal/application/source"
)

// init 注入 source → asset 的索引函数（避免循环导入）。
func init() {
	source.SetIndexer(func(sourceID, checkoutDir, revision, eolPolicy string) (int, error) {
		// 延迟打开 DB：用包级 holder，由 CLI 调用前设置
		if indexHolder == nil {
			return 0, nil
		}
		return indexHolder(sourceID, checkoutDir, revision, eolPolicy)
	})
	implAssetList = doAssetList
	implAssetInfo = doAssetInfo
	implAssetValidate = doAssetValidate
}

var indexHolder func(sourceID, checkoutDir, revision, eolPolicy string) (int, error)

func doAssetList(app *App, query string) error {
	cfg, err := app.loadConfig()
	if err != nil {
		return err
	}
	db, err := app.openDB(cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	svc := asset.New(db, cfg)
	recs, err := svc.List(query)
	if err != nil {
		return err
	}
	if app.Printer.JSON {
		return app.Printer.PrintJSON(NewEnvelope("asset.list", recs))
	}
	if len(recs) == 0 {
		app.Printer.Text("no assets indexed")
		return nil
	}
	for _, r := range recs {
		conf := ""
		if r.Conflict {
			conf = "  [CONFLICT]"
		}
		app.Printer.Text("%-32s %-12s %-8s %s%s", r.ID, r.Type, r.SourceID, r.Version, conf)
	}
	return nil
}

func doAssetInfo(app *App, id string) error {
	cfg, err := app.loadConfig()
	if err != nil {
		return err
	}
	db, err := app.openDB(cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	svc := asset.New(db, cfg)
	recs, err := svc.Get(id)
	if err != nil {
		return err
	}
	if app.Printer.JSON {
		return app.Printer.PrintJSON(NewEnvelope("asset.info", recs))
	}
	for _, r := range recs {
		app.Printer.Text("%s (%s) source=%s version=%s", r.ID, r.Type, r.SourceID, r.Version)
		app.Printer.Text("  name: %s", r.Name)
		app.Printer.Text("  desc: %s", r.Description)
		app.Printer.Text("  hash: %s", r.ContentHash)
		app.Printer.Text("  eol:  %s (core.autocrlf at index time)", r.EOLPolicy)
		if r.Conflict {
			app.Printer.Text("  conflict: yes (multiple sources)")
		}
	}
	return nil
}

func doAssetValidate(app *App) error {
	cfg, err := app.loadConfig()
	if err != nil {
		return err
	}
	db, err := app.openDB(cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	svc := asset.New(db, cfg)
	res, err := svc.ValidateAll()
	if err != nil {
		return err
	}
	if app.Printer.JSON {
		return app.Printer.PrintJSON(NewEnvelope("asset.validate", res))
	}
	for _, r := range res {
		app.Printer.Text("%s: indexed=%d invalid=%d", r.SourceID, r.Indexed, len(r.Invalid))
		for _, i := range r.Invalid {
			app.Printer.Text("  invalid: %s", i)
		}
	}
	return nil
}
