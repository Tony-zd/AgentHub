package lockfile

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAcquireSecondHandleConflictsAndProbe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locks", "targets", "abc.lock")
	l1, err := Acquire(path, Info{OperationID: "op-1", Target: "C:/t/x"}, time.Second)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	// 同进程另一句柄也会被 OS 锁挡住（Windows LockFileEx / Unix flock 均按打开句柄计）
	if _, err := Acquire(path, Info{OperationID: "op-2"}, 120*time.Millisecond); !errors.Is(err, ErrLocked) {
		t.Fatalf("second acquire err = %v, want ErrLocked", err)
	}
	held, info := Probe(path)
	if !held || info.OperationID != "op-1" || info.PID == 0 {
		t.Fatalf("probe = held:%v info:%+v", held, info)
	}
	l1.Release()
	if held, _ := Probe(path); held {
		t.Fatalf("lock should be released")
	}
	l2, err := Acquire(path, Info{OperationID: "op-3"}, 300*time.Millisecond)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	l2.Release()
}

// TestHelperHoldLock 是子进程辅助测试：持有锁并等待被父进程 kill。
func TestHelperHoldLock(t *testing.T) {
	if os.Getenv("AGENTHUB_LOCK_HELPER") != "1" {
		return
	}
	path := os.Getenv("AGENTHUB_LOCK_HELPER_PATH")
	l, err := Acquire(path, Info{OperationID: "helper-op", Target: "helper-target"}, 3*time.Second)
	if err != nil {
		os.Exit(3)
	}
	os.Stdout.WriteString("LOCKED\n")
	time.Sleep(30 * time.Second)
	l.Release()
}

// TestKillReleasesLock 验证持锁进程被强杀后内核释放锁，新进程可立即获取（无陈旧锁死锁）。
func TestKillReleasesLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locks", "targets", "kill.lock")
	cmd := exec.Command(os.Args[0], "-test.run=TestHelperHoldLock")
	cmd.Env = append(os.Environ(), "AGENTHUB_LOCK_HELPER=1", "AGENTHUB_LOCK_HELPER_PATH="+path)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	locked := make(chan bool, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if strings.Contains(sc.Text(), "LOCKED") {
				locked <- true
				return
			}
		}
		locked <- false
	}()
	select {
	case ok := <-locked:
		if !ok {
			_ = cmd.Process.Kill()
			t.Fatal("helper exited without acquiring lock")
		}
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("timeout waiting for helper to acquire lock")
	}
	// 持有期间争用应快速失败
	if _, err := Acquire(path, Info{}, 150*time.Millisecond); !errors.Is(err, ErrLocked) {
		t.Fatalf("contended acquire err = %v, want ErrLocked", err)
	}
	held, info := Probe(path)
	if !held || info.OperationID != "helper-op" {
		t.Fatalf("probe while helper holds = %v %+v", held, info)
	}
	// 强杀持锁进程
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill helper: %v", err)
	}
	_, _ = cmd.Process.Wait()
	// 内核已释放锁：立即获取成功
	l, err := Acquire(path, Info{OperationID: "after-kill"}, 2*time.Second)
	if err != nil {
		t.Fatalf("acquire after kill failed (stale lock?): %v", err)
	}
	l.Release()
}
