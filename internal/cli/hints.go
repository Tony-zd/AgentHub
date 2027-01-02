package cli

import (
	"strings"

	"agenthub.dev/agenthub/internal/errors"
)

// hintsFor 在 CLI 层按错误码与 details 生成“下一步建议”（不改领域层错误语义）。
// 安全约束：hint 不得建议用 --yes 绕过信任/漂移等安全校验；不得拼接未脱敏的凭据。
func hintsFor(ae *errors.Error, args []string) []string {
	if ae == nil {
		return nil
	}
	d := ae.Details
	str := func(k string) string {
		if d == nil {
			return ""
		}
		if v, ok := d[k].(string); ok {
			return v
		}
		return ""
	}
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	switch ae.Code {
	case errors.CodeSecurityBlocked:
		policy := str("policy")
		switch policy {
		case "modified_file_protection":
			if len(args) > 0 && args[0] == "remove" {
				add("re-run with --confirm to release user-modified files (kept on disk, unmanaged), or restore them first")
			} else {
				add("review the modified files, then re-run with --confirm (releases modified files, kept on disk) or restore them first")
			}
		case "allow_untrusted_sources":
			if sid := str("source_id"); sid != "" {
				add("agenthub asset source trust " + sid + " trusted")
			} else {
				add("agenthub asset source list  # review sources, then: agenthub asset source trust <id> trusted")
			}
		default:
			if sid := str("source_id"); sid != "" && policy == "" {
				add("agenthub asset source trust " + sid + " trusted")
			}
		}
	case errors.CodeAssetSourceAmbiguous:
		asset := str("asset_id")
		for _, s := range stringSlice(d["sources"]) {
			if asset != "" {
				add("agenthub add " + asset + " --source " + s)
			} else {
				add("re-run with --source " + s)
			}
		}
		if len(out) == 0 {
			add("re-run with --source <source-id> (see 'agenthub asset source list')")
		}
	case errors.CodeEnvUnavailable:
		if a := str("agent"); a != "" && a != "auto" {
			add("agenthub env inspect " + a)
		} else {
			add("agenthub env list")
		}
		if str("workflow_id") != "" {
			add("check that the workflow executor is installed and on PATH")
		}
	case errors.CodeVersionImmutable:
		if aid := str("asset_id"); aid != "" {
			add("bump version in the manifest of " + aid + ", then run 'agenthub asset source sync " + str("source_id") + "'")
		} else {
			add("bump version in the asset manifest, then run 'agenthub asset source sync'")
		}
	case errors.CodeExecuteAuthRequired:
		if dig := str("command_digest"); dig != "" {
			add("re-run the same command adding: --authorize --digest " + dig)
		} else {
			add("run with --dry-run to print the command digest, then re-run with --authorize --digest <digest>")
		}
	case errors.CodeTargetFileLocked:
		add("another operation is writing the same target; see 'agenthub governance check' (write_locks) and retry")
	case errors.CodeRollbackUnavail:
		if aid := str("asset_id"); aid != "" {
			add("agenthub installation info " + aid + "  # lists rollbackable snapshots")
		}
	case errors.CodeRecoveryManual, errors.CodeRecoveryRequired:
		add("agenthub operation recover --dry-run")
		add("agenthub operation list")
	case errors.CodeConfigInvalid:
		if p := str("path"); p != "" {
			add("check config file: " + p)
		}
		if len(args) > 0 && args[0] == "status" {
			add("agenthub init  # initialize a workspace first")
		}
	case errors.CodeDBMigrationFailed:
		add("agenthub workspace restore --from backups/db/<agenthub-backup-*.db>")
	case errors.CodeUsageInvalidArgument:
		if str("arg") == "project" {
			if v := str("value"); v != "" {
				add("agenthub project add " + v + " --type software")
			}
		}
		if str("arg") == "target" && str("value") == "auto" {
			add("agenthub env list  # check which agent platforms are detected")
		}
	}
	return out
}

// stringSlice 把 details 中的列表值（[]string 或 JSON 解码后的 []any）归一为字符串切片。
func stringSlice(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, it := range x {
			if s, ok := it.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}
