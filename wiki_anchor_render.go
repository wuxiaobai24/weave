package weave

import (
	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
	gmrenderer "github.com/yuin/goldmark/renderer"
	mdhtml "github.com/yuin/goldmark/renderer/html"
	textm "github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// anchorRenderer 给七种块级节点补上 data-a 锚点。
//
// 锚点没有走 SetAttributeString：段落、标题、列表项、引用、表格靠
// RenderAttributes 的 data-* 透传就能拿到；代码块与围栏代码块的默认渲染器
// 不输出 Attributes，这两类只能接管渲染；raw HTML 块需要换成转义输出。
//
// 本渲染器只实现 NodeRenderer、不实现 SetOptioner，拿不到 Unsafe 选项，
// raw HTML 块的默认渲染行为是注释掉整块，所以它必须由本渲染器接管：
// 块里写成转义文本展示，既不丢正文也不让标签生效。
//
// 优先级取 400：低于默认渲染器（1000）与表格扩展（500）。goldmark 按优先级
// 从高到低逐个 RegisterFuncs，后注册的覆盖先注册的，所以本渲染器的函数最后落地。
type anchorRenderer struct{}

// RegisterFuncs 接管七种块级节点；其余节点继续由优先级更高的渲染器处理。
func (a *anchorRenderer) RegisterFuncs(reg gmrenderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindParagraph, a.paragraph)
	reg.Register(ast.KindHeading, a.heading)
	reg.Register(ast.KindListItem, a.listItem)
	reg.Register(ast.KindFencedCodeBlock, a.fencedCode)
	reg.Register(ast.KindCodeBlock, a.codeBlock)
	reg.Register(ast.KindBlockquote, a.blockquote)
	reg.Register(extast.KindTable, a.table)
	reg.Register(ast.KindHTMLBlock, a.htmlBlock)
	reg.Register(ast.KindRawHTML, a.rawHTML)
}

// anchorOf 给节点算出锚点，空段落返回空串。
//
// 纯文本与最近的块级祖先完全相同时不出锚点：宽松列表的 <li> 与它内部的 <p>、
// 只含一段的 <blockquote> 与那个 <p> 都是这种情形。两处同锚点会让批注挂歪，
// wikiBlocks 用的是同一条规则，CLI 算出的锚点才对得上页面。
func anchorOf(source []byte, n ast.Node) string {
	plain := plainTextOf(source, n)
	if plain == "" {
		return ""
	}
	if p := nearestBlockAncestor(n); p != nil {
		if squeeze(plainTextOf(source, p)) == squeeze(plain) {
			return ""
		}
	}
	return AnchorOf(plain)
}

// nearestBlockAncestor 向上找到第一个带锚点的块级祖先。
func nearestBlockAncestor(n ast.Node) ast.Node {
	for p := n.Parent(); p != nil; p = p.Parent() {
		if isBlockKind(p.Kind()) {
			return p
		}
	}
	return nil
}

// openTag 输出开标签：data-a 直接写，其余属性走 goldmark 的白名单渲染。
func openTag(w util.BufWriter, tag, anchor string, n ast.Node, filter util.BytesFilter) {
	_, _ = w.WriteString("<" + tag)
	if anchor != "" {
		_, _ = w.WriteString(` data-a="` + anchor + `"`)
	}
	if n.Attributes() != nil {
		mdhtml.RenderAttributes(w, n, filter)
	}
	_, _ = w.WriteString(">")
}

func (a *anchorRenderer) paragraph(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		openTag(w, "p", anchorOf(source, n), n, mdhtml.ParagraphAttributeFilter)
		return ast.WalkContinue, nil
	}
	_, _ = w.WriteString("</p>\n")
	return ast.WalkContinue, nil
}

func (a *anchorRenderer) heading(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	tag := "h" + elementDigit(n.(*ast.Heading).Level)
	if entering {
		openTag(w, tag, anchorOf(source, n), n, mdhtml.HeadingAttributeFilter)
		return ast.WalkContinue, nil
	}
	_, _ = w.WriteString("</" + tag + ">\n")
	return ast.WalkContinue, nil
}

// listItem 复刻默认渲染器的行为：首个孩子不是 TextBlock 时补一个换行。
func (a *anchorRenderer) listItem(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		openTag(w, "li", anchorOf(source, n), n, mdhtml.ListItemAttributeFilter)
		if fc := n.FirstChild(); fc != nil {
			if _, ok := fc.(*ast.TextBlock); !ok {
				_ = w.WriteByte('\n')
			}
		}
		return ast.WalkContinue, nil
	}
	_, _ = w.WriteString("</li>\n")
	return ast.WalkContinue, nil
}

