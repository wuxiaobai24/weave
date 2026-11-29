package weave

import (
	"encoding/json"
	"html"
	"math"
	"strconv"
	"strings"

	"github.com/yuin/goldmark/ast"
	gmrenderer "github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/util"
)

// chart 围栏把一行 JSON 画成内联 SVG：语法定死为
//
//	```chart
//	{"type":"bar","title":"…","labels":["a","b"],"values":[1,2]}
//	```
//
// 只支持 bar 与 line 两种类型，颜色全部取 CSS 变量，跟随主题；输出里没有任何
// 外部引用与脚本。任何一步出错都退回一行提示，原文按 <pre> 附在后面，绝不让
// 渲染整体失败。

// SVG 画布的固定尺寸：viewBox 定死 640×320，宽度交给 CSS 撑满。
const (
	chartViewW    = 640.0
	chartViewH    = 320.0
	chartPadLeft  = 44.0
	chartPadRight = 16.0
	chartPadBot   = 34.0
	// chartBarGap 是柱间距。
	chartBarGap = 8.0
	// chartHeadroom 是柱顶到画布上沿的留白，数值标注写在这段里。
	chartHeadroom = 16.0
	// chartLabelMin 是画 x 轴标签所需的最小槽宽，再窄就只留数值。
	chartLabelMin = 24.0
)

// chartFence 是围栏里的 JSON 形态。values 走 []any 才能把「不是数字」和
// 「不是合法 JSON」分开报；直接解成 []float64 会把两者混成同一个解码错误。
type chartFence struct {
	Type   string   `json:"type"`
	Title  string   `json:"title"`
	Labels []string `json:"labels"`
	Values []any    `json:"values"`
}

// chartSpec 是校验通过之后的图表规格，值是已经确认过的数字。
type chartSpec struct {
	Type   string
	Title  string
	Labels []string
	Values []float64
}

// chartRenderer 接管 language 为 chart 的围栏，其余围栏原样交给 anchorRenderer。
//
// 优先级取 300：低于 anchorRenderer（400）与默认渲染器（1000）。goldmark 按
// 优先级从高到低逐个 RegisterFuncs，后注册的覆盖先注册的，所以本渲染器的
// fencedCode 最后落地。
type chartRenderer struct{}

// chartFenceFallback 是 chart 之外的围栏共用的渲染路径，与页面其余代码块一致带 data-a。
var chartFenceFallback = &anchorRenderer{}

// RegisterFuncs 只接管围栏代码块。
func (c *chartRenderer) RegisterFuncs(reg gmrenderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindFencedCodeBlock, c.fencedCode)
}

// fencedCode 只拦 lang=chart，其余语言原样转给 anchorRenderer。
func (c *chartRenderer) fencedCode(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	fc, ok := n.(*ast.FencedCodeBlock)
	if !ok || string(fc.Language(source)) != "chart" {
		return chartFenceFallback.fencedCode(w, source, n, entering)
	}
	if !entering {
		return ast.WalkContinue, nil
	}
	content := string(fc.Lines().Value(source))
	_, _ = w.WriteString(renderChartFence(content, anchorOf(source, n)))
	return ast.WalkContinue, nil
}

// renderChartFence 把围栏内容渲染成一段 HTML：成功是 <div class="chart"> 包着 SVG，
// 失败是同一个位置上的提示，原文附在 <pre> 里。
func renderChartFence(content, anchor string) string {
	spec, msg := parseChart(content)
	attr := ""
	if anchor != "" {
		attr = ` data-a="` + anchor + `"`
	}
	if msg != "" {
		var b strings.Builder
		b.WriteString(`<div class="chart err"` + attr + `>`)
		b.WriteString("\n" + `<p class="chart-err">` + html.EscapeString(msg) + `</p>`)
		b.WriteString("\n<pre>" + html.EscapeString(strings.TrimRight(content, "\n")) + "</pre>\n</div>\n")
		return b.String()
	}
	return `<div class="chart"` + attr + ">\n" + chartSVG(spec) + "</div>\n"
}

// parseChart 解析并校验围栏内容：错误消息为空即成功。
func parseChart(content string) (chartSpec, string) {
	var spec chartSpec
	var raw chartFence
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return spec, "图表内容为空"
	}
	if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
		return spec, "图表 JSON 解析失败: " + err.Error()
	}
	switch raw.Type {
	case "bar", "line":
		spec.Type = raw.Type
	case "":
		return spec, "缺少 type"
	default:
		return spec, "未知图表类型: " + raw.Type
	}
	if len(raw.Values) == 0 {
		return spec, "values 不能为空"
	}
	if len(raw.Labels) != len(raw.Values) {
		return spec, "labels 与 values 长度不等: " + strconv.Itoa(len(raw.Labels)) +
			" vs " + strconv.Itoa(len(raw.Values))
	}
	for i, v := range raw.Values {
		f, ok := v.(float64)
		if !ok {
			return spec, "数值不是数字: 第 " + strconv.Itoa(i+1) + " 项"
		}
		spec.Values = append(spec.Values, f)
	}
	spec.Title = strings.TrimSpace(raw.Title)
	spec.Labels = raw.Labels
	return spec, ""
}

