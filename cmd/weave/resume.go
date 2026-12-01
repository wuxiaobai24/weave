package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"

	"github.com/wuxiaobai24/weave"
)

// cmdResume 打印在某条会话的原 CLI 里续上的命令。
// 默认只打印不执行：命令得在会话所在那台机器上跑，--exec 才交出当前终端。
func cmdResume(args []string) error {
	fs := newFlags("resume")
	asExec := fs.Bool("exec", false, "直接执行这条命令，接管当前终端")
	data := fs.String("data", "", "数据目录，缺省 $WEAVE_DATA 或 $HOME/.weave")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: weave resume <id> [--exec]")
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil {
		return fmt.Errorf("id 不是整数: %q", fs.Arg(0))
	}
	db, err := weave.Open(weave.DbPath(dataFlag(*data)))
	if err != nil {
		return err
	}
	defer db.Close()
	r, err := weave.ResumeByID(context.Background(), db, id)
	if err != nil {
		return err
	}
	if !r.Supported {
		return errors.New(r.Reason)
	}
	if !*asExec {
		fmt.Println(r.Command)
		return nil
	}
	// 命令已按 shell 规则拼好，交给 sh 解释；三个标准流直连，会话才能交互。
	c := exec.Command("sh", "-c", r.Command)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	return c.Run()
}
