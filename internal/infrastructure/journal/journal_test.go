package journal

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAppendAndRead(t *testing.T) {
	dir := t.TempDir()
	j, err := Open(dir, "op-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Append(Entry{Step: "plan", StateBefore: "", StateAfter: "planned"}); err != nil {
		t.Fatal(err)
	}
	if err := j.Append(Entry{Step: "apply", StateAfter: "applied", IdemKey: "k1"}); err != nil {
		t.Fatal(err)
	}
	j.Close()

	entries, err := Read(dir, "op-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
	if entries[0].Seq != 1 || entries[1].Seq != 2 {
		t.Errorf("seq = %d,%d", entries[0].Seq, entries[1].Seq)
	}
	if LastState(entries) != "applied" {
		t.Errorf("last = %q", LastState(entries))
	}
	if !HasExecuted(entries, "k1") {
		t.Error("IdemKey not detected")
	}
	if HasExecuted(entries, "k2") {
		t.Error("unknown key falsely detected")
	}
}

func TestTornLineIgnored(t *testing.T) {
	dir := t.TempDir()
	// 模拟崩溃：写了一半的坏行
	p := filepath.Join(dir, "op-2.jsonl")
	os.WriteFile(p, []byte(`{"seq":1,"step":"plan","state_after":"planned"}`+"\n"+`{"seq":2,"step":"apply","sta`), 0o644)
	entries, err := Read(dir, "op-2")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1 (torn line ignored)", len(entries))
	}
}

func TestIdemKeyDeterministic(t *testing.T) {
	a := IdemKey("op", `D:\a\b`, "h1")
	b := IdemKey("op", `D:\a\b`, "h1")
	if a != b {
		t.Error("idem key must be deterministic")
	}
	c := IdemKey("op", `D:\a\b`, "")
	d := IdemKey("op", `D:\a\b`, "absent")
	if c != d {
		t.Error("empty expected hash must equal 'absent'")
	}
}

func TestList(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{"a", "b"} {
		j, _ := Open(dir, id)
		j.Append(Entry{Step: "plan", StateAfter: "planned"})
		j.Close()
	}
	names, err := List(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 2 {
		t.Errorf("list = %v", names)
	}
}
