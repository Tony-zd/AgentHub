package domain

import (
	"testing"
)

func TestAllEnumsComplete(t *testing.T) {
	// 02 §4.1 枚举字段 12 行
	if got := len(AllEnums()); got != 12 {
		t.Fatalf("enum field count = %d, want 12", got)
	}
	for _, f := range AllEnums() {
		if f.Name == "" || len(f.Values) == 0 {
			t.Errorf("invalid enum field: %+v", f)
		}
		seen := map[string]bool{}
		for _, v := range f.Values {
			if seen[v] {
				t.Errorf("duplicate value %q in %s", v, f.Name)
			}
			seen[v] = true
		}
	}
}

func TestOperationStatusSemantics(t *testing.T) {
	// 02 §4.1 注：终态 = committed / rolled_back / failed / cancelled；恢复终态 = recovery_required
	terminal := []OperationStatus{OpCommitted, OpRolledBack, OpFailed, OpCancelled}
	for _, s := range terminal {
		if !s.IsTerminal() {
			t.Errorf("%s should be terminal", s)
		}
		if s.IsOpen() {
			t.Errorf("%s should not be open", s)
		}
	}
	if !OpRecoveryRequired.IsRecoveryTerminal() || !OpRecoveryRequired.IsOpen() == false {
		t.Error("recovery_required must be a recovery terminal")
	}
	if !OpPlanned.IsOpen() || !OpStaged.IsOpen() {
		t.Error("planned/staged must be open")
	}
}

func TestOperationTransitions(t *testing.T) {
	// 02 §4.2 的关键边
	cases := []struct {
		from, to OperationStatus
		want     bool
	}{
		{OpPlanned, OpBackedUp, true},
		{OpBackedUp, OpStaged, true},
		{OpStaged, OpApplied, true},
		{OpApplied, OpCommitted, true},
		{OpApplied, OpRollingBack, true},
		{OpRollingBack, OpRolledBack, true},
		{OpRollingBack, OpRecoveryRequired, true},
		{OpApplied, OpRecoveryRequired, true},
		{OpCommitted, OpRecoveryRequired, true},
		{OpPlanned, OpCancelled, true},
		// 非法边
		{OpCommitted, OpApplied, false},
		{OpRolledBack, OpCommitted, false},
		{OpRecoveryRequired, OpCommitted, false}, // 恢复终态不可自动流转
		{OpFailed, OpCommitted, false},
	}
	for _, c := range cases {
		if got := CanTransitionOperation(c.from, c.to); got != c.want {
			t.Errorf("operation %s -> %s = %v, want %v", c.from, c.to, got, c.want)
		}
	}
}

func TestInstallationTransitions(t *testing.T) {
	cases := []struct {
		from, to InstallationStatus
		want     bool
	}{
		{InstInstalled, InstUpdating, true},
		{InstInstalled, InstRemoving, true},
		{InstInstalled, InstRolledBack, true},
		{InstRolledBack, InstInstalled, true},
		{InstInstalled, InstBroken, true},
		{InstUpdating, InstInstalled, true},
		// 非法
		{InstBroken, InstRemoving, false},
	}
	for _, c := range cases {
		if got := CanTransitionInstallation(c.from, c.to); got != c.want {
			t.Errorf("installation %s -> %s = %v, want %v", c.from, c.to, got, c.want)
		}
	}
}

func TestOwnershipTransitions(t *testing.T) {
	cases := []struct {
		from, to OwnershipStatus
		want     bool
	}{
		{OwnManagedClean, OwnManagedModified, true},
		{OwnManagedClean, OwnMissing, true},
		{OwnManagedModified, OwnReleased, true},
		{OwnManagedClean, OwnReleased, false}, // 未修改的文件不走 released
		{OwnUnmanaged, OwnManagedClean, false},
		{OwnReleased, OwnUnmanaged, true},
	}
	for _, c := range cases {
		if got := CanTransitionOwnership(c.from, c.to); got != c.want {
			t.Errorf("ownership %s -> %s = %v, want %v", c.from, c.to, got, c.want)
		}
	}
}

func TestActiveInstallationStatuses(t *testing.T) {
	// 09 §3 部分唯一索引过滤条件：installed/updating/removing/recovery_required
	for _, s := range []InstallationStatus{InstInstalled, InstUpdating, InstRemoving, InstRecoveryRequired} {
		if !s.IsActive() {
			t.Errorf("%s should be active", s)
		}
	}
	for _, s := range []InstallationStatus{InstRolledBack, InstBroken} {
		if s.IsActive() {
			t.Errorf("%s should not be active", s)
		}
	}
}
