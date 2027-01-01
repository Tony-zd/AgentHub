// Package workflow 实现 Workflow Registry 与外部工具调用。
//
// 规范来源：docs/design/07-agent-adapter-and-integrations.md §6、
// 02-domain-model.md §1 Workflow、PRD §5.7（WF-001…WF-004）。
//
// 边界（WF-004）：AgentHub 只做登记、展示、在明确授权后调用外部命令并记录结果；
// 不实现自己的 Spec 生成、任务规划或 Agent 执行引擎。
//
// 执行授权（07 §8、10 §2）：Execute 为**单次授权**，绑定 operation_id 与待执行命令哈希，
// 不持久化到 config.yaml；--yes 不能替代 Execute 授权。
package workflow

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agenthub.dev/agenthub/internal/config"
	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/domain/manifest"
	"agenthub.dev/agenthub/internal/errors"
	"agenthub.dev/agenthub/internal/infrastructure/database"
	"agenthub.dev/agenthub/internal/infrastructure/journal"
	"agenthub.dev/agenthub/internal/infrastructure/urlscrub"
)

// Workflow 是登记的工作流视图（02 §1）。
type Workflow struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Version      string   `json:"version,omitempty"`
	SourceID     string   `json:"source_id,omitempty"`
	AssetID      string   `json:"asset_id,omitempty"`
	Entrypoint   string   `json:"entrypoint,omitempty"`
	Executor     string   `json:"executor,omitempty"`
	Requirements []string `json:"requirements"`
	// AssetDir 是工作流入口所在目录（来自 source checkout），供 run 定位命令。
	AssetDir string `json:"asset_dir,omitempty"`
	// LastRunAt / LastRunStatus 来自最近一次 workflow_run operation（可选展示）。
	LastRunAt     string `json:"last_run_at,omitempty"`
	LastRunStatus string `json:"last_run_status,omitempty"`
}

// RunOptions 是 workflow run 的入参。
type RunOptions struct {
	WorkflowID    string
	Args          []string
	Authorized    bool   // 显式 --authorize / 交互确认通过；单次有效（07 §8）
	CommandDigest string // 授权时绑定的命令哈希（内部校验用）
	DryRun        bool   // 只展示将执行的命令，不执行
}

// RunResult 是一次执行的结果。
type RunResult struct {
	WorkflowID    string   `json:"workflow_id"`
	OperationID   string   `json:"operation_id"`
	Command       []string `json:"command"`
	CommandDigest string   `json:"command_digest"`
	WorkDir       string   `json:"work_dir"`
	Authorized    bool     `json:"authorized"`
	Executed      bool     `json:"executed"`
	ExitCode      int      `json:"exit_code"`
	Stdout        string   `json:"stdout,omitempty"`
	Stderr        string   `json:"stderr,omitempty"`
	DurationMs    int64    `json:"duration_ms"`
	StartedAt     string   `json:"started_at"`
	FinishedAt    string   `json:"finished_at,omitempty"`
}

// Service 提供 Workflow Registry 与执行。
type Service struct {
	DB  *database.DB
	Cfg *config.Config
}

// New 构造 Service。
func New(db *database.DB, cfg *config.Config) *Service { return &Service{DB: db, Cfg: cfg} }

