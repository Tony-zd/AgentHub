// Package urlscrub 实现 URL 凭据红线：入口拒绝 userinfo、全通道脱敏、审计哈希。
//
// 规范来源：docs/design/05-asset-source-spec.md §8、10-security-and-governance.md §5。
package urlscrub

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
)

// sensitiveQueryKeys 是需要在 query 中抹去值的敏感键（小写比较）。
var sensitiveQueryKeys = map[string]bool{
	"token": true, "access_token": true, "key": true, "api_key": true,
	"secret": true, "password": true, "passwd": true, "pwd": true,
	"auth": true, "authorization": true, "sig": true, "signature": true,
	"credential": true, "private_token": true, "oauth_token": true,
}

// HasCredentials 判断 URL 是否携带凭据（userinfo 或敏感 query）。
func HasCredentials(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		// 解析失败时做保守判断：只要含 `@` 且形似 userinfo 就认为有凭据
		return strings.Contains(raw, "@")
	}
	if u.User != nil {
		return true
	}
	for k := range u.Query() {
		if sensitiveQueryKeys[strings.ToLower(k)] {
			return true
		}
	}
	return false
}

// Scrub 返回脱敏后的 URL：保留 scheme/host/path，抹去 userinfo 与敏感 query 键。
// 若解析失败，返回一个不含任何 `@` 前缀信息的占位字符串。
func Scrub(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "<unparsable-url>"
	}
	// 拷贝一份再改，避免修改调用方数据
	cp := *u
	cp.User = nil
	if q := cp.Query(); len(q) > 0 {
		for k := range q {
			if sensitiveQueryKeys[strings.ToLower(k)] {
				q.Set(k, "REDACTED")
			}
		}
		cp.RawQuery = q.Encode()
	}
	return cp.String()
}

// Hash 返回脱敏后 URL 的 sha256（十六进制），用于审计记录。
func Hash(raw string) string {
	h := sha256.Sum256([]byte(Scrub(raw)))
	return hex.EncodeToString(h[:])
}

// ValidateNoCredential 在入口拒绝带凭据的 URL（source add 等写入口）。
// 通过返回 nil；失败返回错误（调用方映射为 URL_CONTAINS_CREDENTIALS，退出码 4）。
func ValidateNoCredential(raw string) error {
	if HasCredentials(raw) {
		return fmt.Errorf("URL contains credentials; use Git Credential Manager instead (scrubbed: %s)", Scrub(raw))
	}
	return nil
}

// ScrubMessage 对任意字符串做兜底脱敏：把形如 scheme://user:pass@host 的片段替换掉。
// 用于 stderr / 日志全通道。
func ScrubMessage(msg string) string {
	if !strings.Contains(msg, "@") || !strings.Contains(msg, "://") {
		return msg
	}
	var b strings.Builder
	i := 0
	for i < len(msg) {
		idx := strings.Index(msg[i:], "://")
		if idx < 0 {
			b.WriteString(msg[i:])
			break
		}
		schemeEnd := i + idx
		// 找 scheme 起点
		start := schemeEnd
		for start > i && (isSchemeChar(msg[start-1])) {
			start--
		}
		b.WriteString(msg[i:start])
		// 找 authority 结束
		rest := msg[schemeEnd+3:]
		end := len(rest)
		if j := strings.IndexAny(rest, "/?# \t\r\n"); j >= 0 {
			end = j
		}
		authority := rest[:end]
		if at := strings.LastIndex(authority, "@"); at >= 0 {
			authority = "REDACTED@" + authority[at+1:]
		}
		b.WriteString("://")
		b.WriteString(authority)
		i = schemeEnd + 3 + end
	}
	return b.String()
}

func isSchemeChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '+' || c == '-' || c == '.'
}
