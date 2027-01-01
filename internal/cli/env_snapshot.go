package cli

import (
	"encoding/json"
	"time"
)

// persistEnvSnapshots 把环境探测结果 upsert 到 environments 表（07 §3 的探测结果快照）。
// 配置不存在（未初始化）或 DB 不可用时静默跳过，不影响 env 命令本身的输出。
func persistEnvSnapshots(app *App, views []map[string]any) {
	cfg, err := app.loadConfig()
	if err != nil {
		return
	}
	db, err := app.openDB(cfg)
	if err != nil {
		return
	}
	defer db.Close()
	ws := cfg.Workspace.ID
	now := time.Now().UTC().Format(time.RFC3339)
	for _, v := range views {
		agentID, _ := v["agent"].(string)
		if agentID == "" {
			continue
		}
		detected, _ := v["detected"].(bool)
		detInt := 0
		if detected {
			detInt = 1
		}
		version, _ := v["version"].(string)
		snap, _ := json.Marshal(v)
		_, _ = db.Exec(`INSERT INTO environments (id, workspace_id, agent, detected, version, snapshot, checked_at)
			VALUES (?,?,?,?,?,?,?)
			ON CONFLICT(workspace_id, agent) DO UPDATE SET
				detected=excluded.detected, version=excluded.version, snapshot=excluded.snapshot, checked_at=excluded.checked_at`,
			ws+":"+agentID, ws, agentID, detInt, version, string(snap), now)
	}
}
