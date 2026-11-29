package weave

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// wikiCommentDDL 是段落批注的表与索引，随 Init 一起建。
const wikiCommentDDL = `
CREATE TABLE IF NOT EXISTS wiki_comments(
  id          INTEGER PRIMARY KEY,
  path        TEXT NOT NULL,
  anchor      TEXT NOT NULL,
  quote       TEXT NOT NULL,
  body        TEXT NOT NULL,
  author      TEXT NOT NULL,
  created_at  TEXT NOT NULL,
  resolved_at TEXT,
  parent_id   INTEGER);

CREATE INDEX IF NOT EXISTS idx_wiki_comments_path ON wiki_comments(path, id);
`

// ErrWikiCommentNotFound 表示按 id 找不到批注。
var ErrWikiCommentNotFound = errors.New("批注不存在")

// WikiComment 是一条段落批注。
type WikiComment struct {
	ID         int64  `json:"id"`
	Path       string `json:"path"`
	Anchor     string `json:"anchor"`
	Quote      string `json:"quote"`
	Body       string `json:"body"`
	Author     string `json:"author"`
	CreatedAt  string `json:"created_at"`
	ResolvedAt string `json:"resolved_at,omitempty"`
	ParentID   int64  `json:"parent_id,omitempty"`
}

// Resolved 判断这条批注是否已解决。
func (c WikiComment) Resolved() bool { return c.ResolvedAt != "" }

// WikiCommentStore 绑定一个库与作者名。
type WikiCommentStore struct {
	DB     *sql.DB
	Author string
	Now    func() time.Time
}

// now 返回本次写入用的时间戳。
func (s *WikiCommentStore) now() string {
	t := time.Now()
	if s.Now != nil {
		t = s.Now()
	}
	return t.UTC().Format(tsLayout)
}

// author 取作者名：优先 store 上绑定的（来自 token 映射），没有则退回 $WEAVE_AUTHOR 与 human。
// Web 与 /v1 的写入都会把 author 填进 Author，所以这条回退只对 CLI 生效。
func (s *WikiCommentStore) author() string {
	if a := strings.TrimSpace(s.Author); a != "" {
		return a
	}
	if a := strings.TrimSpace(os.Getenv("WEAVE_AUTHOR")); a != "" {
		return a
	}
	return "human"
}

// Add 写入一条批注；ParentID 非零时作为回复。
func (s *WikiCommentStore) Add(c WikiComment) (WikiComment, error) {
	if _, err := NormalizePath(c.Path); err != nil {
		return WikiComment{}, err
	}
	if strings.TrimSpace(c.Body) == "" {
		return WikiComment{}, errors.New("批注正文不能为空")
	}
	if strings.TrimSpace(c.Anchor) == "" {
		return WikiComment{}, errors.New("批注锚点不能为空")
	}
	if c.ParentID != 0 {
		parent, err := s.ByID(c.ParentID)
		if err != nil {
			return WikiComment{}, err
		}
		if parent.Path != c.Path || parent.Anchor != c.Anchor {
			return WikiComment{}, errors.New("回复必须挂在与父批注相同的段落")
		}
	}
	c.ID = 0
	c.Body = strings.TrimSpace(c.Body)
	c.Author = s.author()
	c.CreatedAt = s.now()
	c.ResolvedAt = ""
	res, err := s.DB.Exec(`INSERT INTO wiki_comments(path, anchor, quote, body, author, created_at, parent_id)
		VALUES(?,?,?,?,?,?,?)`,
		c.Path, c.Anchor, c.Quote, c.Body, c.Author, c.CreatedAt, nullID(c.ParentID))
	if err != nil {
		return WikiComment{}, err
	}
	if c.ID, err = res.LastInsertId(); err != nil {
		return WikiComment{}, err
	}
	return c, nil
}

// ByID 按 id 取一条批注。
func (s *WikiCommentStore) ByID(id int64) (WikiComment, error) {
	row := s.DB.QueryRow(selWikiComment+` WHERE id=?`, id)
	c, err := scanWikiComment(row)
	if errors.Is(err, sql.ErrNoRows) {
		return WikiComment{}, fmt.Errorf("%d: %w", id, ErrWikiCommentNotFound)
	}
	return c, err
}

