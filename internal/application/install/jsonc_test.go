package install

import (
	"encoding/json"
	"testing"
)

func TestStripJSONCAndDecode(t *testing.T) {
	cases := []struct {
		name string
		in   string
	}{
		{
			name: "line-and-block-comments",
			in: `// top comment
{
  /* block
     comment */
  "theme": "dark", // trailing comment
  "mcpServers": {
    "existing": { "command": "node", "args": ["https://example.com/a//b"] },
  },
}`,
		},
		{
			name: "bom-and-trailing-commas",
			in:   "\xEF\xBB\xBF{\n  \"a\": [1, 2, ],\n  \"mcpServers\": {},\n}\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			clean := stripJSONC([]byte(c.in))
			var doc map[string]any
			if err := json.Unmarshal(clean, &doc); err != nil {
				t.Fatalf("unmarshal failed: %v\nclean=%s", err, string(clean))
			}
			if doc["theme"] != nil && doc["theme"] != "dark" {
				t.Errorf("theme = %v", doc["theme"])
			}
			if ms, ok := doc["mcpServers"].(map[string]any); ok {
				if existing, ok := ms["existing"].(map[string]any); ok {
					args, _ := existing["args"].([]any)
					if len(args) == 0 || args[0] != "https://example.com/a//b" {
						t.Errorf("string literal with // must be preserved, args=%v", args)
					}
				}
			}
		})
	}
}

func TestStripJSONCPreservesEscapedQuotes(t *testing.T) {
	in := `{"x": "he said \"// not a comment\"", // real comment
"y": 1}`
	clean := stripJSONC([]byte(in))
	var doc map[string]any
	if err := json.Unmarshal(clean, &doc); err != nil {
		t.Fatalf("unmarshal: %v clean=%s", err, string(clean))
	}
	if doc["x"] != `he said "// not a comment"` || doc["y"] != float64(1) {
		t.Errorf("doc = %v", doc)
	}
}
