// Package errors 提供 AgentHub 的错误码注册表、警告码注册表与退出码单点映射。
//
// 规范来源：docs/design/08-cli-specification.md §8 / §8.1 与 ADR-011。
// 约束：
//   - 错误码前缀唯一决定退出码，一个错误码只对应一个退出码；
//   - 新增错误码必须同步更新本表与契约测试（TestExitCodeContract）；
//   - main() 统一把 error 映射为进程退出码，禁止在 Cobra RunE 中散落 os.Exit。
package errors

import (
	"fmt"
	"sort"
)

// ExitCode 是进程退出码（08 §6）。
type ExitCode int

const (
	ExitOK          ExitCode = 0
	ExitGeneric     ExitCode = 1
	ExitUsage       ExitCode = 2
	ExitConfig      ExitCode = 3
	ExitSource      ExitCode = 4
	ExitAsset       ExitCode = 5
	ExitInstall     ExitCode = 6
	ExitEnvironment ExitCode = 7
	ExitSecurity    ExitCode = 8
	ExitRecovery    ExitCode = 9
)

// Category 是错误码的类别名（用于输出与文档）。
type Category string

const (
	CatGeneric     Category = "通用"
	CatUsage       Category = "用法"
	CatConfig      Category = "配置"
	CatSource      Category = "来源"
	CatAsset       Category = "资产"
	CatInstall     Category = "安装"
	CatEnvironment Category = "环境"
	CatSecurity    Category = "安全"
	CatRecovery    Category = "恢复"
)

// Code 是稳定的错误码字符串。
type Code string

// 错误码常量：与 08 §8 表格逐条对应。
const (
	CodeUsageInvalidArgument   Code = "USAGE_INVALID_ARGUMENT"
	CodeUsageUnknownCommand    Code = "USAGE_UNKNOWN_COMMAND"
	CodeConfigInvalid          Code = "CONFIG_INVALID"
	CodeConfigSchemaUnsupport  Code = "CONFIG_SCHEMA_UNSUPPORTED"
	CodeDBMigrationFailed      Code = "DB_MIGRATION_FAILED"
	CodeManifestKindInvalid    Code = "MANIFEST_KIND_INVALID"
	CodeOverrideForbidden      Code = "OVERRIDE_FORBIDDEN_FIELD"
	CodeURLContainsCred        Code = "URL_CONTAINS_CREDENTIALS"
	CodeSourceSyncFailed       Code = "SOURCE_SYNC_FAILED"
	CodeSourceUnreachable      Code = "SOURCE_UNREACHABLE"
	CodeAssetSourceAmbiguous   Code = "ASSET_SOURCE_AMBIGUOUS"
	CodeVersionImmutable       Code = "ASSET_VERSION_IMMUTABLE_VIOLATION"
	CodeDependencyUnresolved   Code = "ASSET_DEPENDENCY_UNRESOLVED"
	CodeTargetOwnedByOther     Code = "TARGET_PATH_OWNED_BY_OTHER_INSTALLATION"
	CodePathCasefoldCollision  Code = "PATH_CASEFOLD_COLLISION"
	CodeInstallFailed          Code = "INSTALL_FAILED"
	CodeRollbackFailed         Code = "ROLLBACK_FAILED"
	CodeRollbackUnavail        Code = "ROLLBACK_SNAPSHOT_UNAVAILABLE"
	CodeCrossVolumeUnsupported Code = "CROSS_VOLUME_UNSUPPORTED"
	CodeTargetFileLocked       Code = "TARGET_FILE_LOCKED"
	CodeTargetAccessDenied     Code = "TARGET_ACCESS_DENIED"
	CodeEnvUnavailable         Code = "ENV_UNAVAILABLE"
	CodeAgentVersionUnsupport  Code = "AGENT_VERSION_UNSUPPORTED"
	CodePathEscapeDetected     Code = "PATH_ESCAPE_DETECTED"
	CodePathLongPath           Code = "PATH_UNSUPPORTED_LONG_PATH"
	CodeSecurityBlocked        Code = "SECURITY_BLOCKED"
	CodeExecuteAuthRequired    Code = "EXECUTE_AUTH_REQUIRED"
	CodeRecoveryRequired       Code = "RECOVERY_REQUIRED"
	CodeRecoveryManual         Code = "RECOVERY_MANUAL_REQUIRED"
	CodeOrphanFiles            Code = "ORPHAN_FILES_DETECTED"
	CodeSidecarMissing         Code = "SIDECAR_MISSING"
	CodeGeneric                Code = "GENERIC_ERROR"
)

