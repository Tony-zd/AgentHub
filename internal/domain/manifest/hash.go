package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// HashAlgoVersion 是资产级 content_hash 的算法版本（03 §9.1、02 §1）。
const HashAlgoVersion = "v1"

// ignoreDirs 是 03 §8.1 的默认忽略目录。
var ignoreDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "dist": true,
	"build": true, "target": true, ".venv": true, "__pycache__": true,
}

// FileHash 是单文件哈希：原始字节的 SHA-256，不做换行归一（03 §9.1）。
func FileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ContentHash 按 03 §9.1 计算资产级 content_hash（hash_algo_version: v1）。
//
// 步骤：
//  1. 枚举资产根目录下所有普通文件（排除 .git/ 与 03 §8.1 忽略目录）；
//  2. 相对路径统一为 "/" 分隔、小写化；
//  3. 按相对路径字典序排序；
//  4. 对每项计算 sha256(file_bytes)；
//  5. 拼装为 "<relpath>\n<file_sha256>\n" 逐行拼接，整体再做 sha256。
//
// 包含 agenthub.yaml 本身；排除空目录与符号链接。
func ContentHash(assetDir string) (string, error) {
	root, err := filepath.Abs(assetDir)
	if err != nil {
		return "", err
	}
	type entry struct{ rel, hash string }
	var entries []entry
	err = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		if info.IsDir() {
			if ignoreDirs[info.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		// 符号链接不参与哈希（03 §9.1 排除项）
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = strings.ToLower(strings.ReplaceAll(rel, "\\", "/"))
		h, err := FileHash(p)
		if err != nil {
			return err
		}
		entries = append(entries, entry{rel, h})
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].rel < entries[j].rel })
	builder := &strings.Builder{}
	for _, e := range entries {
		fmt.Fprintf(builder, "%s\n%s\n", e.rel, e.hash)
	}
	sum := sha256.Sum256([]byte(builder.String()))
	return hex.EncodeToString(sum[:]), nil
}
