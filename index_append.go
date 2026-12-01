package weave

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"strconv"
)

// 增量索引：会话文件只在尾部追加时，没必要把整条会话的事件行删了重插。
// 全量重建（replaceSession）保留给文件被截断或原地重写的情形。
//
// 判定依据来自三处：sessions.n_msg 记着上次入库的事件数，sessions.events_fp
// 记着那 n 条事件的滚动指纹，src_size/src_mtime 记着当时文件的状态。
// 解析仍是全量：解析只读一遍文件，比逐行删改数据库便宜得多。

// AppendSession 把 evs 里超出已有行的那部分追加到会话行尾，不动已有行。
// 返回新增条数与是否走了增量路径；未命中时调用方应退回 replaceSession 全量重建。
func (ix *Indexer) AppendSession(sid string, j Job, meta Meta, evs []Event, fi os.FileInfo) (int, bool, error) {
	tx, err := ix.DB.Begin()
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()

	var (
		id  int64
		n   int
		old string
	)
	err = tx.QueryRow(`SELECT id, COALESCE(n_msg,0), COALESCE(events_fp,'') FROM sessions WHERE sid=?`,
		sid).Scan(&id, &n, &old)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil // 新会话：交给全量重建去建行
	}
	if err != nil {
		return 0, false, err
	}
	// 没有基线指纹、事件变少了、或已有事件对不上：都说明这份字节不是在上次那份后面接的。
	if old == "" || n <= 0 || len(evs) < n {
		return 0, false, nil
	}
	prefix, full := eventsFP(evs, n)
	if prefix != old {
		return 0, false, nil
	}
	if err := updateSessionTail(tx, id, j, meta, evs, fi, full); err != nil {
		return 0, false, err
	}
	added, err := insertEventsTail(tx, id, evs, n)
	if err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return added, true, nil
}

// updateSessionTail 更新元信息、位点与指纹，n_msg 直接取本次解析出的事件数。
// 标题可能来自文件末尾的 title_change，所以追加路径同样要带一遍元信息。
func updateSessionTail(tx *sql.Tx, id int64, j Job, meta Meta, evs []Event, fi os.FileInfo, fp string) error {
	_, err := tx.Exec(`UPDATE sessions SET machine=?, harness=?, native_id=?, title=?, cwd=?,
		model=?, started_at=?, ended_at=?, n_msg=?, src_path=?, src_mtime=?, src_size=?, events_fp=?
		WHERE id=?`,
		j.Machine, j.Harness, meta.NativeID, meta.Title, meta.Cwd, meta.Model,
		nullStr(spanStart(evs)), nullStr(spanEnd(evs)), len(evs), j.Path, mtimeOf(fi), fi.Size(),
		fp, id)
	return err
}

// insertEventsTail 插入 evs[from:] 并同步它们的 FTS 行，返回插入条数。
// seq 沿用已有行的连续编号，所以新行的 seq 正好从 from 开始。
// 事件表是 rowid 表，LastInsertId 就是 FTS 外部内容表要的对齐键。
func insertEventsTail(tx *sql.Tx, id int64, evs []Event, from int) (int, error) {
	insEv, err := tx.Prepare(`INSERT INTO events(sid,seq,ts,role,kind,text,tool,line)
		VALUES(?,?,?,?,?,?,?,?)`)
	if err != nil {
		return 0, err
	}
	defer insEv.Close()
	insFTS, err := tx.Prepare(`INSERT INTO events_fts(rowid,text) VALUES(?,?)`)
	if err != nil {
		return 0, err
	}
	defer insFTS.Close()
	for i := from; i < len(evs); i++ {
		e := evs[i]
		res, err := insEv.Exec(id, i, nullStr(e.TS), e.Role, e.Kind, e.Text, nullStr(e.Tool), e.Line)
		if err != nil {
			return 0, err
		}
		rowid, err := res.LastInsertId()
		if err != nil {
			return 0, err
		}
		if _, err := insFTS.Exec(rowid, e.Text); err != nil {
			return 0, err
		}
	}
	return len(evs) - from, nil
}

// setEventsFP 在全量重建之后补写指纹，让下一次追加能接上。
// replaceSession 的整份重写语义保持不变，指纹这一列只在这里维护。
func (ix *Indexer) setEventsFP(sid string, evs []Event) error {
	_, full := eventsFP(evs, len(evs))
	_, err := ix.DB.Exec(`UPDATE sessions SET events_fp=? WHERE sid=?`, full, sid)
	return err
}

// eventsFP 一次遍历算出两个位置的滚动指纹：前 n 条，以及全部。
// 前缀指纹用来和 sessions.events_fp 比对，全量指纹在写库时落到同一列。
// 每段字段带长度前缀，避免不同的切分拼出同一段字节序列。
func eventsFP(evs []Event, n int) (prefix, full string) {
	h := sha256.New()
	if n == 0 {
		return "", hex.EncodeToString(h.Sum(nil))
	}
	buf := make([]byte, 0, 256)
	for i, e := range evs {
		buf = buf[:0]
		for _, s := range [5]string{e.TS, e.Role, e.Kind, e.Text, e.Tool} {
			buf = append(buf, strconv.Itoa(len(s))...)
			buf = append(buf, ':')
			buf = append(buf, s...)
		}
		h.Write(buf)
		if i+1 == n {
			prefix = hex.EncodeToString(h.Sum(nil))
		}
	}
	return prefix, hex.EncodeToString(h.Sum(nil))
}
