package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/wuxiaobai24/weave"
)

// cmdSkill 是 `weave skill <install>` 的入口。
func cmdSkill(args []string) error {
	if subcommandHelp("skill", args) {
		return nil
	}
	if len(args) == 0 {
		return fmt.Errorf("用法: weave skill install [--all] [--dir <path>] [--dry-run]")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "install":
		return skillInstall(rest)
	}
	return fmt.Errorf("未知的 skill 子命令 %q", sub)
}

// skillInstall 把内置的 SKILL.md 写到本机各 harness 的技能目录。
// --all 只写已经存在的父目录，缺的先跳过并报出来；--dir 指定单个目录时直接写。
func skillInstall(args []string) error {
	fs := newFlags("skill install")
	all := fs.Bool("all", false, "写入全部已存在的 harness 技能目录")
	dir := fs.String("dir", "", "只写到这个目录（weave 技能目录本身）")
	dryRun := fs.Bool("dry-run", false, "只打印将要写到哪里")
	if err := fs.Parse(args); err != nil {
		return err
	}
	res := []weave.InstallResult{}
	if *dir != "" {
		if st, err := os.Stat(*dir); err == nil && !st.IsDir() {
			return fmt.Errorf("--dir 指向的不是目录: %s", *dir)
		}
		r, err := weave.WriteSkill(*dir, weave.SkillMD, *dryRun)
		if err != nil {
			return err
		}
		res = append(res, r)
		if err := printSkillResults(res, *dryRun, false); err != nil {
			return err
		}
		return nil
	}
	if !*all {
		return fmt.Errorf("用法: weave skill install [--all] [--dir <path>] [--dry-run]")
	}
	home := homeDir()
	hadErr := false
	for _, d := range weave.SkillDirs {
		parent := filepath.Join(home, d.Rel)
		if st, err := os.Stat(parent); err != nil || !st.IsDir() {
			// 父目录不存在就不写，也不凭空造出来；这是「没装这个 harness」的信号。
			res = append(res, weave.InstallResult{Path: weave.SkillPath(home, d), Skipped: "无 ~/" + d.Rel})
			continue
		}
		r, err := weave.WriteSkill(filepath.Join(parent, "weave"), weave.SkillMD, *dryRun)
		if err != nil {
			fmt.Fprintf(os.Stderr, "weave: %s: %v\n", d.Harness, err)
			hadErr = true
			continue
		}
		res = append(res, r)
	}
	if err := printSkillResults(res, *dryRun, true); err != nil {
		return err
	}
	if hadErr {
		return fmt.Errorf("部分目录写入失败，见上面的 stderr")
	}
	return nil
}

// printSkillResults 打印每个目标的结果；标 --all 时带上 harness 名。
func printSkillResults(res []weave.InstallResult, dryRun, withHarness bool) error {
	for i, r := range res {
		line := weave.DescribeSkill(r, dryRun)
		if withHarness && i < len(weave.SkillDirs) {
			line = weave.SkillDirs[i].Harness + ": " + line
		}
		fmt.Println(line)
	}
	return nil
}
