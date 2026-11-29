package weave

import (
	"crypto/sha256"
	"encoding/hex"
	"html"
	"strings"

	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

// blockKinds 是带 data-a 锚点的块级节点。
// goldmark 的 GlobalAttributeFilter 不含 data-a，所以这些节点由 anchorRenderer 接管渲染。
var blockKinds = []ast.NodeKind{
	ast.KindParagraph, ast.KindHeading, ast.KindListItem,
	ast.KindFencedCodeBlock, ast.KindCodeBlock,
	ast.KindBlockquote, extast.KindTable, ast.KindHTMLBlock,
}

// anchorQuoteRunes 是参与计算锚点的纯文本前缀长度（rune）。
const anchorQuoteRunes = 120

// AnchorOf 把段落纯文本压成锚点：hex(sha256(空白归一后的前 120 字))[:12]。
// 用内容而不是行号，段落前后插内容时锚点不漂。
func AnchorOf(plain string) string {
	runes := []rune(plain)
	if len(runes) > anchorQuoteRunes {
		runes = runes[:anchorQuoteRunes]
	}
	sum := sha256.Sum256([]byte(strings.Join(strings.Fields(string(runes)), " ")))
	return hex.EncodeToString(sum[:])[:12]
}

// QuoteOf 是 anchor 漂移时兜底展示的段落开头，取前 80 字。
func QuoteOf(plain string) string {
	runes := []rune(strings.Join(strings.Fields(plain), " "))
	if len(runes) > 80 {
		return string(runes[:80]) + "…"
	}
	return string(runes)
}

// plainTextOf 取一个节点的纯文本：文本节点原样拼接，代码块取它的行。
// 软换行补一个空格，避免相邻两行粘成一个词。
func plainTextOf(source []byte, n ast.Node) string {
	var b strings.Builder
	var walk func(ast.Node)
	walk = func(cur ast.Node) {
		switch t := cur.(type) {
		case *ast.Text:
			b.Write(t.Segment.Value(source))
			if t.SoftLineBreak() || t.HardLineBreak() {
				b.WriteByte(' ')
			}
			return
		case *ast.String:
			b.Write(t.Value)
			return
		case *ast.AutoLink:
			b.Write(t.Label(source))
			return
		case *ast.HTMLBlock:
			// raw HTML 块直接取行内容会把标签写进引用文本，
			// 去掉标签、还原实体之后才是页面上看得见的那句话。
			b.WriteString(htmlTextOf(string(t.Lines().Value(source)) + closureOf(t, source)))
			return
		}
		// 代码块没有子文本节点，内容在 Lines 里。
		if lines := cur.Lines(); lines != nil && lines.Len() > 0 {
			for i := 0; i < lines.Len(); i++ {
				seg := lines.At(i)
				b.Write(seg.Value(source))
			}
			return
		}
		for c := cur.FirstChild(); c != nil; c = c.NextSibling() {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// htmlTextOf 去掉标签并还原实体，只留人眼能看到的那部分文字。
func htmlTextOf(s string) string {
	var b strings.Builder
	depth := 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '<':
			depth++
		case s[i] == '>':
			if depth > 0 {
				depth--
			}
		case depth == 0:
			b.WriteByte(s[i])
		}
	}
	return html.UnescapeString(b.String())
}

// closureOf 返回 HTML 块的收尾行（没有闭合标签时为空）。
func closureOf(t *ast.HTMLBlock, source []byte) string {
	if !t.HasClosure() {
		return ""
	}
	seg := t.ClosureLine
	return string(seg.Value(source))
}

// WikiBlock 是一段可评论的块级内容。
type WikiBlock struct {
	Anchor string `json:"anchor"`
	Quote  string `json:"quote"`
}

// wikiBlocks 遍历渲染用的 AST，给集合内的块级节点算出锚点。
// 子节点的纯文本与最近祖先完全相同时不再单独挂锚点：宽松列表的 <li> 与它内部的
// <p>、只含一段的 <blockquote> 与那个 <p> 都是这种情形，同锚点会让批注挂歪。
func wikiBlocks(src string) []WikiBlock {
	var out []WikiBlock
	var walk func(n ast.Node, ancestors []string)
	walk = func(n ast.Node, ancestors []string) {
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			if isBlockKind(c.Kind()) {
				plain := strings.TrimSpace(plainTextOf([]byte(src), c))
				if plain != "" {
					joined := strings.Join(strings.Fields(plain), " ")
					if len(ancestors) > 0 && ancestors[len(ancestors)-1] == joined {
						walk(c, ancestors)
						continue
					}
					out = append(out, WikiBlock{Anchor: AnchorOf(plain), Quote: QuoteOf(plain)})
					walk(c, append(ancestors, joined))
					continue
				}
			}
			walk(c, ancestors)
		}
	}
	walk(markdown.Parser().Parse(text.NewReader([]byte(src))), nil)
	return out
}

// WikiBlocks 是 wikiBlocks 的导出形态，供 CLI 复用同一套锚点计算。
func WikiBlocks(src string) []WikiBlock { return wikiBlocks(src) }

// WikiSource 是 wikiSourceOf 的导出形态：渲染与 CLI 必须走同一个函数，
// 双向链接替换与首个一级标题的去除都会影响纯文本，两侧不一致就算不出同一批锚点。
func WikiSource(body, title string) string { return wikiSourceOf(body, title) }

// MatchQuote 按段落前缀匹配，返回全部命中。
// 两侧都去掉全部空白再比：人抄前缀时不会照抄段落中间的换行与换行留下的空格。
func MatchQuote(blocks []WikiBlock, quote string) []WikiBlock {
	want := noSpace(quote)
	if want == "" {
		return nil
	}
	var out []WikiBlock
	for _, b := range blocks {
		if strings.Contains(noSpace(b.Quote), want) {
			out = append(out, b)
		}
	}
	return out
}

// noSpace 去掉全部空白，供前缀匹配用。
func noSpace(s string) string {
	return strings.Join(strings.Fields(s), "")
}

// isBlockKind 判断节点是否在带锚点的块级集合里。
func isBlockKind(k ast.NodeKind) bool {
	for _, b := range blockKinds {
		if k == b {
			return true
		}
	}
	return false
}

// wikiSourceOf 返回渲染与锚点计算共用的正文形态：双向链接已换成 markdown 链接，
// 与页面标题重复的首个一级标题已去掉。两侧必须走同一个函数，锚点才对得上。
func wikiSourceOf(body, title string) string {
	src := replaceWikiLinks(body)
	if title != "" {
		src = dropDuplicateH1(src, strings.TrimSpace(title))
	}
	return src
}

// formatCommentTime 把库里的 UTC 时间显示成本地「2026-11-29 14:02」。
func formatCommentTime(ts string) string {
	if d, ok := parseTSLocal(ts); ok {
		return d.Format("2006-01-02 15:04")
	}
	return ts
}

// shortAnchor 是锚点在界面上的短形态：前 4 位加省略号。
func shortAnchor(a string) string {
	if len(a) <= 4 {
		return a
	}
	return a[:4] + "…"
}