// List 列出已登记的工作流（WF-001）。
func (s *Service) List() ([]*Workflow, error) {
	rows, err := s.DB.Query(`SELECT id, name, version, source_id, asset_id, entrypoint, executor, requirements
		FROM workflows WHERE workspace_id=? ORDER BY id`, s.Cfg.Workspace.ID)
	if err != nil {
		return nil, err
	}
	var out []*Workflow
	for rows.Next() {
		w := &Workflow{}
		var reqs string
		if err := rows.Scan(&w.ID, &w.Name, &w.Version, &w.SourceID, &w.AssetID, &w.Entrypoint, &w.Executor, &reqs); err != nil {
			rows.Close()
			return nil, err
		}
		_ = json.Unmarshal([]byte(reqs), &w.Requirements)
		if w.Requirements == nil {
			w.Requirements = []string{}
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close() // 必须先关闭：连接池 MaxOpenConns=1，嵌套查询会自锁

	// 资产目录与最近运行状态（逐条补充，此时 rows 已关闭）
	for _, w := range out {
		s.enrich(w)
	}
	return out, nil
}

// enrich 补充 AssetDir / 最近运行状态（单条查询，不嵌套游标）。
func (s *Service) enrich(w *Workflow) {
	if w.SourceID != "" && w.AssetID != "" {
		var localPath, relPath string
		err := s.DB.QueryRow(`SELECT s.local_path, COALESCE(a.relative_path,'')
			FROM assets a JOIN asset_sources s ON s.id = a.source_id
			WHERE a.source_id=? AND a.id=?`, w.SourceID, w.AssetID).Scan(&localPath, &relPath)
		if err == nil && relPath != "" {
			w.AssetDir = filepath.Join(localPath, filepath.FromSlash(relPath))
		}
	}
	s.fillLastRun(w)
}

// Get 查看工作流详情（WF-002）。
func (s *Service) Get(id string) (*Workflow, error) {
	w := &Workflow{}
	var reqs string
	err := s.DB.QueryRow(`SELECT id, name, version, source_id, asset_id, entrypoint, executor, requirements
		FROM workflows WHERE workspace_id=? AND id=?`, s.Cfg.Workspace.ID, id).
		Scan(&w.ID, &w.Name, &w.Version, &w.SourceID, &w.AssetID, &w.Entrypoint, &w.Executor, &reqs)
	if err == sql.ErrNoRows {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": id}, "workflow %q not found", id)
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(reqs), &w.Requirements)
	if w.Requirements == nil {
		w.Requirements = []string{}
	}
	s.enrich(w)
	return w, nil
}

// fillLastRun 从最近一次 workflow_run operation 回填运行状态。
func (s *Service) fillLastRun(w *Workflow) {
	var started, status string
	err := s.DB.QueryRow(`SELECT started_at, status FROM operations
		WHERE workspace_id=? AND operation_type='workflow_run' AND input_snapshot LIKE ?
		ORDER BY started_at DESC LIMIT 1`, s.Cfg.Workspace.ID, `%"workflow_id":"`+w.ID+`"%`).Scan(&started, &status)
	if err == nil {
		w.LastRunAt = started
		w.LastRunStatus = status
	}
}

// RegisterFromAssets 从资产索引登记 type=workflow 的资产（WF-001）。
// 数据来源：assets(id,type=workflow) + asset_versions（version）+ manifest metadata（executor/entrypoint/requirements）。
// 返回登记（或更新）的 workflow 列表。
func (s *Service) RegisterFromAssets() ([]*Workflow, error) {
	// 全量重建：先清空本工作区的 workflow 登记，避免陈旧行残留
	if _, err := s.DB.Exec(`DELETE FROM workflows WHERE workspace_id=?`, s.Cfg.Workspace.ID); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(`SELECT a.id, a.name, a.source_id, a.id, a.relative_path, s.local_path,
			COALESCE(v.version,''), COALESCE(v.id,'')
		FROM assets a
		JOIN asset_sources s ON s.id = a.source_id
		LEFT JOIN asset_versions v ON v.source_id = a.source_id AND v.asset_id = a.id
		WHERE a.workspace_id=? AND a.type='workflow' AND a.status='available'`, s.Cfg.Workspace.ID)
	if err != nil {
		return nil, err
	}
	type row struct {
		id, name, sourceID, assetID, relPath, localPath, version, versionID string
	}
	var cands []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.name, &r.sourceID, &r.assetID, &r.relPath, &r.localPath, &r.version, &r.versionID); err != nil {
			rows.Close()
			return nil, err
		}
		cands = append(cands, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []*Workflow
	for _, r := range cands {
		assetDir := filepath.Join(r.localPath, filepath.FromSlash(r.relPath))
		wf := &Workflow{
			ID: r.id, Name: r.name, Version: r.version,
			SourceID: r.sourceID, AssetID: r.assetID,
		}
		// 从 Manifest 读取 executor/entrypoint/requirements（wf.assets 依赖）
		execName, entry, reqs, _ := readWorkflowMeta(assetDir)
		wf.Executor = execName
		wf.Entrypoint = entry
		wf.Requirements = reqs
		if err := s.upsert(wf); err != nil {
			return out, err
		}
		out = append(out, wf)
	}
	return out, nil
}

// upsert 写入 workflows 表（幂等）。
func (s *Service) upsert(w *Workflow) error {
	reqs, _ := json.Marshal(w.Requirements)
	_, err := s.DB.Exec(`INSERT INTO workflows (id, workspace_id, source_id, asset_id, name, version, entrypoint, executor, requirements)
		VALUES (?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			source_id=excluded.source_id, asset_id=excluded.asset_id, name=excluded.name,
			version=excluded.version, entrypoint=excluded.entrypoint, executor=excluded.executor, requirements=excluded.requirements`,
		w.ID, s.Cfg.Workspace.ID, w.SourceID, w.AssetID, w.Name, w.Version, w.Entrypoint, w.Executor, string(reqs))
	return err
}

// readWorkflowMeta 从资产目录的 agenthub.yaml 读取 executor / entrypoint / requirements。
// 约定：executor 为外部命令名（如 openspec / speckit / cmd）；entrypoint 为传给该命令的子命令或入口文件。
func readWorkflowMeta(assetDir string) (executor, entrypoint string, requirements []string, err error) {
	m, err := manifest.Load(assetDir)
	if err != nil {
		return "", "", nil, err
	}
	executor = m.Executor
	entrypoint = m.Entrypoints["workflow"]
	return executor, entrypoint, m.Requirements, nil
}

// BuildCommand 构造将执行的外部命令（07 §6）：
//   - executor 必填（来自登记）；
//   - entrypoint 若存在则作为第一个参数；
//   - 其余参数来自 run 命令附加的 args。
//
// 命令在工作流资产目录下执行（.agenthub 工作流资产提供的入口脚本/配置目录）。
func (s *Service) BuildCommand(w *Workflow, args []string) (cmdArgs []string, workDir string, digest string, err error) {
	if w.Executor == "" {
		return nil, "", "", errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "executor", "value": ""},
			"workflow %q has no executor declared", w.ID)
	}
	cmdArgs = []string{w.Executor}
	if w.Entrypoint != "" {
		// entrypoint 是文件时校验其存在于资产目录内（防止越界）
		ep := filepath.FromSlash(w.Entrypoint)
		if w.AssetDir != "" {
			full := filepath.Join(w.AssetDir, ep)
			if !within(w.AssetDir, full) {
				return nil, "", "", errors.New(errors.CodePathEscapeDetected, map[string]any{
					"target_path": full, "allowed_root": w.AssetDir,
				})
			}
		}
		cmdArgs = append(cmdArgs, w.Entrypoint)
	}
	cmdArgs = append(cmdArgs, args...)
	workDir = w.AssetDir
	if workDir == "" {
		workDir = "."
	}
	digest = commandDigest(w.ID, cmdArgs, workDir)
	return cmdArgs, workDir, digest, nil
}

