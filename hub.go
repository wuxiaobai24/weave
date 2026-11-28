package weave

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrNotFound 表示被查询的对象不存在，供 HTTP 层映射成 404。
var ErrNotFound = errors.New("not found")

// sessionCols 是 sessions 表在 API 里用到的列，顺序与 scanSession 一致。
const sessionCols = `s.id, s.machine, s.harness, COALESCE(s.title,''), COALESCE(s.cwd,''),
	COALESCE(s.model,''), COALESCE(s.started_at,''), COALESCE(s.ended_at,''), COALESCE(s.n_msg,0)`

// SearchTotal 返回与 Search 同条件的命中总数，不受 limit/offset 影响。
func SearchTotal(ctx context.Context, db *sql.DB, o SearchOpts) (int, error) {
	from, args := buildSearch(o)
	var n int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) `+from, args...).Scan(&n)
	return n, err
}

// SessionFilter 是会话列表的过滤条件。
type SessionFilter struct {
	Machine string
	Harness string
	Since   string // 已归一成 tsLayout 的 UTC 下界，空表示不限
	Limit   int
	Offset  int
}

// sessionWhere 返回 sessions 查询的 WHERE 片段与参数。
func sessionWhere(f SessionFilter) (string, []any) {
	var (
		cond []string
		args []any
	)
	if f.Machine != "" {
		cond = append(cond, "s.machine=?")
		args = append(args, f.Machine)
	}
	if f.Harness != "" {
		cond = append(cond, "s.harness=?")
		args = append(args, f.Harness)
	}
	if f.Since != "" {
		cond = append(cond, "s.started_at >= ?")
		args = append(args, f.Since)
	}
	if len(cond) == 0 {
		return "", nil
	}
	out := " WHERE " + cond[0]
	for _, c := range cond[1:] {
		out += " AND " + c
	}
	return out, args
}

// Sessions 按开始时间倒序分页返回会话。
func Sessions(ctx context.Context, db *sql.DB, f SessionFilter) ([]Session, error) {
	where, args := sessionWhere(f)
	args = append(args, f.Limit, f.Offset)
	rows, err := db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions s`+where+
		` ORDER BY s.started_at DESC, s.id DESC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		s := Session{}
		if err := rows.Scan(&s.ID, &s.Machine, &s.Harness, &s.Title, &s.Cwd, &s.Model,
			&s.StartedAt, &s.EndedAt, &s.NMsg); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// SessionsTotal 返回同条件下的会话总数。
func SessionsTotal(ctx context.Context, db *sql.DB, f SessionFilter) (int, error) {
	where, args := sessionWhere(f)
	var n int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions s`+where, args...).Scan(&n)
	return n, err
}

// SessionByID 取单个会话；不存在时返回包着 ErrNotFound 的错误。
func SessionByID(ctx context.Context, db *sql.DB, id int64) (Session, error) {
	var s Session
	err := db.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions s WHERE s.id=?`, id).
		Scan(&s.ID, &s.Machine, &s.Harness, &s.Title, &s.Cwd, &s.Model,
			&s.StartedAt, &s.EndedAt, &s.NMsg)
	if errors.Is(err, sql.ErrNoRows) {
		return s, fmt.Errorf("session %d: %w", id, ErrNotFound)
	}
	return s, err
}

// SessionEvents 按 seq 升序分页返回会话内事件。
func SessionEvents(ctx context.Context, db *sql.DB, id int64, limit, offset int) ([]Event, error) {
	rows, err := db.QueryContext(ctx, `SELECT seq, COALESCE(ts,''), role, kind, text,
		COALESCE(tool,''), COALESCE(line,0) FROM events WHERE sid=? ORDER BY seq LIMIT ? OFFSET ?`,
		id, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.Seq, &e.TS, &e.Role, &e.Kind, &e.Text, &e.Tool, &e.Line); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// TimelineItem 是活动流的一条：目前只有会话级。
type TimelineItem struct {
	ID      int64
	TS      string
	Machine string
	Harness string
	Title   string
	Cwd     string
	NMsg    int
}

// lastActivity 是会话最后活动时间，没有结束时间时退化成开始时间。
const lastActivity = `COALESCE(s.ended_at, s.started_at)`

// Timeline 返回最后活动时间落在 [from, to) 内的会话，按时间倒序。
func Timeline(ctx context.Context, db *sql.DB, from, to string, limit int) ([]TimelineItem, error) {
	rows, err := db.QueryContext(ctx, `SELECT s.id, `+lastActivity+`, s.machine, s.harness,
		COALESCE(s.title,''), COALESCE(s.cwd,''), COALESCE(s.n_msg,0)
		FROM sessions s WHERE `+lastActivity+` >= ? AND `+lastActivity+` < ?
		ORDER BY `+lastActivity+` DESC, s.id DESC LIMIT ?`, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TimelineItem
	for rows.Next() {
		var it TimelineItem
		if err := rows.Scan(&it.ID, &it.TS, &it.Machine, &it.Harness, &it.Title, &it.Cwd, &it.NMsg); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// MachineStat 是按机器聚合的计数。
type MachineStat struct {
	Machine  string
	Sessions int
	Events   int
	LastSeen string
}

// Machines 返回每台机器的会话数、事件数与最后活动时间。
func Machines(ctx context.Context, db *sql.DB) ([]MachineStat, error) {
	rows, err := db.QueryContext(ctx, `SELECT s.machine, COUNT(DISTINCT s.id), COUNT(e.rowid),
		COALESCE(MAX(`+lastActivity+`),'')
		FROM sessions s LEFT JOIN events e ON e.sid=s.id
		GROUP BY s.machine ORDER BY 3 DESC, 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MachineStat
	for rows.Next() {
		var m MachineStat
		if err := rows.Scan(&m.Machine, &m.Sessions, &m.Events, &m.LastSeen); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
