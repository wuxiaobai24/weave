package weave

import (
	"html/template"
)

// webCSS 是全部页面的样式，内联进 <style>，不引用任何外部资源。
const webCSS = `
:root{
  --bg:#0b0d11; --panel:#141920; --line:#232a35; --ink:#e6e9ef;
  --dim:#8b93a1; --accent:#5eead4; --user:#7dd3fc; --tool:#c4b5fd;
  --mono:ui-monospace,SFMono-Regular,Menlo,Consolas,"Noto Sans Mono CJK SC",monospace;
}
*{box-sizing:border-box}
html,body{margin:0;padding:0;background:var(--bg);color:var(--ink)}
body{
  font:15px/1.7 -apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC",sans-serif;
  min-height:100vh;display:flex;flex-direction:column;
}
pre,code,.sid,.path,.tx,.hunkhead,.no,.sg{font-family:var(--mono)}
.msg>pre{font-family:inherit}
.msg.r-tool>pre,.msg details.tool pre{font-family:var(--mono)}
a{color:var(--accent);text-decoration:none}
a:hover{text-decoration:underline}
.top{
  display:flex;gap:12px;align-items:center;flex-wrap:wrap;
  padding:10px 16px;background:var(--panel);border-bottom:1px solid var(--line);
  position:sticky;top:0;z-index:5;
}
.brand{font-weight:700;letter-spacing:.08em;color:var(--accent)}
.top form.search{display:flex;gap:6px;flex:1 1 240px;min-width:0}
.top input[type=search]{
  flex:1 1 auto;min-width:0;padding:6px 10px;border-radius:6px;
  border:1px solid var(--line);background:#0d1117;color:var(--ink);font:inherit;
}
.top button{
  padding:6px 12px;border-radius:6px;border:1px solid var(--line);
  background:#1b2330;color:var(--ink);font:inherit;cursor:pointer;
}
.top button:hover{border-color:var(--accent);color:var(--accent)}
.top nav{display:flex;gap:4px;align-items:center}
.top nav a{padding:4px 12px;border-radius:999px;border:1px solid transparent;color:var(--dim)}
.top nav a:hover{background:#1b2330;color:var(--ink);text-decoration:none}
.top nav a.on{background:var(--accent);border-color:var(--accent);color:#04211d;font-weight:600}
.top .stats{margin-left:auto;color:var(--dim);font-size:12px;white-space:nowrap}
.n{color:var(--dim)}
.layout{
  display:grid;grid-template-columns:minmax(0,1fr) 210px;gap:20px;
  width:100%;max-width:1180px;margin:0 auto;padding:16px;align-items:start;
}
main{min-width:0}
aside{min-width:0;background:var(--panel);border:1px solid var(--line);border-radius:8px;padding:10px 12px}
aside h2{font-size:12px;text-transform:uppercase;letter-spacing:.1em;color:var(--dim);margin:0 0 8px}
aside ul{list-style:none;margin:0;padding:0}
aside li{display:flex;justify-content:space-between;gap:8px;padding:3px 0;font-size:13px;overflow-wrap:anywhere}
aside .n{color:var(--dim)}
footer{
  padding:14px 16px;margin-top:auto;color:var(--dim);font-size:12px;
  border-top:1px solid var(--line);text-align:center;
}
h1{font-size:18px;margin:0 0 10px;overflow-wrap:anywhere}
h2{font-size:14px;margin:18px 0 8px;color:var(--dim);letter-spacing:.06em}
.switch{display:flex;gap:8px;margin-bottom:14px;flex-wrap:wrap}
.switch a{
  padding:4px 12px;border:1px solid var(--line);border-radius:999px;
  color:var(--dim);background:var(--panel);font-size:13px;
}
.switch a.on{color:#04211d;background:var(--accent);border-color:var(--accent)}
.grp{margin:0 0 18px}
.grp h3{
  font-size:12px;color:var(--accent);letter-spacing:.12em;margin:0 0 6px;
  padding-bottom:4px;border-bottom:1px solid var(--line);
}
.row{
  display:grid;grid-template-columns:max-content minmax(0,1fr) max-content;gap:10px;
  padding:6px 8px;border-radius:6px;align-items:baseline;
  border-bottom:1px solid rgba(35,42,53,.6);
}
.row:hover{background:var(--panel)}
.tl-item{
  background:var(--panel);border:1px solid var(--line);border-left:3px solid var(--user);
  border-radius:10px;padding:8px 12px;margin:0 0 8px;
}
.tl-item:hover{background:#1b2330}
.row .t{color:var(--dim);font-size:12px;white-space:nowrap}
.row .title{overflow-wrap:anywhere;min-width:0}
.row .title .sub{color:var(--dim);font-size:12px}
.row .right{text-align:right;color:var(--dim);font-size:12px;white-space:nowrap}
.tag{
  display:inline-block;padding:0 6px;border-radius:4px;font-size:11px;
  border:1px solid var(--line);color:var(--dim);margin-right:6px;
}
.tag.p{color:var(--accent);border-color:#245a52}
.tag.draft{color:var(--dim);border-style:dashed}
.box{background:var(--panel);border:1px solid var(--line);border-radius:8px;padding:12px 14px;margin-bottom:16px;min-width:0}
.kv{display:grid;grid-template-columns:repeat(auto-fit,minmax(210px,1fr));gap:6px 16px;margin:0}
.kv div{min-width:0}
.kv dt{color:var(--dim);font-size:11px;text-transform:uppercase;letter-spacing:.08em}
.kv dd{margin:0;overflow-wrap:anywhere}
.msgs{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:10px}
.msg{border:1px solid var(--line);border-left:3px solid var(--line);border-radius:8px;background:var(--panel);padding:8px 12px;min-width:0}
.msg.r-user{border-left-color:var(--user)}
.msg.r-assistant{border-left-color:var(--accent)}
.msg.r-tool{border-left-color:var(--tool)}
.msg.r-system{border-left-color:var(--dim)}
.mhead{display:flex;gap:10px;flex-wrap:wrap;align-items:baseline;font-size:12px;color:var(--dim);margin-bottom:6px}
.mhead .role{color:var(--ink);font-weight:600}
.mhead .kind{color:var(--accent)}
.mhead .seq{margin-left:auto}
pre{
  margin:0;white-space:pre-wrap;overflow-wrap:anywhere;word-break:break-word;
  font:inherit;max-width:100%;
}
.r-reasoning pre{color:var(--dim);font-style:italic}
details.tool,details.more{min-width:0}
details.tool>summary{
  cursor:pointer;color:var(--tool);font-size:12.5px;overflow-wrap:anywhere;
  list-style:none;
}
details.tool>summary::marker{content:""}
details.tool>summary::-webkit-details-marker{display:none}
details.tool[open]>summary{margin-bottom:6px;color:var(--accent)}
details.more>summary{cursor:pointer;color:var(--accent);font-size:12.5px;padding:4px 0}
details.more[open]>summary{margin-bottom:4px}
.hit{border:1px solid var(--line);border-left:3px solid var(--accent);border-radius:8px;background:var(--panel);padding:8px 12px;margin-bottom:10px;min-width:0}
.hit .hhead{display:flex;gap:10px;flex-wrap:wrap;font-size:12px;color:var(--dim);margin-bottom:4px}
.hit .ref{color:var(--accent)}
.hit .snip{overflow-wrap:anywhere;word-break:break-word}
mark{background:#facc15;color:#1a1300;border-radius:3px;padding:0 2px}
.filters{display:flex;gap:10px;flex-wrap:wrap;align-items:flex-end;margin-bottom:14px}
.filters label{display:flex;flex-direction:column;gap:4px;font-size:11px;color:var(--dim);text-transform:uppercase;letter-spacing:.08em;min-width:0}
.filters input,.filters select{
  padding:5px 8px;border-radius:6px;border:1px solid var(--line);
  background:#0d1117;color:var(--ink);font:inherit;max-width:100%;
}
.pager{display:flex;gap:12px;justify-content:space-between;margin:16px 0}
.pager .muted{color:var(--dim)}
.md{overflow-wrap:anywhere}
.md h1,.md h2,.md h3{color:var(--ink);letter-spacing:normal;margin:18px 0 8px}
.md h1{font-size:18px}
.md h2{font-size:15px}
.md h3{font-size:14px}
.md p,.md li{margin:8px 0}
.md ul,.md ol{margin:8px 0;padding-left:22px}
.md code{background:#0d1117;border:1px solid var(--line);border-radius:4px;padding:0 4px;font-family:var(--mono);font-size:13px}
.md pre{background:#0d1117;border:1px solid var(--line);border-radius:6px;padding:10px;overflow-x:auto;margin:10px 0}
.md pre code{border:0;padding:0}
.md blockquote{margin:10px 0;padding:2px 12px;border-left:3px solid var(--line);color:var(--dim)}
.md table{border-collapse:collapse;margin:10px 0;display:block;overflow-x:auto}
.md th,.md td{border:1px solid var(--line);padding:4px 8px}
.md a.wikilink{color:var(--accent)}
.md a.broken{color:#fca5a5;border-bottom:1px dashed #fca5a5}
.wiki{display:grid;grid-template-columns:minmax(0,1fr) 260px;gap:18px;align-items:start}
.wiki .side{display:flex;flex-direction:column;gap:14px;min-width:0}
.wiki .side .box{margin:0}
.wiki .side ul{list-style:none;margin:0;padding:0}
.wiki .side li{padding:3px 0;font-size:13px;overflow-wrap:anywhere}
.wrap{display:grid;grid-template-columns:minmax(0,1fr) 260px;gap:18px;align-items:start}
.blk{margin-top:16px}
.blk h2{margin:0 0 8px;color:var(--dim)}
.blk ul{list-style:none;margin:0;padding:0}
.blk li{padding:3px 0;font-size:13px;overflow-wrap:anywhere}
.empty{color:var(--dim);padding:20px 12px;border:1px dashed var(--line);border-radius:8px}
.unverified{margin:0 0 12px;padding:8px 12px;border:1px dashed var(--line);border-radius:6px;color:var(--dim);font-size:13px}
.rvlist{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:8px}
.rvlist li{background:var(--panel);border:1px solid var(--line);border-left:3px solid var(--line);border-radius:8px;padding:8px 12px;min-width:0}
.rvlist li.open{border-left-color:#fbbf24}
.rvlist li.submitted{border-left-color:var(--accent)}
.rvlist li.addressed{border-left-color:#4ade80}
.rvlist .rvhead{display:flex;gap:10px;flex-wrap:wrap;align-items:baseline;font-size:12px;color:var(--dim)}
.rvlist .rvhead a{font-size:13px}
.rvlist .rvsub{color:var(--dim);font-size:12px;overflow-wrap:anywhere;margin-top:2px}
.badge{display:inline-block;padding:0 6px;border-radius:4px;font-size:11px;border:1px solid var(--line)}
.badge.open{color:#fbbf24;border-color:#70561a;background:#2a2113}
.badge.resolved{color:#4ade80;border-color:#1f5a34;background:#10241a}
.badge.wontfix{color:var(--dim)}
.badge.outdated{color:#fca5a5;border-color:#5a2323;background:#2a1414}
.badge.blocking{color:#fca5a5;border-color:#5a2323}
.badge.suggested{color:var(--accent);border-color:#245a52}
.badge.nit{color:var(--tool);border-color:#3f3a63}
.badge.question{color:#7dd3fc;border-color:#1e4a63}
.badge.draft{color:var(--dim)}
.badge.submitted{color:var(--accent);border-color:#245a52}
.badge.addressed{color:#4ade80;border-color:#1f5a34}
.badge.approve{color:#4ade80;border-color:#1f5a34}
.badge.action{color:#fbbf24;border-color:#70561a;background:#2a2113}
.badge.note{color:var(--accent);border-color:#245a52}
.badge.read{color:var(--dim)}
.inbox{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:10px}
.inbox li{background:var(--panel);border:1px solid var(--line);border-left:3px solid var(--line);border-radius:8px;padding:10px 12px;min-width:0}
.inbox li.action{border-left-color:#fbbf24}
.inbox li.note{border-left-color:var(--accent)}
.inbox .ihead{display:flex;gap:10px;flex-wrap:wrap;align-items:baseline;font-size:12px;color:var(--dim);margin-bottom:6px}
.inbox .sender{color:var(--ink);font-weight:600}
.inbox .when{margin-left:auto}
.inbox .ibody{white-space:pre-wrap;overflow-wrap:anywhere;word-break:break-word}
.inbox .iref{font-size:12px;color:var(--dim);margin-top:6px;display:flex;gap:12px;flex-wrap:wrap}
.inbox .ifoot{display:flex;gap:10px;flex-wrap:wrap;align-items:flex-start;margin-top:8px}
.inbox details.reply{flex:1 1 20em;min-width:0}
.inbox details.reply>summary{cursor:pointer;color:var(--accent);font-size:12.5px;list-style:none}
.inbox details.reply>summary::marker{content:""}
.inbox details.reply>summary::-webkit-details-marker{display:none}
.inbox details.reply form{display:flex;gap:8px;align-items:flex-start;margin-top:6px}
.inbox details.reply textarea{flex:1 1 auto;min-width:0;min-height:3em;background:#0b0d11;color:var(--ink);border:1px solid var(--line);border-radius:5px;font:inherit;padding:5px 7px;resize:vertical}
.inbox button{padding:4px 10px;border-radius:5px;border:1px solid var(--line);background:#1b2330;color:var(--ink);font:inherit;cursor:pointer;font-size:12.5px}
.inbox button:hover{border-color:var(--accent);color:var(--accent)}
.inbox .said{background:#0d1117;border:1px solid var(--line);border-left:3px solid var(--accent);border-radius:0 5px 5px 0;padding:6px 10px;margin-top:8px;font-size:13px;white-space:pre-wrap;overflow-wrap:anywhere}
.inbox .said .who{color:var(--dim);font-size:11px;display:block;margin-bottom:2px}
.inbox .said .rbody{white-space:pre-wrap;overflow-wrap:anywhere}
.badge.approve{color:#4ade80;border-color:#1f5a34}
.badge.request_changes{color:#fca5a5;border-color:#5a2323}
.badge.comment{color:#7dd3fc;border-color:#1e4a63}
.diff{border:1px solid var(--line);border-radius:8px;background:var(--panel);margin-bottom:16px;min-width:0;overflow:hidden}
.diff>summary{cursor:pointer;padding:8px 12px;display:flex;gap:10px;flex-wrap:wrap;align-items:baseline;font-size:13px;overflow-wrap:anywhere}
.diff>summary::marker{content:""}
.diff>summary::-webkit-details-marker{display:none}
.diff>summary .fpath{color:var(--accent);overflow-wrap:anywhere}
.diff>summary .stat{margin-left:auto;color:var(--dim);font-size:12px;white-space:nowrap}
.diff>summary .stat .a{color:#4ade80}
.diff>summary .stat .d{color:#fca5a5}
.diffbody{border-top:1px solid var(--line)}
.flines{--cols:max-content max-content max-content minmax(0,1fr) max-content;display:grid;grid-template-columns:var(--cols)}
.hunkhead{grid-column:1/-1;background:#0d1117;color:var(--dim);padding:4px 10px;font-size:12px;white-space:pre;overflow-x:auto;border-top:1px solid var(--line);border-bottom:1px solid var(--line)}
.lnrep{grid-column:1/-1;min-width:0}
.lnrep>summary::marker{content:""}
.lnrep>summary::-webkit-details-marker{display:none}
.lnrep>summary{display:grid;grid-template-columns:var(--cols);align-items:start;cursor:pointer;list-style:none;min-width:0}
.lnrep>summary:hover>.add{color:var(--accent)}
.no{text-align:right;padding:0 6px;color:var(--dim);font-size:12px;user-select:none;white-space:nowrap;border-right:1px solid var(--line)}
.sg{text-align:center;user-select:none;white-space:nowrap;color:var(--dim);padding:0 4px}
.tx{padding:0 10px;white-space:pre;font-family:var(--mono);overflow-x:auto;scrollbar-width:thin;min-width:0}
.add{padding:0 10px;white-space:nowrap;text-align:right;color:var(--dim);font-size:13px;user-select:none;line-height:1.4}
.l-add .tx{background:#0f2a1c;color:#c8f2d8}
.l-add .sg{color:#4ade80;background:#0f2a1c}
.l-del .tx{background:#2a1414;color:#f6d0d0}
.l-del .sg{color:#fca5a5;background:#2a1414}
.cmt{grid-column:1/-1;background:#1b1a10;border-left:3px solid #fbbf24;border-radius:0 6px 6px 0;padding:6px 10px;margin:4px 8px;font-size:13px;min-width:0}
.cmt .cbody{white-space:pre-wrap;overflow-wrap:anywhere;margin-top:4px}
.cmt .chead{display:flex;gap:8px;flex-wrap:wrap;align-items:baseline;font-size:11px;color:var(--dim)}
.cmt .cnote{color:var(--dim);font-size:11px;margin-top:2px}
.cmtform{display:flex;flex-wrap:wrap;gap:8px;align-items:flex-start;background:#0d1117;border:1px solid var(--line);border-radius:6px;padding:8px 10px;margin:4px 8px 8px}
.cmtform label{display:flex;flex-direction:column;gap:3px;font-size:11px;color:var(--dim);letter-spacing:.06em;min-width:0}
.cmtform select,.cmtform textarea{background:#0b0d11;color:var(--ink);border:1px solid var(--line);border-radius:5px;font:inherit;padding:4px 6px;max-width:100%}
.cmtform textarea{width:100%;min-height:3.2em;resize:vertical}
.cmtform .grow{flex:1 1 16em;min-width:0}
.cmtform button,.submitbox button{padding:5px 10px;border-radius:5px;border:1px solid var(--accent);background:var(--accent);color:#04211d;font:inherit;font-weight:600;cursor:pointer}
.submitbox{display:flex;flex-direction:column;gap:10px}
.submitbox .vrow{display:flex;gap:14px;flex-wrap:wrap;align-items:center;font-size:13px}
.submitbox .vrow label{display:flex;gap:6px;align-items:center}
.submitbox textarea{width:100%;min-height:4.5em;background:#0b0d11;color:var(--ink);border:1px solid var(--line);border-radius:6px;font:inherit;padding:6px 8px;resize:vertical;max-width:100%}
.submitbox .err{color:#fca5a5;font-size:13px}
.login{max-width:360px;margin:60px auto;background:var(--panel);border:1px solid var(--line);border-radius:8px;padding:20px}
.login input{width:100%;padding:8px 10px;border-radius:6px;border:1px solid var(--line);background:#0d1117;color:var(--ink);font:inherit;margin:8px 0}
.login button{width:100%;padding:8px;border-radius:6px;border:1px solid var(--accent);background:var(--accent);color:#04211d;font:inherit;font-weight:600;cursor:pointer}
.err{color:#fca5a5;margin:8px 0 0;font-size:13px}
@media (max-width:760px){
  .layout{grid-template-columns:minmax(0,1fr);padding:12px}
  .wrap,.wiki{grid-template-columns:minmax(0,1fr)}
  aside{display:none}
  .wiki .side{display:none}
  .row{grid-template-columns:max-content minmax(0,1fr);gap:4px 8px}
  .row .right{grid-column:2;text-align:left}
  .top{padding:8px 12px;gap:8px}
  .top nav{gap:8px;font-size:13px}
  h1{font-size:16px}
  .diff>summary{padding:6px 8px}
  .no{padding:0 3px}
  .tx{padding:0 6px}
  .cmt,.cmtform{margin:4px 3px}
}
`

