package weave

import (
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// appendLine 是一条可追加的 pi 消息行，内容带序号便于检索。
func appendLine(i int) string {
	return fmt.Sprintf(`{"type":"message","timestamp":"2026-02-01T00:00:%02d.000Z","message":{"role":"assistant","content":[{"type":"text","text":"追加条目 %d 内容"}]}}`+"\n", i%60, i)
}

// bigSession 铺一个 n 条事件的 pi 会话文件并入库，返回索引器、任务与文件路径。
func bigSession(t *testing.T, n int) (*Indexer, Job, string) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "big.jsonl")
	var sb strings.Builder
	sb.WriteString(`{"type":"session","id":"big","timestamp":"2026-02-01T00:00:00.000Z","cwd":"/proj/big"}` + "\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&sb, `{"type":"message","timestamp":"2026-01-01T00:00:00.000Z","message":{"role":"user","content":[{"type":"text","text":"已有条目 %d"}]}}`+"\n", i)
	}
	write(t, p, sb.String())
	db, err := Open(filepath.Join(dir, "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ix := &Indexer{DB: db, Log: io.Discard}
	job := Job{Machine: "m1", Harness: "pi", Path: p}
	if _, err := ix.IndexFile(job); err != nil {
		t.Fatal(err)
	}
	return ix, job, p
}

// appendEvent 往文件末尾追加一条消息并把 mtime 往前推，模拟 harness 续写。
func appendEvent(t *testing.T, p string, i int) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(appendLine(i)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	bumpMtime(t, p)
}

// totalChanges 读 SQLite 的累计行级改动数，用来衡量一次索引动了多少行。
func totalChanges(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	var n int64
	if err := db.QueryRow("SELECT total_changes()").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestIndexAppendOnlyInsertsTail 校验追加只插新增那一条：
// seq 接着往下排、已有行原样不动、FTS 立刻能搜到新行。
func TestIndexAppendOnlyInsertsTail(t *testing.T) {
	ix, job, p := bigSession(t, 50)
	sid := "m1:pi:big"

	var id int64
	var fpBefore string
	if err := ix.DB.QueryRow(`SELECT id, events_fp FROM sessions WHERE sid=?`, sid).Scan(&id, &fpBefore); err != nil {
		t.Fatal(err)
	}
	if fpBefore == "" {
		t.Fatal("首次入库没有写下 events_fp，下一次追加就没有基线")
	}
	rowsBefore := map[int]string{}
	evs, err := ix.DB.Query(`SELECT seq, text FROM events WHERE sid=? ORDER BY seq`, id)
	if err != nil {
		t.Fatal(err)
	}
	for evs.Next() {
		var seq int
		var text string
		if err := evs.Scan(&seq, &text); err != nil {
			t.Fatal(err)
		}
		rowsBefore[seq] = text
	}
	evs.Close()

	appendEvent(t, p, 0)
	// 一条事件只该落一行 events + 一行 FTS，加上元信息那条 UPDATE。
	before := totalChanges(t, ix.DB)
	if _, err := ix.IndexFile(job); err != nil {
		t.Fatal(err)
	}
	changes := totalChanges(t, ix.DB) - before
	if changes > 100 {
		t.Fatalf("追加一条动了 %d 行，不像增量", changes)
	}

	var n int
	var fpAfter string
	if err := ix.DB.QueryRow(`SELECT n_msg, events_fp FROM sessions WHERE sid=?`, sid).Scan(&n, &fpAfter); err != nil {
		t.Fatal(err)
	}
	if n != 51 {
		t.Fatalf("n_msg = %d, want 51", n)
	}
	if fpAfter == fpBefore {
		t.Fatal("追加后指纹没变，下一次追加会继续误判")
	}

	// 已有 50 行的文本与 seq 必须原样保留。
	got := map[int]string{}
	rows, err := ix.DB.Query(`SELECT seq, text FROM events WHERE sid=? ORDER BY seq`, id)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var seq int
		var text string
		if err := rows.Scan(&seq, &text); err != nil {
			t.Fatal(err)
		}
		got[seq] = text
	}
	rows.Close()
	if len(got) != 51 {
		t.Fatalf("events 行数 = %d, want 51", len(got))
	}
	for seq, text := range rowsBefore {
		if got[seq] != text {
			t.Fatalf("seq %d 被改写成 %q，原为 %q", seq, got[seq], text)
		}
	}
	if !strings.HasSuffix(got[50], "追加条目 0 内容") {
		t.Fatalf("seq 50 = %q，不是追加的那条", got[50])
	}

	// FTS 是外部内容表，增量插入后新行必须可检索。
	hits, err := Search(ix.DB, SearchOpts{Query: "追加条目", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || !strings.Contains(hits[0].Text, "追加条目 0") {
		t.Fatalf("新行搜不到: %+v", hits)
	}
	// 旧行仍然搜得到，说明增量没有留下半个索引。
	if hits, err = Search(ix.DB, SearchOpts{Query: "已有条目", Limit: 5}); err != nil || len(hits) == 0 {
		t.Fatalf("旧行搜不到: %v %+v", err, hits)
	}
	var ftsN, evN int
	if err := ix.DB.QueryRow(`SELECT COUNT(*) FROM events_fts`).Scan(&ftsN); err != nil {
		t.Fatal(err)
	}
	if err := ix.DB.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&evN); err != nil {
		t.Fatal(err)
	}
	if ftsN != evN {
		t.Fatalf("fts 行 = %d, events = %d", ftsN, evN)
	}
}

// TestIndexAppendCostsLessThanRebuild 是相对耗时的守卫：追加一次应当明显便宜于全量重建一次。
// 两边都要全量解析一遍文件，差别只在数据库：追加只写一行 events + 一行 FTS，
// 重建要删并重插全部行。取中位数避开机器抖动，断言放宽到一半，不做绝对时间断言。
func TestIndexAppendCostsLessThanRebuild(t *testing.T) {
	if testing.Short() {
		t.Skip("造 20k 事件在 -short 下跳过")
	}
	ix, job, p := bigSession(t, 20000)

	appends := make([]time.Duration, 0, 5)
	for i := 0; i < 5; i++ {
		appendEvent(t, p, i)
		start := time.Now()
		if _, err := ix.IndexFile(job); err != nil {
			t.Fatal(err)
		}
		appends = append(appends, time.Since(start))
	}

	rebuilds := make([]time.Duration, 0, 3)
	for i := 0; i < 3; i++ {
		// 清掉指纹逼下一次走全量重建，量出它一次的成本。
		if _, err := ix.DB.Exec(`UPDATE sessions SET events_fp=''`); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		if _, err := ix.IndexFile(job); err != nil {
			t.Fatal(err)
		}
		rebuilds = append(rebuilds, time.Since(start))
	}

	appendCost, rebuildCost := median(appends), median(rebuilds)
	if appendCost*2 >= rebuildCost {
		t.Fatalf("追加一次 %v，全量重建一次 %v：增量路径没生效", appendCost, rebuildCost)
	}
	t.Logf("追加一次 %v，全量重建一次 %v", appendCost, rebuildCost)
}

// median 取中位数，副本排序，不改调用方的切片。
func median(d []time.Duration) time.Duration {
	if len(d) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), d...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[len(s)/2]
}

// TestIndexRewrittenFileFallsBackToRebuild 校验文件被原地重写时退回全量重建：
// 前缀指纹对不上，事件行整份换成新内容，多出来的旧消息不会残留。
func TestIndexRewrittenFileFallsBackToRebuild(t *testing.T) {
	ix, job, p := bigSession(t, 5)

	// 换掉中间一条的内容但条数不变：前缀指纹必然对不上。
	replaced := `{"type":"session","id":"big","timestamp":"2026-02-01T00:00:00.000Z","cwd":"/proj/big"}
{"type":"message","timestamp":"2026-01-01T00:00:00.000Z","message":{"role":"user","content":[{"type":"text","text":"重写后的第一条"}]}}
{"type":"message","timestamp":"2026-01-01T00:00:00.000Z","message":{"role":"user","content":[{"type":"text","text":"已有条目 1"}]}}
{"type":"message","timestamp":"2026-01-01T00:00:00.000Z","message":{"role":"user","content":[{"type":"text","text":"已有条目 2"}]}}
{"type":"message","timestamp":"2026-01-01T00:00:00.000Z","message":{"role":"user","content":[{"type":"text","text":"已有条目 3"}]}}
{"type":"message","timestamp":"2026-01-01T00:00:00.000Z","message":{"role":"user","content":[{"type":"text","text":"已有条目 4"}]}}
`
	write(t, p, replaced)
	bumpMtime(t, p)
	if _, err := ix.IndexFile(job); err != nil {
		t.Fatal(err)
	}

	var n int
	if err := ix.DB.QueryRow(`SELECT n_msg FROM sessions WHERE sid='m1:pi:big'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 5 {
		t.Fatalf("n_msg = %d, want 5", n)
	}
	// 旧的第一条已经不在了，说明走的是整份重建。
	hits, err := Search(ix.DB, SearchOpts{Query: "已有条目 1", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || !strings.Contains(hits[0].Text, "已有条目 1") {
		t.Fatalf("重建后搜不到应有的行: %+v", hits)
	}
	if hits, err = Search(ix.DB, SearchOpts{Query: "已有条目 0", Limit: 5}); err != nil || len(hits) != 0 {
		t.Fatalf("被重写的旧行还留在库里: %v %+v", err, hits)
	}
	// 重建之后同样要留下新指纹，否则下次追加会一直退回全量。
	var fp string
	if err := ix.DB.QueryRow(`SELECT events_fp FROM sessions WHERE sid='m1:pi:big'`).Scan(&fp); err != nil {
		t.Fatal(err)
	}
	if fp == "" {
		t.Fatal("全量重建后没补指纹")
	}
}

// TestIndexShrinkFallsBackToRebuild 校验文件变短（事件变少）时退回全量重建。
func TestIndexShrinkFallsBackToRebuild(t *testing.T) {
	ix, job, p := bigSession(t, 5)

	short := `{"type":"session","id":"big","timestamp":"2026-02-01T00:00:00.000Z","cwd":"/proj/big"}
{"type":"message","timestamp":"2026-01-01T00:00:00.000Z","message":{"role":"user","content":[{"type":"text","text":"只剩这一条"}]}}
`
	write(t, p, short)
	bumpMtime(t, p)
	if _, err := ix.IndexFile(job); err != nil {
		t.Fatal(err)
	}

	var n, rows int
	if err := ix.DB.QueryRow(`SELECT n_msg FROM sessions WHERE sid='m1:pi:big'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if err := ix.DB.QueryRow(`SELECT COUNT(*) FROM events WHERE sid=(SELECT id FROM sessions WHERE sid='m1:pi:big')`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if n != 1 || rows != 1 {
		t.Fatalf("n_msg=%d rows=%d, want 1/1", n, rows)
	}
	if hits, err := Search(ix.DB, SearchOpts{Query: "已有条目", Limit: 5}); err != nil || len(hits) != 0 {
		t.Fatalf("变短后残留旧行: %v %+v", err, hits)
	}
}

// TestEventsFPPrefixMatches 校验指纹按前 n 条算出来的值与整份算到第 n 条时一致。
func TestEventsFPPrefixMatches(t *testing.T) {
	evs := []Event{
		{TS: "t1", Role: "user", Kind: "message", Text: "a"},
		{TS: "t2", Role: "assistant", Kind: "message", Text: "b"},
		{TS: "t3", Role: "tool", Kind: "tool_result", Text: "c"},
	}
	prefix, full := eventsFP(evs, 2)
	if prefix == full {
		t.Fatal("两条与三条的指纹相同，前缀比对会失去意义")
	}
	if again, _ := eventsFP(evs[:2], 2); again != prefix {
		t.Fatalf("前两条的指纹 = %q, 单独算 = %q", prefix, again)
	}
	// 字段拼接不能因为切分歧义撞车。
	x, _ := eventsFP([]Event{{TS: "ab", Role: "c"}}, 1)
	y, _ := eventsFP([]Event{{TS: "a", Role: "bc"}}, 1)
	if x == y {
		t.Fatal("不同字段切分算出同一指纹")
	}
}

// TestMigrateIndexAdditionsIsIdempotent 校验补列迁移重复执行不报错。
func TestMigrateIndexAdditionsIsIdempotent(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i := 0; i < 3; i++ {
		if err := migrateIndexAdditions(db); err != nil {
			t.Fatalf("第 %d 次补列失败: %v", i+1, err)
		}
	}
	cols, err := tableColsOf(db, "sessions")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range cols {
		found = found || c == "events_fp"
	}
	if !found {
		t.Fatal("events_fp 不存在")
	}
}
