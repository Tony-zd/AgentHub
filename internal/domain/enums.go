// Package domain 定义 AgentHub 的领域枚举字典与状态迁移规则。
//
// 规范来源：docs/design/02-domain-model.md §4（枚举字典与状态迁移表）。
// 约束：本包是枚举取值的唯一事实来源；DDL 的 CHECK 约束、CLI 的参数校验、
// 状态机断言必须引用本包常量，禁止在别处手写字符串字面量。
package domain

// OperationStatus 是 operations.status 的取值（02 §4.1）。
type OperationStatus string

const (
	OpPlanned          OperationStatus = "planned"
	OpBackedUp         OperationStatus = "backed_up"
	OpStaged           OperationStatus = "staged"
	OpApplied          OperationStatus = "applied"
	OpCommitted        OperationStatus = "committed"
	OpRollingBack      OperationStatus = "rolling_back"
	OpRolledBack       OperationStatus = "rolled_back"
	OpRecoveryRequired OperationStatus = "recovery_required"
	OpFailed           OperationStatus = "failed"
	OpCancelled        OperationStatus = "cancelled"
)

// IsTerminal 返回是否普通终态（不再自动流转）。
func (s OperationStatus) IsTerminal() bool {
	switch s {
	case OpCommitted, OpRolledBack, OpFailed, OpCancelled:
		return true
	}
	return false
}

// IsRecoveryTerminal 返回是否为"需恢复终态"：不可自动流转，仅人工处理（02 §4.1 注）。
func (s OperationStatus) IsRecoveryTerminal() bool { return s == OpRecoveryRequired }

// IsOpen 返回是否仍处于可自动流转的中间态（startup 扫描恢复的对象）。
func (s OperationStatus) IsOpen() bool {
	if s.IsTerminal() || s.IsRecoveryTerminal() {
		return false
	}
	return true
}

// OperationType 是 operations.operation_type 的取值（02 §4.1）。
type OperationType string

const (
	OpTypeInstall     OperationType = "install"
	OpTypeUpdate      OperationType = "update"
	OpTypeUninstall   OperationType = "uninstall"
	OpTypeRollback    OperationType = "rollback"
	OpTypeRecover     OperationType = "recover"
	OpTypeSourceSync  OperationType = "source_sync"
	OpTypeConfigWrite OperationType = "config_write"
	OpTypeWorkflowRun OperationType = "workflow_run"
)

// InstallationStatus 是 installations.status 的取值（02 §4.1）。
type InstallationStatus string

const (
	InstInstalled        InstallationStatus = "installed"
	InstUpdating         InstallationStatus = "updating"
	InstRemoving         InstallationStatus = "removing"
	InstRolledBack       InstallationStatus = "rolled_back"
	InstBroken           InstallationStatus = "broken"
	InstRecoveryRequired InstallationStatus = "recovery_required"
)

// IsActive 返回该状态是否占用"有效 Installation"名额（09 §3 部分唯一索引的过滤条件）。
func (s InstallationStatus) IsActive() bool {
	switch s {
	case InstInstalled, InstUpdating, InstRemoving, InstRecoveryRequired:
		return true
	}
	return false
}

// Scope 是 installations.scope 的取值（06 §2 冻结：global | project）。
type Scope string

const (
	ScopeGlobal  Scope = "global"
	ScopeProject Scope = "project"
)

// Placement 是 installations.placement 的取值（06 §2 冻结：file_tree | config_merge）。
type Placement string

const (
	PlacementFileTree    Placement = "file_tree"
	PlacementConfigMerge Placement = "config_merge"
)

// OwnershipStatus 是 installation_files.ownership_status 的取值（02 §4.1/§4.4）。
type OwnershipStatus string

const (
	OwnManagedClean    OwnershipStatus = "managed_clean"
	OwnManagedModified OwnershipStatus = "managed_modified"
	OwnMissing         OwnershipStatus = "missing"
	OwnConflict        OwnershipStatus = "conflict"
	OwnReleased        OwnershipStatus = "released"
	OwnUnmanaged       OwnershipStatus = "unmanaged"
)

// WriteMode 是 installation_files.write_mode 的取值（02 §4.1）。
type WriteMode string

const (
	WriteCreated     WriteMode = "created"
	WriteOverwritten WriteMode = "overwritten"
)

