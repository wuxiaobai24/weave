package weave

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"strings"
)

// 主题系统用到的常量。
const (
	// themeCookie 保存用户选中的主题名，切换器要读所以不是 HttpOnly。
	themeCookie = "weave_theme"
	// themeMaxAge 是主题 cookie 的有效期：30 天。
	themeMaxAge = 30 * 24 * 3600
	// themeAuto 表示跟随系统 prefers-color-scheme。
	themeAuto = "auto"
	// settingsThemePath 是切换器表单的 POST 地址。
	settingsThemePath = "/settings/theme"
)

// theme 是一套配色。色值照抄各配色官方发布值，不做本地微调。
// Ok/Warn/Bad 不在 brief 的 10 个变量里，是同一配色官方的绿/黄/红，
// 供 diff、徽标、搜索高亮这类状态色使用。
type theme struct {
	Name   string
	Label  string
	Dark   bool
	Bg     string
	Panel  string
	Panel2 string
	Line   string
	Ink    string
	Dim    string
	Faint  string
	Accent string
	H1     string
	H2     string
	H3     string
	H4     string
	H5     string
	Ok     string
	Warn   string
	Bad    string
}

// themes 是全部可选主题，顺序即设置页的展示顺序。
var themes = []theme{
	{
		Name: "catppuccin-mocha", Label: "Catppuccin Mocha", Dark: true,
		Bg: "#11111b", Panel: "#1e1e2e", Panel2: "#313244", Line: "#45475a",
		Ink: "#cdd6f4", Dim: "#a6adc8", Faint: "#6c7086", Accent: "#cba6f7",
		H1: "#cba6f7", H2: "#89b4fa", H3: "#f38ba8", H4: "#94e2d5", H5: "#a6e3a1",
		Ok: "#a6e3a1", Warn: "#f9e2af", Bad: "#f38ba8",
	},
	{
		Name: "catppuccin-latte", Label: "Catppuccin Latte", Dark: false,
		Bg: "#eff1f5", Panel: "#ffffff", Panel2: "#e6e9ef", Line: "#dce0e8",
		Ink: "#4c4f69", Dim: "#6c6f85", Faint: "#9ca0b0", Accent: "#8839ef",
		H1: "#8839ef", H2: "#1e66f5", H3: "#d20f39", H4: "#179299", H5: "#40a02b",
		Ok: "#40a02b", Warn: "#df8e1d", Bad: "#d20f39",
	},
	{
		Name: "tokyo-night", Label: "Tokyo Night", Dark: true,
		Bg: "#16161e", Panel: "#1a1b26", Panel2: "#24283b", Line: "#2f3549",
		Ink: "#c0caf5", Dim: "#a9b1d6", Faint: "#565f89", Accent: "#7aa2f7",
		H1: "#bb9af7", H2: "#7aa2f7", H3: "#f7768e", H4: "#7dcfff", H5: "#9ece6a",
		Ok: "#9ece6a", Warn: "#e0af68", Bad: "#f7768e",
	},
	{
		Name: "nord", Label: "Nord", Dark: true,
		Bg: "#2e3440", Panel: "#3b4252", Panel2: "#434c5e", Line: "#4c566a",
		Ink: "#eceff4", Dim: "#d8dee9", Faint: "#7b88a1", Accent: "#88c0d0",
		H1: "#b48ead", H2: "#81a1c1", H3: "#bf616a", H4: "#88c0d0", H5: "#a3be8c",
		Ok: "#a3be8c", Warn: "#ebcb8b", Bad: "#bf616a",
	},
	{
		Name: "gruvbox", Label: "Gruvbox", Dark: true,
		Bg: "#1d2021", Panel: "#282828", Panel2: "#32302f", Line: "#3c3836",
		Ink: "#ebdbb2", Dim: "#bdae93", Faint: "#7c6f64", Accent: "#fe8019",
		H1: "#d3869b", H2: "#83a598", H3: "#fb4934", H4: "#8ec07c", H5: "#b8bb26",
		Ok: "#b8bb26", Warn: "#fabd2f", Bad: "#fb4934",
	},
	{
		Name: "solarized-light", Label: "Solarized Light", Dark: false,
		Bg: "#fdf6e3", Panel: "#eee8d5", Panel2: "#e4ddc8", Line: "#d9d2be",
		Ink: "#657b83", Dim: "#93a1a1", Faint: "#b5ad98", Accent: "#268bd2",
		H1: "#6c71c4", H2: "#268bd2", H3: "#dc322f", H4: "#2aa198", H5: "#859900",
		Ok: "#859900", Warn: "#b58900", Bad: "#dc322f",
	},
	{
		Name: "flexoki-light", Label: "Flexoki Light", Dark: false,
		Bg: "#FFFCF0", Panel: "#F2F0E5", Panel2: "#E6E4D9", Line: "#DAD8CE",
		Ink: "#100F0F", Dim: "#6F6E69", Faint: "#878580", Accent: "#205EA6",
		H1: "#5E409D", H2: "#205EA6", H3: "#AF3029", H4: "#24837B", H5: "#66800B",
		Ok: "#66800B", Warn: "#AD8301", Bad: "#AF3029",
	},
	{
		Name: "flexoki-dark", Label: "Flexoki Dark", Dark: true,
		Bg: "#100F0F", Panel: "#1C1B1A", Panel2: "#282726", Line: "#343331",
		Ink: "#CECDC3", Dim: "#B7B5AC", Faint: "#878580", Accent: "#4385BE",
		H1: "#8B7EC8", H2: "#4385BE", H3: "#D14D41", H4: "#3AA99F", H5: "#879A39",
		Ok: "#879A39", Warn: "#D0A215", Bad: "#D14D41",
	},
}