// shellTmpl 是所有页面共用的外框：顶栏搜索框、两列布局、页脚。
const shellTmpl = `<!DOCTYPE html>
<html lang="zh">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · weave</title>
<style>` + webCSS + `</style>
</head>
<body>
<header class="top">
  <a class="brand" href="/">weave</a>
  <form class="search" method="get" action="/search">
    <input type="search" name="q" placeholder="搜索全部会话" value="{{.Query}}" aria-label="搜索">
    <button type="submit">搜索</button>
  </form>
  <nav>
{{range .Nav}}    <a{{if .On}} class="on"{{end}} href="{{.Href}}">{{.Label}}</a>
{{end}}  </nav>
  <span class="stats">{{.Stats}}</span>
</header>
<div class="layout">
  <main>
{{template "body" .}}
  </main>
  <aside>
    <h2>机器</h2>
    <ul>
{{range .Side}}      <li><a href="/sessions?machine={{.Machine}}">{{.Machine}}</a><span class="n">{{.Sessions}}</span></li>
{{else}}      <li class="n">无数据</li>
{{end}}    </ul>
  </aside>
</div>
<footer>{{.Totals}}</footer>
</body>
</html>
`

// timelineTmpl 是聚合时间线的正文。
const timelineTmpl = `{{define "body"}}
<h1>{{.Label}}</h1>
<div class="switch">
{{range .Switch}}  <a{{if .Active}} class="on"{{end}} href="{{.Href}}">{{.Label}}</a>
{{end}}</div>
{{range .Groups}}<section class="grp">
  <h3>{{.Label}}</h3>
{{range .Items}}  <div class="sess row tl-item">
    <div class="t">{{.T}}</div>
    <div class="title"><a href="/s/{{.ID}}">{{.Title}}</a>
      <div class="sub"><span class="tag">{{.Machine}}</span><span class="tag p">{{.Harness}}</span></div></div>
    <div class="right">{{.NMsg}} 条</div>
  </div>
{{end}}</section>
{{else}}<p class="empty">这一天没有活动。</p>
{{end}}
{{if .Truncated}}<p class="empty">条目已达单次渲染上限，只显示最近的部分；用 <a href="/sessions">会话列表</a> 翻页看全部。</p>
{{end}}
{{end}}`

