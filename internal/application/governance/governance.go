// Package governance 实现 Governance 检查与报告（10 §7）。
package governance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"agenthub.dev/agenthub/internal/adapters/agent"
	"agenthub.dev/agenthub/internal/application/asset"
	"agenthub.dev/agenthub/internal/application/install"
	"agenthub.dev/agenthub/internal/application/project"
	"agenthub.dev/agenthub/internal/application/source"
	"agenthub.dev/agenthub/internal/config"
	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/infrastructure/database"
	"agenthub.dev/agenthub/internal/infrastructure/journal"
	"agenthub.dev/agenthub/internal/infrastructure/pathnorm"
)

// Check 是一项治理检查结果。
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// Report 是治理报告。
type Report struct {
	OK     bool    `json:"ok"`
	Checks []Check `json:"checks"`
}

// Service 提供治理检查。
type Service struct {
	DB  *database.DB
	Cfg *config.Config
}

// New 构造 Service。
func New(db *database.DB, cfg *config.Config) *Service { return &Service{DB: db, Cfg: cfg} }

// Check 运行 10 §7 的检查项（全部只读）。
func (s *Service) Check() (*Report, error) {
	r := &Report{}
	add := func(name string, ok bool, detail string) {
		r.Checks = append(r.Checks, Check{name, ok, detail})
	}
	// 配置合法性（真校验，而非写死 true）
	if err := s.Cfg.Validate(); err != nil {
		add("config_schema", false, err.Error())
	} else {
		add("config_schema", true, "schema_version="+itoa(s.Cfg.SchemaVersion))
	}
	// Source 可达性（同步过的来源本地目录应存在）、同步状态与 trust
	srcSvc := source.New(s.DB, s.Cfg)
	srcs, err := srcSvc.List()
	if err != nil {
		return nil, err
	}
	for _, src := range srcs {
		add("source_sync_"+src.ID, src.SyncStatus == string(domain.SyncOK), src.SyncStatus)
		if src.SyncStatus == string(domain.SyncOK) {
			st, statErr := os.Stat(src.LocalPath)
			add("source_path_"+src.ID, statErr == nil && st.IsDir(), src.LocalPath)
		}
		okTrust := src.Trust == string(domain.TrustTrusted)
		add("source_trust_"+src.ID, okTrust, src.Trust)
	}
	// Agent 环境可用性（10 §7）：对仍有活跃安装的平台做实时探测；
	// 只在需要写该平台的资产时才要求可用，不因机器未装其它平台而误报。
	agentIDs := []string{}
	if rowsA, qerr := s.DB.Query(`SELECT DISTINCT target_agent FROM installations WHERE workspace_id=? AND status IN ('installed','updating','removing') ORDER BY target_agent`, s.Cfg.Workspace.ID); qerr == nil {
		for rowsA.Next() {
			var id string
			if rowsA.Scan(&id) == nil && id != "" {
				agentIDs = append(agentIDs, id)
			}
		}
		rowsA.Close()
	}
	for _, id := range agentIDs {
		a := agent.Get(id)
		if a == nil {
			add("agent_env_"+id, false, "unknown agent")
			continue
		}
		p, derr := a.Detect()
		switch {
		case derr != nil:
			add("agent_env_"+id, false, derr.Error())
		case p.ProbeOnly:
			add("agent_env_"+id, false, "probe-only adapter: no verified asset layout")
		case !p.Detected:
			add("agent_env_"+id, false, "not detected")
		default:
			detail := p.Version
			if detail == "" {
				detail = p.GlobalSkills
			}
			add("agent_env_"+id, true, detail)
		}
	}
	// 跨来源同 ID 冲突（SRC-006：identity_conflict，不静默选源）
	conflicts := []string{}
	if rows, qerr := s.DB.Query(`SELECT id FROM assets WHERE workspace_id=? GROUP BY id HAVING COUNT(DISTINCT source_id) > 1`, s.Cfg.Workspace.ID); qerr == nil {
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				conflicts = append(conflicts, id)
			}
		}
		rows.Close()
	}
	add("identity_conflict", len(conflicts) == 0, joinOrNone(conflicts))
	// 项目声明与安装状态一致性（04 §6：仅检查存在 kind: project 声明的项目）
	if rowsp, perr := s.DB.Query(`SELECT id, path FROM projects WHERE workspace_id=?`, s.Cfg.Workspace.ID); perr == nil {
		type proj struct{ id, path string }
		var projs []proj
		for rowsp.Next() {
			var x proj
			if rowsp.Scan(&x.id, &x.path) == nil {
				projs = append(projs, x)
			}
		}
		rowsp.Close()
		for _, x := range projs {
			decl, derr := project.ReadProjectDeclaration(x.path)
			if derr != nil {
				add("project_declaration_"+x.id, false, derr.Error())
				continue
			}
			if decl == nil || len(decl.Assets) == 0 {
				continue
			}
			installed := map[string]bool{}
			if rowsI, ierr := s.DB.Query(`SELECT DISTINCT asset_id FROM installations WHERE workspace_id=? AND project_id=? AND status='installed'`, s.Cfg.Workspace.ID, x.id); ierr == nil {
				for rowsI.Next() {
					var id string
					if rowsI.Scan(&id) == nil {
						installed[id] = true
					}
				}
				rowsI.Close()
			}
			missing := []string{}
			for _, a := range decl.Assets {
				if !installed[a.ID] {
					missing = append(missing, a.ID)
				}
			}
			add("project_declaration_"+x.id, len(missing) == 0, "missing installs: "+joinOrNone(missing))
		}
	}
	// 未完成 Operation（扫描 operations/*.jsonl 非终态）
	ops, err := journal.List(s.Cfg.ResolvedPaths().Operations)
	if err == nil {
		for _, name := range ops {
			opID := name[:len(name)-len(".jsonl")]
			var status string
			if err := s.DB.QueryRow(`SELECT status FROM operations WHERE id=?`, opID).Scan(&status); err != nil {
				continue
			}
			st := domain.OperationStatus(status)
			if st.IsOpen() {
				add("operation_"+opID, false, "unfinished operation: "+status)
			}
		}
	}
	// 安装文件哈希漂移
	instSvc := install.New(s.DB, s.Cfg)
	drift, err := instSvc.VerifyDrift()
	if err == nil {
		add("file_drift", len(drift) == 0, detailCount(len(drift), "drifted files"))
	}
	// MCP 托管条目生效性（mcp_shadowed_<asset>）：
	// 平台按“优先级最高的已存在候选文件”读取配置；若客户端实际读取的文件不是我们写入的文件，
	// 或 CodeBuddy LOCAL 作用域（~/.codebuddy.json 的 projects.<path>.mcpServers）覆盖了同名 server，
	// 则托管条目不会生效。
	if rowsM, merr := s.DB.Query(`SELECT i.asset_id, i.target_agent, i.scope, IFNULL(i.project_id,''), i.target_path, IFNULL(f.relative_path,'')
		FROM installations i LEFT JOIN installation_files f ON f.installation_id = i.id
		WHERE i.workspace_id=? AND i.placement='config_merge' AND i.status='installed'`, s.Cfg.Workspace.ID); merr == nil {
		type mrow struct{ asset, agentID, scope, projectID, targetPath, relPath string }
		var mrows []mrow
		for rowsM.Next() {
			var m mrow
			if rowsM.Scan(&m.asset, &m.agentID, &m.scope, &m.projectID, &m.targetPath, &m.relPath) == nil {
				mrows = append(mrows, m)
			}
		}
		rowsM.Close()
		for _, m := range mrows {
			ad := agent.Get(m.agentID)
			if ad == nil {
				add("mcp_shadowed_"+m.asset, false, "unknown agent "+m.agentID)
				continue
			}
			projectPath := ""
			if m.scope == string(domain.ScopeProject) && m.projectID != "" {
				_ = s.DB.QueryRow(`SELECT path FROM projects WHERE id=?`, m.projectID).Scan(&projectPath)
				if projectPath == "" {
					// 兼容历史数据：旧版本把项目路径直接写进 installations.project_id
					var legacyID string
					if err := s.DB.QueryRow(`SELECT id FROM projects WHERE lower(path)=lower(?)`, m.projectID).Scan(&legacyID); err == nil {
						projectPath = m.projectID
					}
				}
			}
			eff, eerr := ad.ConfigTarget(m.scope, projectPath)
			if eerr != nil {
				add("mcp_shadowed_"+m.asset, false, eerr.Error())
				continue
			}
			effKey, _ := pathnorm.Casefold(eff)
			tgtKey, _ := pathnorm.Casefold(m.targetPath)
			if effKey != tgtKey {
				add("mcp_shadowed_"+m.asset, false, "managed entry in "+m.targetPath+" but client reads "+eff)
				continue
			}
			if m.agentID == "codebuddy" && m.scope == string(domain.ScopeProject) && projectPath != "" {
				_, section := agent.MCPSpecOf(m.agentID)
				if codebuddyLocalShadows(projectPath, section, m.relPath) {
					add("mcp_shadowed_"+m.asset, false, "overridden by local scope in ~/.codebuddy.json projects[].mcpServers")
					continue
				}
			}
			add("mcp_shadowed_"+m.asset, true, m.targetPath)
		}
	}
	// 边车文件存在性
	add("sidecar", s.sidecarsPresent(), s.sidecarDetail())
	// 备份目录与占用空间（对比 backup_max_bytes）
	bakDir := s.Cfg.ResolvedPaths().Backups
	if _, err := os.Stat(bakDir); err == nil {
		add("backup_dir", true, bakDir)
		total := dirSize(bakDir)
		add("backup_size", total <= s.Cfg.BackupMaxBytes(), itoa(int(total/1024))+" KiB (limit "+itoa(int(s.Cfg.BackupMaxBytes()/1024))+" KiB)")
	} else {
		add("backup_dir", false, bakDir+" missing")
	}
	// 跨进程写锁占用（06 §10）：只读报告当前持锁者，不抢占；无锁时为 ok
	if active := instSvc.ActiveLocks(); len(active) == 0 {
		add("write_locks", true, "no active write locks")
	} else {
		parts := make([]string, 0, len(active))
		for _, l := range active {
			parts = append(parts, "pid="+itoa(l.PID)+" op="+l.OpID+" target="+l.Target+" since="+l.Since)
		}
		add("write_locks", false, "write operation(s) in progress: "+strings.Join(parts, "; "))
	}
	// 资产索引存在
	asvc := asset.New(s.DB, s.Cfg)
	recs, err := asvc.List("")
	if err == nil {
		add("asset_index", true, detailCount(len(recs), "indexed records"))
	}
	// 汇总
	r.OK = true
	for _, c := range r.Checks {
		if !c.OK {
			r.OK = false
		}
	}
	return r, nil
}

