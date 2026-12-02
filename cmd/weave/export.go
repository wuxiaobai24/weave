package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/wuxiaobai24/weave"
)

// cmdExport 是 `weave export` 的入口：--list 只算清单，否则打包。
func cmdExport(args []string) error {
	fs := newFlags("export")
	out := fs.String("out", "", "导出到的 .tar.gz 路径")
	list := fs.Bool("list", false, "只列会打包什么、多大，不落盘")
	withArtifacts := fs.Bool("with-artifacts", false, "把产物文件一并打包")
	withRaw := fs.Bool("with-raw", false, "把 hub 归档的原始会话文件一并打包")
	asJSON := fs.Bool("json", false, "输出 JSON")
	data := fs.String("data", "", "数据目录，缺省 $WEAVE_DATA 或 $HOME/.weave")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}
	if fs.NArg() != 0 || (!*list && strings.TrimSpace(*out) == "") {
		return fmt.Errorf("用法: weave export (--out <path.tar.gz> | --list) [--with-artifacts] [--with-raw] [--json]")
	}
	if *list && strings.TrimSpace(*out) != "" {
		return fmt.Errorf("--list 与 --out 二选一")
	}
	dir := dataFlag(*data)
	db, err := weave.Open(weave.DbPath(dir))
	if err != nil {
		return err
	}
	defer db.Close()
	opts := weave.ExportOpts{DB: db, Data: dir, WithArtifacts: *withArtifacts, WithRaw: *withRaw}
	if *list {
		plan, err := weave.PlanExport(opts)
		if err != nil {
			return err
		}
		if *asJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetEscapeHTML(false)
			return enc.Encode(plan)
		}
		printExportPlan(plan)
		return nil
	}
	opts.Out = *out
	res, err := weave.Export(opts)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		return enc.Encode(res)
	}
	fmt.Printf("已导出 %s（%s），会话 %d / 事件 %d / wiki %d / 产物 %d\n",
		res.Path, weave.ArtifactSize(res.Bytes), res.Meta.Sessions, res.Meta.Events,
		res.Meta.Wiki, res.Meta.Artifacts)
	if *withRaw {
		fmt.Printf("原始会话文件 %d 个\n", res.Meta.RawFiles)
	}
	return nil
}

// printExportPlan 打印清单：每项一行，末行给合计。
func printExportPlan(plan weave.ExportPlan) {
	fmt.Printf("导出根目录: %s/\n", plan.Root)
	for _, e := range plan.Entries {
		if e.Files == 0 {
			fmt.Printf("  %-22s  （不打包）\n", e.Name)
			continue
		}
		fmt.Printf("  %-22s  %4d 个文件  %s\n", e.Name, e.Files, weave.ArtifactSize(e.Bytes))
	}
	fmt.Printf("合计 %s\n", weave.ArtifactSize(plan.Bytes))
	fmt.Printf("会话 %d / 事件 %d / wiki %d / 产物 %d\n",
		plan.Meta.Sessions, plan.Meta.Events, plan.Meta.Wiki, plan.Meta.Artifacts)
}
