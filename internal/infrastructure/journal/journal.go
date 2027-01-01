// Package journal 实现前瞻日志（operations/<op-id>.jsonl）。
//
// 规范来源：docs/design/06-asset-lifecycle-and-installer.md §5.1、
// 01-product-boundaries-and-architecture.md §7。
//
// 约束：
//   - 每行写入后必须 fsync，之后才允许执行该步骤的副作用；
//   - 恢复与 operation recover 以该文件为唯一权威输入；
//   - 每个文件级步骤的幂等键 = operation_id + 规范化目标路径 + 期望前置哈希。
package journal

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Entry 是 journal 的一行记录。
type Entry struct {
	Seq           int            `json:"seq"`
	Step          string         `json:"step"`
	Ts            string         `json:"ts"`
	OpID          string         `json:"op_id"`
	StateBefore   string         `json:"state_before"`
	StateAfter    string         `json:"state_after"`
	PayloadDigest string         `json:"payload_digest"`
	IdemKey       string         `json:"idem_key,omitempty"`
	Payload       map[string]any `json:"payload,omitempty"`
}

// Journal 是一个操作的前瞻日志文件句柄。
type Journal struct {
	path string
	mu   sync.Mutex
	seq  int
	f    *os.File
}

// Open 打开（或创建）某操作的 journal 文件。
func Open(dir, opID string) (*Journal, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	p := filepath.Join(dir, opID+".jsonl")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	// 计算已有行数作为 seq 起点
	n := 0
	if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
		for _, b := range b {
			if b == '\n' {
				n++
			}
		}
	}
	return &Journal{path: p, f: f, seq: n}, nil
}

// Path 返回 journal 文件路径。
func (j *Journal) Path() string { return j.path }

// Append 追加一条记录并 fsync。
func (j *Journal) Append(e Entry) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.seq++
	e.Seq = j.seq
	if e.Ts == "" {
		e.Ts = time.Now().UTC().Format(time.RFC3339Nano)
	}
	// payload digest：对 payload 的规范 JSON 做 sha256
	if e.PayloadDigest == "" && e.Payload != nil {
		b, _ := json.Marshal(e.Payload)
		sum := sha256.Sum256(b)
		e.PayloadDigest = hex.EncodeToString(sum[:])
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if _, err := j.f.Write(b); err != nil {
		return err
	}
	// 关键：fsync 后才允许调用方执行副作用
	if err := j.f.Sync(); err != nil {
		return err
	}
	return nil
}

// Close 关闭 journal 文件。
func (j *Journal) Close() error {
	if j.f == nil {
		return nil
	}
	return j.f.Close()
}

// Read 读取某操作的全部 journal 记录；文件不存在返回 (nil, nil)。
func Read(dir, opID string) ([]Entry, error) {
	p := filepath.Join(dir, opID+".jsonl")
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Entry
	lineStart := 0
	for i := 0; i <= len(b); i++ {
		if i == len(b) || b[i] == '\n' {
			line := b[lineStart:i]
			lineStart = i + 1
			if len(line) == 0 {
				continue
			}
			var e Entry
			if err := json.Unmarshal(line, &e); err != nil {
				// 残缺行（崩溃时写一半）：忽略并提示
				continue
			}
			out = append(out, e)
		}
	}
	return out, nil
}

// List 列出目录下所有 operation journal（按修改时间升序）。
func List(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	type item struct {
		name string
		mod  time.Time
	}
	var items []item
	for _, e := range ents {
		if e.IsDir() || filepath.Ext(e.Name()) != ".jsonl" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		items = append(items, item{e.Name(), info.ModTime()})
	}
	// 简单排序
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j].mod.Before(items[j-1].mod); j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.name)
	}
	return out, nil
}

// IdemKey 生成幂等键：operation_id + 规范化目标路径 + 期望前置哈希。
func IdemKey(opID, normTargetPath, expectedBeforeHash string) string {
	if expectedBeforeHash == "" {
		expectedBeforeHash = "absent"
	}
	sum := sha256.Sum256([]byte(opID + "|" + normTargetPath + "|" + expectedBeforeHash))
	return hex.EncodeToString(sum[:])
}

// HasExecuted 判断某幂等键是否已在 journal 中出现（用于重放时跳过已执行步骤）。
func HasExecuted(entries []Entry, idemKey string) bool {
	for _, e := range entries {
		if e.IdemKey == idemKey {
			return true
		}
	}
	return false
}

// LastState 返回 journal 中最后一条记录的 StateAfter；空 journal 返回 ""。
func LastState(entries []Entry) string {
	if len(entries) == 0 {
		return ""
	}
	return entries[len(entries)-1].StateAfter
}

// String 便于调试。
func (j *Journal) String() string {
	return fmt.Sprintf("journal(%s, seq=%d)", j.path, j.seq)
}