// Definition 描述一个错误码的元数据。
type Definition struct {
	Code     Code
	Exit     ExitCode
	Category Category
	Template string
	Details  []string
}

// table 是错误码注册表（08 §8 的机器可读形式）。
var table = map[Code]Definition{
	CodeUsageInvalidArgument:   {Code: CodeUsageInvalidArgument, Exit: ExitUsage, Category: CatUsage, Template: "Invalid argument: {arg}", Details: []string{"arg", "value"}},
	CodeUsageUnknownCommand:    {Code: CodeUsageUnknownCommand, Exit: ExitUsage, Category: CatUsage, Template: "Unknown command: {cmd}", Details: []string{"cmd"}},
	CodeConfigInvalid:          {Code: CodeConfigInvalid, Exit: ExitConfig, Category: CatConfig, Template: "Invalid config: {reason}", Details: []string{"path", "reason"}},
	CodeConfigSchemaUnsupport:  {Code: CodeConfigSchemaUnsupport, Exit: ExitConfig, Category: CatConfig, Template: "Unsupported schema_version {version}", Details: []string{"version", "supported"}},
	CodeDBMigrationFailed:      {Code: CodeDBMigrationFailed, Exit: ExitConfig, Category: CatConfig, Template: "Database migration failed at version {version}", Details: []string{"version", "backup_path"}},
	CodeManifestKindInvalid:    {Code: CodeManifestKindInvalid, Exit: ExitConfig, Category: CatConfig, Template: "Manifest kind missing or invalid", Details: []string{"path"}},
	CodeOverrideForbidden:      {Code: CodeOverrideForbidden, Exit: ExitConfig, Category: CatConfig, Template: "Override may not modify field {field}", Details: []string{"field", "project_id"}},
	CodeURLContainsCred:        {Code: CodeURLContainsCred, Exit: ExitSource, Category: CatSource, Template: "URL must not contain credentials", Details: []string{"scrubbed_url"}},
	CodeSourceSyncFailed:       {Code: CodeSourceSyncFailed, Exit: ExitSource, Category: CatSource, Template: "Source sync failed: {reason}", Details: []string{"source_id", "git_error_category"}},
	CodeSourceUnreachable:      {Code: CodeSourceUnreachable, Exit: ExitSource, Category: CatSource, Template: "Source unreachable: {host}", Details: []string{"source_id", "host"}},
	CodeAssetSourceAmbiguous:   {Code: CodeAssetSourceAmbiguous, Exit: ExitAsset, Category: CatAsset, Template: "Asset ID exists in multiple sources", Details: []string{"asset_id", "sources"}},
	CodeVersionImmutable:       {Code: CodeVersionImmutable, Exit: ExitAsset, Category: CatAsset, Template: "Version {version} already bound to a different revision", Details: []string{"asset_id", "version", "revisions"}},
	CodeDependencyUnresolved:   {Code: CodeDependencyUnresolved, Exit: ExitAsset, Category: CatAsset, Template: "Dependency unresolved: {dep_id}", Details: []string{"asset_id", "dep_id", "constraint"}},
	CodeTargetOwnedByOther:     {Code: CodeTargetOwnedByOther, Exit: ExitAsset, Category: CatAsset, Template: "Target path owned by another installation", Details: []string{"target_path", "owner_installation_id"}},
	CodePathCasefoldCollision:  {Code: CodePathCasefoldCollision, Exit: ExitAsset, Category: CatAsset, Template: "Paths collide case-insensitively", Details: []string{"paths"}},
	CodeInstallFailed:          {Code: CodeInstallFailed, Exit: ExitInstall, Category: CatInstall, Template: "Install failed: {reason}", Details: []string{"operation_id", "step"}},
	CodeRollbackFailed:         {Code: CodeRollbackFailed, Exit: ExitInstall, Category: CatInstall, Template: "Rollback failed: {reason}", Details: []string{"operation_id", "backup_ref"}},
	CodeRollbackUnavail:        {Code: CodeRollbackUnavail, Exit: ExitInstall, Category: CatInstall, Template: "Snapshot unavailable for rollback", Details: []string{"asset_id", "target_version", "available"}},
	CodeCrossVolumeUnsupported: {Code: CodeCrossVolumeUnsupported, Exit: ExitInstall, Category: CatInstall, Template: "Cross-volume staging is not allowed", Details: []string{"staging_path", "target_path"}},
	CodeTargetFileLocked:       {Code: CodeTargetFileLocked, Exit: ExitInstall, Category: CatInstall, Template: "Target file is locked by another process", Details: []string{"target_path", "pid"}},
	CodeTargetAccessDenied:     {Code: CodeTargetAccessDenied, Exit: ExitInstall, Category: CatInstall, Template: "Access denied: {target_path}", Details: []string{"target_path"}},
	CodeEnvUnavailable:         {Code: CodeEnvUnavailable, Exit: ExitEnvironment, Category: CatEnvironment, Template: "Agent environment unavailable: {agent}", Details: []string{"agent", "checked_paths"}},
	CodeAgentVersionUnsupport:  {Code: CodeAgentVersionUnsupport, Exit: ExitEnvironment, Category: CatEnvironment, Template: "Agent version unsupported: {version}", Details: []string{"agent", "detected", "supported"}},
	CodePathEscapeDetected:     {Code: CodePathEscapeDetected, Exit: ExitSecurity, Category: CatSecurity, Template: "Path escapes allowed root", Details: []string{"target_path", "allowed_root"}},
	CodePathLongPath:           {Code: CodePathLongPath, Exit: ExitSecurity, Category: CatSecurity, Template: "Long path unsupported", Details: []string{"target_path"}},
	CodeSecurityBlocked:        {Code: CodeSecurityBlocked, Exit: ExitSecurity, Category: CatSecurity, Template: "Blocked by security policy: {policy}", Details: []string{"policy", "source_id"}},
	CodeExecuteAuthRequired:    {Code: CodeExecuteAuthRequired, Exit: ExitSecurity, Category: CatSecurity, Template: "Execute authorization required", Details: []string{"operation_id", "command_digest"}},
	CodeRecoveryRequired:       {Code: CodeRecoveryRequired, Exit: ExitRecovery, Category: CatRecovery, Template: "Unfinished operation requires recovery", Details: []string{"operation_id", "journal_path"}},
	CodeRecoveryManual:         {Code: CodeRecoveryManual, Exit: ExitRecovery, Category: CatRecovery, Template: "Recovery requires manual confirmation", Details: []string{"operation_id", "reason"}},
	CodeOrphanFiles:            {Code: CodeOrphanFiles, Exit: ExitRecovery, Category: CatRecovery, Template: "Orphan files detected without installation record", Details: []string{"paths", "operation_id"}},
	CodeSidecarMissing:         {Code: CodeSidecarMissing, Exit: ExitRecovery, Category: CatRecovery, Template: "Installation sidecar file missing", Details: []string{"installation_id", "expected_path"}},
	CodeGeneric:                {Code: CodeGeneric, Exit: ExitGeneric, Category: CatGeneric, Template: "{message}", Details: []string{"cause"}},
}