// themeNames 按展示顺序列出全部配色名，不含 auto。
func themeNames() []string {
	out := make([]string, 0, len(themes))
	for _, t := range themes {
		out = append(out, t.Name)
	}
	return out
}

// themeByName 按名字查主题；auto 不是配色，查不到。
func themeByName(name string) (theme, bool) {
	for _, t := range themes {
		if t.Name == name {
			return t, true
		}
	}
	return theme{}, false
}

// isTheme 判断 v 是不是合法的主题 cookie 值（含 auto）。
func isTheme(v string) bool {
	if v == themeAuto {
		return true
	}
	_, ok := themeByName(v)
	return ok
}

// themeOf 决定本次响应用哪套主题：?theme= 优先，其次 cookie，最后 auto。
func themeOf(r *http.Request) string {
	if r == nil {
		return themeAuto
	}
	if v := r.URL.Query().Get("theme"); isTheme(v) {
		return v
	}
	if c, err := r.Cookie(themeCookie); err == nil && isTheme(c.Value) {
		return c.Value
	}
	return themeAuto
}

// vars 把一个主题展开成 CSS 变量声明。--on-accent 是强调色按钮上的字色，
// 取页面底色：8 套配色里 accent 与 bg 的明暗总是相反的。
func (t theme) vars() string {
	return fmt.Sprintf(
		"--bg:%s;--panel:%s;--panel2:%s;--line:%s;--ink:%s;--dim:%s;--faint:%s;--accent:%s;"+
			"--h1:%s;--h2:%s;--h3:%s;--h4:%s;--h5:%s;--ok:%s;--warn:%s;--bad:%s;--on-accent:%s",
		t.Bg, t.Panel, t.Panel2, t.Line, t.Ink, t.Dim, t.Faint, t.Accent,
		t.H1, t.H2, t.H3, t.H4, t.H5, t.Ok, t.Warn, t.Bad, t.Bg)
}

// rule 生成一条 `选择器{变量;color-scheme}` 规则。
func (t theme) rule(selector string) string {
	scheme := "light"
	if t.Dark {
		scheme = "dark"
	}
	return selector + "{" + t.vars() + ";color-scheme:" + scheme + "}"
}

// themeCSS 输出本次响应需要的主题变量块：选中哪套只产哪套，
// 页面上不会出现别的主题的色值。auto 交给两个 prefers-color-scheme 媒体查询。
func themeCSS(name string) string {
	if name == themeAuto {
		dark, _ := themeByName("catppuccin-mocha")
		light, _ := themeByName("flexoki-light")
		var b strings.Builder
		b.WriteString(`html[data-theme="auto"]{color-scheme:light dark}`)
		b.WriteString(`@media (prefers-color-scheme: dark){` + dark.rule(`html[data-theme="auto"]`) + `}`)
		b.WriteString(`@media (prefers-color-scheme: light){` + light.rule(`html[data-theme="auto"]`) + `}`)
		return b.String()
	}
	t, ok := themeByName(name)
	if !ok {
		return themeCSS(themeAuto)
	}
	return t.rule(`html[data-theme="` + t.Name + `"]`)
}

// cssFor 返回本次响应的完整内联样式：布局常量 + 当前主题变量块。
func cssFor(r *http.Request) template.CSS {
	return template.CSS(webCSS + themeCSS(themeOf(r)))
}

// themeOption 是设置页里的一格色卡。
type themeOption struct {
	Name   string
	Label  string
	Meta   string
	Active bool
	Bg     string
	Panel  string
	Accent string
	Ink    string
}

// themeOptions 列出 9 个可选值：8 套配色 + 自动，Active 标记当前生效的那个。
func themeOptions(active string) []themeOption {
	auto := themeOption{
		Name: themeAuto, Label: "自动", Meta: "跟随系统深浅色",
		Active: active == themeAuto,
		Bg:     themes[0].Bg, Panel: themes[0].Panel,
		Accent: themes[0].Accent, Ink: themes[0].Ink,
	}
	out := make([]themeOption, 0, len(themes)+1)
	out = append(out, auto)
	for _, t := range themes {
		meta := "深色"
		if !t.Dark {
			meta = "浅色"
		}
		out = append(out, themeOption{
			Name: t.Name, Label: t.Label, Meta: meta, Active: active == t.Name,
			Bg: t.Bg, Panel: t.Panel, Accent: t.Accent, Ink: t.Ink,
		})
	}
	return out
}

// settingsPage 是主题设置页。
type settingsPage struct {
	pageCommon
	Options []themeOption
}

// handleWebSettings 渲染 /settings：列出 9 个主题选项，标记当前生效的那个。
func (s *Server) handleWebSettings(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		s.renderError(ctx, w, http.StatusMethodNotAllowed, "这个地址只接受 GET")
		return
	}
	c := s.common(ctx, r, "主题")
	// ?theme= 会把当前主题临时改掉，设置页里的勾选要跟着它，避免两处说法不一致。
	s.render(w, http.StatusOK, webTmplSettings, settingsPage{
		pageCommon: c, Options: themeOptions(c.Theme),
	})
}

// handleWebTheme 处理切换器表单：校验主题名、写 cookie、302 回 /settings。
func (s *Server) handleWebTheme(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.renderError(ctx, w, http.StatusMethodNotAllowed, "这个地址只接受 POST")
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderError(ctx, w, http.StatusBadRequest, "表单格式不正确")
		return
	}
	name := strings.TrimSpace(r.PostFormValue("theme"))
	if !isTheme(name) {
		s.renderError(ctx, w, http.StatusBadRequest, "没有这个主题")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: themeCookie, Value: name, Path: "/", MaxAge: themeMaxAge,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/settings", http.StatusFound)
}