// codebuddyLocalShadows 检查 CodeBuddy 的 LOCAL 作用域（~/.codebuddy.json）是否覆盖了该项目的同名 server。
// 官方优先级：local > project > user；local 配置藏在旧版配置文件的 projects.<workspace_path>.mcpServers 中。
func codebuddyLocalShadows(projectPath, section, relPath string) bool {
	home, _ := os.UserHomeDir()
	if ov := os.Getenv("AGENTHUB_CODEBUDDY_HOME_OVERRIDE"); ov != "" {
		home = ov
	}
	b, err := os.ReadFile(filepath.Join(home, ".codebuddy.json"))
	if err != nil {
		return false
	}
	var doc map[string]any
	if json.Unmarshal(b, &doc) != nil {
		return false
	}
	projects, _ := doc["projects"].(map[string]any)
	if projects == nil {
		return false
	}
	server := strings.TrimPrefix(relPath, section+".")
	want, _ := pathnorm.Casefold(projectPath)
	for k, v := range projects {
		kc, _ := pathnorm.Casefold(k)
		if kc != want {
			continue
		}
		pm, _ := v.(map[string]any)
		if pm == nil {
			continue
		}
		if ms, _ := pm["mcpServers"].(map[string]any); ms != nil {
			if _, exists := ms[server]; exists {
				return true
			}
		}
	}
	return false
}