// sessionsTmpl 是会话列表的正文。
const sessionsTmpl = `{{define "body"}}
<h1>会话 <span class="n">共 {{.Total}} 个</span></h1>
<form class="filters" method="get" action="/sessions">
  <label>machine<input name="machine" value="{{.Machine}}" size="10"></label>
  <label>harness<select name="harness">
    <option value="">全部</option>
{{range .Harnesses}}    <option value="{{.}}"{{if eq . $.Harness}} selected{{end}}>{{.}}</option>
{{end}}  </select></label>
  <label>since<input name="since" value="{{.Since}}" size="8" placeholder="7d / 24h"></label>
  <button type="submit">过滤</button>
</form>
{{range .Rows}}<div class="sess row">
  <div class="t">{{.TS}}</div>
  <div class="title"><a href="/s/{{.ID}}">{{.Title}}</a>
    <div class="sub"><span class="tag">{{.Machine}}</span><span class="tag p">{{.Harness}}</span>{{with .Model}}<span class="tag">{{.}}</span>{{end}}</div></div>
  <div class="right">{{.NMsg}} 条</div>
</div>
{{else}}<p class="empty">没有符合条件的会话。</p>
{{end}}
<div class="pager">
{{if .Prev}}  <a href="{{.Prev}}">← 上一页</a>{{else}}  <span class="muted">← 上一页</span>{{end}}
  <span class="muted">offset {{.Offset}}</span>
{{if .Next}}  <a href="{{.Next}}">下一页 →</a>{{else}}  <span class="muted">下一页 →</span>{{end}}
</div>
{{end}}`

