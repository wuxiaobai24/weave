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

// eventFP 取某个会话某条事件的完整指纹。
func eventFP(t *testing.T, w *Wiki, sid int64, seq int) string {
	t.Helper()
	var fp string
	if err := w.DB.QueryRow(`SELECT fp FROM events WHERE sid=? AND seq=?`, sid, seq).Scan(&fp); err != nil {
		t.Fatal(err)
	}
	return fp
}

// TestSourceRefStates 校验引用的四态：verified / drifted / broken / weak。
func TestSourceRefStates(t *testing.T) {
	w, closer := wikiFixture(t)
	defer closer()

	var sid int64
	if err := w.DB.QueryRow(`SELECT id FROM sessions ORDER BY id LIMIT 1`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	fp := eventFP(t, w, sid, 0)
	cases := []struct {
		name string
		ref  string
		want SourceRefState
	}{
		{"强引用指纹对得上", itoa(sid) + ":0@" + fp[:8], RefVerified},
		{"强引用范围里全是别的指纹", itoa(sid) + ":0@deadbeef", RefDrifted},
		{"强引用 seq 越界", itoa(sid) + ":900@deadbeef", RefBroken},
		{"不带指纹的旧引用", itoa(sid) + ":0", RefWeak},
		{"旧引用连范围都不存在", itoa(sid) + ":900", RefBroken},
		{"会话不存在", "9999:0@deadbeef", RefBroken},
		{"语法不认识", "垃圾", RefBroken},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := w.sourceState(c.ref); got != c.want {
				t.Fatalf("%s = %q，期望 %q", c.ref, got, c.want)
			}
		})
	}
}

// TestParseSourceRef 校验 @指纹 语法的解析，以及旧写法照旧可用。
func TestParseSourceRef(t *testing.T) {
	cases := []struct {
		in       string
		sid      int64
		from, to int
		fp       string
		ok       bool
	}{
		{"44:120", 44, 120, 120, "", true},
		{"44:120-160", 44, 120, 160, "", true},
		{"44:160-120", 44, 120, 160, "", true},
		{"44:120@a1b2c3d4", 44, 120, 120, "a1b2c3d4", true},
		{"44:120-160@A1B2C3D4", 44, 120, 160, "a1b2c3d4", true},
		{"44", 0, 0, 0, "", false},
		{"0:1", 0, 0, 0, "", false},
		{"44:x", 0, 0, 0, "", false},
	}
	for _, c := range cases {
		sid, from, to, fp, ok := parseSourceRef(c.in)
		if ok != c.ok || sid != c.sid || from != c.from || to != c.to || fp != c.fp {
			t.Fatalf("parseSourceRef(%q) = %d %d %d %q %v，期望 %d %d %d %q %v",
				c.in, sid, from, to, fp, ok, c.sid, c.from, c.to, c.fp, c.ok)
		}
	}
}

