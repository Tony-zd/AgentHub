// Package lockfile 提供基于 OS 句柄的跨进程写互斥锁（06 §10）。
//
// 约束：
//   - 锁载体为 OS 文件句柄锁：Windows LockFileEx / Unix flock；进程崩溃或被 kill 时
//     内核关闭句柄即自动释放，不依赖残留清理；
//   - 锁文件路径由调用方按“目标路径”或“全局元数据”粒度给出；加锁顺序由调用方按
//     规范化路径字典序排列以避免死锁；
//   - 持锁后把元数据（pid、进程启动时间、operation_id、目标、获取时间）写入锁文件，
//     仅供诊断读取——判断是否被占用必须依赖 OS 锁本身，绝不凭文件内容或文件存在性。
package lockfile

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// ErrLocked 表示锁被其它进程（或同一进程的另一句柄）持有。
var ErrLocked = errors.New("lock is held by another operation")

// DefaultTimeout 是默认的等锁超时。
const DefaultTimeout = 5 * time.Second

// Info 是写入锁文件的持锁元数据（只用于诊断展示）。
type Info struct {
	PID              int    `json:"pid"`
	ProcessStartedAt string `json:"process_started_at,omitempty"`
	OperationID      string `json:"operation_id,omitempty"`
	Target           string `json:"target,omitempty"`
	AcquiredAt       string `json:"acquired_at,omitempty"`
}

// Lock 是一个已持有的 OS 句柄锁。
type Lock struct {
	f    *os.File
	path string
}

// Path 返回锁文件路径。
func (l *Lock) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Release 释放 OS 锁并关闭句柄（可重复调用）。
func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	_ = unlockFile(l.f)
	err := l.f.Close()
	l.f = nil
	return err
}

// SetInfo 在持锁状态下刷新元数据（耗时操作分配 operation_id 后可回写）。
func (l *Lock) SetInfo(info Info) {
	if l == nil || l.f == nil {
		return
	}
	if info.AcquiredAt == "" {
		info.AcquiredAt = time.Now().UTC().Format(time.RFC3339)
	}
	b, err := json.Marshal(info)
	if err != nil {
		return
	}
	_, _ = l.f.Seek(0, 0)
	_ = l.f.Truncate(0)
	_, _ = l.f.Write(b)
	_ = l.f.Sync()
}

// Acquire 以 OS 句柄锁独占打开 path（自动创建父目录）。
// 锁冲突时轮询等待直到 timeout（<=0 使用 DefaultTimeout）；超时返回 ErrLocked，
// 可用 ReadInfo(path) 读取持锁者元数据。其它 I/O 错误原样返回。
func Acquire(path string, info Info, timeout time.Duration) (*Lock, error) {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	for {
		ok, lerr := tryLockFile(f)
		if lerr != nil {
			_ = f.Close()
			return nil, lerr
		}
		if ok {
			break
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, ErrLocked
		}
		time.Sleep(50 * time.Millisecond)
	}
	l := &Lock{f: f, path: path}
	if info.PID == 0 {
		info.PID = os.Getpid()
	}
	if info.AcquiredAt == "" {
		info.AcquiredAt = time.Now().UTC().Format(time.RFC3339)
	}
	l.SetInfo(info)
	return l, nil
}

// TryAcquire 非阻塞单次尝试加锁（供 recover 预检活跃写操作、doctor 探测等场景）。
// 被占用时立即返回 ErrLocked，不等待。
func TryAcquire(path string, info Info) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	ok, lerr := tryLockFile(f)
	if lerr != nil {
		_ = f.Close()
		return nil, lerr
	}
	if !ok {
		_ = f.Close()
		return nil, ErrLocked
	}
	l := &Lock{f: f, path: path}
	if info.PID == 0 {
		info.PID = os.Getpid()
	}
	if info.AcquiredAt == "" {
		info.AcquiredAt = time.Now().UTC().Format(time.RFC3339)
	}
	l.SetInfo(info)
	return l, nil
}

// Probe 只读探测锁是否被持有：非阻塞尝试取得 OS 锁，成功则说明无人持有（立即释放并返回 false）；
// 失败说明正被持有，返回 true 以及最后写入的元数据（可能为空）。
func Probe(path string) (held bool, info Info) {
	info = ReadInfo(path)
	f, err := os.OpenFile(path, os.O_RDWR, 0o644)
	if err != nil {
		return false, info
	}
	defer f.Close()
	ok, lerr := tryLockFile(f)
	if lerr != nil {
		return false, info
	}
	if ok {
		_ = unlockFile(f)
		return false, info
	}
	return true, info
}

// ReadInfo 读取锁文件内的持锁元数据（文件不存在或内容非法返回零值）。
func ReadInfo(path string) Info {
	var info Info
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return info
	}
	_ = json.Unmarshal(b, &info)
	return info
}

// Describe 把 BusyError 格式化为人可读信息。
func Describe(info Info) string {
	if info.PID == 0 && info.OperationID == "" {
		return "held by another process"
	}
	return fmt.Sprintf("held by pid=%d operation=%s target=%s since %s", info.PID, info.OperationID, info.Target, info.AcquiredAt)
}