func (s *Service) sidecarsPresent() bool {
	// file_tree：目标根/父目录的 .agenthub-installation.json；
	// config_merge：配置目录下按 server 唯一的 .agenthub-mcp-<server>.json。
	rows, err := s.DB.Query(`SELECT id, placement, target_path, target_agent FROM installations WHERE status='installed'`)
	if err != nil {
		return false
	}
	defer rows.Close()
	type srow struct{ id, placement, target, agentID string }
	var list []srow
	for rows.Next() {
		var r srow
		if rows.Scan(&r.id, &r.placement, &r.target, &r.agentID) == nil {
			list = append(list, r)
		}
	}
	all := true
	for _, r := range list {
		var p string
		if r.placement == string(domain.PlacementConfigMerge) {
			var rel string
			_ = s.DB.QueryRow(`SELECT relative_path FROM installation_files WHERE installation_id=? LIMIT 1`, r.id).Scan(&rel)
			_, section := agent.MCPSpecOf(r.agentID)
			server := strings.TrimPrefix(rel, section+".")
			name := strings.NewReplacer("/", "_", "\\", "_", ":", "_", " ", "_").Replace(server)
			p = filepath.Join(filepath.Dir(r.target), ".agenthub-mcp-"+name+".json")
		} else {
			var targets []string
			if rowsT, terr := s.DB.Query(`SELECT target_path FROM installation_files WHERE installation_id=?`, r.id); terr == nil {
				for rowsT.Next() {
					var t string
					if rowsT.Scan(&t) == nil {
						targets = append(targets, t)
					}
				}
				rowsT.Close()
			}
			p = install.SidecarPathForFiles(r.target, targets)
		}
		if _, err := os.Stat(p); err != nil {
			all = false
		}
	}
	return all
}

func (s *Service) sidecarDetail() string {
	if s.sidecarsPresent() {
		return "all installed targets have sidecar"
	}
	return "one or more installed targets missing sidecar (SIDECAR_MISSING)"
}

// joinOrNone 把列表拼成详情；空列表返回 none。
func joinOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	out := ""
	for i, it := range items {
		if i > 0 {
			out += ", "
		}
		out += it
	}
	return out
}

// dirSize 统计目录下文件字节总量（用于对比备份空间上限）。
func dirSize(root string) int64 {
	var total int64
	_ = filepath.Walk(root, func(_ string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total
}

func detailCount(n int, label string) string {
	if n == 0 {
		return "0 " + label
	}
	return itoa(n) + " " + label
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		return "-" + string(b)
	}
	return string(b)
}
