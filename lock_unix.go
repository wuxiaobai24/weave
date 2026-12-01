//go:build unix

package weave

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// LockHandle 是持有的锁。Release 可以重复调用，进程退出时内核也会释放。
type LockHandle struct {
	f        *os.File
	released bool
}

// LockDataDir 在数据目录上加锁，拿不到时返回 *LockBusyError。
// 长驻服务（serve / local）取排他锁，一次性短命令取共享锁：
// 两个长驻服务互斥、长驻服务与短命令互斥、两个短命令可以并行。
// 返回 (nil, nil) 表示文件系统不支持 flock（某些 NFS / FUSE），已降级为跳过检测：
// 库本身仍有 SQLite 的锁兜底，为此拒绝启动反而更糟。
func LockDataDir(dir string, exclusive bool) (*LockHandle, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	p := LockPath(dir)
	f, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	how := unix.LOCK_SH
	if exclusive {
		how = unix.LOCK_EX
	}
	if err := unix.Flock(int(f.Fd()), how|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) {
			f.Close()
			fmt.Fprintf(os.Stderr, "weave: %s 所在的文件系统不支持 flock，跳过占用检测\n", dir)
			return nil, nil
		}
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			holder := readLockHolder(p)
			f.Close()
			return nil, &LockBusyError{Dir: dir, Path: p, Holder: holder, WantExclusive: exclusive}
		}
		f.Close()
		return nil, fmt.Errorf("加锁 %s 失败: %w", p, err)
	}
	// 内容只在拿到锁之后写：两个进程同时开同一个文件时不会互相覆盖。
	if err := writeLockHolder(f); err != nil {
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
		f.Close()
		return nil, err
	}
	return &LockHandle{f: f}, nil
}

// Release 解锁并关闭文件。重复调用无副作用。
func (h *LockHandle) Release() {
	if h == nil || h.released {
		return
	}
	h.released = true
	_ = unix.Flock(int(h.f.Fd()), unix.LOCK_UN)
	h.f.Close()
}
