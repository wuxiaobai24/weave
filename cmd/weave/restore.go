package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/wuxiaobai24/weave"
)

func cmdRestore(args []string) error {
	fs := newFlags("restore")
	check := fs.Bool("check", false, "校验备份")
	data := fs.String("data", "", "恢复目标数据目录")
	asJSON := fs.Bool("json", false, "输出 JSON")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	dir := strings.TrimSpace(*data)
	if fs.NArg() != 1 || *check == (dir != "") {
		return fmt.Errorf("用法: weave restore <path.tar.gz> (--data <new-dir> | --check) [--json]")
	}
	res, err := weave.Restore(weave.RestoreOpts{Archive: fs.Arg(0), Data: dir, CheckOnly: *check})
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(res)
	}
	if *check {
		fmt.Println("备份校验通过")
	} else {
		fmt.Printf("已恢复到 %s\n", res.Path)
	}
	fmt.Printf("会话 %d / 事件 %d / Wiki %d / 产物 %d / 原始会话文件 %d\n",
		res.Meta.Sessions, res.Meta.Events, res.Meta.Wiki, res.Meta.Artifacts, res.Meta.RawFiles)
	return nil
}
