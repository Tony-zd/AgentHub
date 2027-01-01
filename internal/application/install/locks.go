package install

import (
	stderrors "errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agenthub.dev/agenthub/internal/errors"
	"agenthub.dev/agenthub/internal/infrastructure/lockfile"
)

// procStart 是当前进程启动时间（近似为包初始化时刻），写入锁元数据供 doctor 报告（06 §10）。
var procStart = time.Now().UTC().Format(time.RFC3339)

// locksRoot 返回写锁目录（与数据库同级的 locks/）。
func (s *Service) locksRoot() string {
	return filepath.Join(filepath.Dir(s.Cfg.ResolvedPaths().Database), "locks")
}

// targetLockPath 返回目标路径对应的锁文件（规范化 casefold 后哈希命名，避免路径字符与长度问题）。
func (s *Service) targetLockPath(target string) string {
	key := sha256Hex([]byte(mustCasefold(target)))
	return filepath.Join(s.locksRoot(), "targets", key[:16]+".lock")
}

// lockBusyErr 把锁冲突包装为 TARGET_FILE_LOCKED（退出码沿用现有映射），details 带持锁者信息。
func lockBusyErr(path, target string, err error) error {
	info := lockfile.ReadInfo(path)
	return errors.Wrap(errors.CodeTargetFileLocked, map[string]any{
		"lock_path":           path,
		"target_path":         target,
		"lock_kind":           "agenthub_operation",
		"holder_pid":          info.PID,
		"holder_operation_id": info.OperationID,
		"holder_acquired_at":  info.AcquiredAt,
		"lock_timeout":        "see security.lock_timeout_ms",
		"holder_detail":       lockfile.Describe(info),
	}, err)
}

// acquireLocks 按规范化 casefold 路径字典序对多个目标依次加 OS 句柄锁（去重，防死锁，06 §10）。
// 返回按逆序释放的函数；任一目标超时返回 TARGET_FILE_LOCKED 并释放已持有的锁。
func (s *Service) acquireLocks(targets []string, opID string) (func(), error) {
	return s.acquireLocksTimeout(targets, opID, s.Cfg.LockTimeout())
}

func (s *Service) acquireLocksTimeout(targets []string, opID string, timeout time.Duration) (func(), error) {
	type item struct{ key, target string }
	seen := map[string]bool{}
	var items []item
	for _, t := range targets {
		if strings.TrimSpace(t) == "" {
			continue
		}
		k := mustCasefold(t)
		if seen[k] {
			continue
		}
		seen[k] = true
		items = append(items, item{k, t})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].key < items[j].key })

	var locks []*lockfile.Lock
	releaseAll := func() {
		for i := len(locks) - 1; i >= 0; i-- {
			_ = locks[i].Release()
		}
	}
	for _, it := range items {
		p := s.targetLockPath(it.target)
		info := lockfile.Info{PID: os.Getpid(), ProcessStartedAt: procStart, OperationID: opID, Target: it.target}
		l, err := lockfile.Acquire(p, info, timeout)
		if err != nil {
			releaseAll()
			if stderrors.Is(err, lockfile.ErrLocked) {
				return nil, lockBusyErr(p, it.target, err)
			}
			return nil, err
		}
		locks = append(locks, l)
	}
	return releaseAll, nil
}

// tryAcquireLocks 非阻塞尝试加锁（recover 预检活跃写操作）：返回 (释放函数, 是否忙, 持锁者, 错误)。
func (s *Service) tryAcquireLocks(targets []string, opID string) (func(), bool, lockfile.Info, error) {
	var locks []*lockfile.Lock
	releaseAll := func() {
		for i := len(locks) - 1; i >= 0; i-- {
			_ = locks[i].Release()
		}
	}
	for _, t := range targets {
		if strings.TrimSpace(t) == "" {
			continue
		}
		p := s.targetLockPath(t)
		info := lockfile.Info{PID: os.Getpid(), ProcessStartedAt: procStart, OperationID: opID, Target: t}
		l, err := lockfile.TryAcquire(p, info)
		if err != nil {
			releaseAll()
			if stderrors.Is(err, lockfile.ErrLocked) {
				return nil, true, lockfile.ReadInfo(p), nil
			}
			return nil, false, lockfile.Info{}, err
		}
		locks = append(locks, l)
	}
	return releaseAll, false, lockfile.Info{}, nil
}

// acquireWorkspaceLock 获取工作区级元数据写锁（source sync / recover 等不针对单个安装目标的操作）。
func (s *Service) acquireWorkspaceLock(opID string) (func(), error) {
	p := filepath.Join(s.locksRoot(), "workspace-meta.lock")
	l, err := lockfile.Acquire(p, lockfile.Info{PID: os.Getpid(), ProcessStartedAt: procStart, OperationID: opID, Target: "workspace-meta"}, s.Cfg.LockTimeout())
	if err != nil {
		if stderrors.Is(err, lockfile.ErrLocked) {
			return nil, lockBusyErr(p, "workspace-meta", err)
		}
		return nil, err
	}
	return func() { _ = l.Release() }, nil
}

// LockMeta 是锁文件元数据摘要（doctor / governance 展示用）。
type LockMeta struct {
	Path   string
	Held   bool
	Target string
	PID    int
	OpID   string
	Since  string
}

// ActiveLocks 只读扫描 locks 目录，报告当前被持有的锁（不修改任何状态、不自动抢占）。
func (s *Service) ActiveLocks() []LockMeta {
	root := s.locksRoot()
	var files []string
	if meta := filepath.Join(root, "workspace-meta.lock"); true {
		if _, err := os.Stat(meta); err == nil {
			files = append(files, meta)
		}
	}
	if ents, err := os.ReadDir(filepath.Join(root, "targets")); err == nil {
		for _, e := range ents {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".lock") {
				files = append(files, filepath.Join(root, "targets", e.Name()))
			}
		}
	}
	var out []LockMeta
	for _, p := range files {
		held, info := lockfile.Probe(p)
		if !held {
			continue
		}
		out = append(out, LockMeta{Path: p, Held: true, Target: info.Target, PID: info.PID, OpID: info.OperationID, Since: info.AcquiredAt})
	}
	return out
}
