//go:build windows

package lockfile

import (
	"os"

	"golang.org/x/sys/windows"
)

// lockOffset 把锁加在文件的高偏移字节（1 GiB）而不是头部：
// Windows 字节范围锁对读同样生效，若锁头部会导致其它进程读取元数据失败。
const lockOffset = int64(1 << 30)

// tryLockFile 用 LockFileEx 对高偏移单字节加独占非阻塞锁。
// 同一进程的另一句柄也会冲突（Windows 字节范围锁按句柄生效），便于测试。
func tryLockFile(f *os.File) (bool, error) {
	ol := &windows.Overlapped{Offset: uint32(lockOffset & 0xffffffff), OffsetHigh: uint32(lockOffset >> 32)}
	err := windows.LockFileEx(windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol)
	if err == nil {
		return true, nil
	}
	if err == windows.ERROR_LOCK_VIOLATION || err == windows.ERROR_IO_PENDING {
		return false, nil
	}
	return false, err
}

func unlockFile(f *os.File) error {
	ol := &windows.Overlapped{Offset: uint32(lockOffset & 0xffffffff), OffsetHigh: uint32(lockOffset >> 32)}
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, ol)
}
