package weave

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// reviewFixture 造一个临时 git 仓库加一个临时库。
func reviewFixture(t *testing.T, files map[string]string) (*ReviewStore, string, func()) {
	t.Helper()
	repo := t.TempDir()
	gitRun(t, repo, "init", "-q")
	gitRun(t, repo, "config", "user.email", "a@b")
	gitRun(t, repo, "config", "user.name", "t")
	writeFiles(t, repo, files)
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "commit", "-qm", "init")

	db, err := Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	st := &ReviewStore{DB: db, GitDir: repo, Author: "human",
		Now: func() time.Time { return time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC) }}
	return st, repo, func() { db.Close() }
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestCollectWorktree 校验 HEAD..WORKTREE 采到未提交改动的 stat 与 patch。
func TestCollectWorktree(t *testing.T) {
	_, repo, closer := reviewFixture(t, map[string]string{"f.txt": "line1\n"})
	defer closer()
	writeFiles(t, repo, map[string]string{"f.txt": "line1\nline2\n"})

	d, err := Collect(repo, "HEAD..WORKTREE")
	if err != nil {
		t.Fatal(err)
	}
	if d.HeadSHA != HeadWorktree || len(d.BaseSHA) != 40 {
		t.Fatalf("base=%q head=%q", d.BaseSHA, d.HeadSHA)
	}
	if len(d.Files) != 1 || d.Files[0] != (DiffFile{Path: "f.txt", Add: 1, Del: 0}) {
		t.Fatalf("files=%+v", d.Files)
	}
	if !strings.Contains(d.Patch, "+line2") || !strings.Contains(d.Patch, "--- a/f.txt") {
		t.Fatalf("patch=%q", d.Patch)
	}
	if d.Bytes != int64(len(d.Patch)) || d.Truncated {
		t.Fatalf("bytes=%d len=%d truncated=%v", d.Bytes, len(d.Patch), d.Truncated)
	}
}

// TestCollectRangeRenames 校验 A..B 采集、重命名与删除文件的 stat。
func TestCollectRangeRenames(t *testing.T) {
	_, repo, closer := reviewFixture(t, map[string]string{"old.txt": "a\nb\nc\n", "del.txt": "x\ny\n"})
	defer closer()
	gitRun(t, repo, "mv", "old.txt", "new.txt")
	writeFiles(t, repo, map[string]string{"new.txt": "a\nB\nc\n"})
	gitRun(t, repo, "rm", "-q", "del.txt")
	gitRun(t, repo, "commit", "-qam", "second")

	d, err := Collect(repo, "HEAD~1..HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if d.HeadSHA == HeadWorktree || len(d.HeadSHA) != 40 || d.BaseSHA == d.HeadSHA {
		t.Fatalf("base=%q head=%q", d.BaseSHA, d.HeadSHA)
	}
	got := map[string]DiffFile{}
	for _, f := range d.Files {
		got[f.Path] = f
	}
	if got["del.txt"] != (DiffFile{Path: "del.txt", Add: 0, Del: 2}) {
		t.Fatalf("files=%+v", d.Files)
	}
	if _, ok := got["old.txt => new.txt"]; !ok {
		t.Fatalf("rename 没记到目标路径: %+v", d.Files)
	}
	if !strings.Contains(d.Patch, "rename to new.txt") {
		t.Fatalf("patch=%q", d.Patch)
	}
}

// TestCollectBadRange 校验非法 range 与不存在的仓库都报错。
func TestCollectBadRange(t *testing.T) {
	_, repo, closer := reviewFixture(t, map[string]string{"f.txt": "1\n"})
	defer closer()
	if _, err := Collect(repo, "HEAD"); err == nil {
		t.Fatal("缺少 .. 应当报错")
	}
	if _, err := Collect(repo, "nope..HEAD"); err == nil {
		t.Fatal("不存在的 ref 应当报错")
	}
}

