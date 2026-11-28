package weave

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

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

CREATE INDEX IF NOT EXISTS idx_sessions_machine ON sessions(machine, harness);
CREATE INDEX IF NOT EXISTS idx_sessions_path ON sessions(src_path);
`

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

// Open 打开库、建表、开 WAL。
func Open(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(10000)")
	if err != nil {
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
			return nil, fmt.Errorf("%s: %w", p, err)
		}
	}
	if err := Init(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// Init 执行 DDL。
func Init(db *sql.DB) error {
	_, err := db.Exec(DDL)
	return err
}
