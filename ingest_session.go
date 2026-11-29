package weave

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// maxIngestBody 是 POST /v1/ingest 单次请求体的上限。
const maxIngestBody = 8 << 20

// ingestSessionReq 是「会话 + 事件」上传的请求体。
//
// 数据形状：会话元信息在顶层，事件在 events 数组里，每条事件带客户端自己的 seq。
// 模块边界：这里只做校验与入库，不经过 raw 归档，也不认识 harness 的 jsonl 格式。
// 不变量：同一个 sid 永远指向 sessions 表里的同一行 id，只更新不重建。
type ingestSessionReq struct {
	Machine   string          `json:"machine"`
	Harness   string          `json:"harness"`
	SID       string          `json:"sid"`
	Title     string          `json:"title"`
	Cwd       string          `json:"cwd"`
	Model     string          `json:"model"`
	StartedAt string          `json:"started_at"`
	EndedAt   string          `json:"ended_at"`
	Events    []ingestEventIn `json:"events"`
}

// ingestEventIn 是一条待写入的事件；seq 由客户端给出，是 (sid, seq) 的组成部分。
type ingestEventIn struct {
	Seq  int    `json:"seq"`
	TS   string `json:"ts"`
	Role string `json:"role"`
	Kind string `json:"kind"`
	Text string `json:"text"`
	Tool string `json:"tool"`
}

// ingestSessionResp 是成功时返回的统计。inserted 只算本次新插入的事件，
// total 是该会话写完之后在库里的实际事件数。
type ingestSessionResp struct {
	OK       bool  `json:"ok"`
	SID      int64 `json:"sid"`
	Inserted int   `json:"inserted"`
	Total    int   `json:"total"`
}

// handleSessionIngest 收一份完整会话 JSON，按 (sid, seq) upsert 入库。
func (s *Server) handleSessionIngest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "bad_request", "ingest requires POST")
		return
	}
	body, err := readLimitedBody(w, r, maxIngestBody)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "too_large",
				"body exceeds "+fmt.Sprint(maxIngestBody)+" bytes")
			return
		}
		writeError(w, http.StatusBadRequest, "bad_request", "read body: "+err.Error())
		return
	}
	var req ingestSessionReq
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.UseNumber()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "body is not valid JSON: "+err.Error())
		return
	}
	evs, err := req.normalize()
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.writeSessionIngest(req, evs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, res)
}

// readLimitedBody 读请求体并把超限错误原样返回，供调用方区分 413 与 400。
func readLimitedBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	return io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
}

// normalize 校验必填字段与事件 seq，返回按 seq 升序排好的事件。
func (i ingestSessionReq) normalize() ([]ingestEventIn, error) {
	for _, f := range []struct{ name, val string }{
		{"machine", i.Machine}, {"harness", i.Harness}, {"sid", i.SID},
	} {
		if strings.TrimSpace(f.val) == "" {
			return nil, errors.New("missing required field: " + f.name)
		}
	}
	seen := make(map[int]bool, len(i.Events))
	for _, e := range i.Events {
		if e.Seq < 0 {
			return nil, fmt.Errorf("event seq must be non-negative, got %d", e.Seq)
		}
		if seen[e.Seq] {
			return nil, fmt.Errorf("duplicate event seq %d in request", e.Seq)
		}
		seen[e.Seq] = true
	}
	return sortEventsBySeq(i.Events), nil
}

