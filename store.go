package weave

import (
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// DDL 是 M1 的库结构。sessions.id 是对外唯一整数 id，sid 是内部键。
const DDL = `
CREATE TABLE IF NOT EXISTS sessions(
  id INTEGER PRIMARY KEY,
  sid TEXT UNIQUE,
  machine TEXT, harness TEXT, native_id TEXT,
  title TEXT, cwd TEXT, model TEXT,
  started_at TEXT, ended_at TEXT, n_msg INTEGER,
  src_path TEXT, src_mtime REAL, src_size INTEGER);

CREATE TABLE IF NOT EXISTS events(
  sid INTEGER, seq INTEGER,
  ts TEXT, role TEXT, kind TEXT,
  text TEXT, tool TEXT, line INTEGER,
  PRIMARY KEY(sid, seq));

CREATE VIRTUAL TABLE IF NOT EXISTS events_fts USING fts5(
  text, content='events', content_rowid='rowid', tokenize='trigram');

CREATE TABLE IF NOT EXISTS pages(
  path TEXT PRIMARY KEY,
  hash TEXT,
  title TEXT,
  status TEXT DEFAULT 'published',
  updated_at TEXT, updated_by TEXT,
  sources_json TEXT,
  broken_json TEXT);

CREATE TABLE IF NOT EXISTS wiki_links(
  from_path TEXT, to_path TEXT, anchor_text TEXT,
  kind TEXT DEFAULT 'explicit',
  PRIMARY KEY(from_path, to_path, anchor_text));

CREATE INDEX IF NOT EXISTS idx_links_to ON wiki_links(to_path);

CREATE VIRTUAL TABLE IF NOT EXISTS pages_fts USING fts5(
  path, title, body, tokenize='trigram');

CREATE TABLE IF NOT EXISTS reviews(
  id TEXT PRIMARY KEY,
  target_type TEXT,
  target_id TEXT,
  round INTEGER DEFAULT 1,
  verdict TEXT,
  summary TEXT, author TEXT,
  status TEXT,
  created_at TEXT, submitted_at TEXT,
  base_sha TEXT, head_sha TEXT);

CREATE TABLE IF NOT EXISTS diffs(
  id TEXT PRIMARY KEY, repo TEXT, machine TEXT,
  range TEXT, base_sha TEXT, head_sha TEXT,
  patch TEXT, files_json TEXT, bytes INTEGER, created_at TEXT);

CREATE TABLE IF NOT EXISTS comments(
  id TEXT PRIMARY KEY, review_id TEXT,
  anchor_json TEXT,
  path TEXT, side TEXT, line INTEGER, base_sha TEXT,
  body TEXT,
  disposition TEXT,
  status TEXT,
  resolved_at TEXT, resolve_note TEXT);

CREATE TABLE IF NOT EXISTS messages(
  id INTEGER PRIMARY KEY,
  sender TEXT,
  body TEXT,
  kind TEXT,
  ref_page TEXT,
  ref_session INTEGER,
  reply TEXT, replied_at TEXT,
  created_at TEXT, read_at TEXT);

CREATE TABLE IF NOT EXISTS artifacts(
  id         INTEGER PRIMARY KEY,
  sid        INTEGER,
  name       TEXT NOT NULL,
  title      TEXT,
  mime       TEXT NOT NULL,
  size       INTEGER NOT NULL,
  sha256     TEXT NOT NULL UNIQUE,
  created_at TEXT NOT NULL,
  created_by TEXT);

CREATE INDEX IF NOT EXISTS idx_artifacts_sid ON artifacts(sid);
CREATE INDEX IF NOT EXISTS idx_msg_unread ON messages(read_at, created_at);
CREATE INDEX IF NOT EXISTS idx_sessions_machine ON sessions(machine, harness);
CREATE INDEX IF NOT EXISTS idx_sessions_path ON sessions(src_path);
CREATE INDEX IF NOT EXISTS idx_comments_review ON comments(review_id);
CREATE INDEX IF NOT EXISTS idx_reviews_target ON reviews(target_type, target_id, round);
` + wikiCommentDDL + gateDDL

// DBPath 返回库文件路径，可用 WEAVE_DB 覆盖。
func DBPath() string {
	if p := os.Getenv("WEAVE_DB"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, ".weave", "weave.db")
}

// DataDir 归一数据目录，优先级 --data > WEAVE_DATA > $HOME/.weave。
// 全部子命令都经由它定位库与 raw/wiki 的落盘根，保证 send / msg / serve 开的是同一个库。
func DataDir(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	if env := os.Getenv("WEAVE_DATA"); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, ".weave")
}