// sessionTmpl 是会话详情的正文。
const sessionTmpl = `{{define "body"}}
<h1>{{.S.Title}}</h1>
<section class="box">
  <dl class="kv">
    <div><dt>machine</dt><dd>{{.S.Machine}}</dd></div>
    <div><dt>harness</dt><dd>{{.S.Harness}}</dd></div>
    <div><dt>model</dt><dd>{{with .S.Model}}{{.}}{{else}}—{{end}}</dd></div>
    <div><dt>消息数</dt><dd>{{.Total}}</dd></div>
    <div><dt>开始</dt><dd>{{.StartedAt}}</dd></div>
    <div><dt>结束</dt><dd>{{.EndedAt}}</dd></div>
    <div><dt>cwd</dt><dd>{{with .S.Cwd}}{{.}}{{else}}—{{end}}</dd></div>
    <div><dt>id</dt><dd>{{.S.ID}}</dd></div>
  </dl>
</section>
{{with .Summary}}<section class="box"><h2 style="margin-top:0">摘要</h2><p class="snip">{{.}}</p></section>{{end}}
<ol class="msgs">
{{range .Msgs}}  <li class="msg msg-{{.Seq}} r-{{.Class}}" id="m{{.Seq}}">
    <div class="mhead"><span class="role">{{.Role}}</span><span class="kind">{{.Kind}}</span><span>{{.T}}</span><span class="seq">#{{.Seq}}</span></div>
{{if .Tool}}    <details class="tool"><summary>{{.Summary}}</summary>
      <pre>{{.Head}}</pre>
{{if .Fold}}      <details class="more"><summary>展开剩余 {{.Rest}} 行</summary><pre>{{.Tail}}</pre></details>
{{end}}    </details>
{{else if .Fold}}    <pre>{{.Head}}</pre>
    <details class="more"><summary>展开剩余 {{.Rest}} 行</summary><pre>{{.Tail}}</pre></details>
{{else}}    <pre>{{.Head}}</pre>
{{end}}  </li>
{{else}}  <li class="empty">这个会话没有消息。</li>
{{end}}</ol>
<div class="pager">
{{if .Prev}}  <a href="{{.Prev}}">← 上一页</a>{{else}}  <span class="muted">← 上一页</span>{{end}}
  <span class="muted">offset {{.Offset}}</span>
{{if .Next}}  <a href="{{.Next}}">下一页 →</a>{{else}}  <span class="muted">下一页 →</span>{{end}}
</div>
{{end}}`