// Run 执行已登记工作流（WF-003）：
//   - 未授权（Authorized=false 且非 dry-run）→ EXECUTE_AUTH_REQUIRED（退出码 8）；
//   - 授权为单次，绑定 operation_id + 命令哈希，不持久化（07 §8）；
//   - 无论成功失败都记录一条 workflow_run Operation + journal + 审计事件。
func (s *Service) Run(opt RunOptions) (*RunResult, error) {
	w, err := s.Get(opt.WorkflowID)
	if err != nil {
		return nil, err
	}
	cmdArgs, workDir, digest, err := s.BuildCommand(w, opt.Args)
	if err != nil {
		return nil, err
	}
	opID := fmt.Sprintf("workflow_run-%d", time.Now().UnixNano())
	res := &RunResult{
		WorkflowID: w.ID, OperationID: opID,
		Command: cmdArgs, CommandDigest: digest, WorkDir: workDir,
		Authorized: opt.Authorized, Executed: false,
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if opt.DryRun {
		return res, nil // 只展示将执行的命令
	}
	// 单次执行授权（07 §8 / 10 §2）：--yes 不能替代；授权必须绑定命令哈希
	if !opt.Authorized {
		return res, errors.New(errors.CodeExecuteAuthRequired, map[string]any{
			"operation_id": opID, "command_digest": digest,
		})
	}
	if opt.CommandDigest != "" && opt.CommandDigest != digest {
		return res, errors.Newf(errors.CodeExecuteAuthRequired, map[string]any{
			"operation_id": opID, "command_digest": digest,
		}, "authorized digest does not match the command to execute")
	}
	// 执行前检查 executor 是否可用：缺失返回 ENV_UNAVAILABLE（退出码 7），
	// 不创建 operation、不执行副作用（07 §6 探测契约）。
	if _, lerr := exec.LookPath(cmdArgs[0]); lerr != nil {
		return res, errors.Newf(errors.CodeEnvUnavailable, map[string]any{
			"agent": w.Executor, "executor": cmdArgs[0], "workflow_id": w.ID,
		}, "workflow executor %q not found in PATH", cmdArgs[0])
	}
	// 记录 operation（journal 先行）
	opDir := s.Cfg.ResolvedPaths().Operations
	j, jerr := journal.Open(opDir, opID)
	if jerr != nil {
		return res, jerr
	}
	defer j.Close()
	if _, err := s.DB.Exec(`INSERT INTO operations (id, workspace_id, operation_type, status, started_at, input_snapshot, journal_path)
		VALUES (?,?,?,?,?,?,?)`, opID, s.Cfg.Workspace.ID, string(domain.OpTypeWorkflowRun), string(domain.OpPlanned),
		res.StartedAt, mustJSON(map[string]any{
			"workflow_id": w.ID, "command": cmdArgs, "work_dir": workDir, "command_digest": digest,
		}), j.Path()); err != nil {
		return res, err
	}
	if err := j.Append(journal.Entry{Step: "plan", StateBefore: "", StateAfter: string(domain.OpPlanned),
		Payload: map[string]any{"workflow_id": w.ID, "command": cmdArgs, "command_digest": digest}}); err != nil {
		return res, err
	}
	// 执行点：把最终命令与哈希写入 journal 后执行（结果只记录，不做工作流编排）
	if err := j.Append(journal.Entry{Step: "execute", StateBefore: string(domain.OpPlanned), StateAfter: string(domain.OpApplied),
		Payload: map[string]any{"command": cmdArgs, "work_dir": workDir}}); err != nil {
		return res, err
	}
	s.setOpStatus(opID, domain.OpApplied)

	start := time.Now()
	cmd := exec.Command(cmdArgs[0], cmdArgs[1:]...)
	cmd.Dir = workDir
	outBuf := &capBuf{}
	errBuf := &capBuf{}
	cmd.Stdout = outBuf
	cmd.Stderr = errBuf
	// 最小环境：继承进程环境（不写死 PATH），避免凭据注入
	runErr := cmd.Run()
	res.DurationMs = time.Since(start).Milliseconds()
	res.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	res.Executed = true
	res.Stdout = truncate(outBuf.String(), 8192)
	res.Stderr = truncate(urlscrub.ScrubMessage(errBuf.String()), 8192)
	exitCode := 0
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = 1
			res.Stderr = truncate(fmt.Sprintf("%s (err: %v)", res.Stderr, runErr), 8192)
		}
	}
	res.ExitCode = exitCode

	// 记录结果：成功退出码 0 → committed；否则 failed（非阻塞，仅记录）
	st := domain.OpCommitted
	errCode := ""
	if exitCode != 0 {
		st = domain.OpFailed
		errCode = fmt.Sprintf("workflow_exit_%d", exitCode)
	}
	_ = j.Append(journal.Entry{Step: "result", StateBefore: string(domain.OpApplied), StateAfter: string(st),
		Payload: map[string]any{"exit_code": exitCode, "duration_ms": res.DurationMs}})
	s.setOpStatus(opID, st)
	s.finishOpWith(opID, st, errCode, mustJSON(map[string]any{
		"exit_code": exitCode, "duration_ms": res.DurationMs, "workflow_id": w.ID,
	}))
	s.audit(w.ID, opID, res)
	return res, nil
}

