package weave

import (
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fixture 在临时 HOME 下铺一份两会话的 pi 目录，并返回 HOME。
func fixture(t *testing.T) (string, string) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".pi", "agent", "sessions", "--proj--")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(dir, "2026-01-01T00-00-00-000Z_aaa.jsonl")
	write(t, filepath.Join(dir, "s1.jsonl"), piSample)
	write(t, first, `{"type":"session","id":"aaa","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/proj"}
{"type":"message","timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"user","content":[{"type":"text","text":"线上请求超时怎么查"}]}}
`)
	return home, first
}

func write(t *testing.T, p, body string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newIndexer(t *testing.T, home, dbPath string) (*Indexer, func()) {
	t.Helper()
	t.Setenv("WEAVE_MACHINE", "testbox")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	return &Indexer{DB: db, Home: home, Log: io.Discard}, func() { db.Close() }
}

// TestIndexIncremental 校验增量规则与 sessions.id 稳定。
func TestIndexIncremental(t *testing.T) {
	home, first := fixture(t)
	ix, closer := newIndexer(t, home, filepath.Join(t.TempDir(), "w.db"))
	defer closer()

	st, err := ix.Index()
	if err != nil {
		t.Fatal(err)
	}
	if st.Indexed != 2 || st.Events != 4 || st.Failed != 0 {
		t.Fatalf("first index = %+v", st)
	}

	ids := map[string]int64{}
	rows, err := ix.DB.Query("SELECT sid, id FROM sessions")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var s string
		var id int64
		if err := rows.Scan(&s, &id); err != nil {
			t.Fatal(err)
		}
		ids[s] = id
	}
	rows.Close()

	// 文件没变：全部跳过，id 不变。
	st, err = ix.Index()
	if err != nil {
		t.Fatal(err)
	}
	if st.Indexed != 0 || st.Skipped != 2 {
		t.Fatalf("second index = %+v", st)
	}
	for sid, id := range ids {
		var got int64
		if err := ix.DB.QueryRow("SELECT id FROM sessions WHERE sid=?", sid).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != id {
			t.Fatalf("session id drifted: %s %d -> %d", sid, id, got)
		}
	}

	// 追加内容并改 mtime：只重索引那一份，事件被整体重写，id 仍不变。
	write(t, first, `{"type":"session","id":"aaa","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/proj"}
{"type":"message","timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"user","content":[{"type":"text","text":"线上请求超时怎么查"}]}}
{"type":"message","timestamp":"2026-01-01T00:00:09.000Z","message":{"role":"assistant","content":[{"type":"text","text":"先看 proxy_read_timeout"}]}}
`)
	bumpMtime(t, first)
	st, err = ix.Index()
	if err != nil {
		t.Fatal(err)
	}
	if st.Indexed != 1 || st.Events != 2 || st.Skipped != 1 {
		t.Fatalf("third index = %+v", st)
	}
	var id int64
	var n int
	if err := ix.DB.QueryRow("SELECT id, n_msg FROM sessions WHERE sid='testbox:pi:aaa'").Scan(&id, &n); err != nil {
		t.Fatal(err)
	}
	if id != ids["testbox:pi:aaa"] || n != 2 {
		t.Fatalf("id=%d n_msg=%d want %d/2", id, n, ids["testbox:pi:aaa"])
	}
	var evs int
	if err := ix.DB.QueryRow("SELECT COUNT(*) FROM events WHERE sid=?", id).Scan(&evs); err != nil {
		t.Fatal(err)
	}
	if evs != 2 {
		t.Fatalf("events after rewrite = %d, want 2", evs)
	}
	// FTS 是外部内容表，重写后不能留下旧索引行。
	var fts int
	if err := ix.DB.QueryRow("SELECT COUNT(*) FROM events_fts").Scan(&fts); err != nil {
		t.Fatal(err)
	}
	var all int
	if err := ix.DB.QueryRow("SELECT COUNT(*) FROM events").Scan(&all); err != nil {
		t.Fatal(err)
	}
	if fts != all {
		t.Fatalf("fts rows = %d, events = %d", fts, all)
	}
}

