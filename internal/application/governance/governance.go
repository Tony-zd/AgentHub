// Package governance 实现 Governance 检查与报告（10 §7）。
package governance

import (
	"os"
	"path/filepath"

	"agenthub.dev/agenthub/internal/adapters/agent"
	"agenthub.dev/agenthub/internal/application/asset"
	"agenthub.dev/agenthub/internal/application/install"
	"agenthub.dev/agenthub/internal/application/project"
	"agenthub.dev/agenthub/internal/application/source"
	"agenthub.dev/agenthub/internal/config"
	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/infrastructure/database"
	"agenthub.dev/agenthub/internal/infrastructure/journal"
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

func (s *Service) sidecarsPresent() bool {
	// 检查 backups/installations 下镜像是否存在（目标侧边车由数据库记录 target_path 推导，此处做轻量检查）
	rows, err := s.DB.Query(`SELECT target_path FROM installations WHERE status='installed'`)
	if err != nil {
		return false
	}
	defer rows.Close()
	all := true
	for rows.Next() {
		var tp string
		rows.Scan(&tp)
		dir := tp
		if st, err := os.Stat(dir); err == nil && !st.IsDir() {
			dir = filepath.Dir(dir)
		}
		if _, err := os.Stat(filepath.Join(dir, ".agenthub-installation.json")); err != nil {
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