// TestTruncatePatch 校验超限只截前 N 字节并保留原始大小。
func TestTruncatePatch(t *testing.T) {
	p := strings.Repeat("a", 10) + "中文"
	out, n := truncatePatch(p, 11)
	if out != strings.Repeat("a", 10) {
		t.Fatalf("out=%q（切点应退到 rune 边界）", out)
	}
	if n != int64(len(p)) {
		t.Fatalf("bytes=%d want %d", n, len(p))
	}
	if out2, n2 := truncatePatch("abc", 10); out2 != "abc" || n2 != 3 {
		t.Fatalf("未超限不应改动: %q %d", out2, n2)
	}
}

// TestSideLines 校验两侧行号推进：删除行以 "---" 开头时不会被当成文件头。
func TestSideLines(t *testing.T) {
	patch := `diff --git a/f.txt b/f.txt
--- a/f.txt
+++ b/f.txt
@@ -1,3 +1,3 @@
 ctx
---old
+++new
 ctx2
`
	m := sideLines(patch)
	old, new := m["f.txt"]["old"], m["f.txt"]["new"]
	if len(old) != 3 || old[1].Num != 2 || old[1].Text != "--old" {
		t.Fatalf("old=%+v", old)
	}
	if len(new) != 3 || new[1].Num != 2 || new[1].Text != "++new" {
		t.Fatalf("new=%+v", new)
	}
	// 新增文件的 old 侧是 /dev/null，不该出现条目。
	add := sideLines("diff --git a/n.txt b/n.txt\nnew file mode 100644\n--- /dev/null\n+++ b/n.txt\n@@ -0,0 +1,2 @@\n+x\n+y\n")
	if _, ok := add["n.txt"]["old"]; ok {
		t.Fatalf("新增文件不该有 old 行: %+v", add)
	}
	if len(add["n.txt"]["new"]) != 2 {
		t.Fatalf("new=%+v", add["n.txt"]["new"])
	}
}