// TestWikiWithFingerprints 校验 CLI 自动补指纹时保留手写 @、查不到的进 miss。
func TestWikiWithFingerprints(t *testing.T) {
	w, closer := wikiFixture(t)
	defer closer()

	var sid int64
	if err := w.DB.QueryRow(`SELECT id FROM sessions ORDER BY id LIMIT 1`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	fp := eventFP(t, w, sid, 0)
	out, miss := w.WithFingerprints([]string{
		itoa(sid) + ":0",
		itoa(sid) + ":0@手写值", // 不合法但带 @：照原样保留，由校验环节判 broken
		"9999:0",
	})
	if len(out) != 3 || out[0] != itoa(sid)+":0@"+fp[:8] {
		t.Fatalf("补指纹结果 = %v", out)
	}
	if out[1] != itoa(sid)+":0@手写值" {
		t.Fatalf("手写的 @ 被覆盖: %q", out[1])
	}
	if out[2] != "9999:0" || len(miss) != 1 || miss[0] != "9999:0" {
		t.Fatalf("查不到指纹时应原样保留并报 miss: %v miss=%v", out, miss)
	}
}

// TestWikiDriftedDemotesToDraft 校验端到端：强引用写页面后重索引让引用漂移，页面降级为 draft。
func TestWikiDriftedDemotesToDraft(t *testing.T) {
	home, first := fixture(t)
	dbPath := filepath.Join(t.TempDir(), "w.db")
	ix, closer := newIndexer(t, home, dbPath)
	defer closer()
	if _, err := ix.Index(); err != nil {
		t.Fatal(err)
	}
	w := &Wiki{Dir: filepath.Join(t.TempDir(), "wiki"), DB: ix.DB,
		Now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }}

	var sid int64
	if err := ix.DB.QueryRow(`SELECT id FROM sessions WHERE native_id='aaa'`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	fp := eventFP(t, w, sid, 0)
	ref := itoa(sid) + ":0@" + fp[:8]
	res, err := w.Write(WriteOpts{Path: "topics/strong.md",
		Body: "<!-- weave:sources " + ref + " -->\n# 强引用\n\n有指纹的结论。\n"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != PageStatusPublished {
		t.Fatalf("强引用对的上的页面状态 = %q，期望 published（warnings=%v）", res.Status, res.Warn)
	}
	if pg, err := w.Read("topics/strong.md"); err != nil || pg.Refs[0].State != RefVerified {
		t.Fatalf("read 的引用状态 = %+v err=%v", pg.Refs, err)
	}

	// 在文件最前面插一条消息：原来 seq=0 的内容被挤到 seq=1，强引用指到的那条变了。
	write(t, first, `{"type":"session","id":"aaa","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/proj"}
{"type":"message","timestamp":"2026-01-01T00:00:00.500Z","message":{"role":"user","content":[{"type":"text","text":"新插入的一条"}]}}
{"type":"message","timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"user","content":[{"type":"text","text":"线上请求超时怎么查"}]}}
`)
	bumpMtime(t, first)
	if _, err := ix.Index(); err != nil {
		t.Fatal(err)
	}

	res, err = w.Write(WriteOpts{Path: "topics/strong.md",
		Body: "<!-- weave:sources " + ref + " -->\n# 强引用\n\n有指纹的结论。\n"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != PageStatusDraft {
		t.Fatalf("引用漂移后状态 = %q，期望降级为 draft", res.Status)
	}
	if !warnHas(res.Warn, "的内容已变化，引用不再对应原文") {
		t.Fatalf("warnings 里没有逐条漂移说明: %v", res.Warn)
	}
	if !warnHas(res.Warn, itoa(sid)+":0 ") {
		t.Fatalf("漂移说明没有点名是哪一条引用: %v", res.Warn)
	}
	if got := w.storedStatus("topics/strong.md"); got != PageStatusDraft {
		t.Fatalf("落库状态 = %q，期望 draft", got)
	}
	pg, err := w.Read("topics/strong.md")
	if err != nil {
		t.Fatal(err)
	}
	if pg.Refs[0].State != RefDrifted {
		t.Fatalf("read 的引用状态 = %q，期望 drifted", pg.Refs[0].State)
	}
}

// TestWikiWeakRefStaysPublished 校验不带指纹的旧引用仍能撑住 published，只是提醒可能漂移。
func TestWikiWeakRefStaysPublished(t *testing.T) {
	w, closer := wikiFixture(t)
	defer closer()

	var sid int64
	if err := w.DB.QueryRow(`SELECT id FROM sessions ORDER BY id LIMIT 1`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	res, err := w.Write(WriteOpts{Path: "topics/weak.md",
		Body: "<!-- weave:sources " + itoa(sid) + ":0 -->\n# 弱引用\n"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != PageStatusPublished {
		t.Fatalf("弱引用页面状态 = %q，期望 published", res.Status)
	}
	pg, err := w.Read("topics/weak.md")
	if err != nil {
		t.Fatal(err)
	}
	if pg.Refs[0].State != RefWeak {
		t.Fatalf("引用状态 = %q，期望 weak", pg.Refs[0].State)
	}
}

// TestWikiConfirm 校验确认与发布的分离：draft 与漂移引用拒绝确认，正常路径写下戳。
func TestWikiConfirm(t *testing.T) {
	w, closer := wikiFixture(t)
	defer closer()

	var sid int64
	if err := w.DB.QueryRow(`SELECT id FROM sessions ORDER BY id LIMIT 1`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	fp := eventFP(t, w, sid, 0)
	ref := itoa(sid) + ":0@" + fp[:8]
	if _, err := w.Write(WriteOpts{Path: "topics/ok.md",
		Body: "<!-- weave:sources " + ref + " -->\n# 可确认\n"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(WriteOpts{Path: "topics/bare.md", Body: "# 无源\n"}); err != nil {
		t.Fatal(err)
	}

	// draft 页面拒绝确认：没有足够出处可核。
	if _, err := w.Confirm("topics/bare.md", "human:tester"); err == nil ||
		!strings.Contains(err.Error(), "还是 draft") {
		t.Fatalf("draft 页确认 error = %v", err)
	}

	res, err := w.Confirm("topics/ok.md", "human:tester")
	if err != nil {
		t.Fatal(err)
	}
	if res.ConfirmedBy != "human:tester" || res.ConfirmedAt == "" {
		t.Fatalf("确认结果 = %+v", res)
	}
	pg, err := w.Read("topics/ok.md")
	if err != nil {
		t.Fatal(err)
	}
	if pg.ConfirmedBy != "human:tester" || pg.ConfirmedAt == "" || pg.Status != PageStatusPublished {
		t.Fatalf("确认后 read = %+v", pg)
	}

	// 有漂移引用时拒绝确认，并把是哪一条说清。
	if _, err := w.Write(WriteOpts{Path: "topics/drift.md",
		Body: "<!-- weave:sources " + itoa(sid) + ":0@deadbeef -->\n# 漂了\n", ForcePublish: true}); err != nil {
		t.Fatal(err)
	}
	_, err = w.Confirm("topics/drift.md", "human:tester")
	if err == nil || !strings.Contains(err.Error(), itoa(sid)+":0 的内容已变化") {
		t.Fatalf("漂移页确认 error = %v", err)
	}
}

// TestWikiConfirmClearedOnDrift 校验确认戳绑在这一份正文上：正文变了或引用漂了就清掉。
func TestWikiConfirmClearedOnDrift(t *testing.T) {
	w, closer := wikiFixture(t)
	defer closer()

	var sid int64
	if err := w.DB.QueryRow(`SELECT id FROM sessions ORDER BY id LIMIT 1`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	fp := eventFP(t, w, sid, 0)
	body := "<!-- weave:sources " + itoa(sid) + ":0@" + fp[:8] + " -->\n# 可确认\n\n结论一段。\n"
	if _, err := w.Write(WriteOpts{Path: "topics/c.md", Body: body}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Confirm("topics/c.md", "human:tester"); err != nil {
		t.Fatal(err)
	}
	// 只重索引、正文没变：确认要留着。
	if _, err := w.Write(WriteOpts{Path: "topics/c.md", Body: body}); err != nil {
		t.Fatal(err)
	}
	if _, by := w.Confirmed("topics/c.md"); by != "human:tester" {
		t.Fatalf("正文没变的重复写入把确认清掉了，confirmed_by = %q", by)
	}
	// 正文变了：确认跟着失效。
	if _, err := w.Write(WriteOpts{Path: "topics/c.md", Body: body + "\n再补一句。\n"}); err != nil {
		t.Fatal(err)
	}
	if at, _ := w.Confirmed("topics/c.md"); at != "" {
		t.Fatalf("正文改动后确认戳还在: %q", at)
	}
}

// TestWikiRebuildDemotesDrifted 校验 rebuild 按磁盘内容重算状态：
// 引用漂了就降级，而不是沿用上一次写入时的 published。
func TestWikiRebuildDemotesDrifted(t *testing.T) {
	home, first := fixture(t)
	ix, closer := newIndexer(t, home, filepath.Join(t.TempDir(), "w.db"))
	defer closer()
	if _, err := ix.Index(); err != nil {
		t.Fatal(err)
	}
	w := &Wiki{Dir: filepath.Join(t.TempDir(), "wiki"), DB: ix.DB,
		Now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }}
	var sid int64
	if err := ix.DB.QueryRow(`SELECT id FROM sessions WHERE native_id='aaa'`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	ref := itoa(sid) + ":0@" + eventFP(t, w, sid, 0)[:8]
	if _, err := w.Write(WriteOpts{Path: "topics/r.md",
		Body: "<!-- weave:sources " + ref + " -->\n# 重建降级\n"}); err != nil {
		t.Fatal(err)
	}
	write(t, first, `{"type":"session","id":"aaa","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/proj"}
{"type":"message","timestamp":"2026-01-01T00:00:00.500Z","message":{"role":"user","content":[{"type":"text","text":"新插入的一条"}]}}
{"type":"message","timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"user","content":[{"type":"text","text":"线上请求超时怎么查"}]}}
`)
	bumpMtime(t, first)
	if _, err := ix.Index(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Rebuild(); err != nil {
		t.Fatal(err)
	}
	if got := w.storedStatus("topics/r.md"); got != PageStatusDraft {
		t.Fatalf("rebuild 后状态 = %q，期望降级为 draft", got)
	}
}

// TestWikiLintReportsDrift 校验 lint 把证据漂移的页面列进自己的清单，
// 并且 --fix 会把它降级：这类页在批量视角里必须看得见，否则漂移等于没检测。
func TestWikiLintReportsDrift(t *testing.T) {
	home, first := fixture(t)
	dbPath := filepath.Join(t.TempDir(), "w.db")
	ix, closer := newIndexer(t, home, dbPath)
	defer closer()
	if _, err := ix.Index(); err != nil {
		t.Fatal(err)
	}
	w := &Wiki{Dir: filepath.Join(t.TempDir(), "wiki"), DB: ix.DB,
		Now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }}

	var sid int64
	if err := ix.DB.QueryRow(`SELECT id FROM sessions WHERE native_id='aaa'`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	ref := itoa(sid) + ":0@" + eventFP(t, w, sid, 0)[:8]
	if res, err := w.Write(WriteOpts{Path: "topics/strong.md",
		Body: "<!-- weave:sources " + ref + " -->\n# 强引用\n\n有指纹的结论。\n"}); err != nil {
		t.Fatal(err)
	} else if res.Status != PageStatusPublished {
		t.Fatalf("初始状态 = %q，期望 published", res.Status)
	}

	// 在文件最前面插一条：原 seq=0 的内容被挤走，强引用指到的已经是另一条消息。
	write(t, first, `{"type":"session","id":"aaa","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/proj"}
{"type":"message","timestamp":"2026-01-01T00:00:00.500Z","message":{"role":"user","content":[{"type":"text","text":"新插入的一条"}]}}
{"type":"message","timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"user","content":[{"type":"text","text":"线上请求超时怎么查"}]}}
`)
	bumpMtime(t, first)
	if _, err := ix.Index(); err != nil {
		t.Fatal(err)
	}

	// 先把库里状态写回 published，模拟「发布之后源才变」的存量情形。
	if _, err := ix.DB.Exec(`UPDATE pages SET status='published' WHERE path='topics/strong.md'`); err != nil {
		t.Fatal(err)
	}

	rep, err := w.Lint(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Drifted) != 1 || !strings.Contains(rep.Drifted[0], "topics/strong.md") {
		t.Fatalf("证据漂移清单 = %v", rep.Drifted)
	}
	if !strings.Contains(rep.Drifted[0], itoa(sid)+":0") {
		t.Fatalf("漂移清单没有点名是哪条引用: %v", rep.Drifted)
	}
	if rep.Clean() {
		t.Fatal("有漂移页时不该报干净")
	}
	if len(rep.Fixed) != 0 {
		t.Fatalf("不带 --fix 不应降级: %v", rep.Fixed)
	}

	rep, err = w.Lint(true)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(rep.Fixed, "topics/strong.md") {
		t.Fatalf("--fix 没有降级漂移页: %v", rep.Fixed)
	}
	if got := w.storedStatus("topics/strong.md"); got != PageStatusDraft {
		t.Fatalf("降级后状态 = %q，期望 draft", got)
	}
}
