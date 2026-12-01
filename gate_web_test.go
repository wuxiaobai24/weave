package weave

import (
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// gateWebServer 在临时库上开一条 pending 闸门，返回服务与闸门 id。
// 页面内容与鉴权无关，沿用 webServer 的 --no-auth 形态，CSRF 另测。
func gateWebServer(t *testing.T, body string) (*Server, int64) {
	t.Helper()
	srv, _, _ := webServer(t)
	st := &GateStore{DB: srv.DB, Author: "agent:box", Now: srv.Now}
	g, err := st.Open(Gate{Title: "重试方案", Body: body, Machine: "box", TTLSeconds: 3600})
	if err != nil {
		t.Fatal(err)
	}
	return srv, g.ID
}

// TestGateWebPage 校验详情页渲染带 data-a 的正文、三个按钮与批注脚本，并带上 csrf。
func TestGateWebPage(t *testing.T) {
	srv, id := gateWebServer(t, gatePlanBody)
	code, _, body := get(t, srv, "/gate/"+strconv.FormatInt(id, 10), nil)
	if code != 200 {
		t.Fatalf("GET /gate/{id} = %d", code)
	}
	for _, want := range []string{"重试方案", `data-a="`, `name="status" value="approved"`,
		`name="status" value="annotated"`, `name="status" value="dismissed"`,
		`data-comment-url="/gate/` + strconv.FormatInt(id, 10) + `/comment"`,
		`name="csrf" value="`, "hash " + GateHashOf(gatePlanBody)[:8]} {
		if !strings.Contains(body, want) {
			t.Fatalf("页面缺 %q", want)
		}
	}
	// 待决定时导航角标应当数到这一条。
	if !strings.Contains(body, `href="/gates">闸门<span class="badge">1</span>`) {
		t.Fatalf("导航角标没数上待决定的闸门")
	}
}

// TestGateWebDecide 校验点按钮后写库并跳回详情页，页面转为只读并提示轮询。
func TestGateWebDecide(t *testing.T) {
	srv, id := gateWebServer(t, gatePlanBody)
	target := "/gate/" + strconv.FormatInt(id, 10) + "/decide"
	code, hdr := postForm(t, srv, target, url.Values{
		"status": {"approved"}, "note": {"按这个执行"},
	})
	if code != 302 || hdr.Get("Location") != "/gate/"+strconv.FormatInt(id, 10) {
		t.Fatalf("POST decide = %d %q", code, hdr.Get("Location"))
	}
	g, err := (&GateStore{DB: srv.DB}).Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if g.Status != GateApproved || g.Note != "按这个执行" || g.DecidedBy != "human" {
		t.Fatalf("决定结果 = %+v", g)
	}
	_, _, body := get(t, srv, "/gate/"+strconv.FormatInt(id, 10), nil)
	for _, want := range []string{"决定 · 通过", "按这个执行", "agent 已能在下一次轮询里读到这个决定"} {
		if !strings.Contains(body, want) {
			t.Fatalf("已决页面缺 %q", want)
		}
	}
	// 已决页面必须收起全部写入口。
	for _, gone := range []string{`name="status" value="approved"`, "data-comment-url=", "data-marks="} {
		if strings.Contains(body, gone) {
			t.Fatalf("已决页面仍露出 %q", gone)
		}
	}
	// 再决定一次是冲突：不许改口，页面把已有决定摆出来。
	again, _ := postForm(t, srv, target, url.Values{"status": {"dismissed"}})
	if again != 409 {
		t.Fatalf("重复决定 = %d，期望 409", again)
	}
}

// TestGateWebComment 校验段落批注按锚点写入 gate:<id>，页面上能读回。
func TestGateWebComment(t *testing.T) {
	srv, id := gateWebServer(t, gatePlanBody)
	blocks := WikiBlocks(WikiSource(gatePlanBody, "重试方案"))
	if len(blocks) == 0 {
		t.Fatal("正文没有锚点")
	}
	target := "/gate/" + strconv.FormatInt(id, 10) + "/comment"
	form := withCSRFValues(srv, url.Values{
		"anchor": {blocks[0].Anchor}, "quote": {blocks[0].Quote}, "body": {"这一段缺来源"},
	})
	code, hdr := postForm(t, srv, target, form)
	if code != 302 {
		t.Fatalf("POST comment = %d", code)
	}
	if !strings.HasPrefix(hdr.Get("Location"), "/gate/"+strconv.FormatInt(id, 10)+"#c") {
		t.Fatalf("Location = %q", hdr.Get("Location"))
	}
	list, err := (&GateStore{DB: srv.DB}).Comments(id)
	if err != nil || len(list) != 1 {
		t.Fatalf("批注 = %d %v", len(list), err)
	}
	if list[0].Path != GateCommentPath(id) {
		t.Fatalf("批注 path = %q", list[0].Path)
	}
	_, _, body := get(t, srv, "/gate/"+strconv.FormatInt(id, 10), nil)
	for _, want := range []string{"这一段缺来源", "批注 · 1", `id="a-` + blocks[0].Anchor} {
		if !strings.Contains(body, want) {
			t.Fatalf("页面缺 %q", want)
		}
	}
	// 角标数据要按锚点给出未解决数。
	if !strings.Contains(body, `&#34;`+blocks[0].Anchor+`&#34;:1`) {
		t.Fatal("角标数据缺失")
	}
	// 正文里没有的锚点按 400 拒。
	bad := withCSRFValues(srv, url.Values{"anchor": {"deadbeef0000"}, "body": {"x"}})
	if code, _ := postForm(t, srv, target, bad); code != 400 {
		t.Fatalf("非法锚点 = %d", code)
	}
}

// TestGateWebNeedsCSRF 校验两个写入口都过 CSRF。
func TestGateWebNeedsCSRF(t *testing.T) {
	srv, id := gateWebServer(t, gatePlanBody)
	base := "/gate/" + strconv.FormatInt(id, 10)
	for _, path := range []string{base + "/decide", base + "/comment"} {
		code, _, _ := postRaw(t, srv, path, url.Values{"status": {"approved"}, "body": {"x"}}, "")
		if code != 403 {
			t.Fatalf("%s 无令牌 = %d，期望 403", path, code)
		}
	}
	// 同源但令牌错的同样拦。
	code, _, _ := postRaw(t, srv, base+"/decide",
		url.Values{"status": {"approved"}, "csrf": {"wrong"}}, "http://example.com")
	if code != 403 {
		t.Fatalf("错令牌 = %d，期望 403", code)
	}
}

// TestGateWebList 校验 /gates 分开列待决定与已决定，并支持按状态过滤。
func TestGateWebList(t *testing.T) {
	srv, id := gateWebServer(t, gatePlanBody)
	st := &GateStore{DB: srv.DB}
	if _, err := st.Decide(id, GateAnnotated, "human", "先补来源"); err != nil {
		t.Fatal(err)
	}
	other, err := st.Open(Gate{Title: "另一份计划", Body: "另一段正文"})
	if err != nil {
		t.Fatal(err)
	}
	code, _, body := get(t, srv, "/gates", nil)
	if code != 200 {
		t.Fatalf("GET /gates = %d", code)
	}
	for _, want := range []string{"待决定 · 1", "已决定 · 1", "另一份计划", "留了批注", "先补来源"} {
		if !strings.Contains(body, want) {
			t.Fatalf("/gates 缺 %q", want)
		}
	}
	_, _, only := get(t, srv, "/gates?status=pending", nil)
	if !strings.Contains(only, "另一份计划") || strings.Contains(only, "决定 · 通过") {
		t.Fatal("按状态过滤没有生效")
	}
	if code, _, _ := get(t, srv, "/gates?status=bogus", nil); code != 400 {
		t.Fatalf("非法 status = %d，期望 400", code)
	}
	if _, _, body := get(t, srv, "/gate/"+strconv.FormatInt(other.ID, 10), nil); strings.Contains(body, "另一段正文") == false {
		t.Fatal("详情页没有渲染正文")
	}
}

// TestGateWaitedText 校验等待时长的文字形态：分钟档与已决的固定值。
func TestGateWaitedText(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	pending := Gate{CreatedAt: "2026-03-01T11:50:00.000000Z", Status: GatePending}
	if got := gateWaitedOf(pending, now); got != "已等 10 分钟" {
		t.Fatalf("pending 等待 = %q", got)
	}
	decided := Gate{CreatedAt: "2026-03-01T11:50:00.000000Z", Status: GateApproved,
		DecidedAt: "2026-03-01T11:55:00.000000Z"}
	if got := gateWaitedOf(decided, now); got != "等了 5 分钟" {
		t.Fatalf("已决等待 = %q", got)
	}
	if got := gateTTLText(1800); got != "30 分钟" {
		t.Fatalf("ttl 文案 = %q", got)
	}
	if got := gateTTLText(0); got != "不过期" {
		t.Fatalf("零 ttl 文案 = %q", got)
	}
}