// List 取某页的批注；all 为假时只返回未解决的。回复跟在父批注之后，按 id 升序。
func (s *WikiCommentStore) List(path string, all bool) ([]WikiComment, error) {
	np, err := NormalizePath(path)
	if err != nil {
		return nil, err
	}
	q := selWikiComment + ` WHERE path=?`
	if !all {
		q += ` AND resolved_at IS NULL`
	}
	q += ` ORDER BY id`
	rows, err := s.DB.Query(q, np)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WikiComment
	for rows.Next() {
		c, err := scanWikiComment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Resolve 把一条批注连同它下面的回复标为已解决；重复调用是幂等的。
// 回复跟随父批注结束：解决了一条讨论，底下挂在它上面的往来也一并收尾。
func (s *WikiCommentStore) Resolve(id int64) error {
	if _, err := s.ByID(id); err != nil {
		return err
	}
	ids, err := s.descendants(id)
	if err != nil {
		return err
	}
	now := s.now()
	for _, one := range append([]int64{id}, ids...) {
		if _, err := s.DB.Exec(
			`UPDATE wiki_comments SET resolved_at=? WHERE id=? AND resolved_at IS NULL`, now, one); err != nil {
			return err
		}
	}
	return nil
}

// descendants 按层往下收集一条批注的全部回复 id。
func (s *WikiCommentStore) descendants(root int64) ([]int64, error) {
	var out []int64
	queue := []int64{root}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		rows, err := s.DB.Query(`SELECT id FROM wiki_comments WHERE parent_id=?`, cur)
		if err != nil {
			return nil, err
		}
		var kids []int64
		for rows.Next() {
			var k int64
			if err := rows.Scan(&k); err != nil {
				rows.Close()
				return nil, err
			}
			kids = append(kids, k)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		out = append(out, kids...)
		queue = append(queue, kids...)
	}
	return out, nil
}

// selWikiComment 是三个读取入口共用的列清单。
const selWikiComment = `SELECT id, path, anchor, quote, body, author, created_at,
	COALESCE(resolved_at, ''), COALESCE(parent_id, 0) FROM wiki_comments`

func scanWikiComment(sc rowScanner) (WikiComment, error) {
	var c WikiComment
	err := sc.Scan(&c.ID, &c.Path, &c.Anchor, &c.Quote, &c.Body, &c.Author,
		&c.CreatedAt, &c.ResolvedAt, &c.ParentID)
	return c, err
}

// nullID 把 0 变成 SQL NULL，避免 parent_id 上出现无意义的 0。
func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// WikiCommentThreads 把平铺的批注按锚点分组，父批注在前、回复在后。
type WikiCommentThread struct {
	Anchor   string
	Quote    string
	Comments []WikiComment
	Replies  map[int64][]WikiComment
	Open     int
}

// ThreadsOf 按 id 顺序把批注组织成线程；只保留顶层批注及其回复。
func ThreadsOf(list []WikiComment) []WikiCommentThread {
	byAnchor := map[string]*WikiCommentThread{}
	var order []string
	for _, c := range list {
		if c.ParentID != 0 {
			continue
		}
		th, ok := byAnchor[c.Anchor]
		if !ok {
			th = &WikiCommentThread{Anchor: c.Anchor, Quote: c.Quote, Replies: map[int64][]WikiComment{}}
			byAnchor[c.Anchor] = th
			order = append(order, c.Anchor)
		}
		th.Comments = append(th.Comments, c)
	}
	for _, c := range list {
		if c.ParentID == 0 {
			continue
		}
		if th, ok := byAnchor[c.Anchor]; ok {
			th.Replies[c.ParentID] = append(th.Replies[c.ParentID], c)
		}
	}
	out := make([]WikiCommentThread, 0, len(order))
	for _, a := range order {
		th := byAnchor[a]
		for _, c := range th.Comments {
			if !c.Resolved() {
				th.Open++
			}
		}
		out = append(out, *th)
	}
	return out
}