// TestReviewLifecycle 校验 open→comment→submit→reply→done 的状态机。
func TestReviewLifecycle(t *testing.T) {
	st, repo, closer := reviewFixture(t, map[string]string{"f.txt": "line1\n"})
	defer closer()
	writeFiles(t, repo, map[string]string{"f.txt": "line1\nline2\n"})

	rv, err := st.Open("HEAD..WORKTREE")
	if err != nil {
		t.Fatal(err)
	}
	if rv.Status != ReviewDraft || rv.Round != 1 || rv.TargetType != "diff" || rv.Diff == nil {
		t.Fatalf("open=%+v", rv)
	}
	if !strings.HasPrefix(rv.ID, "rv-") || len(rv.ID) != 11 {
		t.Fatalf("id=%q", rv.ID)
	}
	if _, err := st.Done(rv.ID); err == nil {
		t.Fatal("draft 直接 done 应当报错")
	}

	c, err := st.AddComment(rv.ID, Comment{Path: "f.txt", Side: "new", Line: 2,
		Disposition: DispositionBlocking, Body: "这里不要这样"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != CommentOpen || c.BaseSHA != rv.Diff.BaseSHA {
		t.Fatalf("comment=%+v", c)
	}

	sub, err := st.Submit(rv.ID, VerdictRequestChanges, "改一下")
	if err != nil {
		t.Fatal(err)
	}
	if sub.Status != ReviewSubmitted || sub.SubmittedAt == "" || sub.Verdict != VerdictRequestChanges {
		t.Fatalf("submit=%+v", sub)
	}
	var oe *OpenCommentsError
	if _, err := st.Done(rv.ID); !errors.As(err, &oe) || oe.Count != 1 {
		t.Fatalf("done 应报剩余 1 条，得到 %v", err)
	}

	repl, err := st.Reply(rv.ID, c.ID, CommentResolved, "已改")
	if err != nil {
		t.Fatal(err)
	}
	if repl.Status != ReviewAddressed || repl.Comments[0].Status != CommentResolved ||
		repl.Comments[0].ResolveNote != "已改" || repl.Comments[0].ResolvedAt == "" {
		t.Fatalf("reply=%+v", repl)
	}
	done, err := st.Done(rv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done.Status != ReviewAddressed {
		t.Fatalf("done=%+v", done)
	}
	if _, err := st.Submit(rv.ID, VerdictApprove, ""); err == nil {
		t.Fatal("addressed 之后不能再 submit")
	}
}

// TestAddCommentValidation 校验锚点落在 patch 范围内、分级与 side 合法。
func TestAddCommentValidation(t *testing.T) {
	st, repo, closer := reviewFixture(t, map[string]string{"f.txt": "line1\n"})
	defer closer()
	writeFiles(t, repo, map[string]string{"f.txt": "line1\nline2\n"})
	rv, err := st.Open("HEAD..WORKTREE")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		c    Comment
		want string
	}{
		{"分级非法", Comment{Path: "f.txt", Side: "new", Line: 2, Disposition: "praise", Body: "x"}, "disposition"},
		{"文件不在 patch", Comment{Path: "nope.txt", Side: "new", Line: 1, Disposition: DispositionNit, Body: "x"}, "本轮 patch 里没有"},
		{"行号越界", Comment{Path: "f.txt", Side: "new", Line: 99, Disposition: DispositionNit, Body: "x"}, "line 超出范围"},
		{"side 非法", Comment{Path: "f.txt", Side: "both", Line: 1, Disposition: DispositionNit, Body: "x"}, "--side 应是"},
		{"正文为空", Comment{Path: "f.txt", Side: "new", Line: 2, Disposition: DispositionNit, Body: " "}, "--body 不能为空"},
	}
	for _, tc := range cases {
		_, err := st.AddComment(rv.ID, tc.c)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err=%v，期望包含 %q", tc.name, err, tc.want)
		}
	}
	// 新增文件没有 old 侧，必须明确拒绝。
	writeFiles(t, repo, map[string]string{"g.txt": "new file\n"})
	gitRun(t, repo, "add", "-N", "g.txt")
	if _, err := st.Open("HEAD..WORKTREE"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddComment(rv.ID, Comment{Path: "g.txt", Side: "old", Line: 1,
		Disposition: DispositionNit, Body: "x"}); err == nil ||
		!strings.Contains(err.Error(), "只出现在另一侧") {
		t.Fatalf("新增文件的 old 侧应当报错，得到 %v", err)
	}
}

// TestReplyValidation 校验 reply 与 submit 的参数校验。
func TestReplyValidation(t *testing.T) {
	st, repo, closer := reviewFixture(t, map[string]string{"f.txt": "line1\n"})
	defer closer()
	writeFiles(t, repo, map[string]string{"f.txt": "line1\nline2\n"})
	rv, err := st.Open("HEAD..WORKTREE")
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.AddComment(rv.ID, Comment{Path: "f.txt", Side: "new", Line: 2,
		Disposition: DispositionNit, Body: "小问题"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Submit(rv.ID, "lgtm", ""); err == nil {
		t.Fatal("非法 verdict 应当报错")
	}
	if _, err := st.Reply(rv.ID, c.ID, CommentOutdated, ""); err == nil {
		t.Fatal("reply 只能 resolved|wontfix")
	}
	if _, err := st.Reply(rv.ID, "c-nope", CommentResolved, ""); !errors.Is(err, ErrCommentNotFound) {
		t.Fatalf("不存在的批注应报 ErrCommentNotFound，得到 %v", err)
	}
	if _, err := st.Show("rv-nope"); !errors.Is(err, ErrReviewNotFound) {
		t.Fatalf("不存在的 review 应报 ErrReviewNotFound，得到 %v", err)
	}
	if _, err := st.Submit(rv.ID, VerdictComment, "先看看"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Reply(rv.ID, c.ID, CommentWontfix, "不改"); err != nil {
		t.Fatal(err)
	}
	got, err := st.Show(rv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != ReviewAddressed || got.Comments[0].Status != CommentWontfix {
		t.Fatalf("wontfix 之后应转 addressed: %+v", got)
	}
}

// TestReopenRelocates 校验同一 (repo,range) 再次 open 时升轮并重定位批注，
// 文本找不到的批注转 outdated 而不是被删掉。
func TestReopenRelocates(t *testing.T) {
	st, repo, closer := reviewFixture(t, map[string]string{"f.txt": "line1\n"})
	defer closer()
	writeFiles(t, repo, map[string]string{"f.txt": "line1\nline2\n"})
	rv, err := st.Open("HEAD..WORKTREE")
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.AddComment(rv.ID, Comment{Path: "f.txt", Side: "new", Line: 2,
		Disposition: DispositionBlocking, Body: "这里不要这样"})
	if err != nil {
		t.Fatal(err)
	}

	// 顶部插入一行：同一条批注应当跟到第 3 行。
	writeFiles(t, repo, map[string]string{"f.txt": "zero\nline1\nline2\n"})
	rv2, err := st.Open("HEAD..WORKTREE")
	if err != nil {
		t.Fatal(err)
	}
	if rv2.ID != rv.ID || rv2.Round != 2 || rv2.Status != ReviewDraft || rv2.Relocated != 1 || rv2.Outdated != 0 {
		t.Fatalf("第二次 open=%+v", rv2)
	}
	if len(rv2.Comments) != 1 || rv2.Comments[0].Line != 3 || rv2.Comments[0].Status != CommentOpen {
		t.Fatalf("批注没跟着文本走: %+v", rv2.Comments)
	}
	if rv2.Comments[0].ID != c.ID {
		t.Fatalf("批注 id 变了: %+v", rv2.Comments[0])
	}

	// 改掉那一行的内容：定位不到，转 outdated 且保留正文。
	writeFiles(t, repo, map[string]string{"f.txt": "zero\nline1\nline2-rewritten\n"})
	rv3, err := st.Open("HEAD..WORKTREE")
	if err != nil {
		t.Fatal(err)
	}
	if rv3.Round != 3 || rv3.Relocated != 0 || rv3.Outdated != 1 {
		t.Fatalf("第三次 open=%+v", rv3)
	}
	if len(rv3.Comments) != 1 || rv3.Comments[0].Status != CommentOutdated ||
		rv3.Comments[0].Body != "这里不要这样" {
		t.Fatalf("过期批注应保留并转 outdated: %+v", rv3.Comments)
	}
}

// TestListReviews 校验按状态过滤与 open 计数。
func TestListReviews(t *testing.T) {
	st, repo, closer := reviewFixture(t, map[string]string{"f.txt": "line1\n"})
	defer closer()
	writeFiles(t, repo, map[string]string{"f.txt": "line1\nline2\n"})
	rv, err := st.Open("HEAD..WORKTREE")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddComment(rv.ID, Comment{Path: "f.txt", Side: "new", Line: 2,
		Disposition: DispositionSuggested, Body: "抽个函数"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Submit(rv.ID, VerdictRequestChanges, "改一下"); err != nil {
		t.Fatal(err)
	}
	sub, err := st.List(ReviewSubmitted)
	if err != nil {
		t.Fatal(err)
	}
	if len(sub) != 1 || sub[0].Open != 1 || sub[0].Total != 1 || sub[0].Summary != "改一下" {
		t.Fatalf("submitted=%+v", sub)
	}
	if draft, err := st.List(ReviewDraft); err != nil || len(draft) != 0 {
		t.Fatalf("draft=%+v err=%v", draft, err)
	}
	if all, err := st.List(""); err != nil || len(all) != 1 {
		t.Fatalf("all=%+v err=%v", all, err)
	}
}
