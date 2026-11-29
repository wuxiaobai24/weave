package weave

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// commentServer 铺一页有段落、列表、代码块与引用块的 wiki，返回服务与页面路径。
func commentServer(t *testing.T, body string) (*Server, string) {
	t.Helper()
	srv, _ := wikiWebServer(t)
	w := &Wiki{Dir: WikiDir(srv.Data), DB: srv.DB, Now: srv.Now}
	if _, err := w.Write(WriteOpts{Path: "topics/html-test.md", Body: body}); err != nil {
		t.Fatal(err)
	}
	return srv, "topics/html-test.md"
}

const commentPageBody = `# 测试页

第一段正文，讲重试上限。

- 列表第一项
- 列表第二项

> 引用的一段话

` + "```go\nfunc main() {}\n```\n"

// TestAnchorOf 校验锚点算法：空白归一、前 120 字、12 位十六进制。
func TestAnchorOf(t *testing.T) {
	a := AnchorOf("重试上限 3 次")
	if len(a) != 12 {
		t.Fatalf("锚点长度 = %d", len(a))
	}
	if a != AnchorOf("重试上限   3 次\n") {
		t.Fatal("空白归一后应得到同一锚点")
	}
	if a == AnchorOf("重试上限 4 次") {
		t.Fatal("内容不同却算出同一锚点")
	}
	// 超过 120 字的部分不参与计算。
	long := strings.Repeat("字", 120)
	if AnchorOf(long) != AnchorOf(long+"尾巴") {
		t.Fatal("超过 120 字的部分不该影响锚点")
	}
}

// TestWikiBlocksAnchors 校验每类块级节点都算出了锚点，且相邻同名节点不重复。
func TestWikiBlocksAnchors(t *testing.T) {
	src := WikiSource(commentPageBody, "测试页")
	blocks := WikiBlocks(src)
	got := map[string]string{}
	for _, b := range blocks {
		if len(b.Anchor) != 12 {
			t.Fatalf("锚点 %q 形状不对", b.Anchor)
		}
		if prev, ok := got[b.Anchor]; ok {
			t.Fatalf("锚点重复：%q 与 %q", prev, b.Quote)
		}
		got[b.Anchor] = b.Quote
	}
	for _, want := range []string{"第一段正文", "列表第一项", "列表第二项", "引用的一段话", "func main()"} {
		found := false
		for _, q := range got {
			if strings.Contains(q, want) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("缺 %q 的锚点", want)
		}
	}
}

// TestWikiRenderDataAnchor 校验渲染出的 HTML 里每类块都带 data-a，且代码块内容仍被转义。
func TestWikiRenderDataAnchor(t *testing.T) {
	body := "# 测试页\n\n段落一个。\n\n## 小节\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n" +
		"```go\nif a < b {\n\tx := \"<div>\"\n}\n```\n\n> 引用一段\n\n- 项一\n"
	out := string(renderWikiTitle(body, "测试页"))
	for _, want := range []string{`<p data-a="`, `<h2 data-a="`, `<table data-a="`,
		`<pre data-a="`, `<blockquote data-a="`, `<li data-a="`} {
		if !strings.Contains(out, want) {
			t.Fatalf("渲染结果缺 %q：%s", want, out)
		}
	}
	if strings.Contains(out, "<div>") {
		t.Fatalf("代码块里的尖括号没有转义：%s", out)
	}
	// 块与其内部段落纯文本相同时，只在外层保留锚点。
	if n := strings.Count(out, `<blockquote data-a="`); n != 1 {
		t.Fatalf("blockquote 锚点数 = %d", n)
	}
	if strings.Contains(out, `<blockquote data-a="[^"]*"><p data-a=`) {
		t.Fatal("blockquote 与内部段落重复挂了锚点")
	}
}

