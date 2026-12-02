package weave

import (
	"database/sql"
	"os"
)

// replaceSession 在一个事务里重写会话元信息、事件与 FTS 索引。
// sessions.id 一旦分配就保持不变：只更新命中 sid 的那一行，绝不 DELETE + INSERT。
func (ix *Indexer) replaceSession(sid string, j Job, meta Meta, evs []Event, fi os.FileInfo) error {
	tx, err := ix.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var id int64
	err = tx.QueryRow("SELECT id FROM sessions WHERE sid=?", sid).Scan(&id)
	switch err {
	case nil:
		if _, err := tx.Exec(`UPDATE sessions SET machine=?, harness=?, native_id=?, title=?, cwd=?,
			model=?, started_at=?, ended_at=?, n_msg=?, src_path=?, src_mtime=?, src_size=? WHERE id=?`,
			j.Machine, j.Harness, meta.NativeID, meta.Title, meta.Cwd, meta.Model,
			nullStr(spanStart(evs)), nullStr(spanEnd(evs)), len(evs), j.Path, mtimeOf(fi), fi.Size(), id); err != nil {
			return err
		}
	case sql.ErrNoRows:
		res, err := tx.Exec(`INSERT INTO sessions
			(machine,harness,native_id,sid,title,cwd,model,started_at,ended_at,n_msg,src_path,src_mtime,src_size)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			j.Machine, j.Harness, meta.NativeID, sid, meta.Title, meta.Cwd, meta.Model,
			nullStr(spanStart(evs)), nullStr(spanEnd(evs)), len(evs), j.Path, mtimeOf(fi), fi.Size())
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
	default:
		return err
	}

	if err := clearEvents(tx, id); err != nil {
		return err
	}
	// seq 从 0 起。FTS 走 events 的 rowid，靠 DELETE/INSERT 同步。
	// fp 是内容指纹：每次重写都按内容重算，seq 平移不会影响它，wiki 的强引用靠它认原文。
	insEv, err := tx.Prepare(`INSERT INTO events(sid,seq,ts,role,kind,text,tool,line,fp)
		VALUES(?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer insEv.Close()
	for i, e := range normalizeSeq(evs) {
		if _, err := insEv.Exec(id, i, nullStr(e.TS), e.Role, e.Kind, e.Text,
			nullStr(e.Tool), e.Line, eventFingerprint(e)); err != nil {
			return err
		}
	}
	insFTS, err := tx.Prepare(`INSERT INTO events_fts(rowid,text) VALUES(?,?)`)
	if err != nil {
		return err
	}
	defer insFTS.Close()
	rows, err := tx.Query(`SELECT rowid, text FROM events WHERE sid=? ORDER BY seq`, id)
	if err != nil {
		return err
	}
	type pair struct {
		rowid int64
		text  string
	}
	var pairs []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.rowid, &p.text); err != nil {
			rows.Close()
			return err
		}
		pairs = append(pairs, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range pairs {
		if _, err := insFTS.Exec(p.rowid, p.text); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// clearEvents 删掉该会话的 FTS 行与 events 行。
func clearEvents(tx *sql.Tx, id int64) error {
	if _, err := tx.Exec(`DELETE FROM events_fts WHERE rowid IN (SELECT rowid FROM events WHERE sid=?)`, id); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM events WHERE sid=?`, id)
	return err
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// spanStart / spanEnd 返回非空时间戳的最小/最大值。
func spanStart(evs []Event) string {
	var out string
	for _, e := range evs {
		if e.TS != "" && (out == "" || e.TS < out) {
			out = e.TS
		}
	}
	return out
}

func spanEnd(evs []Event) string {
	var out string
	for _, e := range evs {
		if e.TS != "" && e.TS > out {
			out = e.TS
		}
	}
	return out
}

// normalizeSeq 确保 Seq 为 0 起始连续，解析器已按出现顺序输出。
func normalizeSeq(evs []Event) []Event {
	for i := range evs {
		evs[i].Seq = i
	}
	return evs
}
