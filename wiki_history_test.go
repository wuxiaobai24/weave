package weave

import "testing"

// TestParseWikiLog 校验一次 git log -p 的解析：commit 头、作者、时间、主题与增删行数。
func TestParseWikiLog(t *testing.T) {
	out := "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2\x1fa1b2c3d\x1fweave:human\x1f" +
		"2026-11-29T14:38:00+08:00\x1fwrite projects/weave/ops.md\n" +
		"diff --git a/x.md b/x.md\n" +
		"index 111..222 100644\n" +
		"--- a/x.md\n" +
		"+++ b/x.md\n" +
		"@@ -1,2 +1,2 @@\n" +
		" 上下文行\n" +
		"-第一版部署说明。\n" +
		"+改过的部署说明。\n" +
		"0123456789abcdef0123456789abcdef01234567\x1f0123456\x1fweave:agent\x1f" +
		"2026-11-28T09:00:00+08:00\x1fcreate projects/weave/ops.md\n" +
		"diff --git a/x.md b/x.md\n" +
		"--- /dev/null\n" +
		"+++ b/x.md\n" +
		"@@ -0,0 +1,2 @@\n" +
		"+第一行\n" +
		"+第二行\n"
	list := parseWikiLog(out)
	if len(list) != 2 {
		t.Fatalf("解析出 %d 条 commit，期望 2", len(list))
	}
	// 第一条：一次替换，加 1 删 1；文件头的 +++/--- 不能算进增删行数。
	if c := list[0]; c.Short != "a1b2c3d" || c.Author != "weave:human" ||
		c.Subject != "write projects/weave/ops.md" || c.Add != 1 || c.Del != 1 {
		t.Fatalf("第一条 = %+v", c)
	}
	if c := list[0]; c.When.Year() != 2026 || c.When.Hour() != 14 {
		t.Fatalf("第一条时间 = %v", c.When)
	}
	// 第二条：新增文件，两行全是加。
	if c := list[1]; c.Add != 2 || c.Del != 0 || c.Subject != "create projects/weave/ops.md" {
		t.Fatalf("第二条 = %+v", c)
	}
}

// TestCountPatchLines 单独校验增删行计数：只认行首的 + / -，
// 文件头的 +++ / --- 与 hunk 头都不算，纯二进制段记 0。
func TestCountPatchLines(t *testing.T) {
	lines := []string{
		"diff --git a/x.md b/x.md",
		"--- a/x.md",
		"+++ b/x.md",
		"@@ -1,3 +1,3 @@",
		" 上下文",
		"-旧行一",
		"-旧行二",
		"+新行一",
		"\\ No newline at end of file",
	}
	if add, del := countPatchLines(lines); add != 1 || del != 2 {
		t.Fatalf("countPatchLines = +%d -%d", add, del)
	}
	if add, del := countPatchLines([]string{"Binary files a/x and b/x differ"}); add != 0 || del != 0 {
		t.Fatalf("二进制段 = +%d -%d", add, del)
	}
}

// TestWikiHistoryPath 校验 /wiki/{path}/history 与普通页面路径不会互相吃掉。
func TestWikiHistoryPath(t *testing.T) {
	if p, ok := wikiHistoryPath("/wiki/projects/weave/ops.md/history"); !ok || p != "projects/weave/ops.md" {
		t.Fatalf("history 路径 = %q %v", p, ok)
	}
	// 普通页面不是历史页，交给 handleWikiPage。
	if _, ok := wikiHistoryPath("/wiki/projects/weave/ops.md"); ok {
		t.Fatal("普通页面被判成了历史页")
	}
	// 少一层目录时按字面剥掉后缀：/wiki/topics/history 解成页面 topics。
	if p, ok := wikiHistoryPath("/wiki/topics/history"); !ok || p != "topics" {
		t.Fatalf("两层路径 = %q %v", p, ok)
	}
}
