package pathnorm

import (
	"runtime"
	"strings"
	"testing"
)

func TestCanonicalBasic(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-specific drive letter tests")
	}
	got, err := Canonical("d:/projects/foo")
	if err != nil {
		t.Fatal(err)
	}
	if got != `D:\projects\foo` {
		t.Errorf("got %q", got)
	}
}

func TestCanonicalUpperDrive(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-specific")
	}
	got, _ := Canonical(`c:\x`)
	if !strings.HasPrefix(got, `C:\`) {
		t.Errorf("drive not uppercased: %q", got)
	}
}

func TestCasefoldUnchangedOnDiskButCompareEqual(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-specific")
	}
	a, _ := Canonical(`D:\Projects\App`)
	b, _ := Canonical(`d:\projects\app`)
	// Casefold 比较键相等
	if !Same(a, b) {
		t.Errorf("expected Same(%q, %q)", a, b)
	}
	// Canonical 本身保留大小写
	if strings.ToLower(a) == a {
		t.Errorf("Canonical should preserve case, got %q", a)
	}
}

func TestContains(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-specific")
	}
	if !Contains(`D:\Projects`, `D:\Projects\App\SKILL.md`) {
		t.Error("expected containment")
	}
	if Contains(`D:\Projects`, `D:\Projects2\x`) {
		t.Error("prefix-only must not count as containment")
	}
	if !Contains(`D:\Projects`, `D:\Projects`) {
		t.Error("root must contain itself")
	}
}

func TestValidateLexical(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-specific")
	}
	cases := []struct {
		p    string
		want bool // true = should fail
	}{
		{`D:\ok\file.md`, false},
		{`D:\bad\file.`, true},
		{`D:\bad\file `, true},
		{`D:\bad\CON`, true},
		{`D:\bad\aux.txt`, true},
		{`D:\ok\COM10`, false}, // COM10 不在保留列表
	}
	for _, c := range cases {
		msg := ValidateLexical(c.p)
		if (msg != "") != c.want {
			t.Errorf("ValidateLexical(%q) = %q, want fail=%v", c.p, msg, c.want)
		}
	}
}

func TestIsLongPath(t *testing.T) {
	if !IsLongPath(`C:\` + strings.Repeat("a", 300)) {
		t.Error("expected long path")
	}
	if IsLongPath(`C:\short`) {
		t.Error("short path misdetected")
	}
}

func TestJoinRejectsEscape(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-specific")
	}
	if _, err := Join(`D:\root`, `..\outside`); err == nil {
		t.Error("expected escape rejection")
	}
	if _, err := Join(`D:\root`, `sub\file`); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestCanonicalEmpty(t *testing.T) {
	if _, err := Canonical("  "); err == nil {
		t.Error("expected error for empty path")
	}
}