func (a *anchorRenderer) blockquote(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		openTag(w, "blockquote", anchorOf(source, n), n, mdhtml.BlockquoteAttributeFilter)
		return ast.WalkContinue, nil
	}
	_, _ = w.WriteString("</blockquote>\n")
	return ast.WalkContinue, nil
}

// table 只输出开标签，<thead>/<tbody> 等继续由表格扩展自带的渲染器处理。
func (a *anchorRenderer) table(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		openTag(w, "table", anchorOf(source, n), n, mdhtml.GlobalAttributeFilter)
		_, _ = w.WriteString("\n")
		return ast.WalkContinue, nil
	}
	_, _ = w.WriteString("</table>\n")
	return ast.WalkContinue, nil
}

// fencedCode 输出 <pre data-a><code class="language-x">，内容按默认渲染器的方式转义。
func (a *anchorRenderer) fencedCode(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		_, _ = w.WriteString("</code></pre>\n")
		return ast.WalkContinue, nil
	}
	openTag(w, "pre", anchorOf(source, n), n, nil)
	_, _ = w.WriteString("<code")
	if lang := n.(*ast.FencedCodeBlock).Language(source); lang != nil {
		_, _ = w.WriteString(` class="language-`)
		_, _ = w.Write(util.EscapeHTML(lang))
		_, _ = w.WriteString(`"`)
	}
	_, _ = w.WriteString(">")
	writeEscapedLines(w, source, n)
	return ast.WalkContinue, nil
}

// codeBlock 是缩进式代码块：默认渲染器不打语言类名。
func (a *anchorRenderer) codeBlock(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		openTag(w, "pre", anchorOf(source, n), n, nil)
		_, _ = w.WriteString("<code>")
		writeEscapedLines(w, source, n)
		return ast.WalkContinue, nil
	}
	_, _ = w.WriteString("</code></pre>\n")
	return ast.WalkContinue, nil
}

// writeEscapedLines 逐行转义代码内容；行尾换行原样留在行内容里。
func writeEscapedLines(w util.BufWriter, source []byte, n ast.Node) {
	lines := n.Lines()
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		_, _ = w.Write(util.EscapeHTML(seg.Value(source)))
	}
}

// elementDigit 把 1-6 转成标题元素名里的那一位。
func elementDigit(n int) string {
	if n >= 1 && n <= 6 {
		return string(rune('0' + n))
	}
	return "6"
}

// htmlBlock 接管 raw HTML 块，把原文整体转义后包进带 data-a 的 <div>。
//
// 不接管的话这整段内容没有任何可挂锚点的元素：goldmark 把整个 <div>…</div>
// 连同 <table> 一起吞进一个 HTMLBlock，块内的 <p> 之类的标签也不出现在 AST 里。
//
// 转义输出：正文由 agent 写入，原样输出等同于把同源脚本执行权交给它，
// <script>、onerror、javascript: 都是走这条路进来的。块里写成 <div> 这样的
// 文字，作者一眼能看出标签没有生效，也不会像丢掉整块那样连内容一起消失。
func (a *anchorRenderer) htmlBlock(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	hb := n.(*ast.HTMLBlock)
	if entering {
		openTag(w, "div", anchorOf(source, n), n, nil)
		_, _ = w.WriteString("\n")
		writeEscapedHTMLBlock(w, source, hb.Lines())
		return ast.WalkContinue, nil
	}
	if hb.HasClosure() {
		closure := hb.ClosureLine
		_, _ = w.Write(util.EscapeHTML(closure.Value(source)))
	}
	_, _ = w.WriteString("</div>\n")
	return ast.WalkContinue, nil
}

// writeEscapedHTMLBlock 逐行转义 raw HTML 块的内容。
// SecureWrite 只换 NUL，不做 HTML 转义，raw HTML 上不能用它。
func writeEscapedHTMLBlock(w util.BufWriter, source []byte, seg *textm.Segments) {
	for i := 0; i < seg.Len(); i++ {
		s := seg.At(i)
		_, _ = w.Write(util.EscapeHTML(s.Value(source)))
	}
}

// rawHTML 接管段落里的行内标签，同样转义输出。
// 默认渲染器在非 Unsafe 时写一行 <!-- raw HTML omitted -->，标签里的文字跟着丢掉；
// 块级已经改成转义展示了，行内也照同一个口径，作者能看到自己写的标签没生效。
func (a *anchorRenderer) rawHTML(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkSkipChildren, nil
	}
	rh := n.(*ast.RawHTML)
	writeEscapedHTMLBlock(w, source, rh.Segments)
	return ast.WalkSkipChildren, nil
}
