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

// TestOpenIgnoresExclusiveLock 校验短命令的开库路径不参与占用检测：
// hub 跑着的时候 weave search / index / artifact 必须照常能用。
func TestOpenIgnoresExclusiveLock(t *testing.T) {
	dir := t.TempDir()
	db, unlock, err := OpenExclusive(DbPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer unlock()

	short, err := Open(DbPath(dir))
	if err != nil {
		t.Fatalf("hub 占着时短命令仍应能开库: %v", err)
	}
	short.Close()
}

// TestSecondExclusiveBlocked 校验第二个长驻服务拿不到排他锁，报错能指出占用者。
func TestSecondExclusiveBlocked(t *testing.T) {
	dir := t.TempDir()
	db, unlock, err := OpenExclusive(DbPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer unlock()

	if _, _, err := OpenExclusive(DbPath(dir)); err == nil {
		t.Fatal("第二个长驻服务应该拿不到排他锁")
	} else if !isLockBusy(err) {
		t.Fatalf("应返回 LockBusyError，实际 %T: %v", err, err)
	}
	unlock()
	db2, unlock2, err := OpenExclusive(DbPath(dir))
	if err != nil {
		t.Fatalf("释放后应能再拿: %v", err)
	}
	unlock2()
	db2.Close()
}

// isLockBusy 判断错误是不是「被占用」。
func isLockBusy(err error) bool {
	var busy *LockBusyError
	return errors.As(err, &busy)
}