// searchTmpl 是搜索结果的正文。
const searchTmpl = `{{define "body"}}
<h1>搜索{{with .Query}} <span class="n">「{{.}}」</span>{{end}}</h1>
<form class="filters" method="get" action="/search">
  <label>关键词<input name="q" value="{{.Query}}" size="16"></label>
  <label>machine<input name="machine" value="{{.Machine}}" size="10"></label>
  <label>harness<input name="harness" value="{{.Harness}}" size="8"></label>
  <button type="submit">搜索</button>
</form>
{{if .Searched}}{{if .Total}}<p class="muted">共 {{.Total}} 条命中</p>{{end}}{{end}}
{{range .Hits}}<article class="sess hit">
  <div class="hhead"><a class="ref" href="/s/{{.ID}}">{{.Ref}}</a><span>{{.TS}}</span><span class="tag">{{.Machine}}</span><span class="tag p">{{.Harness}}</span></div>
  <div class="snip">{{.Snippet}}</div>
  <div class="hhead"><span>源 {{.SrcPath}}:{{.Line}}</span></div>
</article>
{{else}}{{if .Searched}}<p class="empty">没有命中。</p>{{else}}<p class="empty">输入关键词开始搜索。</p>{{end}}
{{end}}
<div class="pager">
{{if .Prev}}  <a href="{{.Prev}}">← 上一页</a>{{else}}  <span class="muted">← 上一页</span>{{end}}
  <span class="muted">offset {{.Offset}}</span>
{{if .Next}}  <a href="{{.Next}}">下一页 →</a>{{else}}  <span class="muted">下一页 →</span>{{end}}
</div>
{{end}}`

