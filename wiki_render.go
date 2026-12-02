package weave

import (
	"bytes"
	"html"
	"html/template"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	gmrenderer "github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/util"
)

// markdown 是 wiki 正文的渲染器：GFM + 自定义 [[双向链接]] 行内解析，
// 块级节点由 anchorRenderer 补上 data-a 锚点（见 wiki_anchor_render.go）。
//
// 不开 mdhtml.WithUnsafe：正文是 agent 写进仓库的，raw HTML 等于把同源脚本
// 执行权交给写页面的一方。行内 raw HTML 因此被默认渲染器丢掉，块级 raw HTML
// 由 anchorRenderer.htmlBlock 接管，同样不原样输出。
var markdown = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithRendererOptions(
		gmrenderer.WithNodeRenderers(
			util.Prioritized(&chartRenderer{}, 300),
			util.Prioritized(&anchorRenderer{}, 400),
		),
	),
)

var wikiTokenRe = regexp.MustCompile(`\[\[([^\[\]|\n]+)(?:\|([^\[\]\n]*))?\]\]`)

// renderWiki 把正文渲染成 HTML：先转成标准 markdown 链接再交给 goldmark。
func renderWiki(body string) template.HTML {
	return renderWikiTitle(body, "")
}

var wikiH1Re = regexp.MustCompile(`(?m)^#[ \t]+(.+?)[ \t]*$`)

// renderWikiTitle 渲染正文，并消掉与页面标题重复的首个一级标题。
// 页面顶部已经有大标题，正文再渲染一次会让同一行文字出现两遍。
func renderWikiTitle(body, title string) template.HTML {
	src := wikiSourceOf(body, title)
	var buf bytes.Buffer
	if err := markdown.Convert([]byte(src), &buf); err != nil {
		return template.HTML("<pre>" + html.EscapeString(body) + "</pre>")
	}
	return template.HTML(buf.String())
}

// dropDuplicateH1 只在围栏代码之外找到第一处一级标题时判断，命中就整行去掉。
func dropDuplicateH1(src, title string) string {
	lines := strings.Split(src, "\n")
	fence := ""
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence = trimmed[:3]
			continue
		}
		m := wikiH1Re.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if squeeze(m[1]) == squeeze(title) {
			lines = append(lines[:i], lines[i+1:]...)
		}
		break
	}
	return strings.Join(lines, "\n")
}

// replaceWikiLinks 把 [[target|alias]] 换成 [alias](/wiki/target)。
// 跳过代码围栏与行内代码，避免把示例里的方括号渲染成链接。
func replaceWikiLinks(body string) string {
	lines := strings.Split(body, "\n")
	fence := ""
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence = trimmed[:3]
			continue
		}
		lines[i] = wikiLinkReplaceLine(line)
	}
	return strings.Join(lines, "\n")
}

// wikiLinkReplaceLine 处理单行：行内代码段内不动，其余位置替换成 markdown 链接。
func wikiLinkReplaceLine(line string) string {
	var b strings.Builder
	for {
		i := strings.IndexByte(line, '`')
		if i < 0 {
			b.WriteString(linkOut(line))
			return b.String()
		}
		j := strings.IndexByte(line[i+1:], '`')
		if j < 0 {
			b.WriteString(linkOut(line))
			return b.String()
		}
		b.WriteString(linkOut(line[:i]))
		b.WriteString(line[i : i+1+j+1])
		line = line[i+1+j+1:]
	}
}

func linkOut(s string) string {
	return wikiTokenRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := wikiTokenRe.FindStringSubmatch(m)
		target := strings.TrimSpace(sub[1])
		alias := target
		if len(sub) > 2 && strings.TrimSpace(sub[2]) != "" {
			alias = strings.TrimSpace(sub[2])
		}
		np, err := NormalizePath(target)
		if err != nil {
			return m
		}
		return "[" + escapeLinkText(alias) + "](/wiki/" + np + ")"
	})
}

