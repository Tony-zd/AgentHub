// MCP 配置合并（placement=config_merge，operation_type=config_write）。
//
// 规范来源：docs/design/07-agent-adapter-and-integrations.md §5、
// 06-asset-lifecycle-and-installer.md §2、02-domain-model.md §4.1。
//
// 约束：
//   - 只维护托管键（command / args / env），保留用户其他 Server 与自定义字段；
//   - 卸载只删 AgentHub 管理且值未被用户修改的条目（modified → 需 --confirm）；
//   - env 值中的 ${VAR} 引用保持原样，不展开、不写入日志（07 §5）；
//   - 配置文件写入走"同卷临时文件 + rename"，并先备份。
package install

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"agenthub.dev/agenthub/internal/adapters/agent"
	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/domain/manifest"
	"agenthub.dev/agenthub/internal/errors"
	"agenthub.dev/agenthub/internal/infrastructure/journal"
	"agenthub.dev/agenthub/internal/infrastructure/pathnorm"
)

// MCPConfigSpec 描述目标平台的 MCP 配置文件形态（由 Adapter 声明，07 §5）。
//   - Codex：format=toml, section=mcp_servers
//   - WorkBuddy / Trae / CodeBuddy：format=json, section=mcpServers
type MCPConfigSpec struct {
	Format  string // "toml" | "json"
	Section string // MCP Server 顶层表名
}

// normalized 补齐历史记录的默认形态（v0.1 只支持 Codex TOML）。
func (c MCPConfigSpec) normalized() MCPConfigSpec {
	if c.Format == "" {
		c.Format = "toml"
	}
	if c.Section == "" {
		c.Section = "mcp_servers"
	}
	return c
}

func (c MCPConfigSpec) ext() string {
	if c.Format == "json" {
		return ".json"
	}
	return ".toml"
}

// specForAgent 按安装记录的 target_agent 还原配置形态（历史记录缺省按 Codex 处理）。
func specForAgent(targetAgent string) MCPConfigSpec {
	f, s := agent.MCPSpecOf(targetAgent)
	return MCPConfigSpec{Format: f, Section: s}.normalized()
}

// ConfigInstallOptions 是 config_merge 安装入参。
type ConfigInstallOptions struct {
	SourceID      string
	AssetID       string
	Version       string
	TargetAgent   string
	Scope         string
	ProjectID     string
	ConfigPath    string // Adapter 返回的 Agent 配置文件路径
	ConfigFormat  string // Adapter 声明的配置格式：toml | json
	ConfigSection string // Adapter 声明的 MCP Server 表名
	DryRun        bool
}

// ConfigResult 是 config_merge 安装/更新/卸载的结果。
type ConfigResult struct {
	OperationID    string `json:"operation_id,omitempty"`
	InstallationID string `json:"installation_id,omitempty"`
	AssetID        string `json:"asset_id"`
	Server         string `json:"server"`
	ConfigPath     string `json:"config_path"`
	Placement      string `json:"placement"`
	Format         string `json:"format,omitempty"`
	Section        string `json:"section,omitempty"`
	WriteMode      string `json:"write_mode,omitempty"`
	EntryHash      string `json:"entry_hash,omitempty"`
	State          string `json:"state,omitempty"`
	DryRun         bool   `json:"dry_run"`
	FromVersion    string `json:"from_version,omitempty"`
	ToVersion      string `json:"to_version,omitempty"`
	// Changed 表示条目值是否与已有值不同
	Changed  bool     `json:"changed"`
	Warnings []string `json:"warnings,omitempty"`
}