// wikiIndexTmpl 是 /wiki 的正文：按目录分组的页面树 + 最近修改。
const wikiIndexTmpl = `{{define "body"}}
<div class="wrap">
<div>
<h1>wiki <span class="n">共 {{.Total}} 页</span></h1>
{{range .Groups}}<section class="grp">
  <h3>{{.Dir}}</h3>
{{range .Pages}}  <div class="sess row">
    <div class="t">{{.Updated}}</div>
    <div class="title"><a href="/wiki/{{.Path}}">{{.Title}}</a>{{if .Draft}} <span class="tag draft">未验证</span>{{end}}
      <div class="sub">{{.Path}}</div></div>
    <div class="right">{{.Status}}</div>
  </div>
{{end}}</section>
{{else}}<p class="empty">wiki 还是空的。用 <code>weave wiki write</code> 写第一页。</p>
{{end}}
</div>
<div class="side">
  <section class="box"><h2>最近修改</h2>
  <ul>
{{range .Recent}}    <li><a href="/wiki/{{.Path}}">{{.Title}}</a><div class="n">{{.Updated}}</div></li>
{{else}}    <li class="n">暂无</li>
{{end}}  </ul></section>
</div>
</div>
{{end}}`

// wikiPageTmpl 是 /wiki/{path} 的正文：渲染后的 markdown + 被引用 + sources。
const wikiPageTmpl = `{{define "body"}}
<div class="wiki">
<div>
<h1>{{.Title}}</h1>
<p class="muted"><span class="tag {{if .Draft}}draft{{else}}p{{end}}">{{.Status}}</span>{{.Path}}{{if .UpdatedBy}} · 最后一次由 {{.UpdatedBy}} 修改于 {{.Updated}}{{end}}</p>
{{if .Draft}}<p class="unverified">此页未标注来源，结论未经对话验证。</p>{{end}}
<article class="box md">{{.Body}}</article>
<section class="blk box" id="backlinks">
  <h2>{{.BackTitle}}</h2>
  <ul>
{{range .Backlinks}}    <li>{{if .Draft}}<span class="n">{{.Path}}</span>{{else}}<a href="/wiki/{{.Path}}">{{.Path}}</a>{{end}}{{if .Anchor}} <span class="n">«{{.Anchor}}»</span>{{end}}</li>
{{else}}    <li class="n">暂无页面引用此处</li>
{{end}}  </ul>
</section>
{{with .Sources}}<section class="blk box" id="sources">
  <h2>来源会话 · {{len .}}</h2>
  <ul>
{{range .}}    <li><a href="/s/{{.SID}}">{{.Ref}}</a>{{if .Broken}} <span class="n">broken-source</span>{{end}}</li>
{{end}}  </ul>
</section>
{{end}}</div>
<div class="side">
  <section class="box"><h2>出链</h2>
  <ul>
{{range .Links}}    <li>{{if .Broken}}<a class="broken" href="/wiki/{{.Path}}">{{.Path}}</a> <span class="n">broken</span>{{else}}<a href="/wiki/{{.Path}}">{{.Path}}</a>{{end}}</li>
{{else}}    <li class="n">没有出链。</li>
{{end}}  </ul></section>
  <section class="box"><h2>版本</h2>
  <ul><li class="n">hash {{.Hash}}</li></ul></section>
</div>
</div>
{{end}}`

// reviewsTmpl 是 /reviews 的正文。
const reviewsTmpl = `{{define "body"}}
<h1>review <span class="n">共 {{.Total}} 条</span></h1>
{{if .Rows}}<ul class="rvlist">
{{range .Rows}}  <li class="{{.Status}}">
    <div class="rvhead">
      <a href="/review/{{.ID}}">{{.ID}}</a>
      <span class="badge {{.Status}}">{{.Status}}</span>
      <span class="badge {{.Verdict}}">{{.Verdict}}</span>
      <span>r{{.Round}}</span>
      <span>{{.Files}} 文件</span>
      <span>批注 {{.Open}}/{{.Total}}</span>
      <span class="stat">{{.Created}}{{with .When}} → {{.}}{{end}}</span>
    </div>
    <div class="rvsub">{{.Repo}} · {{.Range}}{{with .Summary}} · {{.}}{{end}}</div>
  </li>
{{end}}</ul>
{{else}}<p class="empty">还没有 review。用 <code>weave review open --repo ... --range ...</code> 开一轮。</p>
{{end}}
{{end}}`

