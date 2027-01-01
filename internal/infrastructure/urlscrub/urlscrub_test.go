package urlscrub

import (
	"strings"
	"testing"
)

func TestHasCredentials(t *testing.T) {
	cases := []struct {
		url  string
		want bool
	}{
		{"https://github.com/Tony-zd/personal-ai-assets.git", false},
		{"https://github.com:443/org/repo.git", false}, // 冒号不是凭据
		{"https://ghp_xxx@github.com/org/repo.git", true},
		{"https://user:pass@github.com/org/repo.git", true},
		{"https://github.com/org/repo.git?access_token=abc", true},
		{"https://github.com/org/repo.git?ref=main", false},
	}
	for _, c := range cases {
		if got := HasCredentials(c.url); got != c.want {
			t.Errorf("HasCredentials(%q) = %v, want %v", c.url, got, c.want)
		}
	}
}

func TestScrubRemovesUserinfo(t *testing.T) {
	out := Scrub("https://ghp_secret@github.com/org/repo.git")
	if strings.Contains(out, "ghp_secret") || strings.Contains(out, "@") {
		t.Errorf("userinfo leaked: %q", out)
	}
	if !strings.Contains(out, "github.com/org/repo.git") {
		t.Errorf("host/path lost: %q", out)
	}
}

func TestScrubRemovesSensitiveQuery(t *testing.T) {
	out := Scrub("https://github.com/org/repo.git?access_token=abc&ref=main")
	if strings.Contains(out, "abc") {
		t.Errorf("token leaked: %q", out)
	}
	if !strings.Contains(out, "ref=main") {
		t.Errorf("non-sensitive query lost: %q", out)
	}
}

func TestValidateNoCredential(t *testing.T) {
	if err := ValidateNoCredential("https://github.com/org/repo.git"); err != nil {
		t.Errorf("clean url rejected: %v", err)
	}
	if err := ValidateNoCredential("https://ghp_xxx@github.com/org/repo.git"); err == nil {
		t.Error("credential url accepted")
	}
	// 报错信息本身也必须脱敏
	err := ValidateNoCredential("https://ghp_xxx@github.com/org/repo.git")
	if strings.Contains(err.Error(), "ghp_xxx") {
		t.Errorf("error leaks token: %v", err)
	}
}

func TestHashStableAndScrubbed(t *testing.T) {
	a := Hash("https://ghp_aaa@github.com/org/repo.git")
	b := Hash("https://ghp_bbb@github.com/org/repo.git")
	if a != b {
		t.Error("hash must be computed on scrubbed URL (different tokens, same repo)")
	}
	if len(a) != 64 {
		t.Errorf("hash length = %d", len(a))
	}
}

func TestScrubMessage(t *testing.T) {
	msg := "fatal: unable to access 'https://ghp_xxx@github.com/org/repo.git/': Could not resolve host"
	out := ScrubMessage(msg)
	if strings.Contains(out, "ghp_xxx") {
		t.Errorf("token leaked in message: %q", out)
	}
	if !strings.Contains(out, "github.com") {
		t.Errorf("host lost: %q", out)
	}
}
