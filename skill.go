package weave

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed skills/weave/SKILL.md
var SkillMD string

// SkillDir 是各 harness 放技能的目录（相对 $HOME）与它的名字。
type SkillDir struct {
	Harness string
	Rel     string
}

// SkillDirs 是 `weave skill install --all` 探测的目录，顺序即输出顺序。
var SkillDirs = []SkillDir{
	{Harness: "claude", Rel: ".claude/skills"},
	{Harness: "pi", Rel: ".pi/agent/skills"},
	{Harness: "codex", Rel: ".codex/skills"},
	{Harness: "omp", Rel: ".omp/agent/skills"},
}

// SkillPath 是某个 harness 技能目录下 weave 技能的 SKILL.md 落点。
func SkillPath(home string, d SkillDir) string {
	return filepath.Join(home, d.Rel, "weave", "SKILL.md")
}

// InstallResult 描述一次写入的结果。
type InstallResult struct {
	Path    string
	Lines   int
	Del     int // 相对旧内容删掉的行数
	Add     int // 新增的行数
	Action  string
	Skipped string
}

// InstallSkill 把 SKILL.md 写到 dir（它是 weave 技能的目录），幂等：
// 内容相同返回 action=unchanged，不同则覆盖并把差异行数放进 Del/Add。
// 返回 write=false 表示 dry-run，没有落盘。
func InstallSkill(dir, content string) (InstallResult, bool, error) {
	path := filepath.Join(dir, "SKILL.md")
	res := InstallResult{Path: path, Lines: lineCount(content)}
	old, err := os.ReadFile(path)
	switch {
	case err == nil:
		if string(old) == content {
			res.Action = "unchanged"
			return res, false, nil
		}
		res.Del, res.Add = DiffLines(string(old), content)
		res.Action = "overwritten"
	case errors.Is(err, os.ErrNotExist):
		res.Action = "written"
	default:
		return res, false, err
	}
	return res, true, nil
}

// WriteSkill 落盘并返回结果。dry-run 时只回报将要写到哪。
func WriteSkill(dir, content string, dryRun bool) (InstallResult, error) {
	res, write, err := InstallSkill(dir, content)
	if err != nil {
		return res, err
	}
	if !write || dryRun {
		return res, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return res, err
	}
	if err := os.WriteFile(res.Path, []byte(content), 0o644); err != nil {
		return res, err
	}
	return res, nil
}

// lineCount 数内容的行数（末尾换行不计一行）。
func lineCount(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(strings.TrimSuffix(s, "\n"), "\n") + 1
}

// DiffLines 用最长公共子序列算删/增行数，供覆盖前提示改动量。
func DiffLines(old, nw string) (del, add int) {
	a := strings.Split(strings.TrimSuffix(old, "\n"), "\n")
	b := strings.Split(strings.TrimSuffix(nw, "\n"), "\n")
	// lcs[j] 是 a[:i] 与 b[:j] 的最长公共子序列长度。
	prev := make([]int, len(b)+1)
	lcs := 0
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		for j := 1; j <= len(b); j++ {
			if a[i-1] == b[j-1] {
				cur[j] = prev[j-1] + 1
			} else if prev[j] >= cur[j-1] {
				cur[j] = prev[j]
			} else {
				cur[j] = cur[j-1]
			}
		}
		lcs = cur[len(b)]
		prev = cur
	}
	if len(a) == 1 && a[0] == "" {
		lcs = 0
	}
	return len(a) - lcs, len(b) - lcs
}

// DescribeSkill 把一次结果拼成一行给人看的输出。
func DescribeSkill(res InstallResult, dryRun bool) string {
	if res.Skipped != "" {
		return "skipped: " + res.Skipped
	}
	switch {
	case res.Action == "unchanged":
		return fmt.Sprintf("unchanged %s", res.Path)
	case dryRun:
		if res.Action == "overwritten" {
			return fmt.Sprintf("would overwrite %s (-%d +%d 行)", res.Path, res.Del, res.Add)
		}
		return fmt.Sprintf("would write %s (%d 行)", res.Path, res.Lines)
	case res.Action == "overwritten":
		return fmt.Sprintf("diff %s: -%d +%d 行，已覆盖", res.Path, res.Del, res.Add)
	default:
		return fmt.Sprintf("wrote %s (%d 行)", res.Path, res.Lines)
	}
}