// sortEventsBySeq 按 seq 升序排序（客户端可能乱序发），不改原切片顺序的语义。
func sortEventsBySeq(in []ingestEventIn) []ingestEventIn {
	out := make([]ingestEventIn, len(in))
	copy(out, in)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Seq < out[j-1].Seq; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// writeSessionIngest 在一个事务里 upsert 会话与事件，并重建该会话的 FTS 行。
func (s *Server) writeSessionIngest(req ingestSessionReq, evs []ingestEventIn) (ingestSessionResp, error) {
	res := ingestSessionResp{OK: true}
	tx, err := s.DB.Begin()
	if err != nil {
		return res, err
	}
	defer tx.Rollback()

	id, err := upsertIngestSession(tx, req)
	if err != nil {
		return res, err
	}
	res.SID = id
	// FTS 是外部内容表，删除行要先于 events 的覆盖写，否则会读到不匹配的旧内容
	// 并报 database disk image is malformed。
	if err := clearSessionFTS(tx, id); err != nil {
		return res, err
	}
	for _, e := range evs {
		inserted, err := upsertIngestEvent(tx, id, e)
		if err != nil {
			return res, err
		}
		if inserted {
			res.Inserted++
		}
	}
	if err := reindexSessionFTS(tx, id); err != nil {
		return res, err
	}
	// n_msg 取库里的实际行数，避免用请求长度糊弄出一条对不上的会话。
	if err := tx.QueryRow(`SELECT COUNT(*) FROM events WHERE sid=?`, id).Scan(&res.Total); err != nil {
		return res, err
	}
	if _, err := tx.Exec(`UPDATE sessions SET n_msg=? WHERE id=?`, res.Total, id); err != nil {
		return res, err
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	return res, nil
}

// upsertIngestSession 按外部 sid 更新或新建会话行，返回内部整数 id。
// 重复上传时元信息取最新一份，src_path 保持原样（ingest 的会话没有源文件）。
func upsertIngestSession(tx *sql.Tx, req ingestSessionReq) (int64, error) {
	sid := strings.TrimSpace(req.SID)
	title := strings.TrimSpace(req.Title)
	cwd := strings.TrimSpace(req.Cwd)
	model := strings.TrimSpace(req.Model)
	started := tsNorm(strings.TrimSpace(req.StartedAt))
	ended := tsNorm(strings.TrimSpace(req.EndedAt))
	machine := strings.TrimSpace(req.Machine)
	harness := strings.TrimSpace(req.Harness)
	native := sid

	var id int64
	err := tx.QueryRow(`SELECT id FROM sessions WHERE sid=?`, sid).Scan(&id)
	switch {
	case err == nil:
		if _, err := tx.Exec(`UPDATE sessions SET machine=?, harness=?, title=?, cwd=?, model=?,
			started_at=?, ended_at=? WHERE id=?`,
			machine, harness, nullStr(title), nullStr(cwd), nullStr(model),
			nullStr(started), nullStr(ended), id); err != nil {
			return 0, err
		}
		return id, nil
	case errors.Is(err, sql.ErrNoRows):
		r, err := tx.Exec(`INSERT INTO sessions
			(machine,harness,native_id,sid,title,cwd,model,started_at,ended_at,n_msg)
			VALUES(?,?,?,?,?,?,?,?,?,0)`,
			machine, harness, native, sid, nullStr(title), nullStr(cwd), nullStr(model),
			nullStr(started), nullStr(ended))
		if err != nil {
			return 0, err
		}
		return r.LastInsertId()
	}
	return 0, err
}

// upsertIngestEvent 写入一条事件；已存在同一 (sid, seq) 时覆盖 ts/tool/text，
// 返回这次是否是新增。客户端已按规范给出 role/kind，这里原样入库不做 harness 映射。
func upsertIngestEvent(tx *sql.Tx, id int64, e ingestEventIn) (bool, error) {
	role := strings.TrimSpace(e.Role)
	if role == "" {
		role = "unknown"
	}
	kind := strings.TrimSpace(e.Kind)
	if kind == "" {
		kind = "message"
	}
	text := cutRunes(trimText(e.Text), maxText)
	tool := strings.TrimSpace(e.Tool)
	ts := tsNorm(strings.TrimSpace(e.TS))

	var one int
	err := tx.QueryRow(`SELECT 1 FROM events WHERE sid=? AND seq=?`, id, e.Seq).Scan(&one)
	switch {
	case err == nil:
		_, err := tx.Exec(`UPDATE events SET ts=?, role=?, kind=?, text=?, tool=? WHERE sid=? AND seq=?`,
			nullStr(ts), role, kind, text, nullStr(tool), id, e.Seq)
		return false, err
	case errors.Is(err, sql.ErrNoRows):
		_, err := tx.Exec(`INSERT INTO events(sid,seq,ts,role,kind,text,tool,line)
			VALUES(?,?,?,?,?,?,?,0)`,
			id, e.Seq, nullStr(ts), role, kind, text, nullStr(tool))
		return true, err
	}
	return false, err
}

// clearSessionFTS 删掉该会话在 FTS 里的全部行。
func clearSessionFTS(tx *sql.Tx, id int64) error {
	_, err := tx.Exec(`DELETE FROM events_fts WHERE rowid IN (SELECT rowid FROM events WHERE sid=?)`, id)
	return err
}

// reindexSessionFTS 按会话当前的 events 行重建 FTS 索引。
// events 的 rowid 是隐式主键，覆盖写入不会换 rowid，整份重建能让改写都收敛。
func reindexSessionFTS(tx *sql.Tx, id int64) error {
	rows, err := tx.Query(`SELECT rowid, COALESCE(text,'') FROM events WHERE sid=? ORDER BY seq`, id)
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
	ins, err := tx.Prepare(`INSERT INTO events_fts(rowid,text) VALUES(?,?)`)
	if err != nil {
		return err
	}
	defer ins.Close()
	for _, p := range pairs {
		if _, err := ins.Exec(p.rowid, p.text); err != nil {
			return err
		}
	}
	return nil
}