// SyncStatus 是 asset_sources.sync_status 的取值（02 §4.1）。
type SyncStatus string

const (
	SyncNever  SyncStatus = "never"
	SyncOK     SyncStatus = "ok"
	SyncFailed SyncStatus = "failed"
	SyncStale  SyncStatus = "stale"
)

// AssetStatus 是 assets.status 的取值（02 §4.1）。
type AssetStatus string

const (
	AssetAvailable  AssetStatus = "available"
	AssetDeprecated AssetStatus = "deprecated"
	AssetInvalid    AssetStatus = "invalid"
)

// SnapshotStatus 是 source_snapshots.snapshot_status 的取值（02 §4.1）。
type SnapshotStatus string

const (
	SnapshotCurrent    SnapshotStatus = "current"
	SnapshotSuperseded SnapshotStatus = "superseded"
	SnapshotInvalid    SnapshotStatus = "invalid"
)

// Trust 是 asset_sources.trust 的取值（02 §4.1、05 §7）。
type Trust string

const (
	TrustTrusted   Trust = "trusted"
	TrustUntrusted Trust = "untrusted"
	TrustUnknown   Trust = "unknown"
)

// ProjectStatus 是 projects.status 的取值（02 §4.1）。
type ProjectStatus string

const (
	ProjectActive  ProjectStatus = "active"
	ProjectMissing ProjectStatus = "missing"
)

// AssetType 是 assets.type 的取值（02 §5）。
type AssetType string

const (
	TypeSkill        AssetType = "skill"
	TypeMCP          AssetType = "mcp"
	TypeRule         AssetType = "rule"
	TypePrompt       AssetType = "prompt"
	TypeAgentProfile AssetType = "agent_profile"
	TypeWorkflow     AssetType = "workflow"
	TypeTemplate     AssetType = "template"
	TypeScript       AssetType = "script"
	TypeUnknown      AssetType = "unknown"
)

// RevisionKind 是 source_snapshots/asset_versions 的 revision_kind 取值（05 §5）。
type RevisionKind string

const (
	RevGitCommit      RevisionKind = "git_commit"
	RevDirHash        RevisionKind = "dir_hash"
	RevArchiveDigest  RevisionKind = "archive_digest"
	RevRegistryDigest RevisionKind = "registry_digest"
)

// ---------------------------------------------------------------------------
// 枚举取值表（供 DDL 生成、CLI 校验与契约测试使用）
// ---------------------------------------------------------------------------

// EnumValues 汇总全部枚举字段的合法取值。
type EnumField struct {
	Name   string
	Values []string
}

// AllEnums 返回 02 §4.1 枚举取值表的机器可读形式。
func AllEnums() []EnumField {
	return []EnumField{
		{"Operation.status", []string{string(OpPlanned), string(OpBackedUp), string(OpStaged), string(OpApplied), string(OpCommitted), string(OpRollingBack), string(OpRolledBack), string(OpRecoveryRequired), string(OpFailed), string(OpCancelled)}},
		{"Operation.operation_type", []string{string(OpTypeInstall), string(OpTypeUpdate), string(OpTypeUninstall), string(OpTypeRollback), string(OpTypeRecover), string(OpTypeSourceSync), string(OpTypeConfigWrite), string(OpTypeWorkflowRun)}},
		{"Installation.status", []string{string(InstInstalled), string(InstUpdating), string(InstRemoving), string(InstRolledBack), string(InstBroken), string(InstRecoveryRequired)}},
		{"Installation.scope", []string{string(ScopeGlobal), string(ScopeProject)}},
		{"InstallationFile.ownership_status", []string{string(OwnManagedClean), string(OwnManagedModified), string(OwnMissing), string(OwnConflict), string(OwnReleased), string(OwnUnmanaged)}},
		{"InstallationFile.write_mode", []string{string(WriteCreated), string(WriteOverwritten)}},
		{"AssetSource.sync_status", []string{string(SyncNever), string(SyncOK), string(SyncFailed), string(SyncStale)}},
		{"Asset.status", []string{string(AssetAvailable), string(AssetDeprecated), string(AssetInvalid)}},
		{"SourceSnapshot.snapshot_status", []string{string(SnapshotCurrent), string(SnapshotSuperseded), string(SnapshotInvalid)}},
		{"AssetSource.trust", []string{string(TrustTrusted), string(TrustUntrusted), string(TrustUnknown)}},
		{"Project.status", []string{string(ProjectActive), string(ProjectMissing)}},
		{"Asset.type", []string{string(TypeSkill), string(TypeMCP), string(TypeRule), string(TypePrompt), string(TypeAgentProfile), string(TypeWorkflow), string(TypeTemplate), string(TypeScript), string(TypeUnknown)}},
	}
}