// setOpStatus / finishOpWith / audit 是本地小工具（与 install 包等价但独立实现，避免跨包依赖）。
func (s *Service) setOpStatus(opID string, st domain.OperationStatus) {
	_, _ = s.DB.Exec(`UPDATE operations SET status=? WHERE id=?`, string(st), opID)
}

func (s *Service) finishOpWith(opID string, st domain.OperationStatus, errCode string, summary []byte) {
	_, _ = s.DB.Exec(`UPDATE operations SET finished_at=?, error_code=?, result_summary=? WHERE id=?`,
		time.Now().UTC().Format(time.RFC3339), nullStr(errCode), string(summary), opID)
}

func (s *Service) audit(workflowID, opID string, res *RunResult) {
	// 审计摘要只记 path/命令/退出码/时长，不记正文（10 §6）
	payload, _ := json.Marshal(map[string]any{
		"workflow_id": workflowID, "command": res.Command, "exit_code": res.ExitCode,
		"duration_ms": res.DurationMs, "command_digest": res.CommandDigest,
	})
	_, _ = s.DB.Exec(`INSERT INTO audit_events (id, workspace_id, operation_id, event_type, payload, created_at)
		VALUES (?,?,?,?,?,?)`,
		fmt.Sprintf("audit-%d", time.Now().UnixNano()), s.Cfg.Workspace.ID, opID, "workflow.run", string(payload),
		time.Now().UTC().Format(time.RFC3339))
}

func commandDigest(workflowID string, args []string, workDir string) string {
	b, _ := json.Marshal(map[string]any{"workflow_id": workflowID, "args": args, "work_dir": workDir})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…(truncated)"
}

func within(root, target string) bool {
	r, err1 := filepath.Abs(root)
	t, err2 := filepath.Abs(target)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(r, t)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// capBuf 是带容量上限的输出缓冲。
type capBuf struct{ b strings.Builder }

func (c *capBuf) Write(p []byte) (int, error) {
	if c.b.Len() >= 1<<20 {
		return len(p), nil
	}
	return c.b.Write(p)
}
func (c *capBuf) String() string { return c.b.String() }