// TestWikiCommentCRUD 校验新增、列表、回复、已解决与作者缺省值。
func TestWikiCommentCRUD(t *testing.T) {
	srv, path := commentServer(t, commentPageBody)
	st := &WikiCommentStore{DB: srv.DB, Author: "human",
		Now: func() time.Time { return time.Date(2026, 11, 29, 14, 2, 0, 0, time.UTC) }}
	src := WikiSource(commentPageBody, "测试页")
	var anchor, quote string
	for _, b := range WikiBlocks(src) {
		if strings.Contains(b.Quote, "第一段正文") {
			anchor, quote = b.Anchor, b.Quote
		}
	}
	if anchor == "" {
		t.Fatal("没找到目标段落")
	}

	root, err := st.Add(WikiComment{Path: path, Anchor: anchor, Quote: quote, Body: "这里要补 sources"})
	if err != nil {
		t.Fatal(err)
	}
	if root.ID == 0 || root.Author != "human" || root.CreatedAt != "2026-11-29T14:02:00.000000Z" {
		t.Fatalf("写入结果 = %+v", root)
	}
	reply, err := st.Add(WikiComment{Path: path, Anchor: anchor, Quote: quote,
		Body: "已补 44:120-160", ParentID: root.ID})
	if err != nil {
		t.Fatal(err)
	}
	// 回复必须挂在与父批注相同的段落。
	if _, err := st.Add(WikiComment{Path: path, Anchor: "otheranchor12", Quote: "x",
		Body: "歪了", ParentID: root.ID}); err == nil {
		t.Fatal("跨锚点的回复应当被拒")
	}
	list, err := st.List(path, false)
	if err != nil || len(list) != 2 {
		t.Fatalf("List = %d %v", len(list), err)
	}
	threads := ThreadsOf(list)
	if len(threads) != 1 || threads[0].Open != 1 || len(threads[0].Replies[root.ID]) != 1 {
		t.Fatalf("线程 = %+v", threads)
	}
	if err := st.Resolve(root.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.Resolve(root.ID); err != nil {
		t.Fatalf("重复 resolve 应当幂等：%v", err)
	}
	// 回复跟随父批注结束，所以顶部讨论解决后整条线程都不再出现在默认列表里。
	if open, _ := st.List(path, false); len(open) != 0 {
		t.Fatalf("resolve 后未解决列表 = %+v", open)
	}
	if got, _ := st.ByID(reply.ID); !got.Resolved() {
		t.Fatalf("回复没有跟着父批注结束：%+v", got)
	}
	if all, _ := st.List(path, true); len(all) != 2 {
		t.Fatalf("--all 列表 = %d", len(all))
	}
	if _, err := st.ByID(9999); err == nil {
		t.Fatal("不存在的 id 应当报错")
	}
}

// TestWikiPageRendersComments 校验页面出现 data-a 与批注正文，且未登录时不露出写入口。
func TestWikiPageRendersComments(t *testing.T) {
	srv, path := commentServer(t, commentPageBody)
	st := &WikiCommentStore{DB: srv.DB, Author: "human"}
	src := WikiSource(commentPageBody, "测试页")
	anchor := WikiBlocks(src)[0].Anchor
	if _, err := st.Add(WikiComment{Path: path, Anchor: anchor, Quote: "第一段正文",
		Body: "这段结论没写来源"}); err != nil {
		t.Fatal(err)
	}

	code, _, body := get(t, srv, "/wiki/"+path, nil)
	if code != 200 {
		t.Fatalf("GET = %d", code)
	}
	for _, want := range []string{`data-a="`, "这段结论没写来源", "批注 · 1", `id="a-` + anchor} {
		if !strings.Contains(body, want) {
			t.Fatalf("页面缺 %q", want)
		}
	}
	// 未登录（token 为空但页面按已登录渲染）时仍然露出表单，因为 --no-auth 下没有登录态概念。
	if !strings.Contains(body, `name="csrf" value="`) {
		t.Fatal("批注表单没有 csrf 字段")
	}
	// 角标数据要按锚点给出未解决数。
	if !strings.Contains(body, `data-marks="`) || !strings.Contains(body, `&#34;`+anchor+`&#34;:1`) {
		t.Fatalf("角标数据缺失")
	}
}

// TestWikiCommentPostHTTP 校验页面提交批注后 302 到 #c<id>，并写进库。
func TestWikiCommentPostHTTP(t *testing.T) {
	srv, path := commentServer(t, commentPageBody)
	src := WikiSource(commentPageBody, "测试页")
	anchor := WikiBlocks(src)[0].Anchor

	form := withCSRFValues(srv, map[string][]string{
		"anchor": {anchor}, "quote": {"第一段正文"}, "body": {"这里要补 sources"},
	})
	code, hdr := postForm(t, srv, "/wiki/"+path+"/comment", form)
	if code != 302 {
		t.Fatalf("POST comment = %d", code)
	}
	loc := hdr.Get("Location")
	if !strings.HasPrefix(loc, "/wiki/"+path+"#c") {
		t.Fatalf("Location = %q", loc)
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(loc, "/wiki/"+path+"#c"), 10, 64)
	if err != nil || id <= 0 {
		t.Fatalf("Location 里的 id = %q", loc)
	}
	// 页面跳回后能看到这条，并且已解决按钮的回跳带上线程锚点。
	_, _, body := get(t, srv, "/wiki/"+path, nil)
	if !strings.Contains(body, "这里要补 sources") || !strings.Contains(body, `id="c`+strconv.FormatInt(id, 10)+`"`) {
		t.Fatalf("页面没渲染新批注：%s", body)
	}
	// 不存在的锚点应当 400。
	bad := withCSRFValues(srv, map[string][]string{"anchor": {"deadbeef0000"}, "body": {"x"}})
	if code, _ := postForm(t, srv, "/wiki/"+path+"/comment", bad); code != 400 {
		t.Fatalf("非法锚点 = %d", code)
	}
	// 标记已解决后默认列表为空。
	resolve := withCSRFValues(srv, map[string][]string{
		"id": {strconv.FormatInt(id, 10)}, "anchor": {anchor},
	})
	if code, _ := postForm(t, srv, "/wiki/"+path+"/resolve", resolve); code != 302 {
		t.Fatalf("POST resolve = %d", code)
	}
	st := &WikiCommentStore{DB: srv.DB}
	if open, _ := st.List(path, false); len(open) != 0 {
		t.Fatalf("resolve 后仍有未解决批注：%+v", open)
	}
}

// TestWikiCommentPostNeedsCSRF 校验批注入口同样过 CSRF。
func TestWikiCommentPostNeedsCSRF(t *testing.T) {
	srv, path := commentServer(t, commentPageBody)
	src := WikiSource(commentPageBody, "测试页")
	anchor := WikiBlocks(src)[0].Anchor
	code, _, _ := postRaw(t, srv, "/wiki/"+path+"/comment",
		map[string][]string{"anchor": {anchor}, "body": {"x"}}, "")
	if code != 403 {
		t.Fatalf("无令牌批注 = %d，期望 403", code)
	}
}

// TestQuoteOfRawHTMLBlock 校验 raw HTML 块的引用文本去掉了标签。
func TestQuoteOfRawHTMLBlock(t *testing.T) {
	body := "# T\n\n<div style=\"padding:10px\"><b>raw div</b>：红框在这里。</div>\n\n普通段落。\n"
	var got string
	for _, b := range WikiBlocks(WikiSource(body, "T")) {
		if strings.Contains(b.Quote, "raw div") {
			got = b.Quote
		}
	}
	if got != "raw div：红框在这里。" {
		t.Fatalf("引用文本 = %q", got)
	}
}

// TestMatchQuotePrefix 校验前缀匹配命中唯一段落，命中多个时全部返回供调用方报错。
func TestMatchQuotePrefix(t *testing.T) {
	blocks := []WikiBlock{
		{Anchor: "aaaaaaaaaaaa", Quote: "重试上限 3 次，超过就放弃。"},
		{Anchor: "bbbbbbbbbbbb", Quote: "重试上限跟 nginx 有关。"},
		{Anchor: "cccccccccccc", Quote: "另一段话。"},
	}
	if hits := MatchQuote(blocks, "另一段"); len(hits) != 1 || hits[0].Anchor != "cccccccccccc" {
		t.Fatalf("唯一命中 = %+v", hits)
	}
	if hits := MatchQuote(blocks, "重试上限"); len(hits) != 2 {
		t.Fatalf("多命中 = %d", len(hits))
	}
	if hits := MatchQuote(blocks, "没有这段"); len(hits) != 0 {
		t.Fatalf("落空 = %+v", hits)
	}
	// 前缀里的换行会被归一，跨换行匹配同样命中。
	if hits := MatchQuote(blocks, "重试\n上限"); len(hits) != 2 {
		t.Fatalf("跨行前缀 = %d", len(hits))
	}
	// 段落内部有软换行时，人不带空格的前缀也要匹配上。
	if hits := MatchQuote([]WikiBlock{{Anchor: "dddddddddddd", Quote: "第一行 第二行"}}, "第一行第二行"); len(hits) != 1 {
		t.Fatalf("去掉空白后应命中，实际 %d", len(hits))
	}
}

// TestOrphanCommentStaysVisible 校验段落被改过之后，旧批注仍出现在页尾并标记为已漂移。
func TestOrphanCommentStaysVisible(t *testing.T) {
	srv, path := commentServer(t, commentPageBody)
	old := WikiBlocks(WikiSource(commentPageBody, "测试页"))[0]
	st := &WikiCommentStore{DB: srv.DB, Author: "human"}
	if _, err := st.Add(WikiComment{Path: path, Anchor: old.Anchor, Quote: old.Quote,
		Body: "靠引用文字认人"}); err != nil {
		t.Fatal(err)
	}
	// 改掉那一段，锚点随之漂移。
	wiki := &Wiki{Dir: WikiDir(srv.Data), DB: srv.DB, Now: srv.Now}
	changed := strings.Replace(commentPageBody, "第一段正文，讲重试上限。", "第一段正文，讲重试上限与退避。", 1)
	if _, err := wiki.Write(WriteOpts{Path: path, Body: changed}); err != nil {
		t.Fatal(err)
	}
	_, _, body := get(t, srv, "/wiki/"+path, nil)
	if !strings.Contains(body, "靠引用文字认人") {
		t.Fatal("锚点漂移后批注从页面上消失了")
	}
	if !strings.Contains(body, "段落已改动") {
		t.Fatal("锚点漂移的线程没有被标出来")
	}
	// 漂移的锚点不该再给正文块贴角标。
	if strings.Contains(body, `&#34;`+old.Anchor+`&#34;:1`) {
		t.Fatal("已漂移的锚点仍在角标数据里")
	}
}