// InstallConfig 把 MCP 资产合并写入 Agent 配置文件（placement=config_merge）。
func (s *Service) InstallConfig(opt ConfigInstallOptions) (*ConfigResult, error) {
	if opt.TargetAgent == "" {
		opt.TargetAgent = s.Cfg.Defaults.Agent
	}
	if opt.TargetAgent == "" {
		return nil, errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "target", "value": ""})
	}
	mcpSpec := MCPConfigSpec{Format: opt.ConfigFormat, Section: opt.ConfigSection}.normalized()
	// 1) 解析版本（与 file_tree 安装使用同一版本解析规则）
	_, version, revision, _, contentHash, err := s.resolveVersion(Options{SourceID: opt.SourceID, AssetID: opt.AssetID, Version: opt.Version})
	if err != nil {
		return nil, err
	}
	// 2) 读取资产 Manifest 的 mcp 段
	entry, err := s.readMCPEntry(opt.SourceID, opt.AssetID)
	if err != nil {
		return nil, err
	}
	// 3) 配置文件路径
	cfgPath, err := pathnorm.Canonical(opt.ConfigPath)
	if err != nil {
		return nil, errors.New(errors.CodeUsageInvalidArgument, map[string]any{"arg": "config-path", "value": opt.ConfigPath})
	}
	// 跨进程写互斥（06 §10）：读改写全程持有配置文件目标锁；dry-run 不写不占锁
	opID := ""
	if !opt.DryRun {
		opID = newOperationID(string(domain.OpTypeConfigWrite))
		lockRelease, lerr := s.acquireLocks([]string{cfgPath}, opID)
		if lerr != nil {
			return nil, lerr
		}
		defer lockRelease()
	}
	// 4) 读现有配置（不存在视为空文档；格式由 Adapter 声明）
	doc, existedFile, err := readConfigDoc(cfgPath, mcpSpec.Format)
	if err != nil {
		return nil, errors.Newf(errors.CodeConfigInvalid, map[string]any{"path": cfgPath, "reason": err.Error()}, "parse agent config: %v", err)
	}
	// 5) 记录原条目（用于 write_mode 判定与漂移基线）
	oldEntry, existedEntry := getMCPServer(doc, mcpSpec.Section, entry.Server)
	writeMode := string(domain.WriteCreated)
	oldManagedHash := ""
	if existedEntry {
		writeMode = string(domain.WriteOverwritten)
		oldManagedHash = hashManagedValue(oldEntry)
	}

	// 6) 合并（托管值以规范化形态参与哈希，与回读结果对齐）
	newDoc := mergeMCPServer(copyDoc(doc), mcpSpec.Section, entry)
	newManagedHash := hashManagedValue(managedFromSpec(entry))
	res := &ConfigResult{
		AssetID: opt.AssetID, Server: entry.Server, ConfigPath: cfgPath,
		Placement: string(domain.PlacementConfigMerge),
		Format:    mcpSpec.Format, Section: mcpSpec.Section,
		WriteMode: writeMode, EntryHash: newManagedHash, DryRun: opt.DryRun, ToVersion: version,
	}
	res.Changed = !existedEntry || oldManagedHash != newManagedHash
	switch opt.TargetAgent {
	case "trae", "trae-cn":
		if opt.Scope == string(domain.ScopeProject) {
			res.Warnings = append(res.Warnings, "trae_project_mcp_requires_manual_enable: Trae 项目级 MCP 默认关闭，请在「设置 > MCP」中开启项目级 MCP 开关后生效（AgentHub 不代写客户端设置）")
		}
	case "codebuddy":
		if opt.Scope == string(domain.ScopeProject) {
			res.Warnings = append(res.Warnings, "codebuddy_project_mcp_requires_approval: CodeBuddy 项目级 MCP 首次连接需要用户审批（交互弹窗，或非交互模式 --settings '{\"enabledMcpjsonServers\":[\"<server>\"]}'）")
		}
	}

	if opt.DryRun {
		res.State = "planned"
		return res, nil
	}
	if err := s.checkTrustForWrite(opt.SourceID); err != nil {
		return nil, err
	}

	// 7) 事务执行（config_write）
	if opID == "" {
		opID = newOperationID(string(domain.OpTypeConfigWrite))
	}
	res.OperationID = opID
	j, err := journal.Open(s.Cfg.ResolvedPaths().Operations, opID)
	if err != nil {
		return nil, err
	}
	defer j.Close()
	now := time.Now().UTC().Format(time.RFC3339)
	ws := s.Cfg.Workspace.ID
	planSnap := map[string]any{
		"asset_id": opt.AssetID, "source_id": opt.SourceID, "version": version, "revision": revision,
		"server": entry.Server, "config_path": cfgPath, "write_mode": writeMode,
		"entry_hash": newManagedHash, "placement": string(domain.PlacementConfigMerge),
		"config_format": mcpSpec.Format, "config_section": mcpSpec.Section,
	}
	if _, err := s.DB.Exec(`INSERT INTO operations (id, workspace_id, operation_type, status, started_at, input_snapshot, journal_path)
		VALUES (?,?,?,?,?,?,?)`, opID, ws, string(domain.OpTypeConfigWrite), string(domain.OpPlanned), now, mustJSON(planSnap), j.Path()); err != nil {
		return nil, err
	}
	if err := j.Append(journal.Entry{Step: "plan", StateAfter: string(domain.OpPlanned), Payload: planSnap}); err != nil {
		return nil, err
	}
	res.State = string(domain.OpPlanned)

	// 备份（同卷：配置目录下的 .agenthub-backups/<opID>.<ext>）
	bakPath := filepath.Join(filepath.Dir(cfgPath), ".agenthub-backups", opID+mcpSpec.ext())
	if existedFile {
		if b, rerr := os.ReadFile(cfgPath); rerr == nil {
			_ = os.MkdirAll(filepath.Dir(bakPath), 0o755)
			_ = os.WriteFile(bakPath, b, 0o644)
		}
	}
	if err := j.Append(journal.Entry{Step: "backup", StateAfter: string(domain.OpBackedUp), Payload: map[string]any{"backup": bakPath, "existed": existedFile}}); err != nil {
		return nil, err
	}
	s.setOpStatus(opID, domain.OpBackedUp)
	res.State = string(domain.OpBackedUp)

	// 写入（同卷临时文件 + rename）
	if err := writeConfigAtomic(cfgPath, mcpSpec.Format, newDoc); err != nil {
		s.setOpStatus(opID, domain.OpFailed)
		s.finishOp(opID, domain.OpFailed, err.Error())
		return res, errors.Wrap(errors.CodeInstallFailed, map[string]any{"operation_id": opID, "step": "apply"}, err)
	}
	// Post-validate：回读校验我方托管键
	if h, verr := readManagedHash(cfgPath, mcpSpec, entry.Server); verr != nil || h != newManagedHash {
		// 回滚：恢复备份
		if existedFile {
			if b, rerr := os.ReadFile(bakPath); rerr == nil {
				_ = os.WriteFile(cfgPath, b, 0o644)
			}
		}
		s.setOpStatus(opID, domain.OpFailed)
		s.finishOp(opID, domain.OpFailed, "post-validate failed")
		return res, errors.Newf(errors.CodeInstallFailed, map[string]any{"operation_id": opID, "step": "post_validate"}, "config post-validate failed")
	}
	if err := j.Append(journal.Entry{Step: "apply", StateAfter: string(domain.OpApplied), Payload: map[string]any{"config_path": cfgPath}}); err != nil {
		return nil, err
	}
	s.setOpStatus(opID, domain.OpApplied)
	res.State = string(domain.OpApplied)

	// Commit：Installation + InstallationFile（file_type=config_entry）
	instID := "inst-" + opID
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var avID string
	if err := tx.QueryRow(`SELECT id FROM asset_versions WHERE source_id=? AND asset_id=? AND version=?`, opt.SourceID, opt.AssetID, version).Scan(&avID); err != nil {
		s.failConfigOp(opID, j, "commit", err)
		return res, errors.Wrap(errors.CodeInstallFailed, map[string]any{"operation_id": opID, "step": "commit"}, err)
	}
	if _, err := tx.Exec(`INSERT INTO installations
		(id, workspace_id, source_id, asset_id, asset_version_id, version, revision, revision_kind, commit_sha, content_hash, target_agent, scope, placement, project_id, target_path, status, installed_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		instID, ws, opt.SourceID, opt.AssetID, avID, version, revision, string(domain.RevGitCommit), revision,
		contentHash, opt.TargetAgent, firstNonEmpty(opt.Scope, string(domain.ScopeGlobal)), string(domain.PlacementConfigMerge),
		nullStr(opt.ProjectID), cfgPath, string(domain.InstInstalled), now); err != nil {
		s.failConfigOp(opID, j, "commit", err)
		return res, errors.Wrap(errors.CodeInstallFailed, map[string]any{"operation_id": opID, "step": "commit"}, err)
	}
	cf, _ := pathnorm.Casefold(cfgPath)
	var bakRef any
	if existedFile {
		bakRef = ".agenthub-backups/" + opID + mcpSpec.ext()
	}
	if _, err := tx.Exec(`INSERT INTO installation_files
		(installation_id, workspace_id, relative_path, target_path, norm_target_path, installed_sha256, observed_sha256, write_mode, backup_ref, file_type, ownership_status, last_verified_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		instID, ws, mcpSpec.Section+"."+entry.Server, cfgPath, cf, newManagedHash, newManagedHash, writeMode, bakRef, "config_entry", string(domain.OwnManagedClean), now); err != nil {
		s.failConfigOp(opID, j, "commit", err)
		return res, errors.Wrap(errors.CodeInstallFailed, map[string]any{"operation_id": opID, "step": "commit"}, err)
	}
	if err := tx.Commit(); err != nil {
		s.failConfigOp(opID, j, "commit", err)
		return res, errors.Wrap(errors.CodeInstallFailed, map[string]any{"operation_id": opID, "step": "commit"}, err)
	}
	// 边车（放在配置目录下）
	sidecar := map[string]any{
		"installation_id": instID, "asset_id": opt.AssetID, "source_id": opt.SourceID,
		"revision": revision, "revision_kind": string(domain.RevGitCommit),
		"scope": firstNonEmpty(opt.Scope, string(domain.ScopeGlobal)), "placement": string(domain.PlacementConfigMerge),
		"target_agent": opt.TargetAgent, "server": entry.Server,
		"config_format": mcpSpec.Format, "config_section": mcpSpec.Section,
		"files": []map[string]any{{"rel_path": mcpSpec.Section + "." + entry.Server, "target_path": cfgPath, "write_mode": writeMode}},
	}
	_ = writeSidecarFile(configSidecarPath(filepath.Dir(cfgPath), entry.Server), sidecar)
	mirrorDir := filepath.Join(s.Cfg.ResolvedPaths().Backups, "installations")
	_ = os.MkdirAll(mirrorDir, 0o755)
	_ = os.WriteFile(filepath.Join(mirrorDir, instID+".json"), mustJSON(sidecar), 0o644)

	if err := j.Append(journal.Entry{Step: "commit", StateBefore: string(domain.OpApplied), StateAfter: string(domain.OpCommitted), Payload: map[string]any{"installation_id": instID}}); err != nil {
		return nil, err
	}
	s.setOpStatus(opID, domain.OpCommitted)
	s.finishOp(opID, domain.OpCommitted, "")
	// 清理配置目录内的临时文件由原子写完成
	res.InstallationID = instID
	res.State = string(domain.OpCommitted)
	res.ToVersion = version
	return res, nil
}