// Lookup 返回错误码定义；未登记的码返回 GENERIC_ERROR 并标记 unknown。
func Lookup(c Code) (Definition, bool) {
	d, ok := table[c]
	if !ok {
		return table[CodeGeneric], false
	}
	return d, true
}

// ExitCodeFor 返回错误码对应的退出码；未登记时返回 ExitGeneric。
func ExitCodeFor(c Code) ExitCode {
	if d, ok := table[c]; ok {
		return d.Exit
	}
	return ExitGeneric
}

// All 返回按字典序排序的全部错误码定义（供文档与契约测试使用）。
func All() []Definition {
	out := make([]Definition, 0, len(table))
	for _, d := range table {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}

// Count 返回错误码数量。
func Count() int { return len(table) }

// 警告码（08 §8.1）：不改变退出码，写入 JSON envelope 的 warnings[]。
type WarningCode string

const (
	WarnSourceTrustUnknown WarningCode = "SOURCE_TRUST_UNKNOWN"
	WarnSidecarMissing     WarningCode = "SIDECAR_MISSING"
	WarnDBDegraded         WarningCode = "DB_DEGRADED"
	WarnAssetVersionLegacy WarningCode = "ASSET_VERSION_LEGACY"
)

// Warning 是带结构化字段的警告。
type Warning struct {
	Code    WarningCode    `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

// WarningCodes 返回全部警告码（供契约测试使用）。
func WarningCodes() []WarningCode {
	return []WarningCode{WarnSourceTrustUnknown, WarnSidecarMissing, WarnDBDegraded, WarnAssetVersionLegacy}
}

// IsRegisteredWarning 判断警告码是否已登记。
func IsRegisteredWarning(w WarningCode) bool {
	for _, x := range WarningCodes() {
		if x == w {
			return true
		}
	}
	return false
}

// Error 是 AgentHub 的结构化错误：携带错误码、消息模板渲染结果与 details。
type Error struct {
	Code    Code           `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
	// Hints 是面向用户的下一步建议（由 CLI 层按错误码与 details 生成，不进入领域层逻辑）。
	Hints []string `json:"hints,omitempty"`
	cause error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Message)
	}
	return string(e.Code)
}

