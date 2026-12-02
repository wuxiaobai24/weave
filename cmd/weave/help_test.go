package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wuxiaobai24/weave"
)

// TestEverySubcommandHasHelpLine 校验 --help 列的每条子命令都有一行说明，
// 且都能被 lookkuUsage 查到（文档与实现不许分叉）。
func TestEverySubcommandHasHelpLine(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range cmdUsages {
		if strings.TrimSpace(c.desc) == "" {
			t.Fatalf("子命令 %q 没有一句话说明", c.name)
		}
		if !strings.HasPrefix(c.use, "weave ") {
			t.Fatalf("子命令 %q 的用法行应以 weave 开头: %q", c.name, c.use)
		}
		if seen[c.name] {
			t.Fatalf("子命令 %q 重复登记", c.name)
		}
		seen[c.name] = true
	}
	for _, want := range []string{"index", "stats", "search", "show", "serve", "edge",
		"wiki read", "wiki write", "wiki patch", "wiki links", "wiki ls", "wiki rebuild", "wiki lint",
		"review open", "review show", "review ls", "review comment add", "review submit",
		"review reply", "review done", "send", "msg ls", "msg read", "skill install"} {
		if !seen[want] {
			t.Fatalf("--help 里缺少子命令 %q", want)
		}
	}
}

// TestGroupHelpResolves 校验 `weave wiki --help` 能按分组名与叶子名查到。
func TestGroupHelpResolves(t *testing.T) {
	if g, ok := groupOf("wiki"); !ok || g != "wiki" {
		t.Fatalf("groupOf(wiki) = %q %v", g, ok)
	}
	if g, ok := groupOf("review comment add"); !ok || g != "评审" {
		t.Fatalf("groupOf(review comment add) = %q %v", g, ok)
	}
	if g, ok := groupOf("review"); !ok || g != "评审" {
		t.Fatalf("groupOf(review) = %q %v", g, ok)
	}
	if _, ok := groupOf("nope"); ok {
		t.Fatal("未知分组不该命中")
	}
}

// skillMaxLines 是 SKILL.md 正文的行数上限：它要装下全部子命令的用法，
// 但又得短到 agent 一次读完。超过这个数就说明该拆节或删例子了。
const skillMaxLines = 120

// TestSkillEmbedded 校验 SKILL.md 被嵌进二进制，且 frontmatter 合规、正文不超过 skillMaxLines 行。
func TestSkillEmbedded(t *testing.T) {
	body := weave.SkillMD
	if !strings.HasPrefix(body, "---\nname: weave\n") {
		t.Fatalf("frontmatter 首行应为 name: weave，实际:\n%s", firstLines(body, 3))
	}
	if !strings.Contains(body, "description: ") {
		t.Fatal("frontmatter 缺 description")
	}
	lines := strings.Count(strings.TrimSuffix(body, "\n"), "\n") + 1
	if lines > skillMaxLines {
		t.Fatalf("SKILL.md 正文 %d 行，超过 %d 行上限", lines, skillMaxLines)
	}
	for _, want := range []string{"--sources", "weave show", "weave send", "weave review", "weave wiki", "weave search",
		"weave gate", "artifact sign", "weave wiki confirm"} {
		if !strings.Contains(body, want) {
			t.Fatalf("SKILL.md 缺少 %q", want)
		}
	}
	// 命令列表必须与 --help 一致：SKILL.md 里出现的 weave <子命令> 都得在 cmdUsages 里。
	for _, name := range []string{"index", "search", "show", "stats", "wiki read", "wiki write",
		"wiki patch", "wiki links", "wiki ls", "wiki confirm", "review open", "review show", "review comment add",
		"review submit", "review reply", "review done", "send", "msg ls", "msg read",
		"gate open", "gate wait", "gate decide", "artifact put", "artifact sign"} {
		if _, ok := lookupUsage(name); !ok {
			t.Fatalf("SKILL.md 用到的 %q 不在 --help 里", name)
		}
	}
}

// TestInstallSkillIdempotent 校验重复安装内容相同就跳过，不同则报出差异行数。
func TestInstallSkillIdempotent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "weave")
	first, err := weave.WriteSkill(dir, weave.SkillMD, false)
	if err != nil {
		t.Fatal(err)
	}
	if first.Action != "written" {
		t.Fatalf("首次安装 action = %q，想要 written", first.Action)
	}
	again, err := weave.WriteSkill(dir, weave.SkillMD, false)
	if err != nil {
		t.Fatal(err)
	}
	if again.Action != "unchanged" {
		t.Fatalf("重复安装 action = %q，想要 unchanged", again.Action)
	}
	changed, err := weave.WriteSkill(dir, "---\nname: weave\ndescription: x\n---\n新内容\n", false)
	if err != nil {
		t.Fatal(err)
	}
	if changed.Action != "overwritten" || changed.Del == 0 || changed.Add == 0 {
		t.Fatalf("覆盖 action=%q -%d +%d，想要 overwritten 且两侧都非零", changed.Action, changed.Del, changed.Add)
	}
	got, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "---\nname: weave\ndescription: x\n---\n新内容\n" {
		t.Fatalf("落盘内容不对:\n%s", got)
	}
}

// TestInstallSkillDryRun 校验 --dry-run 不落盘但报出目标路径。
func TestInstallSkillDryRun(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "weave")
	res, err := weave.WriteSkill(dir, weave.SkillMD, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != filepath.Join(dir, "SKILL.md") {
		t.Fatalf("dry-run 报的路径 = %q", res.Path)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("dry-run 不该创建目录 %q: %v", dir, err)
	}
	line := weave.DescribeSkill(res, true)
	if !strings.HasPrefix(line, "would write ") {
		t.Fatalf("dry-run 输出 = %q", line)
	}
}

// TestDiffLines 校验差异行数计算。
func TestDiffLines(t *testing.T) {
	cases := []struct {
		old, nw  string
		del, add int
	}{
		{"a\nb\nc", "a\nb\nc", 0, 0},
		{"a\nb\nc", "a\nx\nc", 1, 1},
		{"a\nb", "a\nb\nc", 0, 1},
		{"a\nb\nc", "a", 2, 0},
	}
	for _, c := range cases {
		del, add := weave.DiffLines(c.old, c.nw)
		if del != c.del || add != c.add {
			t.Fatalf("diffLines(%q,%q) = -%d +%d，想要 -%d +%d", c.old, c.nw, del, add, c.del, c.add)
		}
	}
}

// firstLines 取前 n 行，用于失败时的提示。
func firstLines(s string, n int) string {
	parts := strings.SplitN(s, "\n", n+1)
	if len(parts) > n {
		parts = parts[:n]
	}
	return strings.Join(parts, "\n")
}
