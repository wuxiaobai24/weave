//go:build unix

package weave

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestLockExclusiveExcludesExclusive 校验两个排他锁不能同时持有一份数据目录。
func TestLockExclusiveExcludesExclusive(t *testing.T) {
	dir := t.TempDir()
	h, err := LockDataDir(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Release()
	if _, err := LockDataDir(dir, true); err == nil {
		t.Fatal("第二个排他锁应该失败")
	} else if !isLockBusy(err) {
		t.Fatalf("应返回 LockBusyError，实际 %T: %v", err, err)
	}
}

// TestLockExclusiveExcludesShared 校验排他锁持有时共享锁失败——
// 这正是「hub 常驻时 weave search 该明确报错」的场景。
func TestLockExclusiveExcludesShared(t *testing.T) {
	dir := t.TempDir()
	h, err := LockDataDir(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Release()
	if _, err := LockDataDir(dir, false); err == nil {
		t.Fatal("排他锁持有时共享锁应该失败")
	} else if !isLockBusy(err) {
		t.Fatalf("应返回 LockBusyError，实际 %T: %v", err, err)
	} else if !strings.Contains(err.Error(), "hub") {
		t.Fatalf("共享档位被挡时该提到 hub: %v", err)
	}
}

// TestLockSharedAllowsShared 校验两个短命令可以同时开着同一个库。
func TestLockSharedAllowsShared(t *testing.T) {
	dir := t.TempDir()
	a, err := LockDataDir(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Release()
	b, err := LockDataDir(dir, false)
	if err != nil {
		t.Fatalf("两个共享锁应该共存: %v", err)
	}
	b.Release()
}

// TestLockReleasedCanReacquire 校验释放之后别的进程档位能重新拿到。
func TestLockReleasedCanReacquire(t *testing.T) {
	dir := t.TempDir()
	a, err := LockDataDir(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	a.Release()
	// 重复 Release 不该出错，也不该把别人的锁放掉。
	a.Release()

	b, err := LockDataDir(dir, true)
	if err != nil {
		t.Fatalf("释放后应能重新获取: %v", err)
	}
	defer b.Release()
}

// TestLockFileContentParsable 校验锁文件里记着 pid 与命令行，格式可解析。
func TestLockFileContentParsable(t *testing.T) {
	dir := t.TempDir()
	h, err := LockDataDir(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Release()

	got := readLockHolder(LockPath(dir))
	if got.PID != os.Getpid() {
		t.Fatalf("锁文件 pid = %d，想要 %d", got.PID, os.Getpid())
	}
	if !strings.Contains(got.Command, "weave") && !strings.Contains(got.Command, ".test") {
		t.Fatalf("锁文件 command = %q，看不出是什么程序", got.Command)
	}
	if got.Since.IsZero() {
		t.Fatal("锁文件缺启动时间")
	}
	// 报错文本要把持有者信息带出来。
	busy := &LockBusyError{Dir: dir, Path: LockPath(dir), Holder: got}
	if !strings.Contains(busy.Error(), strconv.Itoa(os.Getpid())) {
		t.Fatalf("报错里应带 pid: %s", busy.Error())
	}
	if !strings.Contains(busy.Error(), "--data") {
		t.Fatalf("报错里应给出解决办法: %s", busy.Error())
	}
}

// TestLockBusyErrorWithoutHolder 校验读不到持有者信息时仍然给出可操作的提示。
func TestLockBusyErrorWithoutHolder(t *testing.T) {
	e := &LockBusyError{Dir: "/tmp/x", Path: "/tmp/x/weave.lock"}
	for _, want := range []string{"/tmp/x", "另一个 weave 进程", "--data"} {
		if !strings.Contains(e.Error(), want) {
			t.Fatalf("报错缺 %q: %s", want, e.Error())
		}
	}
}

// TestOpenSharedBlockedByExclusive 校验接缝本身：排他占着时 weave.Open 拿不到。
func TestOpenSharedBlockedByExclusive(t *testing.T) {
	dir := t.TempDir()
	db, unlock, err := OpenExclusive(DbPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer unlock()

	if _, err := Open(DbPath(dir)); err == nil {
		t.Fatal("hub 占着时短命令的 Open 应该失败")
	} else if !isLockBusy(err) {
		t.Fatalf("应返回 LockBusyError，实际 %T: %v", err, err)
	}
	unlock()
	if _, err := Open(DbPath(dir)); err != nil {
		t.Fatalf("释放后应能开: %v", err)
	}
}

// isLockBusy 判断错误是不是「被占用」。
func isLockBusy(err error) bool {
	var busy *LockBusyError
	return errors.As(err, &busy)
}
