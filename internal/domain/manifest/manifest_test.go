package manifest

import (
	"os"
	"path/filepath"
	"testing"
)

const goodManifest = `schema_version: 1
kind: asset
id: ai-coding-quality-acceptance
name: AI Coding Quality Acceptance
version: 1.0.0
type: skill
description: Multi-dimensional quality acceptance.
tags:
  - coding
  - quality
entrypoints:
  skill: SKILL.md
license: MIT
`

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestParseAndValidateGood(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"agenthub.yaml": goodManifest,
		"SKILL.md":      "# skill\n",
	})
	m, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	warnings, err := m.Validate(dir)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("unexpected warnings: %v", warnings)
	}
	if m.ID != "ai-coding-quality-acceptance" || m.Type != "skill" {
		t.Errorf("unexpected manifest: %+v", m)
	}
}

func TestKindInvalid(t *testing.T) {
	// kind 缺失且无 id → MANIFEST_KIND_INVALID
	_, err := Parse([]byte("schema_version: 1\nname: x\nversion: 1.0.0\ntype: skill\n"), "x/agenthub.yaml")
	if err == nil {
		t.Fatal("expected kind invalid error")
	}
	// 项目声明 kind: project 在 manifest 解析器中同样被拒
	_, err = Parse([]byte("schema_version: 1\nkind: project\nproject:\n  id: x\n"), "p/agenthub.yaml")
	if err == nil {
		t.Fatal("expected kind invalid for project kind")
	}
}

func TestLegacyCompatibility(t *testing.T) {
	// 无 kind 但有 id 且无 project → 推断 asset 并 warning
	m, err := Parse([]byte("schema_version: 1\nid: legacy-skill\nname: Legacy\nversion: 1.0.0\ntype: skill\ndescription: x\n"), "p/agenthub.yaml")
	if err != nil {
		t.Fatalf("legacy manifest rejected: %v", err)
	}
	if !m.Legacy {
		t.Error("expected Legacy=true")
	}
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"SKILL.md": "x"})
	warnings, err := m.Validate(dir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range warnings {
		if contains(w, "kind") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected kind legacy warning, got %v", warnings)
	}
}

func TestValidateErrors(t *testing.T) {
	cases := []struct {
		name string
		mod  func(m *Manifest)
	}{
		{"bad id", func(m *Manifest) { m.ID = "Bad_ID" }},
		{"bad version", func(m *Manifest) { m.Version = "1.0" }},
		{"missing type", func(m *Manifest) { m.Type = "" }},
		{"missing name", func(m *Manifest) { m.Name = "" }},
		{"schema version", func(m *Manifest) { m.SchemaVersion = 2 }},
		{"entry escape", func(m *Manifest) { m.Entrypoints = map[string]string{"skill": "../../etc/passwd"} }},
	}
	for _, c := range cases {
		dir := t.TempDir()
		writeTree(t, dir, map[string]string{"SKILL.md": "x"})
		m, _ := Parse([]byte(goodManifest), "agenthub.yaml")
		c.mod(m)
		if _, err := m.Validate(dir); err == nil {
			t.Errorf("%s: expected error", c.name)
		}
	}
}

func TestUnknownFieldWarning(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"agenthub.yaml": goodManifest + "weird_field: 1\n",
		"SKILL.md":      "# x\n",
	})
	m, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	warnings, err := m.Validate(dir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range warnings {
		if contains(w, "weird_field") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected unknown field warning, got %v", warnings)
	}
}

func TestContentHashStableAndOrderIndependent(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"agenthub.yaml": goodManifest, "SKILL.md": "# x\n", "refs/a.md": "a"})
	h1, err := ContentHash(dir)
	if err != nil {
		t.Fatal(err)
	}
	h2, err := ContentHash(dir)
	if err != nil {
		t.Fatal(err)
	}
	if h1 != h2 {
		t.Errorf("hash not stable: %s vs %s", h1, h2)
	}
	if len(h1) != 64 {
		t.Errorf("hash length = %d", len(h1))
	}
	// 修改文件内容 → 哈希变化
	os.WriteFile(filepath.Join(dir, "refs/a.md"), []byte("a2"), 0o644)
	h3, _ := ContentHash(dir)
	if h3 == h1 {
		t.Error("hash must change on content change")
	}
}

func TestContentHashCRLFvsLF(t *testing.T) {
	d1 := t.TempDir()
	d2 := t.TempDir()
	writeTree(t, d1, map[string]string{"agenthub.yaml": goodManifest, "SKILL.md": "line\n"})
	writeTree(t, d2, map[string]string{"agenthub.yaml": goodManifest, "SKILL.md": "line\r\n"})
	h1, _ := ContentHash(d1)
	h2, _ := ContentHash(d2)
	if h1 == h2 {
		t.Error("CRLF and LF must produce different hashes (raw bytes, no normalization)")
	}
}

func TestContentHashExcludesGitAndNodeModules(t *testing.T) {
	d1 := t.TempDir()
	d2 := t.TempDir()
	writeTree(t, d1, map[string]string{"agenthub.yaml": goodManifest, "SKILL.md": "x"})
	writeTree(t, d2, map[string]string{
		"agenthub.yaml": goodManifest, "SKILL.md": "x",
		".git/config": "git", "node_modules/x.js": "js",
	})
	h1, _ := ContentHash(d1)
	h2, _ := ContentHash(d2)
	if h1 != h2 {
		t.Error("ignored dirs must not affect content hash")
	}
}

func TestScanDiscoveryRules(t *testing.T) {
	root := t.TempDir()
	// 两个合法资产
	writeTree(t, root, map[string]string{
		"skills/skill-a/agenthub.yaml": goodManifest,
		"skills/skill-a/SKILL.md":      "# a\n",
		"skills/skill-b/agenthub.yaml": replaceID(goodManifest, "skill-b"),
		"skills/skill-b/SKILL.md":      "# b\n",
		// kind: project 跳过
		"proj/agenthub.yaml": "schema_version: 1\nkind: project\nproject:\n  id: p\n",
		// 一个坏的 manifest
		"skills/bad/agenthub.yaml": "schema_version: 1\nkind: asset\nid: X\nname: bad\nversion: 1.0.0\ntype: skill\ndescription: bad\n",
		// 忽略目录里的 manifest 不应被扫描
		"node_modules/dep/agenthub.yaml": goodManifest,
	})
	res, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Assets) != 2 {
		t.Errorf("assets = %d, want 2: %+v", len(res.Assets), res.Assets)
	}
	if len(res.Invalid) != 1 {
		t.Errorf("invalid = %d, want 1 (bad manifest)", len(res.Invalid))
	}
	if len(res.SkippedProject) != 1 {
		t.Errorf("skipped project = %d, want 1", len(res.SkippedProject))
	}
}

func replaceID(manifest, id string) string {
	// 直接替换 manifest 中的 id 行
	out := ""
	for _, line := range splitLines(manifest) {
		if len(line) > 3 && line[:3] == "id:" {
			out += "id: " + id + "\n"
		} else {
			out += line + "\n"
		}
	}
	return out
}

func splitLines(s string) []string {
	var lines []string
	cur := ""
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			lines = append(lines, cur)
			cur = ""
		} else {
			cur += string(s[i])
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
