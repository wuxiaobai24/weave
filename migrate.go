package weave

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
)

// migrations 是按版本号顺序排好的迁移步骤：migrations[i] 把库从版本 i 推到 i+1，
// 版本号存在 PRAGMA user_version 里（DDL 建出来的新库是 0）。
//
// 扩展方式：往尾部追加一个函数，同时什么都不用改 —— 长度就是版本号。
// 已发布的步骤永不修改：别的机器上的库早就跑过了，改了也不会重跑，只会让两边的结构分叉。
var migrations = []func(*sql.DB) error{migrateEventFingerprint, migrateIndexAdditions}

// migrateIndexAdditions 是 v1 -> v2：增量索引要的 sessions.events_fp。
// 它原本挂在 Init 里单独跑（PRAGMA table_info 自保幂等），收进版本号之后
// 加列的规则只剩这一处入口，不必再猜哪一套管哪些列。
func migrateIndexAdditions(db *sql.DB) error {
	return addColumn(db, "sessions", "events_fp", "TEXT")
}

// migrate 把库推进到 migrations 的最新版本。
// 幂等：只跑版本号大于当前库的步骤，每步跑完立刻写回新版本号，
// 中途失败的话下次从断点继续，已经跑过的步骤不会重放。
func migrate(db *sql.DB) error {
	var from int
	if err := db.QueryRow("PRAGMA user_version").Scan(&from); err != nil {
		return err
	}
	for v := from; v < len(migrations); v++ {
		if err := migrations[v](db); err != nil {
			return fmt.Errorf("schema v%d -> v%d: %w", v, v+1, err)
		}
		// user_version 是库头里的一个整数，PRAGMA 不吃占位符，只能拼字面量。
		if _, err := db.Exec(fmt.Sprintf("PRAGMA user_version=%d", v+1)); err != nil {
			return err
		}
	}
	return nil
}

// migrateEventFingerprint 给 events 加内容指纹列，给 pages 加「人已确认」的两个戳。
// 指纹与 seq 无关：插入一条消息会把后面所有 seq 平移，但每条消息自己的指纹不动。
func migrateEventFingerprint(db *sql.DB) error {
	for _, c := range []struct{ tbl, col, typ string }{
		{"events", "fp", "TEXT"},
		{"pages", "confirmed_at", "TEXT"},
		{"pages", "confirmed_by", "TEXT"},
	} {
		if err := addColumn(db, c.tbl, c.col, c.typ); err != nil {
			return err
		}
	}
	// 强引用按 sid + 指纹前缀查，索引让这次查询不至于全表扫。
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_events_fp ON events(sid, fp)`); err != nil {
		return err
	}
	return backfillEventFingerprints(db)
}

// addColumn 只在列缺失时才加：SQLite 的 ADD COLUMN 没有 IF NOT EXISTS，重复执行直接报错。
func addColumn(db *sql.DB, tbl, col, typ string) error {
	cols, err := tableColsOf(db, tbl)
	if err != nil {
		return err
	}
	for _, c := range cols {
		if c == col {
			return nil
		}
	}
	_, err = db.Exec(`ALTER TABLE ` + tbl + ` ADD COLUMN ` + col + ` ` + typ)
	return err
}

// tableColsOf 返回表的列名，表不存在时返回空。
func tableColsOf(db *sql.DB, tbl string) ([]string, error) {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, tbl)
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

// backfillBatch 是回填一次读取的行数：大库不把全部事件正文读进内存。
const backfillBatch = 5000

// backfillEventFingerprints 在一个事务里补齐 fp 为空的存量行。
// 按 rowid 分批推进而不是 LIMIT/OFFSET：更新不改变 rowid，游标不会错位，
// 也不会像 OFFSET 那样每批都从头重扫一遍。
func backfillEventFingerprints(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	upd, err := tx.Prepare(`UPDATE events SET fp=? WHERE rowid=?`)
	if err != nil {
		return err
	}
	defer upd.Close()
	type pending struct {
		rowid int64
		fp    string
	}
	var last int64
	for {
		rows, err := tx.Query(`SELECT rowid, ts, role, kind, text, tool FROM events
			WHERE fp IS NULL AND rowid>? ORDER BY rowid LIMIT ?`, last, backfillBatch)
		if err != nil {
			return err
		}
		var batch []pending
		for rows.Next() {
			var (
				p                    pending
				ts, role, kind, text sql.NullString
				tool                 sql.NullString
			)
			if err := rows.Scan(&p.rowid, &ts, &role, &kind, &text, &tool); err != nil {
				rows.Close()
				return err
			}
			p.fp = eventFingerprint(Event{TS: ts.String, Role: role.String, Kind: kind.String,
				Text: text.String, Tool: tool.String})
			last = p.rowid
			batch = append(batch, p)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(batch) == 0 {
			return tx.Commit()
		}
		for _, p := range batch {
			if _, err := upd.Exec(p.fp, p.rowid); err != nil {
				return err
			}
		}
	}
}

// eventFingerprint 是一条事件的内容指纹：sha256(ts\x00role\x00kind\x00tool\x00text) 的前 16 位 hex。
// 刻意把 seq 与 line 排除在外 —— 它们正是插入一条消息就会漂移的位置编号，
// 算进去就等于换了个字段继续用 seq。
func eventFingerprint(e Event) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{e.TS, e.Role, e.Kind, e.Tool, e.Text}, "\x00")))
	return hex.EncodeToString(sum[:])[:16]
}
