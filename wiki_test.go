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

// wikiFixture 在临时数据目录里铺库与 wiki 仓库。
func wikiFixture(t *testing.T) (*Wiki, func()) {
	t.Helper()
	home, _ := fixture(t)
	ix, closer := newIndexer(t, home, filepath.Join(t.TempDir(), "w.db"))
	if _, err := ix.Index(); err != nil {
		t.Fatal(err)
	}
	w := &Wiki{Dir: filepath.Join(t.TempDir(), "wiki"), DB: ix.DB,
		Now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }}
	return w, closer
}

// gitLog 取 wiki 仓库的提交记录。
func gitLog(t *testing.T, dir string, n int) []string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "log", "--oneline", "-n", "1", "--skip", "0").Output()
	if err != nil {
		return nil
	}
	full, err := exec.Command("git", "-C", dir, "log", "--format=%h %an %s").Output()
	if err != nil {
		_ = out
		return nil
	}
	lines := strings.Split(strings.TrimSpace(string(full)), "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return lines
}

// TestWikiWriteCommits 校验写入落盘并产生 git commit，author 随身份变化。
func TestWikiWriteCommits(t *testing.T) {
	w, closer := wikiFixture(t)
	defer closer()

	res, err := w.Write(WriteOpts{Path: "topics/nginx-502", Body: "# nginx 502\n\n上游超时。\n"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Created || res.Title != "nginx 502" {
		t.Fatalf("write result = %+v", res)
	}
	body, err := os.ReadFile(filepath.Join(w.Dir, "topics", "nginx-502.md"))
	if err != nil {
		t.Fatal(err)
	}
	if HashBody(string(body)) != res.Hash {
		t.Fatalf("hash 与磁盘不符: %s vs %s", HashBody(string(body)), res.Hash)
	}
	log := gitLog(t, w.Dir, 5)
	if len(log) != 1 || !strings.Contains(log[0], wikiAuthorHuman) {
		t.Fatalf("git log = %v", log)
	}

	if _, err := w.Write(WriteOpts{Path: "topics/nginx-502", Body: "# nginx 502\n\n新的结论。\n", Agent: true, Force: true}); err != nil {
		t.Fatal(err)
	}
	log = gitLog(t, w.Dir, 5)
	if len(log) != 2 || !strings.Contains(log[0], wikiAuthorAgent) {
		t.Fatalf("agent 提交后 git log = %v", log)
	}
}

// TestWikiBaseHashConflict 校验乐观锁：错误的 base_hash 返回 ConflictError 且不落盘。
func TestWikiBaseHashConflict(t *testing.T) {
	w, closer := wikiFixture(t)
	defer closer()

	res, err := w.Write(WriteOpts{Path: "index.md", Body: "# 首页\n"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.Write(WriteOpts{Path: "index.md", Body: "覆盖\n", BaseHash: "deadbeef"})
	var ce *ConflictError
	if !errors.As(err, &ce) {
		t.Fatalf("期望 ConflictError，得到 %v", err)
	}
	if ce.CurrentHash != res.Hash {
		t.Fatalf("current_hash = %s，期望 %s", ce.CurrentHash, res.Hash)
	}
	body, _ := os.ReadFile(filepath.Join(w.Dir, "index.md"))
	if string(body) != "# 首页\n" {
		t.Fatalf("冲突后磁盘被改写: %q", body)
	}
	if _, err := w.Write(WriteOpts{Path: "index.md", Body: "# 首页 v2\n", BaseHash: res.Hash}); err != nil {
		t.Fatalf("正确 base_hash 应成功: %v", err)
	}
}

// TestWikiAutoRegion 校验 auto 区只替换标记之间，human 区保留；agent 无 auto 区被拒。
func TestWikiAutoRegion(t *testing.T) {
	w, closer := wikiFixture(t)
	defer closer()

	first := "# 排查\n\n" + wikiAutoStart + "\n旧内容\n" + wikiAutoEnd + "\n\n## 我的备注\n人手写的内容\n"
	if _, err := w.Write(WriteOpts{Path: "topics/a.md", Body: first}); err != nil {
		t.Fatal(err)
	}
	second := "# 排查\n\n" + wikiAutoStart + "\n改成别的内容\n" + wikiAutoEnd + "\n"
	if _, err := w.Write(WriteOpts{Path: "topics/a.md", Body: second, Agent: true}); err != nil {
		t.Fatal(err)
	}
	got, err := w.Read("topics/a.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Body, "人手写的内容") {
		t.Fatalf("human 区被覆盖: %q", got.Body)
	}
	if !strings.Contains(got.Body, "改成别的内容") || strings.Contains(got.Body, "旧内容") {
		t.Fatalf("auto 区没有按预期替换: %q", got.Body)
	}

	if _, err := w.Write(WriteOpts{Path: "topics/plain.md", Body: "# 纯人写\n"}); err != nil {
		t.Fatal(err)
	}
	_, err = w.Write(WriteOpts{Path: "topics/plain.md", Body: "# agent 改\n", Agent: true})
	if !errors.Is(err, ErrHumanRegion) {
		t.Fatalf("agent 覆盖无 auto 区页面应被拒，得到 %v", err)
	}
	if _, err := w.Write(WriteOpts{Path: "topics/plain.md", Body: "# 覆盖\n", Agent: true, Force: true}); err != nil {
		t.Fatalf("--force 应放行: %v", err)
	}
}

// TestWikiLinksAndBacklinks 校验 [[link]] 建图、反链查询与 broken 标记。
func TestWikiLinksAndBacklinks(t *testing.T) {
	w, closer := wikiFixture(t)
	defer closer()

	if _, err := w.Write(WriteOpts{Path: "topics/nginx-502.md",
		Body: "# 502\n\n见 [[topics/nginx-timeouts|超时与重试]] 与 [[/topics/missing]]。\n"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(WriteOpts{Path: "topics/nginx-timeouts.md", Body: "# 超时\n"}); err != nil {
		t.Fatal(err)
	}
	got, err := w.Read("topics/nginx-502")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Links) != 2 {
		t.Fatalf("出链 = %+v", got.Links)
	}
	if got.Links[0].To != "topics/nginx-timeouts.md" || got.Links[0].Anchor != "超时与重试" {
		t.Fatalf("首条出链 = %+v", got.Links[0])
	}
	if !got.Links[1].Broken {
		t.Fatalf("缺失目标应标 broken: %+v", got.Links[1])
	}
	back, err := w.Backlinks("topics/nginx-timeouts.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(back) != 1 || back[0].From != "topics/nginx-502.md" {
		t.Fatalf("反链 = %+v", back)
	}

	// 重写时先清旧边再插新边。
	if _, err := w.Write(WriteOpts{Path: "topics/nginx-502.md", Body: "# 502\n\n不再引用。\n", Force: true}); err != nil {
		t.Fatal(err)
	}
	back, _ = w.Backlinks("topics/nginx-timeouts.md")
	if len(back) != 0 {
		t.Fatalf("重写后反链应清空: %+v", back)
	}
}

// TestWikiSources 校验 sources 解析与 broken-source 标注。
func TestWikiSources(t *testing.T) {
	w, closer := wikiFixture(t)
	defer closer()

	var sid int64
	if err := w.DB.QueryRow(`SELECT id FROM sessions ORDER BY id LIMIT 1`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	good := itoa(sid) + ":0-1"
	body := "<!-- weave:sources " + good + ",9999:5 -->\n# 有来源\n"
	res, err := w.Write(WriteOpts{Path: "topics/src.md", Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Sources) != 2 || res.Sources[0] != good {
		t.Fatalf("sources = %v", res.Sources)
	}
	var warns string
	for _, s := range res.Warn {
		warns += s + " "
	}
	if !strings.Contains(warns, "broken-source: 9999:5") {
		t.Fatalf("warnings = %v", res.Warn)
	}
	pg, err := w.Read("topics/src.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(pg.Broken) != 1 || pg.Broken[0] != "9999:5" {
		t.Fatalf("broken = %v", pg.Broken)
	}
}

// TestWikiStatusBySources 校验：无 sources 只能 draft，合法 sources 才 published。
func TestWikiStatusBySources(t *testing.T) {
	w, closer := wikiFixture(t)
	defer closer()

	res, err := w.Write(WriteOpts{Path: "topics/bare.md", Body: "# 无源\n结论\n"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != PageStatusDraft {
		t.Fatalf("无 sources 的状态 = %q", res.Status)
	}
	if !warnHas(res.Warn, "无 sources") || len(res.Hint) != 1 {
		t.Fatalf("warnings = %v hints = %v", res.Warn, res.Hint)
	}
	if pg, err := w.Read("topics/bare.md"); err != nil || pg.Status != PageStatusDraft {
		t.Fatalf("read status = %+v err = %v", pg.Status, err)
	}

	var sid int64
	if err := w.DB.QueryRow(`SELECT id FROM sessions ORDER BY id LIMIT 1`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	good := itoa(sid) + ":0-1"
	res, err = w.Write(WriteOpts{Path: "topics/sourced.md",
		Body: "<!-- weave:sources " + good + " -->\n# 有源\n"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != PageStatusPublished || len(res.Warn) != 0 {
		t.Fatalf("合法 sources 的状态 = %q warnings = %v", res.Status, res.Warn)
	}

	res, err = w.Write(WriteOpts{Path: "topics/broken.md",
		Body: "<!-- weave:sources 9999:1 -->\n# 断源\n"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != PageStatusDraft || !warnHas(res.Warn, "broken-source: 9999:1") {
		t.Fatalf("坏 sources 的状态 = %q warnings = %v", res.Status, res.Warn)
	}

	res, err = w.Write(WriteOpts{Path: "topics/forced.md", Body: "# 强发\n", ForcePublish: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != PageStatusPublished || !warnHas(res.Warn, "无 sources") {
		t.Fatalf("--force-publish 的状态 = %q warnings = %v", res.Status, res.Warn)
	}
	if pg, _ := w.Read("topics/forced.md"); pg.Status != PageStatusPublished {
		t.Fatalf("force-publish 落库状态 = %q", pg.Status)
	}
	if items, err := w.List(""); err != nil {
		t.Fatal(err)
	} else {
		if len(items) != 4 {
			t.Fatalf("ls = %+v", items)
		}
		for _, it := range items {
			if it.Path == "topics/forced.md" && it.Status != PageStatusPublished {
				t.Fatalf("force-publish 在 ls 里被降级: %q", it.Status)
			}
		}
	}

	// 正文没变也报同样的纪律，不能因为跳过 commit 就静默。
	res, err = w.Write(WriteOpts{Path: "topics/bare.md", Body: "# 无源\n结论\n"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != PageStatusDraft || !warnHas(res.Warn, "无 sources") {
		t.Fatalf("重复写入的状态 = %q warnings = %v", res.Status, res.Warn)
	}
	// 旧的无来源页再写一次也还是 draft：只有 --force-publish 能把它抬回 published。
	res, err = w.Write(WriteOpts{Path: "topics/bare.md", Body: "# 无源\n换个结论\n"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != PageStatusDraft {
		t.Fatalf("无来源旧页重写的状态 = %q", res.Status)
	}
}

// TestWikiLint 校验 lint 的清单，以及 --fix 只降级无来源的 published。
func TestWikiLint(t *testing.T) {
	w, closer := wikiFixture(t)
	defer closer()

	if _, err := w.Write(WriteOpts{Path: "topics/no-source.md", Body: "# 无源\n"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(WriteOpts{Path: "topics/hub.md",
		Body: "# 枢纽\n\n[[topics/no-source]] 与 [[topics/nowhere]]\n"}); err != nil {
		t.Fatal(err)
	}
	rep, err := w.Lint(false)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(rep.NoSources, "topics/no-source.md") || !contains(rep.NoSources, "topics/hub.md") {
		t.Fatalf("无来源清单 = %v", rep.NoSources)
	}
	if len(rep.BrokenLinks) != 1 || !strings.Contains(rep.BrokenLinks[0], "topics/nowhere.md") {
		t.Fatalf("断链清单 = %v", rep.BrokenLinks)
	}
	// 两页都没人引用自己以外的东西：hub 指向 no-source，所以 no-source 不是孤儿。
	if !contains(rep.Orphans, "topics/hub.md") || contains(rep.Orphans, "topics/no-source.md") {
		t.Fatalf("孤儿清单 = %v", rep.Orphans)
	}
	if len(rep.Fixed) != 0 {
		t.Fatalf("不带 --fix 不应降级: %v", rep.Fixed)
	}

	// 模拟存量：库里存着 published，但页面没有 sources。
	if _, err := w.DB.Exec(`UPDATE pages SET status='published' WHERE path='topics/hub.md'`); err != nil {
		t.Fatal(err)
	}
	rep, err = w.Lint(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Fixed) != 1 || rep.Fixed[0] != "topics/hub.md" {
		t.Fatalf("降级清单 = %v", rep.Fixed)
	}
	var status string
	if err := w.DB.QueryRow(`SELECT status FROM pages WHERE path='topics/hub.md'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != PageStatusDraft {
		t.Fatalf("降级后库里的状态 = %q", status)
	}
}

// warnHas 判断告警里有没有包含 sub 的一条。
func warnHas(warns []string, sub string) bool {
	for _, w := range warns {
		if strings.Contains(w, sub) {
			return true
		}
	}
	return false
}

// contains 判断字符串切片里有没有 v。
func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// TestWikiRebuildFromDisk 校验删掉派生表后能从 wiki/ 目录重建。
func TestWikiRebuildFromDisk(t *testing.T) {
	w, closer := wikiFixture(t)
	defer closer()

	if _, err := w.Write(WriteOpts{Path: "topics/x.md", Body: "# X\n\n[[topics/y]]\n"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(WriteOpts{Path: "topics/y.md", Body: "# Y\n"}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DELETE FROM pages`, `DELETE FROM wiki_links`, `DELETE FROM pages_fts`} {
		if _, err := w.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.Rebuild(); err != nil {
		t.Fatal(err)
	}
	back, err := w.Backlinks("topics/y.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(back) != 1 || back[0].From != "topics/x.md" {
		t.Fatalf("重建后反链 = %+v", back)
	}
	items, err := w.List("topics/")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("重建后 ls = %+v", items)
	}
}

// TestWikiPatch 校验替换写入与 human 区内容保留。
func TestWikiPatch(t *testing.T) {
	w, closer := wikiFixture(t)
	defer closer()

	body := "# 页\n\n" + wikiAutoStart + "\n旧值 A\n" + wikiAutoEnd + "\n\n## 备注\n人写的 B\n"
	if _, err := w.Write(WriteOpts{Path: "p.md", Body: body}); err != nil {
		t.Fatal(err)
	}
	res, err := w.Patch("p.md", "旧值 A", "新值 C", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Hash == "" {
		t.Fatalf("patch 结果 = %+v", res)
	}
	got, _ := w.Read("p.md")
	if !strings.Contains(got.Body, "新值 C") || !strings.Contains(got.Body, "人写的 B") {
		t.Fatalf("patch 后正文 = %q", got.Body)
	}
	if _, err := w.Patch("p.md", "不存在的文本", "x", "", true); err == nil {
		t.Fatal("替换目标缺失应报错")
	}
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
