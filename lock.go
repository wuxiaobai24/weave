package weave

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// LockFileName 是数据目录下的占用标记文件。它标记「有 weave 在跑」，
// 不保护库本身（SQLite 自己有锁），所以可以和库文件放在同一目录。
const LockFileName = "weave.lock"

// LockPath 返回数据目录下的锁文件路径。
func LockPath(dir string) string { return filepath.Join(dir, LockFileName) }

// LockHolder 是锁文件里记录的持有者信息，用于报错时告诉用户是谁占了数据目录。
type LockHolder struct {
	PID     int
	Command string
	Since   time.Time
}

// LockBusyError 表示数据目录已被另一个 weave 进程占用。
// WantExclusive 是本次想拿的档位：共享档位被挡说明有长驻服务在跑，提示也不同。
type LockBusyError struct {
	Dir           string
	Path          string
	Holder        LockHolder
	WantExclusive bool
}

// Error 拼出「谁占了、该怎么办」。持有者信息读不到时退化成只说被占用。
func (e *LockBusyError) Error() string {
	hint := "先停掉它，或者用 --data 指定另一个数据目录"
	if !e.WantExclusive {
		hint = "它可能是正在运行的 hub，命令请走 HTTP 接口，或者先停掉它、用 --data 指定另一个数据目录"
	}
	if e.Holder.PID == 0 {
		return fmt.Sprintf("%s 已被另一个 weave 进程占用（读不到 %s 里的持有者信息）；%s",
			e.Dir, e.Path, hint)
	}
	since := ""
	if !e.Holder.Since.IsZero() {
		since = "，启动于 " + e.Holder.Since.Format("2006-01-02 15:04:05")
	}
	return fmt.Sprintf("%s 已被另一个 weave 进程占用（pid %d，命令 %s%s）；%s",
		e.Dir, e.Holder.PID, e.Holder.Command, since, hint)
}

// writeLockHolder 覆盖写锁文件内容。先截断，避免旧内容残留成半截文本。
func writeLockHolder(f *os.File) error {
	line := fmt.Sprintf("pid=%d\ncommand=%s\nsince=%s\n",
		os.Getpid(), strings.Join(os.Args, " "), time.Now().Format(time.RFC3339))
	if _, err := f.Seek(0, 0); err != nil {
		return err
	}
	if err := f.Truncate(0); err != nil {
		return err
	}
	if _, err := f.WriteString(line); err != nil {
		return err
	}
	return f.Sync()
}

// readLockHolder 读锁文件里的持有者信息。锁文件可能被截断在写入中间，读不全就返回零值。
func readLockHolder(path string) LockHolder {
	b, err := os.ReadFile(path)
	if err != nil {
		return LockHolder{}
	}
	var h LockHolder
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch k {
		case "pid":
			h.PID, _ = strconv.Atoi(strings.TrimSpace(v))
		case "command":
			h.Command = strings.TrimSpace(v)
		case "since":
			if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(v)); err == nil {
				h.Since = ts
			}
		}
	}
	return h
}