// reviewTmpl 是 /review/{id} 的正文：分文件 diff、行内批注、底部提交区。
const reviewTmpl = `{{define "body"}}
<h1>review {{.ID}} <span class="badge {{.Status}}">{{.Status}}</span> <span class="badge {{.Verdict}}">{{.Verdict}}</span></h1>
<section class="box">
  <dl class="kv">
    <div><dt>repo</dt><dd>{{with .Repo}}{{.}}{{else}}—{{end}}</dd></div>
    <div><dt>range</dt><dd>{{with .Range}}{{.}}{{else}}—{{end}}</dd></div>
    <div><dt>base → head</dt><dd>{{with .Base}}{{.}}{{else}}—{{end}} → {{with .Head}}{{.}}{{else}}—{{end}}</dd></div>
    <div><dt>round</dt><dd>r{{.Round}}</dd></div>
    <div><dt>文件 / 行</dt><dd>{{.NFiles}} 个 · <span class="a">+{{.Add}}</span> <span class="d">−{{.Del}}</span></dd></div>
    <div><dt>批注</dt><dd>open {{.Open}} / 共 {{.Total}}</dd></div>
    <div><dt>作者</dt><dd>{{.Author}}</dd></div>
    <div><dt>时间</dt><dd>{{.Created}}{{with .Submitted}} → 提交于 {{.}}{{end}}</dd></div>
  </dl>
</section>
{{if .Error}}<p class="empty err" style="color:#fca5a5">{{.Error}}</p>
{{end}}{{if .Truncated}}<p class="empty">patch 太长，已截断：只展示前 2MB 内的行。</p>
{{end}}{{if .Orphans}}<section class="box">
  <h2 style="margin-top:0">挂不到当前 diff 行的批注</h2>
{{range .Orphans}}  <div class="cmt">
    <div class="chead"><span class="badge {{.Disposition}}">{{.Disposition}}</span><span class="badge {{.Status}}">{{.Status}}</span><span>{{.Path}}:{{.Line}} {{.Side}}</span></div>
    <div class="cbody">{{.Body}}</div>
  </div>
{{end}}</section>
{{end}}
{{range .Diff}}<details class="diff" open>
  <summary><span class="fpath">{{.Path}}</span><span class="stat"><span class="a">+{{.Add}}</span> <span class="d">−{{.Del}}</span></span></summary>
  <div class="diffbody">
{{if .Note}}    <p class="empty" style="margin:8px">{{.Note}}</p>
{{else}}    <div class="flines">
{{range .Hunks}}      <div class="hunkhead">{{.Header}}</div>
{{range .Lines}}      <details class="lnrep {{.Class}}">
        <summary>
          <span class="no">{{if .Old}}{{.Old}}{{end}}</span>
          <span class="no">{{if .New}}{{.New}}{{end}}</span>
          <span class="sg">{{.Sign}}</span>
          <span class="tx">{{.Text}}</span>
          <span class="add" aria-label="在这一行加批注">+</span>
        </summary>
        <form class="cmtform" method="post" action="{{$.CommentURL}}">
          <input type="hidden" name="path" value="{{.Path}}">
          <input type="hidden" name="line" value="{{.Line}}">
          <input type="hidden" name="side" value="{{.Side}}">
          <label>分级<select name="disposition">
            <option value="blocking">blocking</option>
            <option value="suggested">suggested</option>
            <option value="nit">nit</option>
            <option value="question">question</option>
          </select></label>
          <span class="grow"><label>批注<textarea name="body" required placeholder="这里要改什么"></textarea></label></span>
          <button type="submit">加批注</button>
        </form>
      </details>
{{range .Comments}}      <div class="cmt">
        <div class="chead"><span class="badge {{.Disposition}}">{{.Disposition}}</span><span class="badge {{.Status}}">{{.Status}}</span><span>{{.Path}}:{{.Line}} {{.Side}}</span><span>{{.ID}}</span></div>
        <div class="cbody">{{.Body}}</div>
{{if .Note}}        <div class="cnote">结清说明：{{.Note}}</div>
{{end}}      </div>
{{end}}{{end}}{{end}}    </div>
{{end}}  </div>
</details>
{{else}}<p class="empty">这一轮没有可渲染的 diff。</p>
{{end}}{{if .ReadOnly}}<section class="box">
  <h2 style="margin-top:0">已提交</h2>
  <dl class="kv">
    <div><dt>verdict</dt><dd><span class="badge {{.Verdict}}">{{.Verdict}}</span></dd></div>
    <div><dt>提交于</dt><dd>{{with .Submitted}}{{.}}{{else}}—{{end}}</dd></div>
    <div><dt>批注</dt><dd>open {{.Open}} / 共 {{.Total}}</dd></div>
  </dl>
{{with .Summary}}  <p class="cbody">{{.}}</p>
{{end}}</section>
{{else}}<section class="box submitbox" id="submit">
  <h2 style="margin-top:0">提交 review</h2>
  <form method="post" action="{{.SubmitURL}}" class="submitbox">
    <div class="vrow">
{{range .Verdicts}}      <label><input type="radio" name="verdict" value="{{.Value}}"{{if eq .Value "comment"}} checked{{end}}> {{.Label}}</label>
{{end}}    </div>
    <textarea name="summary" placeholder="总体意见（可选）"></textarea>
    <div><button type="submit">提交 review</button></div>
  </form>
</section>
{{end}}{{end}}`

