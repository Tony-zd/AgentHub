package manifest

import (
	"os"
	"path/filepath"
	"strings"

	"agenthub.dev/agenthub/internal/errors"
)

// MaxDepth 默认扫描深度（03 §8.1）。
const MaxDepth = 8

// IgnoreDirs 返回默认忽略目录集合（供测试断言）。
func IgnoreDirs() []string {
	out := make([]string, 0, len(ignoreDirs))
	for d := range ignoreDirs {
		out = append(out, d)
	}
	return out
}

// ScannedAsset 是扫描到的一个资产候选。
type ScannedAsset struct {
	Dir           string
	Manifest      *Manifest
	ManifestPath  string
	ContentHash   string
	ManifestHash  string
	Warnings      []string
}

// ScanResult 是一次扫描的结果。
type ScanResult struct {
	Assets        []ScannedAsset
	Invalid       []InvalidAsset // 单个 Manifest 校验失败，不拖垮整仓（03 §8.1）
	SkippedProject []string      // kind: project 的文件被跳过
}

// InvalidAsset 是一条校验失败记录。
type InvalidAsset struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

// Scan 按 03 §8.1 的发现规则扫描资产源根目录。
func Scan(sourceRoot string) (*ScanResult, error) {
	absRoot, err := filepath.Abs(sourceRoot)
	if err != nil {
		return nil, err
	}
	res := &ScanResult{}
	err = filepath.Walk(absRoot, func(p string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return nil // 不因单点错误中断整仓
		}
		rel, _ := filepath.Rel(absRoot, p)
		depth := 0
		if rel != "." {
			depth = len(strings.Split(rel, string(filepath.Separator)))
		}
		if info.IsDir() {
			// 深度限制
			if depth > MaxDepth {
				return filepath.SkipDir
			}
			// 默认忽略目录
			if p != absRoot && ignoreDirs[info.Name()] {
				return filepath.SkipDir
			}
			// 不跟随符号链接（filepath.Walk 本身不跟随目录链接）
			return nil
		}
		if info.Name() != "agenthub.yaml" {
			return nil
		}
		// 符号链接不跟随
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		dir := filepath.Dir(p)
		m, err := loadManifestFile(p)
		if err != nil {
			// 判断是否为 kind: project 的项目声明 → 跳过不计错误
			if isProjectKind(p) {
				res.SkippedProject = append(res.SkippedProject, p)
				return nil
			}
			res.Invalid = append(res.Invalid, InvalidAsset{Path: p, Error: err.Error()})
			return nil
		}
		warnings, verr := m.Validate(dir)
		if verr != nil {
			res.Invalid = append(res.Invalid, InvalidAsset{Path: p, Error: verr.Error()})
			return nil
		}
		ch, hashErr := ContentHash(dir)
		if hashErr != nil {
			res.Invalid = append(res.Invalid, InvalidAsset{Path: p, Error: "content hash: " + hashErr.Error()})
			return nil
		}
		mh, _ := FileHash(p)
		res.Assets = append(res.Assets, ScannedAsset{
			Dir: dir, Manifest: m, ManifestPath: p,
			ContentHash: ch, ManifestHash: mh, Warnings: warnings,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// loadManifestFile 解析单个 Manifest 文件。
func loadManifestFile(path string) (*Manifest, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	m, err := Parse(b, path)
	if err != nil {
		return nil, err
	}
	return m, nil
}

// isProjectKind 探测文件是否为 kind: project 项目声明。
func isProjectKind(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	// 轻量判断：避免依赖 yaml 包引入循环
	return strings.Contains(string(b), "kind: project")
}

// SortAssets 按 (id, source) 稳定排序，便于确定性测试。
func SortAssets(list []ScannedAsset) {
	// 简单插入排序（量小）
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && less(list[j], list[j-1]); j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
}

func less(a, b ScannedAsset) bool {
	if a.Manifest.ID != b.Manifest.ID {
		return a.Manifest.ID < b.Manifest.ID
	}
	return a.Dir < b.Dir
}

var _ = errors.New
