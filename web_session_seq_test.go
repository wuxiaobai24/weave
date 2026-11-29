package weave

import (
	"strings"
	"testing"
)

// TestSeqWindowBefore 校验 `?seq=N` 的窗口计算：N 必须落在 [before-limit, before) 内，
// 窗口宽度不超过 limit，贴边时夹到会话首尾。
func TestSeqWindowBefore(t *testing.T) {
	sp := sessionSpan{MinSeq: 0, MaxSeq: 199, Total: 200}
	// 中间起跳：以 120 为中心取 80 条，窗口 80..159，120 在窗内。
	before := seqWindowBefore(120, 80, sp)
	if before != 160 {
		t.Fatalf("seq=120 的 before = %d", before)
	}
	if !seqInWindow(120, before, 80) {
		t.Fatal("窗口没有包含起跳的 seq")
	}
	// 尾部起跳：窗口夹到会话末尾，不会给出超过 MaxSeq+1 的 before。
	if before := seqWindowBefore(199, 80, sp); before != sp.MaxSeq+1 {
		t.Fatalf("seq=199 的 before = %d", before)
	}
}

// TestSeqWindowClampHead 校验贴头部起跳时窗口从 MinSeq 开始，宽度仍然是 limit。
func TestSeqWindowClampHead(t *testing.T) {
	sp := sessionSpan{MinSeq: 0, MaxSeq: 199, Total: 200}
	before := seqWindowBefore(3, 80, sp)
	if before != 80 {
		t.Fatalf("seq=3 的 before = %d", before)
	}
	// 落在最低位时窗口起点不能是负序号。
	if !seqInWindow(sp.MinSeq, before, 80) {
		t.Fatal("窗口没有包含会话首条")
	}
	// 越界 seq 本身不在窗内，交给页面给「已不在会话中」的提示。
	if seqInWindow(9999, before, 80) {
		t.Fatal("越界 seq 被判进了窗口")
	}
	// limit 退化成 1 时窗口不能塌成 0 宽。
	if before := seqWindowBefore(5, 0, sp); before != 6 {
		t.Fatalf("limit=0 的 before = %d", before)
	}
}

// TestMarkJump 校验 ?seq=N 的高亮标记：消息块看 Seq，工具折叠组看它覆盖的区间。
func TestMarkJump(t *testing.T) {
	blocks := []tlBlock{
		{Seq: 0, Role: "tl-user"},
		{Group: true, Seq: 1, N: 3},
		{Seq: 4, Role: "tl-assistant"},
	}
	if !markJump(blocks, 2) {
		t.Fatal("seq=2 落在工具组 1..3 内，应命中")
	}
	if !blocks[1].Jump || blocks[0].Jump || blocks[2].Jump {
		t.Fatalf("高亮落点错了: %+v", blocks)
	}
	// 不存在的 seq 不标记任何块。
	if markJump(blocks, 99) {
		t.Fatal("不存在的 seq 被判成命中")
	}
}

// TestSourceHref 校验 sources 的回跳地址形态：seq 为 0 也要带参数与锚点。
func TestSourceHref(t *testing.T) {
	if got := sourceHref(44, 120); got != "/s/44?seq=120#e120" {
		t.Fatalf("sourceHref = %q", got)
	}
	if got := sourceHref(44, 0); got != "/s/44?seq=0#e0" {
		t.Fatalf("sourceHref seq=0 = %q", got)
	}
}

// TestSessionPageSeqJump 校验 /s/{id}?seq=N 端到端：窗口包含 N、该条带 hl、
// seq 超出范围时给友好提示而不是 500。
func TestSessionPageSeqJump(t *testing.T) {
	srv, _, _ := webServer(t)
	id := seedLongSession(t, srv, 200)
	path := "/s/" + itoa(id)

	_, _, body := get(t, srv, path+"?seq=120", nil)
	// 窗口按 120 居中：80..159，120 必须在里面。
	if !strings.Contains(body, `id="e120"`) {
		t.Fatalf("?seq=120 没有渲染出 e120 锚点: %s", between(body, `class="sspan">`, "</p>"))
	}
	if !strings.Contains(body, `class="tl-item `) || !strings.Contains(body, " hl") {
		t.Fatal("?seq=120 的落点没有高亮 class")
	}
	if !strings.Contains(body, "已定位到 sources 引用的") {
		t.Fatal("?seq=120 没有定位提示")
	}
	if strings.Contains(body, `id="e199"`) {
		t.Fatal("?seq=120 的窗口不该含最新一条")
	}

	// 会话变了、seq 已经不存在：给提示，状态码仍是 200。
	code, _, miss := get(t, srv, path+"?seq=9999", nil)
	if code != 200 {
		t.Fatalf("?seq=9999 状态码 = %d", code)
	}
	if !strings.Contains(miss, "该消息已不在会话中") {
		t.Fatal("?seq=9999 没有友好提示")
	}
	// 负数 seq 是非法参数。
	if code, _, _ := get(t, srv, path+"?seq=-1", nil); code != 400 {
		t.Fatalf("?seq=-1 状态码 = %d", code)
	}
}
