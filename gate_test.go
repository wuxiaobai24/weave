package weave

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// gateStore 造一个临时库上的 GateStore，时钟固定住让时间断言可复现。
func gateStore(t *testing.T, now time.Time) (*GateStore, func()) {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "g.db"))
	if err != nil {
		t.Fatal(err)
	}
	st := &GateStore{DB: db, Author: "agent:box", Now: func() time.Time { return now }}
	return st, func() { db.Close() }
}

const gatePlanBody = `# 重试方案

把重试上限从 3 次降到 2 次，退避改成指数。

- 第一次等 1s
- 第二次等 2s

## 影响

只影响 nginx 侧的 502。
`

// TestGateOpenPending 校验新建的闸门是 pending，hash 由正文算出，标题从正文取。
func TestGateOpenPending(t *testing.T) {
	now := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	st, closer := gateStore(t, now)
	defer closer()
	g, err := st.Open(Gate{Kind: GateKindPlan, Title: "重试方案", Body: gatePlanBody,
		TTLSeconds: 1800, Machine: "box"})
	if err != nil {
		t.Fatal(err)
	}
	if g.ID == 0 || g.Status != GatePending || g.Author != "agent:box" {
		t.Fatalf("写入结果 = %+v", g)
	}
	if g.Hash != GateHashOf(gatePlanBody) || len(g.Hash) != 64 {
		t.Fatalf("hash = %q", g.Hash)
	}
	if g.ShortHash() != g.Hash[:8] {
		t.Fatalf("短 hash = %q", g.ShortHash())
	}
	if g.CreatedAt != "2026-03-01T10:00:00.000000Z" || g.TTLSeconds != 1800 {
		t.Fatalf("时间与 ttl = %q %d", g.CreatedAt, g.TTLSeconds)
	}
	// 标题缺省时从正文的首个标题取。
	auto, err := st.Open(Gate{Body: gatePlanBody})
	if err != nil {
		t.Fatal(err)
	}
	if auto.Title != "重试方案" || auto.Kind != GateKindPlan {
		t.Fatalf("缺省标题/种类 = %q %q", auto.Title, auto.Kind)
	}
	// 空正文与超长标题都拒绝。
	if _, err := st.Open(Gate{Title: "x", Body: "  \n "}); err == nil {
		t.Fatal("空正文应当被拒")
	}
	if _, err := st.Open(Gate{Title: strings.Repeat("标", gateTitleMax+1), Body: "正文"}); err == nil {
		t.Fatal("超长标题应当被拒")
	}
}