func (e *Error) Unwrap() error { return e.cause }

// ExitCode 返回该错误对应的退出码。
func (e *Error) ExitCode() ExitCode {
	if e == nil {
		return ExitOK
	}
	return ExitCodeFor(e.Code)
}

// New 构造一个使用错误码默认模板的结构化错误。
func New(code Code, details map[string]any) *Error {
	d, _ := Lookup(code)
	return &Error{Code: code, Message: renderTemplate(d.Template, details), Details: details}
}

// Newf 构造一个使用自定义消息的结构化错误（仍保留错误码语义）。
func Newf(code Code, details map[string]any, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Details: details}
}

// Wrap 构造一个包装底层错误的错误（保留错误码，cause 供 stderr 诊断）。
func Wrap(code Code, details map[string]any, cause error) *Error {
	e := New(code, details)
	e.cause = cause
	return e
}

// From 从 error 提取结构化错误；非结构化错误归为 GENERIC_ERROR。
func From(err error) *Error {
	if err == nil {
		return nil
	}
	if ae, ok := err.(*Error); ok {
		return ae
	}
	return Wrap(CodeGeneric, map[string]any{"cause": err.Error()}, err)
}

// renderTemplate 把 "{key}" 占位符替换为 details[key] 的字符串形式。
func renderTemplate(tpl string, details map[string]any) string {
	out := tpl
	// 固定按已知键替换即可，无需通用解析器；模板中占位符均为 details 的键。
	for k, v := range details {
		out = replacePlaceholder(out, "{"+k+"}", fmt.Sprintf("%v", v))
	}
	return out
}

func replacePlaceholder(s, ph, val string) string {
	res := make([]rune, 0, len(s))
	rs := []rune(s)
	rs2 := []rune(ph)
	i := 0
	for i < len(rs) {
		if i+len(rs2) <= len(rs) && string(rs[i:i+len(rs2)]) == ph {
			res = append(res, []rune(val)...)
			i += len(rs2)
			continue
		}
		res = append(res, rs[i])
		i++
	}
	return string(res)
}