// MachineID 返回本机标识，可用 WEAVE_MACHINE 覆盖。
func MachineID() string {
	if m := os.Getenv("WEAVE_MACHINE"); m != "" {
		return m
	}
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "unknown"
	}
	return h
}

// DbPath 返回库文件路径：--data 优先，其次 WEAVE_DATA，最后 WEAVE_DB / $HOME/.weave。
func DbPath(data string) string {
	if data = strings.TrimSpace(data); data != "" {
		return filepath.Join(data, "weave.db")
	}
	if env := strings.TrimSpace(os.Getenv("WEAVE_DATA")); env != "" {
		return filepath.Join(env, "weave.db")
	}
	return DBPath()
}

// RawPath 是远端文件的落盘位置：<data>/raw/<machine>/<harness>/<sha1(path)[:12]>-<basename>。
func RawPath(data, machine, harness, path string) string {
	sum := sha1.Sum([]byte(path))
	return filepath.Join(data, "raw", sanitizeSeg(machine), sanitizeSeg(harness),
		hex.EncodeToString(sum[:])[:12]+"-"+sanitizeSeg(filepath.Base(path)))
}

// sanitizeSeg 把可能带路径分隔符或上跳的段换成安全字符，防止写到 raw 目录之外。
func sanitizeSeg(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == 0 || r < 0x20 {
			return '_'
		}
		return r
	}, s)
	if s == "" || s == "." || s == ".." {
		return "_"
	}
	return s
}

// Open 开库、建表、开 WAL，不加任何占用检测。
//
// 短命令（search / index / wiki / artifact …）都走这里：它们必须能在 hub 跑着的
// 时候正常工作，所以不能取锁。排除并发长驻服务靠的是一条更窄的规则——
// 长驻服务之间靠同一个监听端口互斥，它们自己拿排他锁的问题由 OpenExclusive 说明。
func Open(path string) (*sql.DB, error) {
	return openDB(path, nil)
}

// OpenExclusive 打开库并独占数据目录，给 serve / local 这类长驻服务用。
// 返回的 unlock 要在服务停掉之后调用，把「锁活到服务结束」写成显式可见的约定。
//
// 注意它不是「hub 在跑时拒绝一切」的机制：短命令走 Open、不取锁，被这个排他锁
// 挡住的是第二个长驻服务，也就是端口冲突之前先给出一个能读懂的报错。
func OpenExclusive(path string) (*sql.DB, func(), error) {
	lh, err := LockDataDir(filepath.Dir(path), true)
	if err != nil {
		return nil, nil, err
	}
	db, err := openDB(path, lh)
	if err != nil {
		return nil, nil, err
	}
	return db, lh.Release, nil
}

// openDB 是开库的实际动作，失败时把刚拿到的锁放掉。
func openDB(path string, lh *LockHandle) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		lh.Release()
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(10000)")
	if err != nil {
		lh.Release()
		return nil, err
	}
	// 单写者：SQLite 的并发写在这里没有收益，限制成一条连接避免 SQLITE_BUSY。
	db.SetMaxOpenConns(1)
	for _, p := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA temp_store=MEMORY",
		"PRAGMA cache_size=-64000",
	} {
		if _, err := db.Exec(p); err != nil {
			db.Close()
			lh.Release()
			return nil, fmt.Errorf("%s: %w", p, err)
		}
	}
	if err := Init(db); err != nil {
		db.Close()
		lh.Release()
		return nil, err
	}
	return db, nil
}

// Init 建表后跑一遍迁移：DDL 只用 CREATE TABLE IF NOT EXISTS，新列与数据回填都靠 migrate。
func Init(db *sql.DB) error {
	if _, err := db.Exec(DDL); err != nil {
		return err
	}
	return migrate(db)
}
