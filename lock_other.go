//go:build !unix

package weave

// LockHandle 是持有的锁。
type LockHandle struct{}

// LockDataDir 在 Windows 上直接放行：没有 flock 这种轻量等价原语，
// 用 LockFileEx 实现一套跨进程读写锁的代价远大于它挡住的那点误用，
// 所以这里不做占用检测，库仍然靠 SQLite 自己的锁保证一致性。
func LockDataDir(dir string, exclusive bool) (*LockHandle, error) { return nil, nil }

// Release 在 Windows 上是空操作。
func (h *LockHandle) Release() {}