func (s *Service) failConfigOp(opID string, j *journal.Journal, step string, err error) {
	_ = j.Append(journal.Entry{Step: "rollback", StateAfter: string(domain.OpRecoveryRequired), Payload: map[string]any{"step": step, "error": err.Error()}})
	s.setOpStatus(opID, domain.OpRecoveryRequired)
	s.finishOp(opID, domain.OpRecoveryRequired, err.Error())
}

// readMCPEntry 从资产 Manifest 读取 mcp 段（server/command/args/env）。
func (s *Service) readMCPEntry(sourceID, assetID string) (*manifest.MCPConfig, error) {
	var localPath, relPath string
	err := s.DB.QueryRow(`SELECT s.local_path, COALESCE(a.relative_path,'')
		FROM assets a JOIN asset_sources s ON s.id = a.source_id
		WHERE a.source_id=? AND a.id=?`, sourceID, assetID).Scan(&localPath, &relPath)
	if err != nil {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": assetID}, "asset %q not found in source %s", assetID, sourceID)
	}
	assetDir := filepath.Join(localPath, filepath.FromSlash(relPath))
	m, err := manifest.Load(assetDir)
	if err != nil {
		return nil, errors.Newf(errors.CodeConfigInvalid, map[string]any{"path": assetDir, "reason": err.Error()}, "load manifest: %v", err)
	}
	if m.MCP == nil {
		return nil, errors.Newf(errors.CodeConfigInvalid, map[string]any{"path": assetDir, "reason": "missing mcp section"}, "asset %q is not an MCP asset (missing mcp section)", assetID)
	}
	return m.MCP, nil
}

// ---------------------------------------------------------------------------
// 配置文档合并辅助（TOML / JSON 双格式）
// ---------------------------------------------------------------------------

