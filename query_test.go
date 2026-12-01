package weave

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// TestFtsQuery 校验查询构造：多词拆成 AND 短语、单段保持短语语义、特殊字符都被短语包住。
func TestFtsQuery(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"普通单词", "nginx", `"nginx"`},
		{"两个词", "nginx 502", `"nginx" AND "502"`},
		{"多个空格", "  nginx   502  bad  ", `"nginx" AND "502" AND "bad"`},
		{"制表符与换行", "nginx\t502\nupstream", `"nginx" AND "502" AND "upstream"`},
		{"带引号", `a"b c"d`, `"a""b" AND "c""d"`},
		{"整段被引号包住", `"nginx 502"`, `"""nginx" AND "502"""`},
		{"FTS 运算符", "nginx AND 502", `"nginx" AND "AND" AND "502"`},
		{"全是运算符", "AND OR NOT", `"AND" AND "NOT"`},
		{"含 NEAR 与星号", "NEAR nginx*", `"NEAR" AND "nginx*"`},
		{"括号与冒号", "(nginx):502", `"(nginx):502"`},
		{"纯中文整句", "数据库连接超时", `"数据库连接超时"`},
		// 三字以上的中文词进 MATCH，两字词留给 LIKE。
		{"中文按空格拆", "数据库 连接 超时", `"数据库"`},
		{"中英混合", "nginx 反向代理 upstream", `"nginx" AND "反向代理" AND "upstream"`},
		{"中文短语加英文", "502 网关", `"502"`},
		{"超长词", strings.Repeat("a", 500), `"` + strings.Repeat("a", 500) + `"`},
		// 切不出 trigram 的词不进 MATCH，由 buildSearch 改用 LIKE 收敛。
		{"全空白", "   \t\n ", ""},
		{"空串", "", ""},
		{"只有短词", "ab cd", ""},
		{"短词与长词", "ab nginx", `"nginx"`},
		{"两字中文与整句", "超时 数据库连接超时", `"数据库连接超时"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ftsQuery(c.in); got != c.want {
				t.Fatalf("ftsQuery(%q) = %q，期望 %q", c.in, got, c.want)
			}
		})
	}
}

// TestFtsTerms 校验长短词的拆分规则，它决定走 FTS 还是 LIKE。
func TestFtsTerms(t *testing.T) {
	cases := []struct {
		name            string
		in              string
		long, shortTerm []string
	}{
		{"普通单词", "nginx", []string{"nginx"}, nil},
		{"两字英文", "ab", nil, []string{"ab"}},
		{"两字中文", "超时", nil, []string{"超时"}},
		{"中英混合", "nginx 反代 502", []string{"nginx", "502"}, []string{"反代"}},
		{"恰好三个字", "超时了", []string{"超时了"}, nil},
		{"全空白", "  ", nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			long, short := ftsTerms(c.in)
			if strings.Join(long, "|") != strings.Join(c.long, "|") ||
				strings.Join(short, "|") != strings.Join(c.shortTerm, "|") {
				t.Fatalf("ftsTerms(%q) = %v / %v，期望 %v / %v", c.in, long, short, c.long, c.shortTerm)
			}
		})
	}
}

// TestSearchMultiWordRecall 校验多词查询不再要求严格相邻，且命中词的摘要能取到。
func TestSearchMultiWordRecall(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	seed := func(id, seq int64, ts, text string) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO sessions(id, sid, machine, harness, title, started_at,
			ended_at, n_msg) VALUES(?1, ?2, 'm', 'pi', 't', ?3, ?3, 1)`,
			id, "s"+string(rune('0'+id)), ts); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO events(sid, seq, ts, role, kind, text)
			VALUES(?,?,?,'user','message',?)`, id, seq, ts, text); err != nil {
			t.Fatal(err)
		}
	}
	// 只有一条严格相邻，另一条两词分散。
	seed(1, 0, "2026-03-01T00:00:00.000000Z", "nginx 502 的排查")
	seed(2, 0, "2026-01-01T00:00:00.000000Z", "502 是网关报的，先看 nginx 日志")
	if _, err := db.Exec(`INSERT INTO events_fts(events_fts) VALUES('rebuild')`); err != nil {
		t.Fatal(err)
	}
	hits, err := Search(db, SearchOpts{Query: "nginx 502", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("多词命中 %d 条，期望 2 条: %+v", len(hits), hits)
	}
	for _, h := range hits {
		if s := Snippet(h.Text, "nginx 502", 6); strings.HasPrefix(s, "…") && !strings.Contains(s, "502") {
			t.Fatalf("摘要没落在命中词附近: %q", s)
		}
	}
}

// TestSearchBM25Order 校验精确命中的排在只是顺带提到的前面（bm25），而 SortRecent 仍按时间倒序。
func TestSearchBM25Order(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	seedSession := func(id int64, ts string) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO sessions(id, sid, machine, harness, title, started_at,
			ended_at, n_msg) VALUES(?1, ?2, 'm', 'pi', 't', ?3, ?3, 1)`,
			id, "s"+string(rune('0'+id)), ts); err != nil {
			t.Fatal(err)
		}
	}
	seedSession(1, "2026-01-01T00:00:00.000000Z")
	seedSession(2, "2026-03-01T00:00:00.000000Z")
	// 会话 1（旧）：精确命中，正文几乎只有关键词。
	if _, err := db.Exec(`INSERT INTO events(sid, seq, ts, role, kind, text)
		VALUES(1,0,'2026-01-01T00:00:00.000000Z','user','message','proxy_read_timeout')`); err != nil {
		t.Fatal(err)
	}
	// 会话 2（新）：只是顺带提到，周围塞满无关词把词频密度压下去。
	for i := 0; i < 5; i++ {
		text := "今天讨论了很多别的事情，包括部署流程、日志轮转、磁盘告警、备份策略，" +
			"最后才顺带提了一句 proxy_read_timeout 以及若干无关的细节记录"
		if _, err := db.Exec(`INSERT INTO events(sid, seq, ts, role, kind, text)
			VALUES(2,?,'2026-03-01T00:00:00.000000Z','user','message',?)`, i, text); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO events_fts(events_fts) VALUES('rebuild')`); err != nil {
		t.Fatal(err)
	}

	hits, err := Search(db, SearchOpts{Query: "proxy_read_timeout", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 || hits[0].SID != 1 {
		t.Fatalf("默认应按相关性排，首条应是精确命中的会话 1: %+v", hits)
	}

	recent, err := Search(db, SearchOpts{Query: "proxy_read_timeout", Limit: 10, Sort: SortRecent})
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) == 0 || recent[0].SID != 2 {
		t.Fatalf("SortRecent 应按时间倒序，首条应是会话 2: %+v", recent)
	}

	// total 与排序无关，两种排序下相同。
	a, err := SearchTotal(context.Background(), db, SearchOpts{Query: "proxy_read_timeout"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := SearchTotal(context.Background(), db, SearchOpts{Query: "proxy_read_timeout", Sort: SortRecent})
	if err != nil {
		t.Fatal(err)
	}
	if a != b || a != len(hits) {
		t.Fatalf("total 随排序变化: %d / %d / %d", a, b, len(hits))
	}
}

// TestSearchMixedTerms 校验长短词混合时短词没被丢掉，而是改用 LIKE 收敛。
func TestSearchMixedTerms(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	seed := func(id int64, text string) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO sessions(id, sid, machine, harness, title, started_at,
			ended_at, n_msg) VALUES(?1, ?2, 'm', 'pi', 't', '2026-01-01T00:00:00.000000Z',
			'2026-01-01T00:00:00.000000Z', 1)`, id, "s"+string(rune('0'+id))); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO events(sid, seq, ts, role, kind, text)
			VALUES(?,0,'2026-01-01T00:00:00.000000Z','user','message',?)`, id, text); err != nil {
			t.Fatal(err)
		}
	}
	seed(1, "nginx 的 up 状态")
	seed(2, "nginx 的 down 状态")
	if _, err := db.Exec(`INSERT INTO events_fts(events_fts) VALUES('rebuild')`); err != nil {
		t.Fatal(err)
	}
	hits, err := Search(db, SearchOpts{Query: "nginx up", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	// "up" 只有 2 个字符切不出 trigram，但必须仍作为子串约束生效。
	if len(hits) != 1 || hits[0].SID != 1 {
		t.Fatalf("混合长短词命中 = %+v，期望只有会话 1", hits)
	}
}

// TestLikePattern 校验 LIKE 模式里的通配符被转义，不会扩大匹配范围。
func TestLikePattern(t *testing.T) {
	cases := []struct{ in, want string }{
		{"ab", "%ab%"},
		{"a%b", `%a\%b%`},
		{"a_b", `%a\_b%`},
		{`a\b`, `%a\\b%`},
	}
	for _, c := range cases {
		if got := likePattern(c.in); got != c.want {
			t.Fatalf("likePattern(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

// TestSearchBlankAndShort 校验空查询不命中任何行、纯短词查询仍能命中。
func TestSearchBlankAndShort(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`INSERT INTO sessions(id, sid, machine, harness, title, started_at,
		ended_at, n_msg) VALUES(1,'s1','m','pi','t','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO events(sid, seq, ts, role, kind, text)
		VALUES(1,0,'2026-01-01T00:00:00Z','user','message','线上超时了')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO events_fts(events_fts) VALUES('rebuild')`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"", "   ", "\t\n"} {
		hits, err := Search(db, SearchOpts{Query: q, Limit: 5})
		if err != nil {
			t.Fatalf("空查询 %q: %v", q, err)
		}
		if len(hits) != 0 {
			t.Fatalf("空查询 %q 命中 %d 条，期望 0", q, len(hits))
		}
	}
	hits, err := Search(db, SearchOpts{Query: "超时", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("两字中文命中 %d 条，期望 1", len(hits))
	}
}
