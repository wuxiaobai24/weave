package weave

import (
	"context"
	"database/sql"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// searchWikiWidth 是 wiki 命中摘要的半径：命中位置前后各取这么多字符。
const searchWikiWidth = 40

// searchWikiPerSection 是 all 模式下 wiki / 产物每段最多打印的条数。
const searchWikiPerSection = 10

// WikiHit 是一次 wiki 命中：正文或标题含关键词，Anchor 是命中段落可回跳的锚点。
type WikiHit struct {
	Path    string `json:"path"`
	Title   string `json:"title"`
	Snippet string `json:"snippet"`
	Anchor  string `json:"anchor,omitempty"`
}

// ArtifactHit 是一次产物命中：name 或 title 含关键词。
type ArtifactHit struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Title string `json:"title"`
	Mime  string `json:"mime"`
	Size  int64  `json:"size"`
}

// SearchWiki 扫一遍 wiki 目录找关键词。页面只有个位数，直接子串匹配比建索引便宜，
// 中文也不需要分词；命中顺序按路径排序，保证同样输入打印同样结果。
func SearchWiki(w *Wiki, q string, limit int) ([]WikiHit, error) {
	needle := strings.TrimSpace(q)
	if needle == "" || w == nil {
		return nil, nil
	}
	items, err := w.List("")
	if err != nil {
		return nil, err
	}
	var out []WikiHit
	for _, it := range items {
		// 只读正文与标题：Read 还要算反链与 sources，检索用不上。
		body, err := w.readFile(it.Path)
		if err != nil {
			// List 与读文件之间被删掉的页面直接跳过，不因此让整次检索失败。
			continue
		}
		hit, ok := wikiHitOf(it, Page{Path: it.Path, Title: it.Title, Body: body}, needle)
		if !ok {
			continue
		}
		out = append(out, hit)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// wikiHitOf 判断一页是否命中：正文优先，正文没命中再看标题。
func wikiHitOf(it PageInfo, pg Page, needle string) (WikiHit, bool) {
	h := WikiHit{Path: it.Path, Title: pg.Title}
	if strings.Contains(strings.ToLower(pg.Body), strings.ToLower(needle)) {
		h.Snippet = Snippet(pg.Body, needle, searchWikiWidth)
		h.Anchor = wikiMatchAnchor(pg.Body, pg.Title, needle)
		return h, true
	}
	if strings.Contains(strings.ToLower(pg.Title), strings.ToLower(needle)) {
		h.Snippet = pg.Title
		return h, true
	}
	return WikiHit{}, false
}

// wikiMatchAnchor 找命中位置所在的最内层块，返回它的锚点。
// 锚点算法与页面渲染共用 AnchorOf，块级集合共用 isBlockKind；
// 嵌套块纯文本相同时两侧算出的锚点一致，所以这里取最短的那块不会算错。
func wikiMatchAnchor(body, title, needle string) string {
	src := wikiSourceOf(body, title)
	source := []byte(src)
	low := strings.ToLower(needle)
	best, bestLen := "", 0
	var walk func(n ast.Node)
	walk = func(n ast.Node) {
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			if isBlockKind(c.Kind()) {
				plain := strings.TrimSpace(plainTextOf(source, c))
				if plain != "" && strings.Contains(strings.ToLower(plain), low) {
					if bestLen == 0 || len(plain) < bestLen {
						best, bestLen = AnchorOf(plain), len(plain)
					}
				}
			}
			walk(c)
		}
	}
	walk(markdown.Parser().Parse(text.NewReader(source)))
	return best
}

// SearchArtifacts 在产物表里按 name / title 找关键词。
// SQLite 的 LIKE 对 ASCII 不分大小写，中文按子串精确匹配，够用。
func SearchArtifacts(ctx context.Context, db *sql.DB, q string, limit int) ([]ArtifactHit, error) {
	needle := strings.TrimSpace(q)
	if needle == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 20
	}
	like := "%" + needle + "%"
	rows, err := db.QueryContext(ctx, `SELECT id, name, COALESCE(title,''), mime, size
		FROM artifacts WHERE name LIKE ? OR COALESCE(title,'') LIKE ?
		ORDER BY created_at DESC, id DESC LIMIT ?`, like, like, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ArtifactHit
	for rows.Next() {
		var a ArtifactHit
		if err := rows.Scan(&a.ID, &a.Name, &a.Title, &a.Mime, &a.Size); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