// bumpMtime 把文件 mtime 往前推，模拟后续追加。
func bumpMtime(t *testing.T, p string) {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	nt := fi.ModTime().AddDate(0, 0, -1)
	if err := os.Chtimes(p, nt, nt); err != nil {
		t.Fatal(err)
	}
}

// TestSearchAndShow 校验中文 trigram 检索、短查询降级、过滤与上下文展开。
func TestSearchAndShow(t *testing.T) {
	home, _ := fixture(t)
	ix, closer := newIndexer(t, home, filepath.Join(t.TempDir(), "w.db"))
	defer closer()
	if _, err := ix.Index(); err != nil {
		t.Fatal(err)
	}

	// 三字以上走 FTS5 trigram。
	hits, err := Search(ix.DB, SearchOpts{Query: "请求超时", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("fts hits = %+v", hits)
	}
	for _, h := range hits {
		if h.SID == 0 || h.Machine != "testbox" || h.Harness != "pi" ||
			!strings.Contains(h.Text, "请求超时") {
			t.Fatalf("hit = %+v", h)
		}
	}

	// 两个字符：trigram 切不出词，降级 LIKE 仍能命中。
	hits, err = Search(ix.DB, SearchOpts{Query: "超时", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("short query hits = %d, want 2", len(hits))
	}

	// 过滤器生效。
	hits, err = Search(ix.DB, SearchOpts{Query: "超时", Limit: 5, Harness: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 {
		t.Fatalf("harness filter hits = %d, want 0", len(hits))
	}

	// 英文子串同样能命中。
	hits, err = Search(ix.DB, SearchOpts{Query: "proxy_read_timeout", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("ascii hits = %d, want 1", len(hits))
	}

	// 引号不会破坏 FTS 语法。
	if _, err := Search(ix.DB, SearchOpts{Query: `a"b`, Limit: 5}); err != nil {
		t.Fatalf("quoted query: %v", err)
	}

	// show 展开命中前后 3 条。
	all, err := Search(ix.DB, SearchOpts{Query: "proxy_read_timeout", Limit: 1})
	if err != nil || len(all) != 1 {
		t.Fatalf("seed hit: %v %+v", err, all)
	}
	c, err := Show(ix.DB, all[0].SID, all[0].Seq, 3)
	if err != nil {
		t.Fatal(err)
	}
	if c.Session.Machine != "testbox" || len(c.Events) != 3 || c.HitSeq != all[0].Seq {
		t.Fatalf("context = %+v", c)
	}
	if _, err := Show(ix.DB, 99999, 0, 3); err == nil {
		t.Fatal("missing session should error")
	}
}

// TestStats 校验按 harness 汇总。
func TestStats(t *testing.T) {
	home, _ := fixture(t)
	ix, closer := newIndexer(t, home, filepath.Join(t.TempDir(), "w.db"))
	defer closer()
	if _, err := ix.Index(); err != nil {
		t.Fatal(err)
	}
	stats, tot, err := Stats(ix.DB)
	if err != nil {
		t.Fatal(err)
	}
	if len(stats) != 1 || stats[0].Harness != "pi" || stats[0].Sessions != 2 || stats[0].Events != 4 {
		t.Fatalf("stats = %+v", stats)
	}
	if stats[0].Chars == 0 || stats[0].First == "" || stats[0].Last == "" {
		t.Fatalf("stats detail = %+v", stats[0])
	}
	if tot.Sessions != 2 || tot.Events != 4 {
		t.Fatalf("totals = %+v", tot)
	}
}

// TestWALMode 校验库确实跑在 WAL 且表结构与契约一致。
func TestWALMode(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var mode string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(mode, "wal") {
		t.Fatalf("journal_mode = %q", mode)
	}
	cols, err := tableCols(db, "sessions")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"id", "sid", "machine", "harness", "native_id", "title", "cwd", "model",
		"started_at", "ended_at", "n_msg", "src_path", "src_mtime", "src_size", "events_fp"}
	if strings.Join(cols, ",") != strings.Join(want, ",") {
		t.Fatalf("sessions cols = %v", cols)
	}
	var tok string
	if err := db.QueryRow("SELECT sql FROM sqlite_master WHERE name='events_fts'").Scan(&tok); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tok, "trigram") || !strings.Contains(tok, "content_rowid='rowid'") {
		t.Fatalf("events_fts ddl = %q", tok)
	}
}

// tableCols 返回表的列名顺序。
func tableCols(db *sql.DB, tbl string) ([]string, error) {
	rows, err := db.Query("SELECT name FROM pragma_table_info(?)", tbl)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// TestDataDirPriority 校验数据目录归一：--data > WEAVE_DATA > $HOME/.weave。
// 这条是 t-08 回归：serve 曾经只读 --data，忽略 WEAVE_DATA，与 send 分叉。
func TestDataDirPriority(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("WEAVE_DATA", "/tmp/from-env")
	if got := DataDir("/tmp/from-flag"); got != "/tmp/from-flag" {
		t.Fatalf("--data 应优先，得到 %q", got)
	}
	if got := DataDir(""); got != "/tmp/from-env" {
		t.Fatalf("无 --data 时用 WEAVE_DATA，得到 %q", got)
	}
	t.Setenv("WEAVE_DATA", "")
	if got := DataDir(""); got != filepath.Join(home, ".weave") {
		t.Fatalf("都缺省时用 ~/.weave，得到 %q", got)
	}
}

// TestDbPathFollowsDataDir 校验库路径与 DataDir 同源。
func TestDbPathFollowsDataDir(t *testing.T) {
	t.Setenv("WEAVE_DATA", "/tmp/from-env")
	t.Setenv("WEAVE_DB", "")
	if got, want := DbPath(""), "/tmp/from-env/weave.db"; got != want {
		t.Fatalf("DbPath(\"\") = %q，想要 %q", got, want)
	}
	if got, want := DbPath("/tmp/from-flag"), "/tmp/from-flag/weave.db"; got != want {
		t.Fatalf("DbPath(flag) = %q，想要 %q", got, want)
	}
	// 环境变量与 flag 同源：serve 与 send 不会各开一个库。
	if DbPath("") != filepath.Join(DataDir(""), "weave.db") {
		t.Fatalf("DbPath 与 DataDir 不一致: %q vs %q", DbPath(""), DataDir(""))
	}
}

// TestMigrateAddsFingerprintColumns 校验老库升级：补列、回填 fp、写版本号，且重复跑幂等。
func TestMigrateAddsFingerprintColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	// 手搓一个升级前的老库：events 没有 fp，pages 没有确认戳，user_version 为 0。
	oldDDL := `
CREATE TABLE sessions(id INTEGER PRIMARY KEY, sid TEXT UNIQUE, machine TEXT, harness TEXT,
  native_id TEXT, title TEXT, cwd TEXT, model TEXT, started_at TEXT, ended_at TEXT,
  n_msg INTEGER, src_path TEXT, src_mtime REAL, src_size INTEGER);
CREATE TABLE events(sid INTEGER, seq INTEGER, ts TEXT, role TEXT, kind TEXT,
  text TEXT, tool TEXT, line INTEGER, PRIMARY KEY(sid, seq));
CREATE TABLE pages(path TEXT PRIMARY KEY, hash TEXT, title TEXT,
  status TEXT DEFAULT 'published', updated_at TEXT, updated_by TEXT,
  sources_json TEXT, broken_json TEXT);`
	if _, err := db.Exec(oldDDL); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO events(sid,seq,ts,role,kind,text,tool,line)
		VALUES(1,0,'2026-01-01T00:00:01.000000Z','user','message','原文','',4)`); err != nil {
		t.Fatal(err)
	}
	if v := userVersion(t, db); v != 0 {
		t.Fatalf("老库 user_version = %d，期望 0", v)
	}

	if err := Init(db); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"events", "fp"}, {"pages", "confirmed_at"}, {"pages", "confirmed_by"}} {
		cols, err := tableCols(db, c[0])
		if err != nil {
			t.Fatal(err)
		}
		if !contains(cols, c[1]) {
			t.Fatalf("%s 缺列 %s: %v", c[0], c[1], cols)
		}
	}
	// v1 是引用指纹，v2 是增量索引的 events_fp，Init 一次推到最新。
	if v := userVersion(t, db); v != len(migrations) {
		t.Fatalf("升级后 user_version = %d，期望 %d", v, len(migrations))
	}
	want := eventFingerprint(Event{TS: "2026-01-01T00:00:01.000000Z", Role: "user", Kind: "message", Text: "原文"})
	var got string
	if err := db.QueryRow(`SELECT fp FROM events WHERE sid=1 AND seq=0`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("回填的 fp = %q，期望 %q", got, want)
	}
	// 索引也建了出来，强引用查询才走得动。
	var idx int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master
		WHERE type='index' AND name='idx_events_fp'`).Scan(&idx); err != nil {
		t.Fatal(err)
	}
	if idx != 1 {
		t.Fatal("idx_events_fp 没有建出来")
	}

	// 幂等：再跑一次不报错，指纹不被重算改写。
	if err := Init(db); err != nil {
		t.Fatalf("重复迁移报错: %v", err)
	}
	if v := userVersion(t, db); v != len(migrations) {
		t.Fatalf("重复迁移后 user_version = %d，期望仍为 %d", v, len(migrations))
	}
	var again string
	if err := db.QueryRow(`SELECT fp FROM events WHERE sid=1 AND seq=0`).Scan(&again); err != nil {
		t.Fatal(err)
	}
	if again != want {
		t.Fatalf("回填被重复执行: %q -> %q", want, again)
	}
}

// userVersion 读 PRAGMA user_version。
func userVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// TestFingerprintSurvivesInsert 校验插入一条消息后 seq 平移、fp 不动。
func TestFingerprintSurvivesInsert(t *testing.T) {
	home, first := fixture(t)
	ix, closer := newIndexer(t, home, filepath.Join(t.TempDir(), "w.db"))
	defer closer()
	if _, err := ix.Index(); err != nil {
		t.Fatal(err)
	}

	var sid int64
	if err := ix.DB.QueryRow(`SELECT id FROM sessions WHERE native_id='aaa'`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	fpOf := func(seq int) string {
		var fp sql.NullString
		if err := ix.DB.QueryRow(`SELECT fp FROM events WHERE sid=? AND seq=?`, sid, seq).Scan(&fp); err != nil {
			t.Fatalf("seq=%d: %v", seq, err)
		}
		return fp.String
	}
	// 重传前：文件里只有一条 user 消息，占 seq=0。
	before := fpOf(0)

	// 在最前面插一条新消息，原来第 1 条被挤到第 2 位。
	write(t, first, `{"type":"session","id":"aaa","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/proj"}
{"type":"message","timestamp":"2026-01-01T00:00:00.500Z","message":{"role":"user","content":[{"type":"text","text":"新插入的一条"}]}}
{"type":"message","timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"user","content":[{"type":"text","text":"线上请求超时怎么查"}]}}
{"type":"message","timestamp":"2026-01-01T00:00:09.000Z","message":{"role":"assistant","content":[{"type":"text","text":"先看 proxy_read_timeout"}]}}
`)
	bumpMtime(t, first)
	if _, err := ix.Index(); err != nil {
		t.Fatal(err)
	}
	after := fpOf(1)
	if after != before {
		t.Fatalf("同一条消息的 fp 变了: %q -> %q", before, after)
	}
	if fpOf(0) == before {
		t.Fatal("seq=0 现在应该是新插入的消息，fp 不该与原文相同")
	}
}