// chartSVG 按类型画图：坐标全部按 640×320 的定值算出，交给 viewBox 缩放。
func chartSVG(spec chartSpec) string {
	top := 26.0
	if spec.Title != "" {
		top = 48.0
	}
	baseY := chartViewH - chartPadBot
	plotW := chartViewW - chartPadLeft - chartPadRight
	n := float64(len(spec.Values))
	slot := plotW / n
	headroom := chartHeadroom
	if h := baseY - top - 12; h < headroom {
		headroom = h
	}
	maxV := 0.0
	for _, v := range spec.Values {
		if v > maxV {
			maxV = v
		}
	}
	// values 全零或全负时不给比例留 0 除数，柱高一律记 0。
	scale, empty := maxV, false
	if scale <= 0 {
		scale, empty = 1, true
	}
	barH := func(v float64) float64 {
		if empty || v <= 0 {
			return 0
		}
		return v / scale * (baseY - top - headroom)
	}

	var b strings.Builder
	b.WriteString(`<svg viewBox="0 0 640 320" width="100%" height="auto" preserveAspectRatio="xMidYMid meet" role="img"`)
	b.WriteString(` aria-label="` + html.EscapeString(chartAriaLabel(spec)) + `">` + "\n")
	if spec.Title != "" {
		b.WriteString(`<text x="20" y="26" font-size="14" fill="var(--h1)">` +
			html.EscapeString(spec.Title) + "</text>\n")
	}
	// 底部基线：两种图共用，颜色取线条色。
	b.WriteString(`<line x1="` + chartNum(chartPadLeft) + `" y1="` + chartNum(baseY) +
		`" x2="` + chartNum(chartViewW-chartPadRight) + `" y2="` + chartNum(baseY) +
		`" stroke="var(--line)" stroke-width="1"/>` + "\n")

	if spec.Type == "bar" {
		bw := slot - chartBarGap
		if bw < 2 {
			bw = math.Max(1, slot-1)
		}
		for i, v := range spec.Values {
			h := barH(v)
			x := chartPadLeft + slot*float64(i) + (slot-bw)/2
			y := baseY - h
			b.WriteString(`<rect x="` + chartNum(x) + `" y="` + chartNum(y) + `" width="` + chartNum(bw) +
				`" height="` + chartNum(h) + `" fill="var(--accent)"/>` + "\n")
			b.WriteString(chartValueText(chartPadLeft+slot*(float64(i)+0.5), y-5, v))
		}
	} else {
		pts := make([]string, 0, len(spec.Values))
		xs := make([]float64, 0, len(spec.Values))
		ys := make([]float64, 0, len(spec.Values))
		for i, v := range spec.Values {
			x := chartPadLeft + slot*(float64(i)+0.5)
			y := baseY - barH(v)
			xs, ys = append(xs, x), append(ys, y)
			pts = append(pts, chartNum(x)+","+chartNum(y))
		}
		b.WriteString(`<polyline points="` + strings.Join(pts, " ") +
			`" fill="none" stroke="var(--accent)" stroke-width="2"/>` + "\n")
		for i := range pts {
			b.WriteString(`<circle cx="` + chartNum(xs[i]) + `" cy="` + chartNum(ys[i]) +
				`" r="3" fill="var(--accent)"/>` + "\n")
			b.WriteString(chartValueText(xs[i], ys[i]-7, spec.Values[i]))
		}
	}

	// x 轴标签只在槽位够宽时画，截断到槽位放得下，避免相邻两条叠在一起。
	if slot >= chartLabelMin {
		room := int(slot / 7)
		for i, lb := range spec.Labels {
			lb = cutRunes(lb, room)
			b.WriteString(`<text x="` + chartNum(chartPadLeft+slot*(float64(i)+0.5)) + `" y="` +
				chartNum(baseY+18) + `" font-size="11" fill="var(--dim)" text-anchor="middle">` +
				html.EscapeString(lb) + "</text>\n")
		}
	}
	b.WriteString("</svg>\n")
	return b.String()
}

// chartValueText 是柱顶或数据点上方的数值标注，字号 11、颜色取次要文字色。
func chartValueText(x, y, v float64) string {
	return `<text x="` + chartNum(x) + `" y="` + chartNum(y) +
		`" font-size="11" fill="var(--dim)" text-anchor="middle">` + chartNum(v) + "</text>\n"
}

// chartAriaLabel 给读屏用的图名：有标题取标题，否则按类型说一句。
func chartAriaLabel(spec chartSpec) string {
	if spec.Title != "" {
		return spec.Title
	}
	if spec.Type == "line" {
		return "折线图"
	}
	return "柱状图"
}

// chartNum 把坐标与数值写成定长小数，整数不带小数点。
func chartNum(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "0"
	}
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'f', 1, 64)
}