// readConfigDoc 读取配置文件为 map；文件不存在返回空文档。
func readConfigDoc(path, format string) (map[string]any, bool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, false, nil
		}
		return nil, false, err
	}
	doc := map[string]any{}
	if len(strings.TrimSpace(string(b))) == 0 {
		return doc, true, nil
	}
	switch format {
	case "json":
		dec := json.NewDecoder(bytes.NewReader(stripJSONC(b)))
		dec.UseNumber()
		if err := dec.Decode(&doc); err != nil {
			return nil, true, err
		}
		if doc == nil {
			doc = map[string]any{}
		}
	default:
		if err := toml.Unmarshal(b, &doc); err != nil {
			return nil, true, err
		}
	}
	return doc, true, nil
}

// writeConfigAtomic 以同卷临时文件 + rename 原子写入配置（格式由 spec 决定）。
func writeConfigAtomic(path, format string, doc map[string]any) error {
	var out []byte
	var err error
	switch format {
	case "json":
		out, err = json.MarshalIndent(doc, "", "  ")
		if err == nil {
			out = append(out, '\n')
		}
	default:
		out, err = toml.Marshal(doc)
	}
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(dir, ".agenthub.tmp.config.*")
	if err != nil {
		return err
	}
	tmp := tmpFile.Name()
	if _, err := tmpFile.Write(out); err != nil {
		tmpFile.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Chmod(tmp, 0o644)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// getMCPServer 取 <section>.<server> 条目（存在返回 map 与 true）。
func getMCPServer(doc map[string]any, section, server string) (map[string]any, bool) {
	ms, ok := doc[section].(map[string]any)
	if !ok {
		return nil, false
	}
	entry, ok := ms[server].(map[string]any)
	if !ok {
		return nil, false
	}
	return entry, true
}

// mergeMCPServer 把托管键写入 doc 的 <section>.<server>，保留用户自定义字段。
// 只覆盖 command / args / env 三个托管键；其它键原样保留。
func mergeMCPServer(doc map[string]any, section string, spec *manifest.MCPConfig) map[string]any {
	ms, ok := doc[section].(map[string]any)
	if !ok {
		ms = map[string]any{}
		doc[section] = ms
	}
	entry, _ := ms[spec.Server].(map[string]any)
	if entry == nil {
		entry = map[string]any{}
	}
	entry["command"] = spec.Command
	if len(spec.Args) > 0 {
		args := make([]any, 0, len(spec.Args))
		for _, a := range spec.Args {
			args = append(args, a)
		}
		entry["args"] = args
	} else {
		delete(entry, "args")
	}
	if len(spec.Env) > 0 {
		env := map[string]any{}
		for k, v := range spec.Env {
			env[k] = v
		}
		entry["env"] = env
	} else {
		delete(entry, "env")
	}
	ms[spec.Server] = entry
	return doc
}

// managedFromSpec 返回托管的规范化值（与合并后回读形态一致）。
func managedFromSpec(spec *manifest.MCPConfig) map[string]any {
	m := map[string]any{"command": spec.Command}
	if len(spec.Args) > 0 {
		args := make([]any, 0, len(spec.Args))
		for _, a := range spec.Args {
			args = append(args, a)
		}
		m["args"] = args
	}
	if len(spec.Env) > 0 {
		env := map[string]any{}
		for k, v := range spec.Env {
			env[k] = v
		}
		m["env"] = env
	}
	return m
}

// hashManagedValue 计算托管键集合的稳定哈希（键排序由 json.Marshal 对 map 保证）。
func hashManagedValue(entry map[string]any) string {
	m := map[string]any{}
	for _, k := range []string{"command", "args", "env"} {
		if v, ok := entry[k]; ok {
			m[k] = v
		}
	}
	b, _ := json.Marshal(m)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// readManagedHash 从配置文件读回 server 条目的托管键哈希。
func readManagedHash(path string, spec MCPConfigSpec, server string) (string, error) {
	doc, _, err := readConfigDoc(path, spec.Format)
	if err != nil {
		return "", err
	}
	entry, ok := getMCPServer(doc, spec.Section, server)
	if !ok {
		return "", fmt.Errorf("mcp server %q not found in config", server)
	}
	return hashManagedValue(entry), nil
}

// copyDoc 浅拷贝顶层 map（够用：合并只改 MCP Server 子表）。
func copyDoc(doc map[string]any) map[string]any {
	out := make(map[string]any, len(doc))
	for k, v := range doc {
		out[k] = v
	}
	return out
}

// UninstallConfig 从配置文件中移除托管条目（只删 AgentHub 管理且值未修改者）。
func (s *Service) UninstallConfig(assetID string, confirm bool) (*ConfigResult, error) {
	var instID, cfgPath, targetAgent string
	err := s.DB.QueryRow(`SELECT id, target_agent, target_path FROM installations WHERE asset_id=? AND workspace_id=? AND placement=? AND status='installed'
		ORDER BY installed_at DESC, rowid DESC LIMIT 1`, assetID, s.Cfg.Workspace.ID, string(domain.PlacementConfigMerge)).Scan(&instID, &targetAgent, &cfgPath)
	if err != nil {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": assetID}, "no installed config_merge installation for asset %q", assetID)
	}
	var relPath, installedHash, writeMode, backupRef string
	if err := s.DB.QueryRow(`SELECT relative_path, installed_sha256, write_mode, COALESCE(backup_ref,'')
		FROM installation_files WHERE installation_id=?`, instID).Scan(&relPath, &installedHash, &writeMode, &backupRef); err != nil {
		return nil, err
	}
	mcpSpec := specForAgent(targetAgent)
	server := strings.TrimPrefix(relPath, mcpSpec.Section+".")
	res := &ConfigResult{AssetID: assetID, Server: server, ConfigPath: cfgPath,
		Placement: string(domain.PlacementConfigMerge), InstallationID: instID,
		Format: mcpSpec.Format, Section: mcpSpec.Section}

	// 跨进程写互斥：读改写全程持有配置文件目标锁
	opID := newOperationID(string(domain.OpTypeConfigWrite))
	if lockRelease, lerr := s.acquireLocks([]string{cfgPath}, opID); lerr != nil {
		return nil, lerr
	} else {
		defer lockRelease()
	}
	doc, _, err := readConfigDoc(cfgPath, mcpSpec.Format)
	if err != nil {
		return nil, errors.Newf(errors.CodeConfigInvalid, map[string]any{"path": cfgPath, "reason": err.Error()}, "parse agent config: %v", err)
	}
	entry, ok := getMCPServer(doc, mcpSpec.Section, server)
	if !ok {
		// 条目已不存在：记录 missing，不报成功删除
		s.markInstallationFileStatus(instID, domain.OwnMissing)
		_, _ = s.DB.Exec(`DELETE FROM installations WHERE id=?`, instID)
		res.State = "missing"
		return res, nil
	}
	curHash := hashManagedValue(entry)
	if curHash != installedHash && !confirm {
		// 用户修改过：拒绝静默删除（06 §6）
		s.markInstallationFileStatus(instID, domain.OwnManagedModified)
		return res, errors.New(errors.CodeSecurityBlocked, map[string]any{"policy": "modified_file_protection", "source_id": instID})
	}
	// 卸载语义：write_mode=overwritten 且备份可用 → 还原用户原条目（保留其原值）；
	// 否则只删除托管键（command/args/env），保留条目中的用户自定义字段。
	ms, _ := doc[mcpSpec.Section].(map[string]any)
	restored := false
	if writeMode == string(domain.WriteOverwritten) && backupRef != "" {
		if prevDoc, _, perr := readConfigDoc(filepath.Join(filepath.Dir(cfgPath), filepath.FromSlash(backupRef)), mcpSpec.Format); perr == nil {
			if prevEntry, ok := getMCPServer(prevDoc, mcpSpec.Section, server); ok {
				// 保留当前条目中用户后来添加的自定义字段（非托管键）
				merged := map[string]any{}
				for k, v := range prevEntry {
					merged[k] = v
				}
				for k, v := range entry {
					if k == "command" || k == "args" || k == "env" {
						continue
					}
					if _, exists := merged[k]; !exists {
						merged[k] = v
					}
				}
				ms[server] = merged
				restored = true
			}
		}
	}
	if !restored {
		rest := map[string]any{}
		for k, v := range entry {
			if k == "command" || k == "args" || k == "env" {
				continue
			}
			rest[k] = v
		}
		if len(rest) == 0 {
			delete(ms, server)
		} else {
			ms[server] = rest
		}
		if len(ms) == 0 {
			delete(doc, mcpSpec.Section)
		}
	}
	// 操作记录（config_write + uninstall 语义；opID 已在加锁时分配）
	res.OperationID = opID
	j, jerr := journal.Open(s.Cfg.ResolvedPaths().Operations, opID)
	if jerr == nil {
		defer j.Close()
		now := time.Now().UTC().Format(time.RFC3339)
		_, _ = s.DB.Exec(`INSERT INTO operations (id, workspace_id, operation_type, status, started_at, input_snapshot, journal_path)
			VALUES (?,?,?,?,?,?,?)`, opID, s.Cfg.Workspace.ID, string(domain.OpTypeConfigWrite), string(domain.OpPlanned), now,
			mustJSON(map[string]any{"action": "uninstall", "asset_id": assetID, "server": server, "config_path": cfgPath}), j.Path())
		_ = j.Append(journal.Entry{Step: "plan", StateAfter: string(domain.OpPlanned), Payload: map[string]any{"action": "uninstall", "server": server}})
		_ = j.Append(journal.Entry{Step: "apply", StateAfter: string(domain.OpApplied), Payload: map[string]any{"config_path": cfgPath}})
	}
	if err := writeConfigAtomic(cfgPath, mcpSpec.Format, doc); err != nil {
		if j != nil {
			_ = j.Append(journal.Entry{Step: "failed", StateAfter: string(domain.OpFailed), Payload: map[string]any{"error": err.Error()}})
		}
		s.setOpStatus(opID, domain.OpFailed)
		return res, errors.Wrap(errors.CodeInstallFailed, map[string]any{"operation_id": opID, "step": "apply"}, err)
	}
	_, _ = s.DB.Exec(`DELETE FROM installation_files WHERE installation_id=?`, instID)
	_, _ = s.DB.Exec(`DELETE FROM installations WHERE id=?`, instID)
	_ = os.Remove(configSidecarPath(filepath.Dir(cfgPath), server))
	if j != nil {
		_ = j.Append(journal.Entry{Step: "commit", StateAfter: string(domain.OpCommitted)})
	}
	s.setOpStatus(opID, domain.OpCommitted)
	s.finishOp(opID, domain.OpCommitted, "")
	res.State = string(domain.OpCommitted)
	return res, nil
}

func (s *Service) markInstallationFileStatus(instID string, st domain.OwnershipStatus) {
	_, _ = s.DB.Exec(`UPDATE installation_files SET ownership_status=? WHERE installation_id=?`, string(st), instID)
}

// UpdateConfig 更新 config_merge 安装到新版本（漂移检查 + 重新合并）。
func (s *Service) UpdateConfig(assetID string, version string, confirm bool, dryRun bool) (*ConfigResult, error) {
	var instID, cfgPath, fromVersion, sourceID, targetAgent string
	err := s.DB.QueryRow(`SELECT id, source_id, version, target_agent, target_path FROM installations
		WHERE asset_id=? AND workspace_id=? AND placement=? AND status='installed'
		ORDER BY installed_at DESC, rowid DESC LIMIT 1`, assetID, s.Cfg.Workspace.ID, string(domain.PlacementConfigMerge)).Scan(&instID, &sourceID, &fromVersion, &targetAgent, &cfgPath)
	if err != nil {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": assetID}, "no installed config_merge installation for asset %q", assetID)
	}
	var relPath, installedHash string
	if err := s.DB.QueryRow(`SELECT relative_path, installed_sha256 FROM installation_files WHERE installation_id=?`, instID).Scan(&relPath, &installedHash); err != nil {
		return nil, err
	}
	mcpSpec := specForAgent(targetAgent)
	server := strings.TrimPrefix(relPath, mcpSpec.Section+".")
	// 跨进程写互斥：读改写全程持有配置文件目标锁（dry-run 不占锁）
	opID := ""
	if !dryRun {
		opID = newOperationID(string(domain.OpTypeConfigWrite))
		lockRelease, lerr := s.acquireLocks([]string{cfgPath}, opID)
		if lerr != nil {
			return nil, lerr
		}
		defer lockRelease()
	}
	// 读当前条目并做漂移检查
	doc, _, err := readConfigDoc(cfgPath, mcpSpec.Format)
	if err != nil {
		return nil, errors.Newf(errors.CodeConfigInvalid, map[string]any{"path": cfgPath, "reason": err.Error()}, "parse agent config: %v", err)
	}
	entry, ok := getMCPServer(doc, mcpSpec.Section, server)
	if !ok {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": assetID}, "managed mcp server %q missing from config", server)
	}
	if hashManagedValue(entry) != installedHash && !confirm {
		return nil, errors.New(errors.CodeSecurityBlocked, map[string]any{"policy": "modified_file_protection", "source_id": instID})
	}
	// 新版本规范
	_, newVer, newRev, _, newContentHash, err := s.resolveVersion(Options{SourceID: sourceID, AssetID: assetID, Version: version})
	if err != nil {
		return nil, err
	}
	spec, err := s.readMCPEntry(sourceID, assetID)
	if err != nil {
		return nil, err
	}
	newHash := hashManagedValue(managedFromSpec(spec))
	res := &ConfigResult{AssetID: assetID, Server: spec.Server, ConfigPath: cfgPath,
		Placement: string(domain.PlacementConfigMerge), InstallationID: instID,
		Format: mcpSpec.Format, Section: mcpSpec.Section,
		FromVersion: fromVersion, ToVersion: newVer, EntryHash: newHash, DryRun: dryRun,
		WriteMode: "overwritten", Changed: newHash != hashManagedValue(entry)}
	if newVer == fromVersion && newRev == "" {
		_ = newRev
	}
	if dryRun {
		res.State = "planned"
		return res, nil
	}
	if err := s.checkTrustForWrite(sourceID); err != nil {
		return nil, err
	}
	// 合并并原子写
	newDoc := mergeMCPServer(copyDoc(doc), mcpSpec.Section, spec)
	if opID == "" {
		opID = newOperationID(string(domain.OpTypeConfigWrite))
	}
	res.OperationID = opID
	// 更新前备份当前配置（供 rollback 使用；同卷配置目录下的 .agenthub-backups/<opID>.<ext>）
	bakPath := filepath.Join(filepath.Dir(cfgPath), ".agenthub-backups", opID+mcpSpec.ext())
	if b, rerr := os.ReadFile(cfgPath); rerr == nil {
		_ = os.MkdirAll(filepath.Dir(bakPath), 0o755)
		_ = os.WriteFile(bakPath, b, 0o644)
	}
	j, jerr := journal.Open(s.Cfg.ResolvedPaths().Operations, opID)
	if jerr == nil {
		defer j.Close()
		now := time.Now().UTC().Format(time.RFC3339)
		_, _ = s.DB.Exec(`INSERT INTO operations (id, workspace_id, operation_type, status, started_at, input_snapshot, journal_path)
			VALUES (?,?,?,?,?,?,?)`, opID, s.Cfg.Workspace.ID, string(domain.OpTypeConfigWrite), string(domain.OpPlanned), now,
			mustJSON(map[string]any{
				"action": "update", "asset_id": assetID, "server": server, "config_path": cfgPath,
				"from_version": fromVersion, "to_version": newVer, "backup": bakPath,
			}), j.Path())
		_ = j.Append(journal.Entry{Step: "plan", StateAfter: string(domain.OpPlanned), Payload: map[string]any{"from": fromVersion, "to": newVer}})
		_ = j.Append(journal.Entry{Step: "backup", StateAfter: string(domain.OpBackedUp), Payload: map[string]any{"backup": bakPath}})
		_ = j.Append(journal.Entry{Step: "apply", StateAfter: string(domain.OpApplied), Payload: map[string]any{"config_path": cfgPath}})
	}
	if err := writeConfigAtomic(cfgPath, mcpSpec.Format, newDoc); err != nil {
		s.setOpStatus(opID, domain.OpFailed)
		return res, errors.Wrap(errors.CodeInstallFailed, map[string]any{"operation_id": opID, "step": "apply"}, err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = s.DB.Exec(`UPDATE installations SET version=?, revision=?, content_hash=?, installed_at=? WHERE id=?`, newVer, newRev, newContentHash, now, instID)
	_, _ = s.DB.Exec(`UPDATE installation_files SET installed_sha256=?, observed_sha256=?, last_verified_at=? WHERE installation_id=?`, newHash, newHash, now, instID)
	if j != nil {
		_ = j.Append(journal.Entry{Step: "commit", StateAfter: string(domain.OpCommitted)})
	}
	s.setOpStatus(opID, domain.OpCommitted)
	s.finishOp(opID, domain.OpCommitted, "")
	res.State = string(domain.OpCommitted)
	return res, nil
}

// RollbackConfig 回滚 config_merge 安装到指定历史状态（06 §8 的配置合并分支）。
//
//	--to-operation <op>：使用该操作写入前的配置备份（.agenthub-backups/<op>.<ext>）
//	--to-version <v>   ：查找 from_version=v 的最近一次更新，并使用其备份
//	缺省               ：最近一次 update 操作的备份（即上一个版本）
//
// 回滚只替换 <section>.<server> 的托管键，其它 server 与自定义字段保持不变；
// 备份中不存在该 server 时表示在目标操作之前它不存在，回滚会删除托管键。
func (s *Service) RollbackConfig(assetID, toOperation, toVersion string) (*ConfigResult, error) {
	var instID, cfgPath, curVersion, targetAgent string
	err := s.DB.QueryRow(`SELECT id, version, target_agent, target_path FROM installations
		WHERE asset_id=? AND workspace_id=? AND placement=? AND status='installed'
		ORDER BY installed_at DESC, rowid DESC LIMIT 1`,
		assetID, s.Cfg.Workspace.ID, string(domain.PlacementConfigMerge)).Scan(&instID, &curVersion, &targetAgent, &cfgPath)
	if err != nil {
		return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "id", "value": assetID},
			"no installed config_merge installation for asset %q", assetID)
	}
	mcpSpec := specForAgent(targetAgent)
	var relPath string
	if err := s.DB.QueryRow(`SELECT relative_path FROM installation_files WHERE installation_id=?`, instID).Scan(&relPath); err != nil {
		return nil, err
	}
	server := strings.TrimPrefix(relPath, mcpSpec.Section+".")

	// 解析目标 operation
	var targetOpID string
	var opSnapshot map[string]any
	if strings.TrimSpace(toOperation) != "" {
		var raw string
		if err := s.DB.QueryRow(`SELECT COALESCE(input_snapshot,'') FROM operations WHERE id=? AND workspace_id=?`,
			toOperation, s.Cfg.Workspace.ID).Scan(&raw); err != nil {
			return nil, errors.New(errors.CodeRollbackUnavail, map[string]any{
				"asset_id": assetID, "target_version": toVersion, "available": s.configSnapshots(assetID),
			})
		}
		opSnapshot = parseSnapshot(raw)
		if a, _ := opSnapshot["asset_id"].(string); a != "" && a != assetID {
			return nil, errors.New(errors.CodeRollbackUnavail, map[string]any{
				"asset_id": assetID, "target_version": toVersion, "available": s.configSnapshots(assetID),
			})
		}
		targetOpID = toOperation
	} else {
		rows, qerr := s.DB.Query(`SELECT id, COALESCE(input_snapshot,'') FROM operations
			WHERE workspace_id=? AND operation_type=? ORDER BY started_at DESC, rowid DESC`,
			s.Cfg.Workspace.ID, string(domain.OpTypeConfigWrite))
		if qerr != nil {
			return nil, qerr
		}
		type opRow struct {
			id   string
			snap map[string]any
		}
		var ops []opRow
		for rows.Next() {
			var id, raw string
			if rows.Scan(&id, &raw) == nil {
				ops = append(ops, opRow{id, parseSnapshot(raw)})
			}
		}
		rows.Close()
		for _, op := range ops {
			if a, _ := op.snap["asset_id"].(string); a != assetID {
				continue
			}
			action, _ := op.snap["action"].(string)
			if toVersion != "" {
				if from, _ := op.snap["from_version"].(string); from == toVersion {
					targetOpID, opSnapshot = op.id, op.snap
					break
				}
				continue
			}
			if action == "update" {
				targetOpID, opSnapshot = op.id, op.snap
				break
			}
		}
		if targetOpID == "" {
			return nil, errors.New(errors.CodeRollbackUnavail, map[string]any{
				"asset_id": assetID, "target_version": toVersion, "available": s.configSnapshots(assetID),
			})
		}
	}

	// 跨进程写互斥：读备份/读当前配置/改写全程持有配置文件目标锁
	opID := newOperationID(string(domain.OpTypeRollback))
	if lockRelease, lerr := s.acquireLocks([]string{cfgPath}, opID); lerr != nil {
		return nil, lerr
	} else {
		defer lockRelease()
	}

	// 读取当前配置
	doc, _, err := readConfigDoc(cfgPath, mcpSpec.Format)
	if err != nil {
		return nil, errors.Newf(errors.CodeConfigInvalid, map[string]any{"path": cfgPath, "reason": err.Error()}, "parse agent config: %v", err)
	}
	curEntry, _ := getMCPServer(doc, mcpSpec.Section, server)
	if curEntry == nil {
		curEntry = map[string]any{}
	}

	// 读取目标操作写入前的备份
	bakPath := filepath.Join(filepath.Dir(cfgPath), ".agenthub-backups", targetOpID+mcpSpec.ext())
	var prevEntry map[string]any
	prevExists := false
	if _, berr := os.Stat(bakPath); berr == nil {
		prevDoc, _, perr := readConfigDoc(bakPath, mcpSpec.Format)
		if perr != nil {
			return nil, errors.Newf(errors.CodeConfigInvalid, map[string]any{"path": bakPath, "reason": perr.Error()}, "parse config backup: %v", perr)
		}
		prevEntry, prevExists = getMCPServer(prevDoc, mcpSpec.Section, server)
	} else if !os.IsNotExist(berr) {
		return nil, errors.Wrap(errors.CodeRollbackUnavail, map[string]any{
			"asset_id": assetID, "target_version": toVersion, "available": s.configSnapshots(assetID),
		}, berr)
	} else {
		// 无备份：只允许回滚到“当时文件尚不存在/条目为首次创建”的 install 操作
		wm, _ := opSnapshot["write_mode"].(string)
		if wm != string(domain.WriteCreated) {
			return nil, errors.New(errors.CodeRollbackUnavail, map[string]any{
				"asset_id": assetID, "target_version": toVersion, "available": s.configSnapshots(assetID),
			})
		}
	}

	// 计算回滚后的条目（恢复托管键；保留用户在当前条目添加的自定义字段）
	newDoc := copyDoc(doc)
	entryHash := ""
	if prevExists {
		ms, ok := newDoc[mcpSpec.Section].(map[string]any)
		if !ok {
			ms = map[string]any{}
		}
		merged := map[string]any{}
		for k, v := range prevEntry {
			merged[k] = v
		}
		for k, v := range curEntry {
			if k == "command" || k == "args" || k == "env" {
				continue
			}
			if _, exists := merged[k]; !exists {
				merged[k] = v
			}
		}
		ms[server] = merged
		newDoc[mcpSpec.Section] = ms
		entryHash = hashManagedValue(merged)
	} else if ms, ok := newDoc[mcpSpec.Section].(map[string]any); ok {
		rest := map[string]any{}
		for k, v := range curEntry {
			if k == "command" || k == "args" || k == "env" {
				continue
			}
			rest[k] = v
		}
		if len(rest) == 0 {
			delete(ms, server)
		} else {
			ms[server] = rest
			entryHash = hashManagedValue(rest)
		}
		if len(ms) == 0 {
			delete(newDoc, mcpSpec.Section)
		}
	}

	// 操作记录 + journal（与 file_tree 回滚一致：记 rollback Operation；opID 已在加锁时分配）
	j, jerr := journal.Open(s.Cfg.ResolvedPaths().Operations, opID)
	if jerr != nil {
		return nil, jerr
	}
	defer j.Close()
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.DB.Exec(`INSERT INTO operations (id, workspace_id, operation_type, status, started_at, input_snapshot, journal_path)
		VALUES (?,?,?,?,?,?,?)`, opID, s.Cfg.Workspace.ID, string(domain.OpTypeRollback), string(domain.OpPlanned), now,
		mustJSON(map[string]any{
			"action": "rollback_config", "asset_id": assetID, "server": server, "config_path": cfgPath,
			"to_operation": targetOpID, "from_version": curVersion, "backup": bakPath,
		}), j.Path()); err != nil {
		return nil, err
	}
	_ = j.Append(journal.Entry{Step: "rollback_plan", StateAfter: string(domain.OpStaged),
		Payload: map[string]any{"backup": bakPath, "to_operation": targetOpID, "server": server}})
	if err := writeConfigAtomic(cfgPath, mcpSpec.Format, newDoc); err != nil {
		s.setOpStatus(opID, domain.OpRecoveryRequired)
		return nil, errors.Wrap(errors.CodeRollbackFailed, map[string]any{"operation_id": opID, "backup_ref": bakPath}, err)
	}
	// 回滚后的托管状态：条目仍在时保持 Installation 为 installed 并把版本回退到目标版本，
	// 刷新托管键哈希（否则后续 update/uninstall 会因找不到 active installation 失效）；
	// 仅当条目被整体移除时才置 rolled_back。
	_, entryStillExists := getMCPServer(newDoc, mcpSpec.Section, server)
	if entryStillExists {
		newVersion := curVersion
		if fv, _ := opSnapshot["from_version"].(string); fv != "" {
			newVersion = fv
		}
		_, _ = s.DB.Exec(`UPDATE installations SET version=?, installed_at=? WHERE id=?`, newVersion, now, instID)
		if entryHash != "" {
			_, _ = s.DB.Exec(`UPDATE installation_files SET installed_sha256=?, observed_sha256=?, last_verified_at=? WHERE installation_id=?`,
				entryHash, entryHash, now, instID)
		}
	} else {
		_, _ = s.DB.Exec(`UPDATE installations SET status='rolled_back' WHERE id=?`, instID)
	}
	_ = j.Append(journal.Entry{Step: "rollback_done", StateAfter: string(domain.OpCommitted),
		Payload: map[string]any{"server": server, "config_path": cfgPath}})
	s.setOpStatus(opID, domain.OpCommitted)
	s.finishOp(opID, domain.OpCommitted, "")
	return &ConfigResult{
		OperationID: opID, InstallationID: instID, AssetID: assetID, Server: server,
		ConfigPath: cfgPath, Placement: string(domain.PlacementConfigMerge),
		Format: mcpSpec.Format, Section: mcpSpec.Section,
		WriteMode: "rollback", EntryHash: entryHash, State: string(domain.OpCommitted),
		FromVersion: curVersion, Changed: true,
	}, nil
}

// parseSnapshot 解析 operations.input_snapshot JSON；空串或非法内容返回空 map。
func parseSnapshot(raw string) map[string]any {
	out := map[string]any{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

// configSnapshots 返回该资产可用的 config_write 操作 ID（供 ROLLBACK_SNAPSHOT_UNAVAILABLE 提示）。
func (s *Service) configSnapshots(assetID string) []string {
	out := []string{}
	rows, err := s.DB.Query(`SELECT id, COALESCE(input_snapshot,'') FROM operations
		WHERE workspace_id=? AND operation_type=? ORDER BY started_at DESC, rowid DESC`,
		s.Cfg.Workspace.ID, string(domain.OpTypeConfigWrite))
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, raw string
		if rows.Scan(&id, &raw) != nil {
			continue
		}
		snap := parseSnapshot(raw)
		if a, _ := snap["asset_id"].(string); a == assetID {
			out = append(out, id)
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
