package errors

import (
	"testing"
)

func TestTableMatchesDesign(t *testing.T) {
	// 08 §8 错误码表共 32 条（含末尾 GENERIC_ERROR），核对数量与全部定义完整。
	if Count() != 32 {
		t.Fatalf("error code count = %d, want 32 (08 §8)", Count())
	}
	for _, d := range All() {
		if d.Code == "" || d.Exit == 0 || d.Category == "" || d.Template == "" {
			t.Errorf("incomplete definition: %+v", d)
		}
	}
}

func TestExitCodeContract(t *testing.T) {
	// 每个错误码的退出码必须与设计文档一致（前缀 → 退出码）。
	want := map[Code]ExitCode{
		CodeUsageInvalidArgument:   ExitUsage,
		CodeUsageUnknownCommand:    ExitUsage,
		CodeConfigInvalid:          ExitConfig,
		CodeConfigSchemaUnsupport:  ExitConfig,
		CodeDBMigrationFailed:      ExitConfig,
		CodeManifestKindInvalid:    ExitConfig,
		CodeOverrideForbidden:      ExitConfig,
		CodeURLContainsCred:        ExitSource,
		CodeSourceSyncFailed:       ExitSource,
		CodeSourceUnreachable:      ExitSource,
		CodeAssetSourceAmbiguous:   ExitAsset,
		CodeVersionImmutable:       ExitAsset,
		CodeDependencyUnresolved:   ExitAsset,
		CodeTargetOwnedByOther:     ExitAsset,
		CodePathCasefoldCollision:  ExitAsset,
		CodeInstallFailed:          ExitInstall,
		CodeRollbackFailed:         ExitInstall,
		CodeRollbackUnavail:        ExitInstall,
		CodeCrossVolumeUnsupported: ExitInstall,
		CodeTargetFileLocked:       ExitInstall,
		CodeTargetAccessDenied:     ExitInstall,
		CodeEnvUnavailable:         ExitEnvironment,
		CodeAgentVersionUnsupport:  ExitEnvironment,
		CodePathEscapeDetected:     ExitSecurity,
		CodePathLongPath:           ExitSecurity,
		CodeSecurityBlocked:        ExitSecurity,
		CodeExecuteAuthRequired:    ExitSecurity,
		CodeRecoveryRequired:       ExitRecovery,
		CodeRecoveryManual:         ExitRecovery,
		CodeOrphanFiles:            ExitRecovery,
		CodeSidecarMissing:         ExitRecovery,
		CodeGeneric:                ExitGeneric,
	}
	for code, exit := range want {
		if got := ExitCodeFor(code); got != exit {
			t.Errorf("%s exit = %d, want %d", code, got, exit)
		}
		if _, ok := Lookup(code); !ok {
			t.Errorf("%s not registered", code)
		}
	}
	// 表内不得存在未覆盖的错误码
	if len(want) != Count() {
		t.Errorf("contract map size %d != table size %d", len(want), Count())
	}
}

func TestNewRendersTemplate(t *testing.T) {
	e := New(CodeAssetSourceAmbiguous, map[string]any{
		"asset_id": "example-skill",
		"sources":  []string{"a", "b"},
	})
	if e.Code != CodeAssetSourceAmbiguous {
		t.Errorf("code = %s", e.Code)
	}
	if e.Message != "Asset ID exists in multiple sources" {
		t.Errorf("message = %q", e.Message)
	}
	if e.ExitCode() != ExitAsset {
		t.Errorf("exit = %d", e.ExitCode())
	}
}

func TestFromNonStructured(t *testing.T) {
	raw := errString("boom")
	ae := From(raw)
	if ae.Code != CodeGeneric {
		t.Errorf("code = %s, want GENERIC_ERROR", ae.Code)
	}
	if ae.ExitCode() != ExitGeneric {
		t.Errorf("exit = %d", ae.ExitCode())
	}
}

func TestWarningCodesRegistered(t *testing.T) {
	codes := WarningCodes()
	if len(codes) != 4 {
		t.Fatalf("warning code count = %d, want 4", len(codes))
	}
	for _, c := range codes {
		if !IsRegisteredWarning(c) {
			t.Errorf("warning %s not registered", c)
		}
	}
}

type errString string

func (e errString) Error() string { return string(e) }