// inboxTmpl 是 /inbox 的正文：「需要你」置顶，「通知」其次，已读折叠在页尾。
const inboxTmpl = `{{define "body"}}
<h1>inbox</h1>
{{if .Error}}<p class="empty err" style="color:#fca5a5">{{.Error}}</p>
{{end}}<h2>需要你 · {{len .Action}}</h2>
{{if .Action}}<ul class="inbox">
{{range .Action}}  <li class="action">
    <div class="ihead"><span class="sender">{{.Sender}}</span><span class="when">{{.When}}</span><span class="badge action">{{.Kind}}</span></div>
    <div class="ibody">{{.Body}}</div>
{{if .RefPage}}    <div class="iref"><a href="/wiki/{{.RefPage}}">wiki · {{.RefPage}}</a></div>
{{end}}{{if .RefSession}}    <div class="iref"><a href="/s/{{.RefSession}}">会话 #{{.RefSession}}</a></div>
{{end}}    <div class="ifoot">
      <details class="reply"><summary>回复</summary>
        <form method="post" action="/inbox/{{.ID}}/reply"><textarea name="reply" required placeholder="回一句"></textarea><button type="submit">发送</button></form>
      </details>
      <form method="post" action="/inbox/{{.ID}}/read"><button type="submit">已读</button></form>
    </div>
  </li>
{{end}}</ul>
{{else}}<p class="empty">没有等你处理的事。agent 发出需要你动手的请求时会出现在这里。</p>
{{end}}
<h2>通知 · {{len .Note}}</h2>
{{if .Note}}<ul class="inbox">
{{range .Note}}  <li class="note">
    <div class="ihead"><span class="sender">{{.Sender}}</span><span class="when">{{.When}}</span><span class="badge note">{{.Kind}}</span></div>
    <div class="ibody">{{.Body}}</div>
{{if .RefPage}}    <div class="iref"><a href="/wiki/{{.RefPage}}">wiki · {{.RefPage}}</a></div>
{{end}}{{if .RefSession}}    <div class="iref"><a href="/s/{{.RefSession}}">会话 #{{.RefSession}}</a></div>
{{end}}    <div class="ifoot">
      <details class="reply"><summary>回复</summary>
        <form method="post" action="/inbox/{{.ID}}/reply"><textarea name="reply" required placeholder="回一句"></textarea><button type="submit">发送</button></form>
      </details>
      <form method="post" action="/inbox/{{.ID}}/read"><button type="submit">已读</button></form>
    </div>
  </li>
{{end}}</ul>
{{else}}<p class="empty">没有未读通知。</p>
{{end}}
{{if .Read}}<details class="more"><summary>已读 · {{len .Read}}</summary>
  <ul class="inbox">
{{range .Read}}    <li>
      <div class="ihead"><span class="sender">{{.Sender}}</span><span class="when">{{.When}}</span><span class="badge read">{{.Kind}}</span><span class="badge read">已读</span></div>
{{if .RefPage}}      <div class="iref"><a href="/wiki/{{.RefPage}}">wiki · {{.RefPage}}</a></div>
{{end}}{{if .RefSession}}      <div class="iref"><a href="/s/{{.RefSession}}">会话 #{{.RefSession}}</a></div>
{{end}}{{if .Reply}}      <div class="said"><span class="who">human 回复</span><div class="rbody">{{.Reply}}</div></div>
{{end}}    </li>
{{end}}  </ul>
</details>
{{end}}{{end}}`

// loginTmpl 是登录页面，整页独立，不带侧栏数据。
const loginTmpl = `<!DOCTYPE html>
<html lang="zh">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>登录 · weave</title>
<style>` + webCSS + `</style>
</head>
<body>
<form class="login" method="post" action="/login">
  <h1>weave</h1>
  <p class="muted">输入 serve 的 token。</p>
  <input type="password" name="token" placeholder="token" autofocus aria-label="token">
  <input type="hidden" name="next" value="{{.Next}}">
  <button type="submit">进入</button>
{{with .Error}}  <p class="err">{{.}}</p>
{{end}}</form>
<footer>{{.Totals}}</footer>
</body>
</html>
`

// errTmpl 是 404/500 页面的正文。
const errTmpl = `{{define "body"}}
<h1>{{.Title}}</h1>
<p class="empty">{{.Message}}</p>
<p><a href="/">回到时间线</a></p>
{{end}}`

// 每个页面独立构造一个模板实例：外框 + 该页的 body。
func mustTmpl(body string) *template.Template {
	return template.Must(template.New("shell").Parse(shellTmpl + body))
}

var (
	webTmplTimeline  = mustTmpl(timelineTmpl)
	webTmplSessions  = mustTmpl(sessionsTmpl)
	webTmplSession   = mustTmpl(sessionTmpl)
	webTmplSearch    = mustTmpl(searchTmpl)
	webTmplError     = mustTmpl(errTmpl)
	webTmplWikiIndex = mustTmpl(wikiIndexTmpl)
	webTmplWikiPage  = mustTmpl(wikiPageTmpl)
	webTmplReviews   = mustTmpl(reviewsTmpl)
	webTmplReview    = mustTmpl(reviewTmpl)
	webTmplInbox     = mustTmpl(inboxTmpl)
	webTmplLogin     = template.Must(template.New("login").Parse(loginTmpl))
)