// escapeLinkText 防止别名里的方括号与反斜杠破坏 markdown 链接语法。
func escapeLinkText(s string) string {
	return strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`).Replace(s)
}

// pageView 是 wiki 页面模板的一行。
type wikiPageView struct {
	Path    string
	Title   string
	Status  string
	Draft   bool
	Updated string
}

// wikiIndexPage 是 /wiki 的视图。
type wikiIndexPage struct {
	pageCommon
	Groups   []wikiGroup
	Recent   []wikiPageView
	Total    int
	Prefix   string
	Selected string
	// Drafts 是当前列表里待确认页面的条数，标题用它。
	Drafts int
	// DraftsOnly 为真时只列 draft，每条卡片带发布与删除两个按钮。
	DraftsOnly bool
	// Warn 是上一个动作留下的提示（例如发布后仍无 sources）。
	Warn string
}

type wikiGroup struct {
	Dir   string
	Pages []wikiPageView
}

// wikiDetailPage 是 /wiki/{path} 的视图。
type wikiDetailPage struct {
	pageCommon
	Path      string
	Title     string
	Status    string
	Draft     bool
	Body      template.HTML
	Updated   string
	UpdatedBy string
	Hash      string
	Backlinks []wikiLinkView
	BackTitle string
	Links     []wikiLinkView
	Sources   []wikiSourceView

	// ConfirmedAt 非空表示这一页的结论已经由人确认过，Unconfirmed 是它的反影。
	ConfirmedAt string
	ConfirmedBy string
	Unconfirmed bool
	// DriftWarn 是一条已漂移引用的具体说明，非空时页面顶部要把它摆出来。
	DriftWarn string

	// PageURL 是页面自身的地址，批注的两个写入口由它拼出。
	PageURL string
	// CommentURL 是页面上的批注提交地址。
	CommentURL string
	// LoggedIn 为真时页面露出悬浮加号、回复与已解决入口；未登录只读。
	LoggedIn bool
	// Comments 是页尾「批注」区的线程。
	Comments []wikiThreadView
	// CommentOpen 是未解决的批注条数，页尾标题用它。
	CommentOpen int
	// Marks 是「锚点 → 未解决数」，渲染后由页面脚本给块贴角标。
	Marks map[string]int
	// MarksJSON 是 Marks 的 JSON 形态，直接写进 data-marks。
	MarksJSON template.JS
	// HistoryURL 是页面的历史页地址，空串表示该文件只有一个 commit、不露出入口。
	HistoryURL string
}

// wikiThreadView 是页尾一条批注线程：同一段落下的顶层批注与它们的回复。
type wikiThreadView struct {
	Anchor string
	Short  string
	Quote  string
	Path   string
	Open   int
	// Orphan 为真表示页面正文里已经没有这个锚点了，段落被改过，靠 quote 认人。
	Orphan bool
	Items  []wikiCommentView
}

// wikiCommentView 是页尾一条批注的展示形状。
type wikiCommentView struct {
	ID       int64
	Body     string
	Author   string
	When     string
	Quote    string
	Resolved bool
	ParentID int64
	Replies  []wikiCommentView
}

type wikiLinkView struct {
	Path   string
	Anchor string
	Kind   string
	Broken bool
	Draft  bool
}

type wikiSourceView struct {
	Ref    string
	SID    int64
	Seq    int
	Broken bool
	// Drifted 为真表示引用带指纹但对不上了：来源内容变了，这一页的结论可能已经不对。
	Drifted bool
	// Weak 为真表示这是一条没绑指纹的旧引用，只能确认位置上还有事件。
	Weak bool
	// HasTarget 为真表示 ref 解析出了会话与起始序号，模板把它渲染成可回跳的链接。
	HasTarget bool
	// Href 是回跳地址，形如 /s/44?seq=120#e120。
	Href string
}