// TestGateDecideOnce 校验状态机的唯一入口：只有 pending 可决，重复决定返回冲突。
func TestGateDecideOnce(t *testing.T) {
	now := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	st, closer := gateStore(t, now)
	defer closer()
	g, err := st.Open(Gate{Title: "计划", Body: "正文"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.Decide(g.ID, GateApproved, "human", "就按这个来")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != GateApproved || got.DecidedBy != "human" || got.Note != "就按这个来" {
		t.Fatalf("决定结果 = %+v", got)
	}
	if got.DecidedAt != "2026-03-01T10:00:00.000000Z" {
		t.Fatalf("决定时间 = %q", got.DecidedAt)
	}
	// 第二次决定必须报冲突，且不覆盖已有决定。
	_, err = st.Decide(g.ID, GateDismissed, "other", "")
	if !errors.Is(err, ErrGateDecided) {
		t.Fatalf("重复决定 err = %v", err)
	}
	again, err := st.Get(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Status != GateApproved || again.DecidedBy != "human" {
		t.Fatalf("已有决定被覆盖了: %+v", again)
	}
	// 三个终态都能写入，待定与过期不能由人直写。
	other, err := st.Open(Gate{Title: "计划 2", Body: "正文 2"})
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{GateAnnotated, GateDismissed} {
		one, err := st.Open(Gate{Title: "计划 " + status, Body: "正文 " + status})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.Decide(one.ID, status, "human", ""); err != nil {
			t.Fatalf("decide %s: %v", status, err)
		}
	}
	for _, bad := range []string{GatePending, GateExpired, "whatever"} {
		if _, err := st.Decide(other.ID, bad, "human", ""); err == nil {
			t.Fatalf("状态 %q 不该被接受", bad)
		}
	}
	if _, err := st.Decide(9999, GateApproved, "human", ""); !errors.Is(err, ErrGateNotFound) {
		t.Fatalf("不存在的 id err = %v", err)
	}
}

// TestGateExpire 校验 ttl 到点转 expired，没过期的与不过期的不动。
func TestGateExpire(t *testing.T) {
	base := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	clock := base
	st, closer := gateStore(t, clock)
	st.Now = func() time.Time { return clock }
	defer closer()
	short, err := st.Open(Gate{Title: "一小时", Body: "甲", TTLSeconds: 3600})
	if err != nil {
		t.Fatal(err)
	}
	forever, err := st.Open(Gate{Title: "不过期", Body: "乙"})
	if err != nil {
		t.Fatal(err)
	}
	// 差 1 秒还没到点。
	clock = base.Add(3599 * time.Second)
	if n, err := st.Expire(clock); err != nil || n != 0 {
		t.Fatalf("未到点 Expire = %d %v", n, err)
	}
	clock = base.Add(3600 * time.Second)
	n, err := st.Expire(clock)
	if err != nil || n != 1 {
		t.Fatalf("到点 Expire = %d %v", n, err)
	}
	got, err := st.Get(short.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != GateExpired || got.DecidedAt == "" {
		t.Fatalf("过期结果 = %+v", got)
	}
	// 已过期的不再被人决定。
	if _, err := st.Decide(short.ID, GateApproved, "human", ""); !errors.Is(err, ErrGateDecided) {
		t.Fatalf("过期后仍可决定: %v", err)
	}
	if ok, err := st.Get(forever.ID); err != nil || ok.Status != GatePending {
		t.Fatalf("不过期的被改了: %+v %v", ok, err)
	}
	// 重复 Expire 幂等：已经转过的不再计数。
	if n, err := st.Expire(clock); err != nil || n != 0 {
		t.Fatalf("重复 Expire = %d %v", n, err)
	}
	if GateExpiredAt("bad-time", 60, base) {
		t.Fatal("解析不了的时间不该判成过期")
	}
}

// TestGateListFilter 校验按状态过滤并按时间倒序；列表不搬运正文。
func TestGateListFilter(t *testing.T) {
	base := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	st, closer := gateStore(t, base)
	defer closer()
	var ids []int64
	for i, title := range []string{"一号", "二号", "三号"} {
		st.Now = func() time.Time { return base.Add(time.Duration(i) * time.Minute) }
		g, err := st.Open(Gate{Title: title, Body: "正文 " + title})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, g.ID)
	}
	if _, err := st.Decide(ids[0], GateApproved, "human", ""); err != nil {
		t.Fatal(err)
	}
	all, err := st.List(GateFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].ID != ids[2] {
		t.Fatalf("全部列表 = %+v", all)
	}
	if all[0].Body != "" {
		t.Fatalf("列表不该带正文: %q", all[0].Body)
	}
	pending, err := st.List(GateFilter{Status: GatePending})
	if err != nil || len(pending) != 2 {
		t.Fatalf("pending 列表 = %d %v", len(pending), err)
	}
	done, err := st.List(GateFilter{Status: GateApproved})
	if err != nil || len(done) != 1 || done[0].ID != ids[0] {
		t.Fatalf("approved 列表 = %d %v", len(done), err)
	}
}

// TestGateCommentsAndBody 校验批注走 wiki 批注表、已决后不再收批注，Body 返回正文与 hash。
func TestGateCommentsAndBody(t *testing.T) {
	st, closer := gateStore(t, time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC))
	defer closer()
	g, err := st.Open(Gate{Title: "重试方案", Body: gatePlanBody})
	if err != nil {
		t.Fatal(err)
	}
	blocks := WikiBlocks(WikiSource(g.Body, g.Title))
	if len(blocks) == 0 {
		t.Fatal("正文没有算出锚点")
	}
	c, err := st.AddComment(g.ID, blocks[0], "这一段缺来源", 0)
	if err != nil {
		t.Fatal(err)
	}
	if c.Path != GateCommentPath(g.ID) || c.Author != "agent:box" {
		t.Fatalf("批注 = %+v", c)
	}
	// 回复挂在同一条闸门的同一段上。
	if _, err := st.AddComment(g.ID, blocks[0], "补了 44:120", c.ID); err != nil {
		t.Fatal(err)
	}
	// 锚点不在正文里就拒。
	if _, err := st.AddComment(g.ID, WikiBlock{Anchor: "deadbeef0000", Quote: "x"}, "歪了", 0); err == nil {
		t.Fatal("不存在的锚点应当被拒")
	}
	shown, err := st.Show(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(shown.Comments) != 2 || shown.Body != gatePlanBody {
		t.Fatalf("Show = %d 条批注, body %q", len(shown.Comments), shown.Body)
	}
	body, hash, err := st.Body(g.ID)
	if err != nil || body != gatePlanBody || hash != g.Hash {
		t.Fatalf("Body = %q %q %v", body, hash, err)
	}
	if _, err := st.Decide(g.ID, GateAnnotated, "human", "先补来源"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddComment(g.ID, blocks[0], "迟到的意见", 0); !errors.Is(err, ErrGateDecided) {
		t.Fatalf("已决后仍能加批注: %v", err)
	}
	// 已决的闸门仍然能读回当时的批注。
	if again, _ := st.Show(g.ID); len(again.Comments) != 2 {
		t.Fatalf("已决后批注丢了: %+v", again.Comments)
	}
	if _, _, err := st.Body(9999); !errors.Is(err, ErrGateNotFound) {
		t.Fatalf("Body 不存在 err = %v", err)
	}
}
