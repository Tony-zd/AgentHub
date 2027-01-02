package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestConfirmDecision(t *testing.T) {
	cases := []struct {
		name        string
		input       string
		interactive bool
		jsonMode    bool
		yes         bool
		want        bool
	}{
		{"yes flag bypasses prompt only", "", false, false, true, true},
		{"non-interactive rejects even with input", "y\n", false, false, false, false},
		{"json mode never prompts", "y\n", true, true, false, false},
		{"interactive y", "y\n", true, false, false, true},
		{"interactive yes", "YES\n", true, false, false, true},
		{"interactive n", "n\n", true, false, false, false},
		{"interactive empty answer", "\n", true, false, false, false},
		{"interactive EOF", "", true, false, false, false},
		{"interactive garbage", "maybe\n", true, false, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			var in *strings.Reader
			if c.input == "" {
				in = strings.NewReader("")
			} else {
				in = strings.NewReader(c.input)
			}
			got := confirmDecision(in, c.interactive, c.jsonMode, c.yes, &out, "Proceed?")
			if got != c.want {
				t.Errorf("confirmDecision = %v, want %v", got, c.want)
			}
			if c.interactive && !c.jsonMode && !c.yes && !strings.Contains(out.String(), "Proceed?") {
				t.Errorf("prompt not printed: %q", out.String())
			}
			if c.jsonMode && out.Len() != 0 {
				t.Errorf("json mode must not write prompt: %q", out.String())
			}
		})
	}
}

func TestDeriveSourceID(t *testing.T) {
	cases := map[string]string{
		"https://github.com/you/personal-ai-assets.git": "personal-ai-assets",
		"file:///C:/tmp/Repo_URL.git":                   "repo_url",
		"git@github.com:you/My Skills.git":              "my-skills",
	}
	for in, want := range cases {
		if got := deriveSourceID(in); got != want {
			t.Errorf("deriveSourceID(%q) = %q, want %q", in, got, want)
		}
	}
}
