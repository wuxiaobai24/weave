package weave

import (
	"strings"
	"testing"
)

// chartFenceOf 把一段围栏内容按 goldmark 的路径渲染成 HTML。
func chartFenceOf(t *testing.T, content string) string {
	t.Helper()
	return string(renderWiki("```chart\n" + content + "\n```\n"))
}

// TestChartBar 校验柱状图输出内联 SVG、CSS 变量、标题与数值标注。
func TestChartBar(t *testing.T) {
	out := chartFenceOf(t, `{"type":"bar","title":"各 harness 会话数","labels":["pi","omp","hermes","codex"],"values":[384,103,66,5]}`)
	for _, want := range []string{
		"<svg", `viewBox="0 0 640 320"`, `preserveAspectRatio="xMidYMid meet"`,
		"var(--accent)", "var(--line)", "var(--dim)", "var(--h1)",
		">各 harness 会话数</text>", ">384</text>", ">5</text>", ">pi</text>", ">codex</text>",
		"<rect ",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("柱状图缺 %q\n%s", want, out)
		}
	}
	if strings.Contains(out, "<script") || strings.Contains(out, "http") {
		t.Fatal("SVG 里出现了脚本或外部引用")
	}
	if n := strings.Count(out, "<rect "); n != 4 {
		t.Fatalf("柱数 = %d，期望 4", n)
	}
}

// TestChartLine 校验折线图输出折线、数据点与同一套数值标注。
func TestChartLine(t *testing.T) {
	out := chartFenceOf(t, `{"type":"line","title":"近 7 天事件","labels":["11-23","11-24","11-25","11-26","11-27","11-28","11-29"],"values":[1200,980,1430,1100,1600,1520,1800]}`)
	for _, want := range []string{
		"<svg", "<polyline ", `stroke="var(--accent)"`, "<circle ", ">1800</text>", ">11-23</text>",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("折线图缺 %q\n%s", want, out)
		}
	}
	if n := strings.Count(out, "<circle "); n != 7 {
		t.Fatalf("数据点 = %d，期望 7", n)
	}
	if strings.Contains(out, "<rect ") {
		t.Fatal("折线图不该画柱子")
	}
}

// TestChartUnknownType 校验未知 type 只渲染一行提示，页面仍正常。
func TestChartUnknownType(t *testing.T) {
	out := chartFenceOf(t, `{"type":"pie","labels":["a"],"values":[1]}`)
	if !strings.Contains(out, "未知图表类型: pie") {
		t.Fatalf("未知类型提示缺失: %s", out)
	}
	if strings.Contains(out, "<svg") {
		t.Fatal("未知类型不该出 SVG")
	}
	if !strings.Contains(out, `class="chart err"`) || !strings.Contains(out, "<pre>") {
		t.Fatal("错误提示没有按围栏形态输出")
	}
}

// TestChartLengthMismatch 校验 labels 与 values 长度不等时报错并附原文。
func TestChartLengthMismatch(t *testing.T) {
	raw := `{"type":"bar","labels":["a","b"],"values":[1]}`
	out := chartFenceOf(t, raw)
	if !strings.Contains(out, "labels 与 values 长度不等: 2 vs 1") {
		t.Fatalf("长度不等提示缺失: %s", out)
	}
	if !strings.Contains(out, `[&#34;a&#34;,&#34;b&#34;]`) {
		t.Fatalf("原文没有原样附上: %s", out)
	}
}

// TestChartBadJSON 校验非法 JSON 报错、原文按 <pre> 原样显示，不返回 500。
func TestChartBadJSON(t *testing.T) {
	raw := `{"type":"bar", "values":[1,2,]`
	out := chartFenceOf(t, raw)
	if !strings.Contains(out, "图表 JSON 解析失败") {
		t.Fatalf("JSON 解析错误提示缺失: %s", out)
	}
	if strings.Contains(out, "<svg") {
		t.Fatal("解析失败还画了图")
	}
	// 原文要原样可见：引号与花括号都不能被当成 HTML 吞掉。
	if !strings.Contains(out, `{&#34;type&#34;:&#34;bar&#34;, &#34;values&#34;:[1,2,]`) {
		t.Fatalf("原文没有转义后原样附上: %s", out)
	}
	// 页面整体渲染不能因为这段围栏失败。
	if !strings.Contains(string(renderWiki("# 标题\n\n```chart\n"+raw+"\n```\n")), ">标题</h1>") {
		t.Fatal("一段坏围栏把整页渲染弄坏了")
	}
}

// TestChartNonNumeric 校验 values 里的非数字报错。
func TestChartNonNumeric(t *testing.T) {
	out := chartFenceOf(t, `{"type":"bar","labels":["a","b"],"values":[1,"oops"]}`)
	if !strings.Contains(out, "数值不是数字: 第 2 项") {
		t.Fatalf("非数字提示缺失: %s", out)
	}
}

// TestChartAllZero 校验 values 全零时不出现除零产生的 NaN/Inf。
func TestChartAllZero(t *testing.T) {
	out := chartFenceOf(t, `{"type":"bar","labels":["a","b","c"],"values":[0,0,0]}`)
	if !strings.Contains(out, "<svg") {
		t.Fatalf("全零也应该出一张空图: %s", out)
	}
	for _, bad := range []string{"NaN", "+Inf", "-Inf", "Inf"} {
		if strings.Contains(out, bad) {
			t.Fatalf("全零引脚出了 %q: %s", bad, out)
		}
	}
	if !strings.Contains(out, `height="0"`) {
		t.Fatalf("全零的柱子高度应该是 0: %s", out)
	}
	if out := chartFenceOf(t, `{"type":"line","labels":["a","b"],"values":[0,0]}`); strings.Contains(out, "NaN") {
		t.Fatalf("全零折线引出了 NaN: %s", out)
	}
}

// TestChartEmptyValues 校验 values 为空时报错，不画空图。
func TestChartEmptyValues(t *testing.T) {
	out := chartFenceOf(t, `{"type":"bar","labels":[],"values":[]}`)
	if !strings.Contains(out, "values 不能为空") {
		t.Fatalf("空 values 提示缺失: %s", out)
	}
}

// TestChartFenceLeavesOthersAlone 校验非 chart 的围栏仍走原来的代码块渲染。
func TestChartFenceLeavesOthersAlone(t *testing.T) {
	out := string(renderWiki("```go\nfunc main() {}\n```\n"))
	for _, want := range []string{`<pre data-a="`, `<code class="language-go">`, "func main() {}"} {
		if !strings.Contains(out, want) {
			t.Fatalf("go 围栏缺 %q: %s", want, out)
		}
	}
	if strings.Contains(out, `class="chart"`) {
		t.Fatal("go 围栏被当成了 chart")
	}
	// 没有语言的围栏同样不受影响。
	if out := string(renderWiki("```\nplain\n```\n")); !strings.Contains(out, "<code>plain") {
		t.Fatalf("无语言围栏被改: %s", out)
	}
}
