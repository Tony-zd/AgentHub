package install

import (
	"os"
	"path/filepath"
	"strings"

	"agenthub.dev/agenthub/internal/infrastructure/pathnorm"
)

// SidecarPathForFiles 返回 file_tree 安装的边车文件路径：安装文件目标路径的“公共目录”下的
// .agenthub-installation.json。对 CLI 安装（<targetRoot>/<assetID>/...）即
// <targetRoot>/<assetID>/.agenthub-installation.json，避免同一目标根（如 ~/.workbuddy/skills）
// 下多个资产的边车互相覆盖；无法确定公共目录时退回目标根。
func SidecarPathForFiles(targetRoot string, targets []string) string {
	root := targetRoot
	if c, err := pathnorm.Canonical(targetRoot); err == nil {
		root = c
	}
	if len(targets) == 0 {
		return filepath.Join(root, ".agenthub-installation.json")
	}
	var common []string
	first := true
	for _, t := range targets {
		rel, err := filepath.Rel(root, t)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		dir := filepath.ToSlash(filepath.Dir(rel))
		var parts []string
		if dir != "." && dir != "" {
			parts = strings.Split(dir, "/")
		}
		if first {
			common = parts
			first = false
			continue
		}
		n := 0
		for n < len(common) && n < len(parts) && strings.EqualFold(common[n], parts[n]) {
			n++
		}
		common = common[:n]
	}
	dir := root
	for _, p := range common {
		if p != "" && p != "." {
			dir = filepath.Join(dir, p)
		}
	}
	return filepath.Join(dir, ".agenthub-installation.json")
}

// pruneEmptyDirs 从 filePath 所在目录向上清理空目录（只删空目录，且不删除 stopRoot 及其上级）。
func pruneEmptyDirs(filePath, stopRoot string) {
	root := stopRoot
	if c, err := pathnorm.Canonical(stopRoot); err == nil {
		root = c
	}
	dir := filepath.Dir(filePath)
	for i := 0; i < 64; i++ {
		dc, err := pathnorm.Canonical(dir)
		if err != nil || strings.EqualFold(dc, root) || !pathnorm.Contains(root, dc) {
			return
		}
		ents, rerr := os.ReadDir(dir)
		if rerr != nil || len(ents) > 0 {
			return
		}
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}