// ---------------------------------------------------------------------------
// 状态迁移邻接表（02 §4.2 ~ §4.4）
// ---------------------------------------------------------------------------

// Transitions 是状态机的邻接表：from -> 允许的 to 集合。
type TransitionTable map[string][]string

// OperationTransitions 返回 02 §4.2 的 Operation 状态迁移邻接表。
// 键为 from 状态；"*new" 表示从无到有的初始迁移。
func OperationTransitions() TransitionTable {
	return TransitionTable{
		newStateKey:           {string(OpPlanned)},
		string(OpPlanned):     {string(OpBackedUp), string(OpFailed), string(OpCancelled)},
		string(OpBackedUp):    {string(OpStaged), string(OpFailed), string(OpRollingBack)},
		string(OpStaged):      {string(OpApplied), string(OpRollingBack)},
		string(OpApplied):     {string(OpCommitted), string(OpRollingBack), string(OpRecoveryRequired)},
		string(OpCommitted):   {string(OpRecoveryRequired)},
		string(OpRollingBack): {string(OpRolledBack), string(OpRecoveryRequired)},
		// recovery_required 不可自动流转（仅人工），故无出边。
	}
}

// InstallationTransitions 返回 02 §4.3 的 Installation 状态迁移邻接表。
func InstallationTransitions() TransitionTable {
	return TransitionTable{
		newStateKey:            {string(InstInstalled)},
		string(InstInstalled):  {string(InstUpdating), string(InstRemoving), string(InstRolledBack), string(InstBroken), string(InstRecoveryRequired)},
		string(InstUpdating):   {string(InstInstalled), string(InstBroken), string(InstRecoveryRequired)},
		string(InstRemoving):   {"", string(InstBroken), string(InstRecoveryRequired)}, // "" 表示记录被删除
		string(InstRolledBack): {string(InstInstalled), string(InstBroken), string(InstRecoveryRequired)},
		string(InstBroken):     {string(InstInstalled), string(InstRecoveryRequired)},
	}
}

// OwnershipTransitions 返回 02 §4.4 的 ownership_status 迁移邻接表。
func OwnershipTransitions() TransitionTable {
	return TransitionTable{
		string(OwnManagedClean):    {string(OwnManagedModified), string(OwnMissing), string(OwnConflict), string(OwnUnmanaged)},
		string(OwnManagedModified): {string(OwnMissing), string(OwnConflict), string(OwnReleased), string(OwnUnmanaged)},
		string(OwnMissing):         {string(OwnConflict), string(OwnUnmanaged)},
		string(OwnConflict):        {string(OwnMissing), string(OwnUnmanaged)},
		string(OwnReleased):        {string(OwnUnmanaged)},
		string(OwnUnmanaged):       {},
	}
}

// newStateKey 表示"从无到有"的初始迁移键。
const newStateKey = "*new"

// NewStateKey 导出初始迁移键。
func NewStateKey() string { return newStateKey }

// Allowed 判断 from -> to 是否在邻接表允许范围内。
func Allowed(t TransitionTable, from, to string) bool {
	tos, ok := t[from]
	if !ok {
		return false
	}
	for _, x := range tos {
		if x == to {
			return true
		}
	}
	return false
}

// CanTransitionOperation 校验 Operation 状态迁移是否合法。
func CanTransitionOperation(from, to OperationStatus) bool {
	return Allowed(OperationTransitions(), string(from), string(to))
}

// CanTransitionInstallation 校验 Installation 状态迁移是否合法。
func CanTransitionInstallation(from, to InstallationStatus) bool {
	return Allowed(InstallationTransitions(), string(from), string(to))
}

// CanTransitionOwnership 校验所有权状态迁移是否合法。
func CanTransitionOwnership(from, to OwnershipStatus) bool {
	return Allowed(OwnershipTransitions(), string(from), string(to))
}
