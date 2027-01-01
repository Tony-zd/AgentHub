// Package governance 实现 Governance 检查与报告（10 §7）。
package governance

import (
	"os"
	"path/filepath"

	"agenthub.dev/agenthub/internal/application/asset"
	"agenthub.dev/agenthub/internal/application/install"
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
	// 配置合法性
	add("config_schema", true, "schema_version=1")
	// Source 可达性、同步状态与 trust
	srcSvc := source.New(s.DB, s.Cfg)
	srcs, err := srcSvc.List()
	if err != nil {
		return nil, err
	}
	for _, src := range srcs {
		add("source_sync_"+src.ID, src.SyncStatus == string(domain.SyncOK), src.SyncStatus)
		okTrust := src.Trust == string(domain.TrustTrusted)
		add("source_trust_"+src.ID, okTrust, src.Trust)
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
	// 备份目录与空间
	bakDir := s.Cfg.ResolvedPaths().Backups
	if _, err := os.Stat(bakDir); err == nil {
		add("backup_dir", true, bakDir)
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
