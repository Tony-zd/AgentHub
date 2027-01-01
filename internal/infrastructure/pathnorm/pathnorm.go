// Package pathnorm 提供全项目唯一的路径规范化实现。
//
// 规范来源：docs/design/04-workspace-project-config-spec.md §7。
// 约束：所有模块必须调用本包的 Canonical，禁止各写一版；比较键使用 Casefold 后的形式。
package pathnorm

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
)

// reservedDeviceNames 是 Windows 保留设备名（06 §9 词法边界）。
var reservedDeviceNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// Canonical 按 04 §7 的 8 步算法规范化路径。
//
//  1. 转为绝对路径（相对路径以当前工作目录为基准）。
//  2. 驱动器字母统一为大写。
//  3. 分隔符统一为 `\`。
//  4. 折叠 `.` 与重复分隔符；解析 `..` 并在越界时拒绝。
//  5. 不解析 8.3 短名；不折叠大小写（保留磁盘真实大小写）。
//  6. 不解析重解析点/junction 的真实目标（由 ResolveLinks 显式请求）。
//  7. 长路径保留原样，不改写 `\\?\` 前缀。
//  8. 返回规范化结果；比较时请用 Casefold(Canonical(p))。
func Canonical(p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", fmt.Errorf("pathnorm: empty path")
	}
	// 1. 绝对路径
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("pathnorm: abs %q: %w", p, err)
	}
	// 3. 统一分隔符（Windows 下 filepath 已用 `\`，此处统一处理跨平台输入）
	abs = strings.ReplaceAll(abs, "/", string(filepath.Separator))
	// 4. 折叠 . 与 ..，越界拒绝
	abs = filepath.Clean(abs)
	// 2. 驱动器字母大写
	abs = upperDrive(abs)

	// 4 的越界检查：Clean 后若以 `..` 开头说明试图越过根
	if strings.HasPrefix(abs, "..") {
		return "", fmt.Errorf("pathnorm: path escapes root: %q", p)
	}
	return abs, nil
}

// Casefold 返回用于比较的键：Canonical + 大小写折叠（Windows 大小写不敏感）。
// 注意：不改变磁盘上的真实大小写，只用于比较。
func Casefold(p string) (string, error) {
	c, err := Canonical(p)
	if err != nil {
		return "", err
	}
	return foldCase(c), nil
}

// Same 判断两个路径是否指向同一位置（规范化 + casefold 后相等）。
func Same(a, b string) bool {
	ca, errA := Casefold(a)
	cb, errB := Casefold(b)
	return errA == nil && errB == nil && ca == cb
}

// Contains 判断 target 是否位于 root 之内（含 root 自身）。
func Contains(root, target string) bool {
	cr, errA := Casefold(root)
	ct, errB := Casefold(target)
	if errA != nil || errB != nil {
		return false
	}
	if cr == ct {
		return true
	}
	if !strings.HasSuffix(cr, string(filepath.Separator)) {
		cr += string(filepath.Separator)
	}
	return strings.HasPrefix(ct, cr)
}

// foldCase 是小写化实现：先做 ASCII 快路径，再对非 ASCII 做 Unicode 小写。
func foldCase(s string) string { return strings.ToLower(s) }

// upperDrive 把驱动器字母大写：c:\x -> C:\x
func upperDrive(p string) string {
	if len(p) >= 2 && p[1] == ':' && p[0] >= 'a' && p[0] <= 'z' {
		return string(unicode.ToUpper(rune(p[0]))) + p[1:]
	}
	return p
}

// ValidateLexical 执行 06 §9 的 Windows 词法边界检查。
// 返回违规原因；空字符串表示通过。
//
// 注意：必须在 Canonical 之前对原始输入调用——filepath.Clean 会静默去掉尾点/尾空格，
// 若先 Clean 再检查，`file.` 这类路径会被悄悄改写而不是被拒绝。
func ValidateLexical(p string) string {
	if strings.TrimSpace(p) == "" {
		return "empty path"
	}
	raw := strings.ReplaceAll(p, "/", string(filepath.Separator))
	for _, seg := range strings.Split(raw, string(filepath.Separator)) {
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
			return fmt.Sprintf("path segment ends with dot or space: %q", seg)
		}
		base := seg
		if i := strings.IndexByte(base, '.'); i >= 0 {
			base = base[:i]
		}
		if reservedDeviceNames[strings.ToUpper(base)] {
			return fmt.Sprintf("reserved device name: %q", seg)
		}
	}
	return ""
}

// IsLongPath 判断是否超过 Windows 传统 260 上限。
func IsLongPath(p string) bool { return len(p) >= 260 }

// ResolveLinks 解析重解析点（junction/符号链接）的真实目标。
// 默认不调用（见 04 §7 第 6 条）；Apply 阶段做 TOCTOU 复核时显式调用。
func ResolveLinks(p string) (string, error) {
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(r)
	if err != nil {
		return "", err
	}
	return upperDrive(filepath.Clean(strings.ReplaceAll(abs, "/", string(filepath.Separator)))), nil
}

// Join 在 root 下拼接相对路径并做越界校验。
// rel 必须为相对路径且不得逃出 root。
func Join(root, rel string) (string, error) {
	cr, err := Canonical(root)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("pathnorm: relative path required: %q", rel)
	}
	joined, err := Canonical(filepath.Join(cr, rel))
	if err != nil {
		return "", err
	}
	if !Contains(cr, joined) {
		return "", fmt.Errorf("pathnorm: path escapes root: %q", rel)
	}
	return joined, nil
}
