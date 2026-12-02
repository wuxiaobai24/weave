package weave

import (
	"html/template"
	"strconv"
	"strings"
)

// webCSS 是全部页面的布局样式，内联进 <style>，不引用任何外部资源。
// 色值全部走主题变量，变量块由 themeCSS 按本次请求的主题拼在后面。
const webCSS = `
:root{
  --mono:ui-monospace,SFMono-Regular,Menlo,Consolas,"Noto Sans Mono CJK SC",monospace;
}

*{box-sizing:border-box}
html,body{margin:0;padding:0;background:var(--bg);color:var(--ink)}
body{
  font:15px/1.7 -apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC",sans-serif;
  min-height:100vh;display:flex;flex-direction:column;
}
pre,code,.sid,.path,.tx,.hunkhead,.no,.sg{font-family:var(--mono)}
.tl-item>pre,.tl-tools .ti{font-family:inherit}
pre.code{font-family:var(--mono);background:var(--panel2);border:1px solid var(--line);border-radius:6px;padding:8px 10px}
a{color:var(--accent);text-decoration:none}
a:hover{text-decoration:underline}
/* 骨架：宽屏左侧固定导航 + 右侧内容列，窄屏回到顶部 pill。 */
.shell{display:grid;grid-template-columns:minmax(0,1fr);min-height:100vh}
.col{display:flex;flex-direction:column;min-width:0}
.sidebar{display:none}
/* 卡片：时间线、会话列表、wiki、inbox、review 共用一套外观。 */
.card{
  position:relative;display:flex;flex-direction:column;gap:8px;min-width:0;
  background:var(--panel);border:1px solid var(--line);border-left:3px solid var(--dim);
  border-radius:10px;padding:12px 14px;overflow-wrap:anywhere;
}
.card:hover{background:var(--panel2)}
.card.hb-pi{border-left-color:var(--accent)}
.card.hb-omp{border-left-color:var(--h1)}
.card.hb-codex{border-left-color:var(--h2)}
.card.hb-claude{border-left-color:var(--h3)}
.card.hb-hermes{border-left-color:var(--ok)}
.card.hb-other{border-left-color:var(--dim)}
.chead{
  display:flex;gap:10px;align-items:baseline;min-width:0;
  font-size:12px;color:var(--dim);padding-bottom:8px;border-bottom:1px solid var(--line);
}
.chead .ct{white-space:nowrap;font-family:var(--mono)}
.chead .cname{flex:1 1 auto;min-width:0;color:var(--ink);font-weight:600;font-size:14px;overflow-wrap:anywhere}
.chead .cbadge{white-space:nowrap;color:var(--dim)}
.cbody{
  display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden;
  color:var(--dim);font-size:13px;line-height:1.6;overflow-wrap:anywhere;
}
.cfoot{display:flex;gap:10px;align-items:baseline;min-width:0;font-size:12px;color:var(--dim)}
.cfoot .cmeta{flex:1 1 auto;min-width:0;overflow-wrap:anywhere}
.cfoot .copen{margin-left:auto;white-space:nowrap;color:var(--accent)}
/* 首页统计条。 */
.statbar{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:12px;margin:0 0 16px}
.stat{background:var(--panel);border:1px solid var(--line);border-radius:10px;padding:12px 14px;min-width:0}
.stat .sl{font-size:11px;letter-spacing:.09em;color:var(--dim);text-transform:uppercase}
.stat .sv{font-size:24px;font-weight:700;line-height:1.25;color:var(--ink)}
.stat .sn{font-size:11.5px;color:var(--dim);overflow-wrap:anywhere}
/* 两列卡片流：默认单列，宽屏两列（由文件末尾的 media query 打开）。 */
.grid2{display:grid;grid-template-columns:minmax(0,1fr);gap:14px;min-width:0}
/* 阅读场景（搜索、会话详情、review 详情）保持单列窄版。 */
.narrow{max-width:900px;margin:0 auto;min-width:0}
.top{
  display:flex;gap:12px;align-items:center;flex-wrap:wrap;
  padding:10px 16px;background:var(--panel);border-bottom:1px solid var(--line);
  position:sticky;top:0;z-index:5;
}
.brand{font-weight:700;letter-spacing:.08em;color:var(--accent)}
.top form.search{display:flex;gap:6px;flex:1 1 240px;min-width:0}
.top input[type=search]{
  flex:1 1 auto;min-width:0;padding:6px 10px;border-radius:6px;
  border:1px solid var(--line);background:var(--panel2);color:var(--ink);font:inherit;
}
.top button{
  padding:6px 12px;border-radius:6px;border:1px solid var(--line);
  background:var(--panel2);color:var(--ink);font:inherit;cursor:pointer;
}
.top button:hover{border-color:var(--accent);color:var(--accent)}
.top nav{display:flex;gap:4px;align-items:center}
.top nav a{
  position:relative;padding:4px 12px;border-radius:999px;border:1px solid transparent;color:var(--dim);
  white-space:nowrap;
}
.top nav a:hover{background:var(--panel2);color:var(--ink);text-decoration:none}
.top nav a.on{background:var(--accent);border-color:var(--accent);color:var(--on-accent);font-weight:600}
.top .stats{margin-left:0;color:var(--dim);font-size:12px;white-space:nowrap}
/* 顶栏右端：主题入口与统计并排，不让圆点自己占一行。 */
.top .tfoot{margin-left:auto;display:flex;gap:8px;align-items:center;min-width:0}
/* 导航数字角标：侧栏与顶栏共用 .badge 基类，默认是带数字的胶囊。 */
.snav .badge{
  display:inline-block;min-width:16px;padding:0 4px;margin-left:5px;border-radius:999px;
  background:var(--accent);color:var(--on-accent);font-size:11px;font-weight:600;
  line-height:16px;text-align:center;vertical-align:1px;border:0;
}
/* 顶栏角标是绝对定位的小上标，不占 nav 项宽度。 */
.top nav .badge{
  position:absolute;top:-2px;right:-4px;min-width:16px;width:auto;height:16px;padding:0 4px;
  border-radius:999px;background:var(--accent);color:var(--on-accent);font-size:10px;
  font-weight:600;line-height:16px;text-align:center;
}
/* 主题入口：顶栏与侧栏底部各一个，属于页面壳而非导航项。 */
.theme-dot{
  width:14px;height:14px;border-radius:50%;background:var(--accent);
  border:1px solid var(--line);flex:0 0 auto;display:block;
}
.theme-dot:hover{outline:2px solid var(--panel2)}
/* 待确认收件箱：卡片底部的发布 / 删除两个按钮。 */
.wact{display:flex;gap:8px;flex-wrap:wrap;margin-top:8px}
.wact button{padding:4px 10px;border-radius:5px;border:1px solid var(--line);background:var(--panel2);color:var(--ink);font:inherit;cursor:pointer;font-size:12.5px}
.wact button:hover{border-color:var(--accent);color:var(--accent)}
.wact button.del:hover{border-color:var(--bad);color:var(--bad)}
.warnbar{background:color-mix(in srgb, var(--warn) 14%, var(--panel));border:1px solid color-mix(in srgb, var(--warn) 45%, var(--line));border-radius:8px;padding:8px 12px;margin:0 0 14px;font-size:13px;color:var(--ink)}
/* chart 围栏：内联 SVG 撑满所在列，出错时只留一行提示与原文。 */
.chart{margin:14px 0;min-width:0}
.chart svg{display:block;width:100%;height:auto}
.chart.err{border:1px solid var(--line);border-radius:8px;padding:8px 12px;background:var(--panel)}
.chart-err{color:var(--warn);font-size:13px;margin:0 0 6px}
.chart.err pre{margin:0;color:var(--dim);font-size:12px;white-space:pre-wrap;overflow-wrap:anywhere}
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
.switch a.on{color:var(--on-accent);background:var(--accent);border-color:var(--accent)}
.grp{margin:0 0 18px}
.grp h3{
  font-size:12px;color:var(--accent);letter-spacing:.12em;margin:0 0 6px;
  padding-bottom:4px;border-bottom:1px solid var(--line);
}
.tag{
  display:inline-block;padding:0 6px;border-radius:4px;font-size:11px;
  border:1px solid var(--line);color:var(--dim);margin-right:6px;
}
.tag.p{color:var(--accent);border-color:color-mix(in srgb, var(--accent) 45%, var(--line))}
.tag.h1{color:var(--h1);border-color:color-mix(in srgb, var(--h1) 45%, var(--line))}
.tag.h2{color:var(--h2);border-color:color-mix(in srgb, var(--h2) 45%, var(--line))}
.tag.h3{color:var(--h3);border-color:color-mix(in srgb, var(--h3) 45%, var(--line))}
.tag.h4{color:var(--h4);border-color:color-mix(in srgb, var(--h4) 45%, var(--line))}
.tag.h5{color:var(--h5);border-color:color-mix(in srgb, var(--h5) 45%, var(--line))}
.tag.draft{color:var(--dim);border-style:dashed}
.box{background:var(--panel);border:1px solid var(--line);border-radius:8px;padding:12px 14px;margin-bottom:16px;min-width:0}
.kv{display:grid;grid-template-columns:repeat(auto-fit,minmax(210px,1fr));gap:6px 16px;margin:0}
.kv div{min-width:0}
.kv dt{color:var(--dim);font-size:11px;text-transform:uppercase;letter-spacing:.08em}
.kv dd{margin:0;overflow-wrap:anywhere}
/* 会话详情：页头压到一行元信息，消息流按 terminal transcript 排版。 */
.shead{position:relative;padding-right:16em;margin:0 0 6px}
.shead h1{font-size:17px;margin:0 0 4px}
/* 页头的右侧动作区：续接入口与原始文件入口并排，都压在标题右上。 */
.shead .sacts{position:absolute;right:0;top:2px;display:flex;gap:10px;align-items:baseline}
.shead .sacts .sraw{font-size:12px;color:var(--dim)}
.shead .sacts .sraw:hover{color:var(--accent)}
.shead .rcmd{padding:1px 8px;border-radius:5px;border:1px solid var(--line);background:var(--panel2);color:var(--accent);font:inherit;font-size:12px;cursor:pointer}
.shead .rcmd:hover{border-color:var(--accent)}
.shead .rno{font-size:11.5px;color:var(--faint)}
.shead .rhint{margin:2px 0 0;color:var(--faint);font-size:11.5px;line-height:1.5}
.smeta{margin:0;color:var(--dim);font-size:12px;line-height:1.5;overflow-wrap:anywhere}
.slead{margin:8px 0 0;color:var(--dim);font-size:12.5px;display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden}
.sspan{margin:10px 0 0;color:var(--faint);font-size:11.5px;letter-spacing:.04em}
.shint{margin:10px 0 0;color:var(--faint);font-size:11.5px}
.shint code{color:var(--dim)}
.tl{margin:8px 0 0;border-top:1px solid var(--line)}
.tl-item{border-left:2px solid var(--dim);padding:8px 0 8px 12px;min-width:0}
.tl-item.tl-user{border-left-color:var(--dim)}
.tl-item.tl-assistant{border-left-color:var(--accent)}
.tl-item.tl-reasoning{border-left-color:var(--line)}
.tl-item.tl-reasoning>pre{color:var(--dim);font-style:italic}
.tl-item.tl-system,.tl-item.tl-other{border-left-color:var(--line)}
.tl-h{display:flex;gap:8px;align-items:baseline;font-size:11.5px;color:var(--faint);margin:0 0 2px}
.tl-h .tl-role{color:var(--dim);letter-spacing:.04em}
.tl-h .tl-seq{margin-left:auto;font-family:var(--mono)}
.tl-item>pre{font-size:13.5px;line-height:1.55;margin:2px 0 0}
.tl-reasoning>pre{color:var(--dim);font-style:italic}
.tl-item>pre.code,.tl-item details>pre.code{font-size:12.5px;line-height:1.5}
details.tl-more,details.tl-tools{min-width:0;margin:4px 0 0}
details.tl-more>summary,details.tl-tools>summary{cursor:pointer;list-style:none;overflow-wrap:anywhere}
details.tl-more>summary::marker,details.tl-tools>summary::marker{content:""}
details.tl-more>summary::-webkit-details-marker,details.tl-tools>summary::-webkit-details-marker{display:none}
details.tl-more>summary{color:var(--accent);font-size:12px;padding:2px 0}
details.tl-more[open]>summary{margin-bottom:4px}
details.tl-tools{border-left:2px solid var(--line);padding:2px 0 2px 12px;margin:6px 0 6px 2px}
details.tl-tools>summary{display:flex;gap:8px;align-items:baseline;flex-wrap:wrap;font-size:12px;color:var(--dim)}
details.tl-tools>summary:hover{color:var(--ink)}
details.tl-tools .tt-mark{color:var(--h1)}
details.tl-tools[open] .tt-mark{color:var(--accent)}
details.tl-tools .tt-n{color:var(--ink)}
details.tl-tools .tt-names{font-family:var(--mono);font-size:11.5px}
details.tl-tools .tt-sep{color:var(--faint)}
details.tl-tools .tt-lines{color:var(--faint);font-family:var(--mono);font-size:11.5px}
details.tl-tools .tt-t{margin-left:auto;color:var(--faint);font-family:var(--mono);font-size:11.5px}
details.tl-tools .tt-t{margin-left:0}
.tl-tools .ti{display:flex;flex-wrap:wrap;gap:8px;align-items:baseline;font-size:12px;color:var(--dim);padding:1px 0;overflow-wrap:anywhere}
.tl-tools .ti-seq,.tl-tools .ti-lines{font-family:var(--mono);color:var(--faint);white-space:nowrap}
.tl-tools .ti-sep{color:var(--faint)}
.tl-tools .ti-name{color:var(--ink);white-space:nowrap}
.tl-tools .ti-head{flex:1 1 12em;color:var(--dim);min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.tl-older{margin:8px 0 0;font-size:12.5px}
.tl-older a{color:var(--accent)}
/* 会话列表：一行时间 + 标题 + 徽章，第二行摘要 + 模型/时长。 */
.slist{list-style:none;margin:0;padding:0;border-top:1px solid var(--line)}
.srow{display:flex;flex-direction:column;gap:1px;padding:7px 10px 7px 11px;border-left:3px solid var(--dim);border-bottom:1px solid var(--line);min-width:0}
.srow:hover{background:var(--panel)}
.srow.hb-pi{border-left-color:var(--accent)}
.srow.hb-omp{border-left-color:var(--h1)}
.srow.hb-codex{border-left-color:var(--h2)}
.srow.hb-claude{border-left-color:var(--h3)}
.srow.hb-hermes{border-left-color:var(--ok)}
.srow .s1,.srow .s2{display:flex;gap:10px;align-items:baseline;min-width:0}
.srow .st{font-family:var(--mono);font-size:11.5px;color:var(--faint);white-space:nowrap}
.srow .sname{color:var(--ink);font-weight:600;font-size:13.5px;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.srow .sname:hover{color:var(--accent)}
.srow .sbody{font-size:11.5px;color:var(--dim);min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.srow .smeta{margin-left:auto;font-size:11.5px;color:var(--faint);white-space:nowrap}
.srow .s2 .smeta{color:var(--dim)}
details.more{min-width:0}
details.more>summary{cursor:pointer;color:var(--accent);font-size:12.5px;padding:4px 0}
details.more[open]>summary{margin-bottom:4px}
pre{
  margin:0;white-space:pre-wrap;overflow-wrap:anywhere;word-break:break-word;
  font:inherit;max-width:100%;
}
/* 搜索命中：两行片段，元信息压成一行。 */
.hits{list-style:none;margin:0;padding:0;border-top:1px solid var(--line)}
.hit{padding:8px 10px 8px 11px;border-left:2px solid var(--accent);border-bottom:1px solid var(--line);min-width:0}
.hit:hover{background:var(--panel)}
.hit .h1l{display:flex;gap:10px;align-items:baseline;font-size:11.5px;color:var(--dim);min-width:0}
.hit .ref{color:var(--accent);font-family:var(--mono);white-space:nowrap}
.hit .hit-title{flex:1 1 auto;color:var(--ink);font-size:12.5px;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.hit .hmeta{color:var(--faint);white-space:nowrap}
.hit .snip{
  margin:2px 0 0;font-size:12.5px;line-height:1.5;overflow-wrap:anywhere;word-break:break-word;
  display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden;
}
.hit .hsrc{margin:2px 0 0;font-family:var(--mono);font-size:11px;color:var(--faint);overflow-wrap:anywhere}
mark{background:var(--warn);color:var(--on-accent);border-radius:3px;padding:0 2px}
.filters{display:flex;gap:10px;flex-wrap:wrap;align-items:flex-end;margin-bottom:14px}
.filters label{display:flex;flex-direction:column;gap:4px;font-size:11px;color:var(--dim);text-transform:uppercase;letter-spacing:.08em;min-width:0}
.filters input,.filters select{
  padding:5px 8px;border-radius:6px;border:1px solid var(--line);
  background:var(--panel2);color:var(--ink);font:inherit;max-width:100%;
}
.pager{display:flex;gap:12px;justify-content:space-between;margin:16px 0}
.pager .muted{color:var(--dim)}
.themes+.muted{margin:12px 0 0;font-size:12.5px}
.md{overflow-wrap:anywhere}
.md h1,.md h2,.md h3{color:var(--ink);letter-spacing:normal;margin:18px 0 8px}
.md h1{font-size:18px}
.md h2{font-size:15px}
.md h3{font-size:14px}
.md p,.md li{margin:8px 0}
.md ul,.md ol{margin:8px 0;padding-left:22px}
.md code{background:var(--panel2);border:1px solid var(--line);border-radius:4px;padding:0 4px;font-family:var(--mono);font-size:13px}
.md pre{background:var(--panel2);border:1px solid var(--line);border-radius:6px;padding:10px;overflow-x:auto;margin:10px 0}
.md pre code{border:0;padding:0}
.md blockquote{margin:10px 0;padding:2px 12px;border-left:3px solid var(--line);color:var(--dim)}
.md table{border-collapse:collapse;margin:10px 0;display:block;overflow-x:auto}
.md th,.md td{border:1px solid var(--line);padding:4px 8px}
.md a.wikilink{color:var(--accent)}
.md a.broken{color:var(--bad);border-bottom:1px dashed var(--bad)}
.wiki{display:grid;grid-template-columns:minmax(0,1fr) 260px;gap:18px;align-items:start}
.wiki .side{display:flex;flex-direction:column;gap:14px;min-width:0}
.wiki .side .box{margin:0}
.wiki .side ul{list-style:none;margin:0;padding:0}
.wiki .side li{padding:3px 0;font-size:13px;overflow-wrap:anywhere}
/* 页面右上角的编辑 / 发布 / 删除入口，与标题同排。 */
.whead{display:flex;gap:12px;align-items:baseline;justify-content:space-between;flex-wrap:wrap;margin:0 0 10px}
.whead h1{margin:0}
.pacts{display:flex;gap:12px;align-items:baseline;font-size:12px}
.pacts a,.pacts button,.pacts .hist{color:var(--accent);text-decoration:none;white-space:nowrap}
.pacts .hist{float:none;font-size:12px;font-weight:400}
.pacts a:hover,.pacts button:hover{text-decoration:underline}
.pacts button{padding:0;border:0;background:none;font:inherit;cursor:pointer}
.pacts button.del:hover{color:var(--bad)}
/* 编辑页：一整页高的等宽文本框。 */
.editpage{display:flex;flex-direction:column;gap:10px;min-width:0}
.editpage textarea{
  width:100%;min-height:60vh;background:var(--panel);color:var(--ink);
  border:1px solid var(--line);border-radius:8px;padding:12px 14px;
  font-family:var(--mono);font-size:13.5px;line-height:1.65;resize:vertical;
}
.editpage .ebar{display:flex;gap:10px;flex-wrap:wrap;align-items:center}
.editpage .ebar button{
  padding:5px 14px;border-radius:6px;border:1px solid var(--accent);
  background:var(--accent);color:var(--on-accent);font:inherit;font-weight:600;cursor:pointer;
}
.editpage .ebar .back{color:var(--dim);font-size:12.5px}
.editpage .ehint{color:var(--dim);font-size:12.5px;margin:0}
.editpage .enotice{color:var(--warn);font-size:12.5px;margin:0}
.editpage .ebar input[type=text]{
  flex:1 1 260px;min-width:0;padding:5px 9px;border-radius:6px;border:1px solid var(--line);
  background:var(--panel);color:inherit;font-family:var(--mono);font-size:12.5px;
}
/* 冲突页：两栏并排各自的正文，窄屏或手动切换时上下堆叠。 */
.conflict{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:14px;align-items:start}
.conflict.stack{grid-template-columns:minmax(0,1fr)}
.conflict .cside{min-width:0}
.conflict .cside h2{float:none;margin:0 0 6px;font-size:12px;letter-spacing:.08em;color:var(--dim);display:flex;gap:8px;align-items:baseline;flex-wrap:wrap}
.conflict .cside .chash{font-family:var(--mono);font-size:11px;font-weight:400;letter-spacing:normal;color:var(--faint);overflow-wrap:anywhere}
.conflict pre{
  background:var(--panel);border:1px solid var(--line);border-radius:8px;
  padding:12px 14px;font-family:var(--mono);font-size:13px;line-height:1.6;
  white-space:pre-wrap;overflow-wrap:anywhere;max-height:60vh;overflow-y:auto;margin:0;
}
.conflict .cside.mine pre{border-left:3px solid var(--warn)}
.conflict .cside.theirs pre{border-left:3px solid var(--ok)}
.cacts{display:flex;gap:14px;flex-wrap:wrap;align-items:center;margin:14px 0 0}
.cacts form{margin:0}
.cacts button{
  padding:5px 14px;border-radius:6px;border:1px solid var(--line);
  background:var(--panel2);color:var(--ink);font:inherit;cursor:pointer;font-size:13px;
}
.cacts button.force{border-color:var(--warn);color:var(--warn);font-weight:600}
.cacts .back{color:var(--dim);font-size:12.5px}
.wrap{display:grid;grid-template-columns:minmax(0,1fr) 260px;gap:18px;align-items:start}
.blk{margin-top:16px}
.blk h2{margin:0 0 8px;color:var(--dim)}
.blk ul{list-style:none;margin:0;padding:0}
.blk li{padding:3px 0;font-size:13px;overflow-wrap:anywhere}
.empty{color:var(--dim);padding:20px 12px;border:1px dashed var(--line);border-radius:8px}
/* 产物列表：会话列表的紧凑版，右端固定打开与下载。 */
.alist{list-style:none;margin:0;padding:0;border-top:1px solid var(--line)}
.arow{display:flex;flex-direction:column;gap:1px;padding:7px 10px 7px 11px;border-left:3px solid var(--accent);border-bottom:1px solid var(--line);min-width:0}
.arow:hover{background:var(--panel)}
.arow .a1,.arow .a2{display:flex;gap:10px;align-items:baseline;min-width:0}
.arow .aname{color:var(--ink);font-weight:600;font-size:13.5px;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.arow .aname:hover{color:var(--accent)}
.arow .a2{font-size:11.5px;color:var(--dim);overflow-wrap:anywhere}
.arow .ameta{margin-left:auto;font-size:11.5px;color:var(--faint);white-space:nowrap}
.arow .ainfo{flex:1 1 auto;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.arow .adl,.arow .aopen{white-space:nowrap}
.arow .adl{color:var(--dim)}
.unverified{margin:0 0 12px;padding:8px 12px;border:1px dashed var(--line);border-radius:6px;color:var(--dim);font-size:13px}
.rvlist{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:8px}
.rvlist li{background:var(--panel);border:1px solid var(--line);border-left:3px solid var(--line);border-radius:8px;padding:8px 12px;min-width:0}
.rvlist li.open{border-left-color:var(--warn)}
.rvlist li.submitted{border-left-color:var(--accent)}
.rvlist li.addressed{border-left-color:var(--ok)}
.rvlist .rvhead{display:flex;gap:10px;flex-wrap:wrap;align-items:baseline;font-size:12px;color:var(--dim)}
.rvlist .rvhead a{font-size:13px}
.rvlist .rvsub{color:var(--dim);font-size:12px;overflow-wrap:anywhere;margin-top:2px}
.badge{display:inline-block;padding:0 6px;border-radius:4px;font-size:11px;border:1px solid var(--line)}
.badge.open{color:var(--warn);border-color:color-mix(in srgb, var(--warn) 45%, var(--line));background:color-mix(in srgb, var(--warn) 14%, var(--panel))}
.badge.resolved{color:var(--ok);border-color:color-mix(in srgb, var(--ok) 45%, var(--line));background:color-mix(in srgb, var(--ok) 14%, var(--panel))}
.badge.wontfix{color:var(--dim)}
.badge.outdated{color:var(--bad);border-color:color-mix(in srgb, var(--bad) 45%, var(--line));background:color-mix(in srgb, var(--bad) 14%, var(--panel))}
.badge.blocking{color:var(--bad);border-color:color-mix(in srgb, var(--bad) 45%, var(--line))}
.badge.suggested{color:var(--accent);border-color:color-mix(in srgb, var(--accent) 45%, var(--line))}
.badge.nit{color:var(--h1);border-color:color-mix(in srgb, var(--h1) 45%, var(--line))}
.badge.question{color:var(--h2);border-color:color-mix(in srgb, var(--h4) 45%, var(--line))}
.badge.draft{color:var(--dim)}
.badge.submitted{color:var(--accent);border-color:color-mix(in srgb, var(--accent) 45%, var(--line))}
.badge.addressed{color:var(--ok);border-color:color-mix(in srgb, var(--ok) 45%, var(--line))}
.badge.approve{color:var(--ok);border-color:color-mix(in srgb, var(--ok) 45%, var(--line))}
.badge.action{color:var(--warn);border-color:color-mix(in srgb, var(--warn) 45%, var(--line));background:color-mix(in srgb, var(--warn) 14%, var(--panel))}
.badge.note{color:var(--accent);border-color:color-mix(in srgb, var(--accent) 45%, var(--line))}
.badge.read{color:var(--dim)}
.inbox{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:10px}
.inbox li{background:var(--panel);border:1px solid var(--line);border-left:3px solid var(--line);border-radius:8px;padding:10px 12px;min-width:0}
.inbox li.action{border-left-color:var(--warn)}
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
.inbox details.reply textarea{flex:1 1 auto;min-width:0;min-height:3em;background:var(--bg);color:var(--ink);border:1px solid var(--line);border-radius:5px;font:inherit;padding:5px 7px;resize:vertical}
.inbox button{padding:4px 10px;border-radius:5px;border:1px solid var(--line);background:var(--panel2);color:var(--ink);font:inherit;cursor:pointer;font-size:12.5px}
.inbox button:hover{border-color:var(--accent);color:var(--accent)}
.inbox .said{background:var(--panel2);border:1px solid var(--line);border-left:3px solid var(--accent);border-radius:0 5px 5px 0;padding:6px 10px;margin-top:8px;font-size:13px;white-space:pre-wrap;overflow-wrap:anywhere}
.inbox .said .who{color:var(--dim);font-size:11px;display:block;margin-bottom:2px}
.inbox .said .rbody{white-space:pre-wrap;overflow-wrap:anywhere}
.badge.approve{color:var(--ok);border-color:color-mix(in srgb, var(--ok) 45%, var(--line))}
.badge.request_changes{color:var(--bad);border-color:color-mix(in srgb, var(--bad) 45%, var(--line))}
.badge.comment{color:var(--h2);border-color:color-mix(in srgb, var(--h4) 45%, var(--line))}
.diff{border:1px solid var(--line);border-radius:8px;background:var(--panel);margin-bottom:16px;min-width:0;overflow:hidden}
.diff>summary{cursor:pointer;padding:8px 12px;display:flex;gap:10px;flex-wrap:wrap;align-items:baseline;font-size:13px;overflow-wrap:anywhere}
.diff>summary::marker{content:""}
.diff>summary::-webkit-details-marker{display:none}
.diff>summary .fpath{color:var(--accent);overflow-wrap:anywhere}
.diff>summary .stat{margin-left:auto;color:var(--dim);font-size:12px;white-space:nowrap}
.diff>summary .stat .a{color:var(--ok)}
.diff>summary .stat .d{color:var(--bad)}
.diffbody{border-top:1px solid var(--line)}
.hist{float:right;font-size:12px;font-weight:400;color:var(--accent);text-decoration:none;white-space:nowrap}
.hist:hover{text-decoration:underline}
.hlog>summary{cursor:pointer;padding:8px 12px;display:flex;gap:10px;flex-wrap:wrap;align-items:baseline;font-size:13px;overflow-wrap:anywhere}
.hlog>summary::marker{content:""}
.hlog>summary::-webkit-details-marker{display:none}
.hlog>summary .hsub{color:var(--ink);min-width:0;overflow-wrap:anywhere}
.hlog>summary .hwhen{margin-left:auto;color:var(--dim);font-size:12px;white-space:nowrap}
.flines{--cols:max-content max-content max-content minmax(0,1fr) max-content;display:grid;grid-template-columns:var(--cols)}
.hunkhead{grid-column:1/-1;background:var(--panel2);color:var(--dim);padding:4px 10px;font-size:12px;white-space:pre;overflow-x:auto;border-top:1px solid var(--line);border-bottom:1px solid var(--line)}
.lnrep{grid-column:1/-1;min-width:0}
.lnrep>summary::marker{content:""}
.lnrep>summary::-webkit-details-marker{display:none}
.lnrep>summary{display:grid;grid-template-columns:var(--cols);align-items:start;cursor:pointer;list-style:none;min-width:0}
.lnrep>summary:hover>.add{color:var(--accent)}
.no{text-align:right;padding:0 6px;color:var(--dim);font-size:12px;user-select:none;white-space:nowrap;border-right:1px solid var(--line)}
.sg{text-align:center;user-select:none;white-space:nowrap;color:var(--dim);padding:0 4px}
.tx{padding:0 10px;white-space:pre;font-family:var(--mono);overflow-x:auto;scrollbar-width:thin;min-width:0}
.add{padding:0 10px;white-space:nowrap;text-align:right;color:var(--dim);font-size:13px;user-select:none;line-height:1.4}
.l-add .tx{background:color-mix(in srgb, var(--ok) 14%, var(--panel));color:color-mix(in srgb, var(--ok) 45%, var(--ink))}
.l-add .sg{color:var(--ok);background:color-mix(in srgb, var(--ok) 14%, var(--panel))}
.l-del .tx{background:color-mix(in srgb, var(--bad) 14%, var(--panel));color:color-mix(in srgb, var(--bad) 45%, var(--ink))}
.l-del .sg{color:var(--bad);background:color-mix(in srgb, var(--bad) 14%, var(--panel))}
.tl-item.hl,.tl-tools.hl{outline:2px solid var(--accent);outline-offset:2px;border-radius:4px}
.jumpok{margin:0 0 10px;font-size:12.5px;color:var(--ok)}
.jumpok a{color:var(--accent)}
.jumpmiss{margin:0 0 10px;font-size:12.5px;color:var(--warn)}
.cmt{grid-column:1/-1;background:color-mix(in srgb, var(--warn) 10%, var(--panel));border-left:3px solid var(--warn);border-radius:0 6px 6px 0;padding:6px 10px;margin:4px 8px;font-size:13px;min-width:0}
.cmt .cbody{white-space:pre-wrap;overflow-wrap:anywhere;margin-top:4px}
.cmt .chead{display:flex;gap:8px;flex-wrap:wrap;align-items:baseline;font-size:11px;color:var(--dim)}
.cmt .cnote{color:var(--dim);font-size:11px;margin-top:2px}
.cmtform{display:flex;flex-wrap:wrap;gap:8px;align-items:flex-start;background:var(--panel2);border:1px solid var(--line);border-radius:6px;padding:8px 10px;margin:4px 8px 8px}
.cmtform label{display:flex;flex-direction:column;gap:3px;font-size:11px;color:var(--dim);letter-spacing:.06em;min-width:0}
.cmtform select,.cmtform textarea{background:var(--bg);color:var(--ink);border:1px solid var(--line);border-radius:5px;font:inherit;padding:4px 6px;max-width:100%}
.cmtform textarea{width:100%;min-height:3.2em;resize:vertical}
.cmtform .grow{flex:1 1 16em;min-width:0}
.cmtform button,.submitbox button{padding:5px 10px;border-radius:5px;border:1px solid var(--accent);background:var(--accent);color:var(--on-accent);font:inherit;font-weight:600;cursor:pointer}
.submitbox{display:flex;flex-direction:column;gap:10px}
.submitbox .vrow{display:flex;gap:14px;flex-wrap:wrap;align-items:center;font-size:13px}
.submitbox .vrow label{display:flex;gap:6px;align-items:center}
.submitbox textarea{width:100%;min-height:4.5em;background:var(--bg);color:var(--ink);border:1px solid var(--line);border-radius:6px;font:inherit;padding:6px 8px;resize:vertical;max-width:100%}
.submitbox .err{color:var(--bad);font-size:13px}
.login{max-width:360px;margin:60px auto;background:var(--panel);border:1px solid var(--line);border-radius:8px;padding:20px}
.login input{width:100%;padding:8px 10px;border-radius:6px;border:1px solid var(--line);background:var(--panel2);color:var(--ink);font:inherit;margin:8px 0}
.login button{width:100%;padding:8px;border-radius:6px;border:1px solid var(--accent);background:var(--accent);color:var(--on-accent);font:inherit;font-weight:600;cursor:pointer}
.err{color:var(--bad);margin:8px 0 0;font-size:13px}
.themes{display:grid;grid-template-columns:repeat(auto-fill,minmax(200px,1fr));gap:10px;margin:12px 0 0}
.themes button{
  display:flex;flex-direction:column;gap:8px;text-align:left;cursor:pointer;
  padding:10px 12px;border-radius:8px;border:1px solid var(--line);
  background:var(--panel);color:var(--ink);font:inherit;min-width:0;
}
.themes button:hover{border-color:var(--accent)}
.themes button.on{border-color:var(--accent);box-shadow:inset 0 0 0 1px var(--accent)}
.themes .tn{display:flex;gap:8px;align-items:baseline;justify-content:space-between;min-width:0}
.themes .tn b{font-weight:600;overflow-wrap:anywhere}
.themes .tn span{color:var(--faint);font-size:11px;white-space:nowrap}
.themes .chips{display:flex;gap:4px}
.themes .chips i{width:22px;height:14px;border-radius:3px;border:1px solid var(--line);display:block}
@media (max-width:760px){
  .layout{grid-template-columns:minmax(0,1fr);padding:12px}
  .shead{padding-right:14em}
  .shead .sacts{gap:8px}
  .srow .st{display:none}
  .shead .sacts .sraw,.shead .rcmd{font-size:11.5px}
  .hit .hmeta{font-size:10.5px}
  .tl-item{padding:6px 0 6px 10px}
  .wrap,.wiki,.conflict{grid-template-columns:minmax(0,1fr)}
  aside{display:none}
  .wiki .side{display:none}
  .top{padding:8px 12px;gap:8px}
  .top nav{gap:8px;font-size:13px}
  .top .tfoot{flex:1 1 100%;margin-left:0}
  .top .stats{white-space:normal;overflow-wrap:anywhere;font-size:11px}
  h1{font-size:16px}
  .diff>summary{padding:6px 8px}
  .no{padding:0 3px}
  .tx{padding:0 6px}
  .cmt,.cmtform{margin:4px 3px}
}
@media (max-width:520px){
  /* 窄屏放不下就让 nav 横向滚动，绝不断行。上内边距给角标的 -2px 留出不被截断的空间。 */
  .top nav{padding:2px 4px 0 0;overflow-x:auto;scrollbar-width:none}
}
@media (min-width:1080px){
  .shell{grid-template-columns:208px minmax(0,1fr)}
  .sidebar{
    display:flex;flex-direction:column;gap:10px;min-width:0;
    position:sticky;top:0;height:100vh;overflow-y:auto;
    padding:16px 14px;background:var(--panel);border-right:1px solid var(--line);
  }
  .sidebar .brand{font-size:15px;padding:0 2px}
  .sidebar .ssearch{display:flex;flex-direction:column;gap:6px;min-width:0}
  .sidebar .ssearch input{
    width:100%;min-width:0;padding:6px 9px;border-radius:6px;border:1px solid var(--line);
    background:var(--panel2);color:var(--ink);font:inherit;font-size:13px;
  }
  .sidebar .ssearch button{
    padding:5px 10px;border-radius:6px;border:1px solid var(--line);
    background:var(--panel2);color:var(--ink);font:inherit;font-size:13px;cursor:pointer;
  }
  .sidebar .ssearch button:hover{border-color:var(--accent);color:var(--accent)}
  .sidebar .snav{display:flex;flex-direction:column;gap:2px;min-width:0}
  .sidebar .snav a{
    display:block;padding:6px 10px;border-radius:6px;color:var(--dim);
    font-size:13.5px;overflow-wrap:anywhere;
  }
  .sidebar .snav a:hover{background:var(--panel2);color:var(--ink);text-decoration:none}
  .sidebar .snav a.on{
    background:var(--panel2);color:var(--accent);font-weight:600;
    box-shadow:inset 2px 0 0 var(--accent);
  }
  .sidebar .sfoot{
    margin-top:auto;padding-top:12px;border-top:1px solid var(--line);
    display:flex;gap:8px;justify-content:space-between;align-items:center;
    color:var(--faint);font-size:11px;overflow-wrap:anywhere;
  }
  /* 宽屏不再用顶部 pill 导航，导航已在左栏。 */
  .top{display:none}
  .layout{max-width:none;padding:24px;grid-template-columns:minmax(0,1fr) 230px;gap:24px}
  .grid2{grid-template-columns:repeat(2,minmax(0,1fr))}
  /* wiki 索引的两列卡片需要整幅宽度，最近修改挪到列表下方。 */
  .wrap{grid-template-columns:minmax(0,1fr)}
  .wrap .side{display:grid;grid-template-columns:repeat(auto-fit,minmax(240px,1fr));gap:14px}
}
/* wiki 段落批注：块右侧的悬浮加号/角标、块下的新批注表单、页尾线程区。 */
.md [data-a]{position:relative}
.cmark{
  position:absolute;right:-2px;top:2px;width:22px;height:22px;padding:0;
  border-radius:50%;border:1px solid var(--line);background:var(--panel2);color:var(--dim);
  font:600 13px/1 var(--mono);cursor:pointer;opacity:0;transition:opacity .12s;
}
[data-a]:hover>.cmark,.cmark:focus{opacity:1}
.cmark.has{opacity:1;background:var(--accent);border-color:var(--accent);color:var(--bg)}
.cnew{margin:8px 0 12px;padding:10px;border:1px solid var(--accent);border-radius:8px;background:var(--panel2)}
.cnew textarea{width:100%;min-height:64px;font:inherit;padding:6px 8px;border-radius:6px;
  border:1px solid var(--line);background:var(--panel);color:var(--ink)}
.cnewfoot{display:flex;gap:8px;margin-top:6px}
.cthread{padding:10px 0;border-top:1px solid var(--line)}
.cthread.flash{background:var(--panel2)}
.cquote{color:var(--dim);font-style:italic;margin-bottom:6px}
.cquote .corp{font-style:normal;font-size:11px;border:1px solid var(--line);border-radius:4px;padding:0 4px;margin-left:6px}
.citem{padding:6px 0 6px 10px;border-left:2px solid var(--accent)}
.citem.done{border-left-color:var(--dim);opacity:.65}
.creply{margin:6px 0 0 14px;padding-left:8px;border-left:1px dashed var(--line)}
.chead{display:flex;gap:10px;align-items:baseline;font-size:12px}
.chead .cauthor{font-weight:600;color:var(--ink)}
.chead .ctag{color:var(--ok);border:1px solid var(--ok);border-radius:4px;padding:0 4px}
.cbody{margin:2px 0 4px;overflow-wrap:anywhere}
.cact{display:flex;gap:10px;align-items:flex-start;flex-wrap:wrap}
.creplybox textarea{min-height:48px;width:100%;font:inherit;padding:4px 6px;border-radius:6px;
  border:1px solid var(--line);background:var(--panel);color:var(--ink)}
/* 闸门：顶部三个决定按钮与附言输入框、已决的只读区块，以及五种状态的徽章色。 */
.gateact form{display:flex;flex-direction:column;gap:8px}
.gateact textarea{width:100%;min-height:3.6em;font:inherit;padding:6px 8px;border-radius:6px;
  border:1px solid var(--line);background:var(--bg);color:var(--ink);resize:vertical}
.gateact .gbtns{display:flex;gap:10px;flex-wrap:wrap;align-items:center}
.gateact .gbtns button{padding:5px 14px;border-radius:6px;border:1px solid var(--line);
  background:var(--panel2);color:var(--ink);font:inherit;font-weight:600;cursor:pointer;font-size:13px}
.gateact .gbtns button:hover{border-color:var(--accent);color:var(--accent)}
.gateact .gbtns button.del:hover{border-color:var(--bad);color:var(--bad)}
.gateact .gbtns .n{margin-left:auto;font-size:12px}
.gatedone .cbody{white-space:pre-wrap;margin:10px 0 0}
.badge.pending{color:var(--warn);border-color:color-mix(in srgb, var(--warn) 45%, var(--line));background:color-mix(in srgb, var(--warn) 14%, var(--panel))}
.badge.approved{color:var(--ok);border-color:color-mix(in srgb, var(--ok) 45%, var(--line))}
.badge.annotated{color:var(--accent);border-color:color-mix(in srgb, var(--accent) 45%, var(--line))}
.badge.dismissed{color:var(--bad);border-color:color-mix(in srgb, var(--bad) 45%, var(--line))}
.badge.expired{color:var(--dim)}
.tag.pending{color:var(--warn);border-color:color-mix(in srgb, var(--warn) 45%, var(--line))}
.rvlist li.pending{border-left-color:var(--warn)}
.rvlist li.approved{border-left-color:var(--ok)}
.rvlist li.annotated{border-left-color:var(--accent)}
.rvlist li.dismissed{border-left-color:var(--bad)}
`

// shellTmpl 是所有页面共用的外框：宽屏左栏导航、窄屏顶栏、内容区与页脚。
const shellTmpl = `<!DOCTYPE html>
<html lang="zh" data-theme="{{.Theme}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · weave</title>
<style>{{.CSS}}</style>
</head>
<body>
<div class="shell">
<nav class="sidebar" aria-label="主导航">
  <a class="brand" href="/">weave</a>
  <form class="ssearch" method="get" action="/search">
    <input type="search" name="q" placeholder="搜索全部会话" value="{{.Query}}" aria-label="搜索">
    <button type="submit">搜索</button>
  </form>
  <div class="snav">
{{range .Nav}}    <a{{if .On}} class="on"{{end}} href="{{.Href}}">{{.Label}}{{with .Badge}}<span class="badge">{{.}}</span>{{end}}</a>
{{end}}  </div>
  <div class="sfoot"><a class="theme-dot" href="/settings" title="主题" aria-label="主题"></a><span>{{.Totals}}</span></div>
</nav>
<div class="col">
<header class="top">
  <a class="brand" href="/">weave</a>
  <form class="search" method="get" action="/search">
    <input type="search" name="q" placeholder="搜索全部会话" value="{{.Query}}" aria-label="搜索">
    <button type="submit">搜索</button>
  </form>
  <nav>
{{range .Nav}}    <a{{if .On}} class="on"{{end}} href="{{.Href}}">{{.Label}}{{with .Badge}}<span class="badge">{{.}}</span>{{end}}</a>
{{end}}  </nav>
  <div class="tfoot"><a class="theme-dot" href="/settings" title="主题" aria-label="主题"></a><span class="stats">{{.Stats}}</span></div>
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
</div>
</div>
</body>
</html>
`

// timelineTmpl 是仪表盘正文：统计条 + 窗口档位 + 两列卡片流。
const timelineTmpl = `{{define "body"}}
<h1>{{.Label}}</h1>
<div class="statbar">
  <div class="stat"><div class="sl">今日会话</div><div class="sv">{{.Cards.Sessions}}</div><div class="sn">{{.Cards.SessNote}}</div></div>
  <div class="stat"><div class="sl">今日事件</div><div class="sv">{{.Cards.Events}}</div><div class="sn">{{.Cards.EvNote}}</div></div>
  <div class="stat"><div class="sl">活跃 harness</div><div class="sv">{{.Cards.Harness}}</div><div class="sn">{{.Cards.HarNames}} · {{.Cards.HarNote}}</div></div>
  <div class="stat"><div class="sl">wiki</div><div class="sv">{{.Cards.Wiki}}</div><div class="sn">{{.Cards.WikiNote}}</div></div>
</div>
<div class="switch">
{{range .Switch}}  <a{{if .Active}} class="on"{{end}} href="{{.Href}}">{{.Label}}</a>
{{end}}</div>
{{range .Groups}}<section class="grp">
  <h3>{{.Label}}</h3>
  <div class="grid2">
{{range .Items}}    <div class="sess card{{.Bar}}">
      <div class="chead"><span class="ct">{{.T}}</span><span class="cname"><a href="/s/{{.ID}}">{{.Title}}</a></span><span class="cbadge">{{.Harness}} · {{.NMsg}} 条</span></div>
      <div class="cbody">{{.Body}}</div>
      <div class="cfoot"><span class="cmeta">{{.Machine}} · {{with .Model}}{{.}}{{else}}—{{end}} · {{.Dur}}{{if .NAttach}} · 📎{{.NAttach}}{{end}}</span><a class="copen" href="/s/{{.ID}}">打开 →</a></div>
    </div>
{{end}}  </div>
</section>
{{else}}<p class="empty">这个窗口没有活动。</p>
{{end}}
{{if .Truncated}}<p class="empty">条目已达单次渲染上限，只显示最近的部分；用 <a href="/sessions">会话列表</a> 翻页看全部。</p>
{{end}}
{{end}}`

// sessionsTmpl 是会话列表的正文：每行两行字，标题走票号改写。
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
<ul class="slist">
{{range .Rows}}  <li class="srow{{.Bar}}">
    <div class="s1"><span class="st">{{.T}}</span><a class="sname" href="/s/{{.ID}}">{{.Title}}</a><span class="smeta">{{.Harness}} · {{.NMsg}} 条</span></div>
    <div class="s2"><span class="sbody">{{.Body}}</span><span class="smeta">{{with .Model}}{{.}}{{else}}—{{end}} · {{.Dur}}</span></div>
  </li>
{{else}}  <li class="empty">没有符合条件的会话。</li>
{{end}}</ul>
<div class="pager">
{{if .Prev}}  <a href="{{.Prev}}">← 上一页</a>{{else}}  <span class="muted">← 上一页</span>{{end}}
  <span class="muted">offset {{.Offset}}</span>
{{if .Next}}  <a href="{{.Next}}">下一页 →</a>{{else}}  <span class="muted">下一页 →</span>{{end}}
</div>
{{end}}`

// segTmpl 递归渲染消息正文的段：折起来的段展开后仍是同一种段。
const segTmpl = `{{define "segs"}}{{range .}}{{if .Fold}}    <details class="tl-more"><summary>{{.Label}}</summary>
{{if .Sub}}{{template "segs" .Sub}}{{else}}    <pre{{if .Code}} class="code"{{end}}>{{.Text}}</pre>
{{end}}    </details>
{{else}}    <pre{{if .Code}} class="code"{{end}}>{{.Text}}</pre>
{{end}}{{end}}{{end}}`

// sessionTmpl 是会话详情的正文：一行元信息 + transcript 消息流 + 分页。
const sessionTmpl = `{{define "body"}}
<div class="narrow">
<header class="shead">
  <h1 title="{{.S.Title}}">{{.Head}}</h1>
  <div class="sacts">{{if .Resume.Supported}}<button type="button" class="rcmd" data-copy="{{.Resume.Command}}" title="{{.Resume.Command}}">复制续接命令</button>{{else if .Resume.Reason}}<span class="rno">不可续</span>{{end}}{{with .SrcHref}}<a class="sraw" href="{{.}}">打开原始文件 →</a>{{end}}</div>
  <p class="smeta">{{range $i, $m := .Meta}}{{if $i}} · {{end}}{{$m}}{{end}}</p>
{{with .Resume.Reason}}  <p class="rhint">{{.}}</p>
{{end}}</header>
{{with .Artifacts}}<section class="blk box" id="artifacts">
  <h2>产出物 · {{len .}}</h2>
  <ul>
{{range .}}    <li><a href="/a/{{.ID}}">📄 {{.Name}}</a> · {{.Size}} · {{with .Title}}{{.}} · {{end}}<a href="/a/{{.ID}}">打开</a> · <a href="/a/{{.ID}}?download=1">下载</a></li>
{{end}}  </ul>
  <p class="shint">挂新的产出物：<code>weave artifact put … --session {{$.S.ID}}</code></p>
</section>
{{end}}
{{with .Summary}}<p class="slead">{{.}}</p>
{{end}}<p class="sspan">{{.Span}}</p>
{{if .Jump.Seq}}{{if .Jump.Found}}<p class="jumpok">已定位到 sources 引用的 <a href="#e{{.Jump.Seq}}">#{{.Jump.Seq}}</a>。</p>
{{else}}<p class="jumpmiss">该消息已不在会话中（引用的 #{{.Jump.Seq}} 找不到），下面是它附近的内容。</p>
{{end}}{{end}}
{{if .Links.Older}}<p class="tl-older"><a href="{{.Links.Older}}" rel="prev">↑ 加载更早的 {{.Per}} 条</a></p>
{{end}}<div class="tl">
{{range .Blocks}}{{if .Group}}  <details class="tl-tools{{if .Jump}} hl{{end}}"{{if .Jump}} id="e{{.Seq}}"{{end}}>
    <summary><span class="tt-mark">▸</span><span class="tt-n">{{.N}} 次工具</span><span class="tt-sep">·</span><span class="tt-names">{{.Names}}</span><span class="tt-sep">·</span><span class="tt-lines">共 {{.Lines}} 行</span>{{with .T}}<span class="tt-t">{{.}}</span>{{end}}</summary>
{{range .Items}}    <div class="ti"><span class="ti-seq">#{{.Seq}}</span><span class="ti-name">{{.Name}}</span><span class="ti-sep">·</span><span class="ti-lines">{{.Lines}} 行</span><span class="ti-sep">·</span><span class="ti-head">{{.Head}}</span></div>
{{end}}  </details>
{{else}}  <article class="tl-item {{.Role}}{{if .Jump}} hl{{end}}" id="e{{.Seq}}">
    <div class="tl-h"><span class="tl-role">{{.Label}}</span>{{with .T}}<span class="tl-t">{{.}}</span>{{end}}<span class="tl-seq">#{{.Seq}}</span></div>
{{template "segs" .Segs}}  </article>
{{end}}{{else}}  <p class="empty">这个会话没有消息。</p>
{{end}}</div>
<div class="pager">
{{if .Links.Older}}  <a href="{{.Links.Older}}" rel="prev">← 加载更早的 {{.Per}} 条</a>{{else}}  <span class="muted">← 加载更早</span>{{end}}
  <span class="muted">{{if .Links.First}}<a href="{{.Links.First}}">最早</a> · {{end}}{{if .Links.Last}}<a href="{{.Links.Last}}">最新</a>{{end}}</span>
{{if .Links.Newer}}  <a href="{{.Links.Newer}}" rel="next">加载更新 →</a>{{else}}  <span class="muted">加载更新 →</span>{{end}}
</div>
</div>
{{if .Resume.Supported}}<script>
// 只复制不执行：命令得在会话所在那台机器上跑，点一下只是把它放进剪贴板。
// 事件委托挂在 [data-copy] 上，不写内联 onclick，模板以后套 CSP 也不用改这里。
(function(){
  Array.prototype.forEach.call(document.querySelectorAll('[data-copy]'),function(b){
    var label=b.textContent;
    b.addEventListener('click',function(){
      navigator.clipboard.writeText(b.getAttribute('data-copy')).then(function(){
        b.textContent='已复制';
        setTimeout(function(){b.textContent=label;},1500);
      });
    });
  });
})();
</script>
{{end}}{{end}}`

// searchTmpl 是搜索结果的正文。
const searchTmpl = `{{define "body"}}
<div class="narrow">
<h1>搜索{{with .Query}} <span class="n">「{{.}}」</span>{{end}}</h1>
<form class="filters" method="get" action="/search">
  <label>关键词<input name="q" value="{{.Query}}" size="16"></label>
  <label>machine<input name="machine" value="{{.Machine}}" size="10"></label>
  <label>harness<input name="harness" value="{{.Harness}}" size="8"></label>
  <button type="submit">搜索</button>
</form>
{{if .Searched}}{{if .Total}}<p class="muted">共 {{.Total}} 条命中</p>{{end}}{{end}}
{{if .Hits}}<section class="grp">
<h3>会话</h3>
<ul class="hits">
{{range .Hits}}  <li class="hit">
    <div class="h1l"><a class="ref" href="/s/{{.ID}}">{{.Ref}}</a><span class="hit-title">{{.Title}}</span><span class="hmeta">{{.TS}} · {{.Machine}} · {{.Harness}}</span></div>
    <div class="snip">{{.Snippet}}</div>
    <div class="hsrc">{{.SrcPath}}:{{.Line}}</div>
  </li>
{{end}}</ul>
</section>{{end}}
{{if .WikiHits}}<section class="grp">
<h3>wiki</h3>
<ul class="hits">
{{range .WikiHits}}  <li class="hit">
    <div class="h1l"><a class="ref" href="/wiki/{{.Path}}{{if .Anchor}}#a-{{.Anchor}}{{end}}">{{.Path}}</a><span class="hit-title">{{.Title}}</span></div>
    <div class="snip">{{.Snippet}}</div>
  </li>
{{end}}</ul>
</section>{{end}}
{{if .ArtHits}}<section class="grp">
<h3>产物</h3>
<ul class="hits">
{{range .ArtHits}}  <li class="hit">
    <div class="h1l"><a class="ref" href="/a/{{.ID}}">{{.ID}}</a><a class="hit-title" href="/a/{{.ID}}">{{.Name}}</a><span class="hmeta">{{.Mime}} · {{.Size}}</span></div>
{{with .Title}}    <div class="snip">{{.}}</div>
{{end}}  </li>
{{end}}</ul>
</section>{{end}}
{{if .Searched}}{{if not .Hits}}{{if not .WikiHits}}{{if not .ArtHits}}<p class="empty">没有命中。</p>{{end}}{{end}}{{end}}{{end}}
{{if not .Searched}}<p class="empty">输入关键词开始搜索。</p>{{end}}
<div class="pager">
{{if .Prev}}  <a href="{{.Prev}}">← 上一页</a>{{else}}  <span class="muted">← 上一页</span>{{end}}
  <span class="muted">offset {{.Offset}}</span>
{{if .Next}}  <a href="{{.Next}}">下一页 →</a>{{else}}  <span class="muted">下一页 →</span>{{end}}
</div>
</div>
{{end}}`

// wikiIndexTmpl 是 /wiki 的正文：按目录分组的页面树 + 最近修改。
// ?status=draft 时只列待确认的页面，每条卡片带发布与删除两个按钮。
const wikiIndexTmpl = `{{define "body"}}
<div class="wrap">
<div>
{{if .DraftsOnly}}<h1>待确认 <span class="n">· {{.Drafts}}</span> <a class="n" href="/wiki">全部页面</a></h1>
{{with .Warn}}<p class="warnbar">{{.}}</p>
{{end}}{{else}}<h1>wiki <span class="n">共 {{.Total}} 页</span>{{if .Drafts}} · <a href="/wiki?status=draft">待确认 · {{.Drafts}}</a>{{end}}</h1>
{{end}}{{range .Groups}}<section class="grp">
  <h3>{{.Dir}}</h3>
  <div class="grid2">
{{range .Pages}}    <div class="sess card">
      <div class="chead"><span class="ct">{{.Updated}}</span><span class="cname"><a href="/wiki/{{.Path}}">{{.Title}}</a>{{if .Draft}} <span class="tag draft">未验证</span>{{end}}</span></div>
      <div class="cbody">{{.Path}}</div>
      <div class="cfoot"><span class="copen">{{if and $.DraftsOnly .Draft}}待确认 · {{end}}{{.Status}}</span></div>
{{if and $.DraftsOnly .Draft}}      <div class="wact">
        <form method="post" action="/wiki/{{.Path}}/publish" data-confirm="发布后这一页会从待确认列表里消失，继续？"><input type="hidden" name="csrf" value="{{$.CSRF}}"><button type="submit">发布</button></form>
        <form method="post" action="/wiki/{{.Path}}/delete" data-confirm="删除后文件与内容会从 wiki 仓库里移除，继续？"><input type="hidden" name="csrf" value="{{$.CSRF}}"><button type="submit" class="del">删除</button></form>
      </div>
{{end}}    </div>
{{end}}  </div>
</section>
{{else}}{{if .DraftsOnly}}<p class="empty">没有待确认的页面。agent 写下的无来源页会出现在这里。</p>{{else}}<p class="empty">wiki 还是空的。用 <code>weave wiki write</code> 写第一页。</p>{{end}}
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
<script nonce="{{$.Nonce}}">
// 发布与删除都不可撤销，提交前过一次确认。
Array.prototype.forEach.call(document.querySelectorAll('[data-confirm]'),function(f){
  f.addEventListener('submit',function(ev){if(!confirm(f.getAttribute('data-confirm'))){ev.preventDefault();}});
});
</script>
{{end}}`

// wikiPageTmpl 是 /wiki/{path} 的正文：渲染后的 markdown + 被引用 + sources + 批注。
const wikiPageTmpl = `{{define "body"}}
<div class="wiki"{{if .LoggedIn}} data-comment-url="{{.CommentURL}}" data-csrf="{{.CSRF}}" data-marks="{{.MarksJSON}}"{{end}}>
<div>
<div class="whead">
<h1>{{.Title}}</h1>
{{if .LoggedIn}}<div class="pacts"><a href="{{.PageURL}}/edit">编辑</a>{{if .Draft}}<form method="post" action="{{.PageURL}}/publish" data-confirm="发布后这一页会从待确认列表里消失，继续？"><input type="hidden" name="csrf" value="{{.CSRF}}"><button type="submit">发布</button></form>{{end}}{{if not .Draft}}{{if not .ConfirmedAt}}<form method="post" action="{{.PageURL}}/confirm" data-confirm="确认后表示你已经核对过这一页的结论，继续？"><input type="hidden" name="csrf" value="{{.CSRF}}"><button type="submit">确认结论</button></form>{{end}}{{end}}<form method="post" action="{{.PageURL}}/delete" data-confirm="删除后文件与内容会从 wiki 仓库里移除，继续？"><input type="hidden" name="csrf" value="{{.CSRF}}"><button type="submit" class="del">删除</button></form>{{with .HistoryURL}}<a class="hist" href="{{.}}">历史 →</a>{{end}}</div>{{else}}{{with .HistoryURL}}<div class="pacts"><a class="hist" href="{{.}}">历史 →</a></div>{{end}}{{end}}
</div>
<p class="muted"><span class="tag {{if .Draft}}draft{{else}}p{{end}}">{{.Status}}</span>{{if .Unconfirmed}}<span class="tag draft">未确认</span>{{end}}{{.Path}}{{if .UpdatedBy}} · 最后一次由 {{.UpdatedBy}} 修改于 {{.Updated}}{{end}}{{if .ConfirmedAt}} · 已由 {{.ConfirmedBy}} 于 {{.ConfirmedAt}} 确认{{end}}</p>
{{if .Draft}}<p class="unverified">此页未标注来源，结论未经对话验证。</p>{{end}}
{{with .DriftWarn}}<p class="unverified">来源已漂移：{{.}}。这一页的结论可能已经不对，需要对照原文重新核一遍。</p>{{end}}
<article class="box md">{{.Body}}</article>
{{if .LoggedIn}}<script nonce="{{.Nonce}}">
(function(){
  var root=document.querySelector('.wiki');
  var url=root.getAttribute('data-comment-url');
  var csrf=root.getAttribute('data-csrf');
  var marks=JSON.parse(root.getAttribute('data-marks')||'{}');
  // 每个带锚点的块：右侧挂一个加号，有未解决批注时换成数字角标。
  Array.prototype.forEach.call(document.querySelectorAll('article.md [data-a]'),function(el){
    var a=el.getAttribute('data-a');
    var n=marks[a]||0;
    var btn=document.createElement('button');
    btn.type='button';
    btn.className='cmark'+(n?' has':'');
    btn.textContent=n?String(n):'+';
    btn.title=n?'查看 '+n+' 条未解决批注':'给这一段加批注';
    if(n){btn.addEventListener('click',function(){location.hash='a-'+a;});el.appendChild(btn);return;}
    var box=null;
    btn.addEventListener('click',function(){
      if(box){box.parentNode.removeChild(box);box=null;return;}
      box=document.createElement('form');
      box.className='cnew';
      box.method='post';
      box.action=url;
      box.innerHTML='<input type="hidden" name="csrf"><input type="hidden" name="anchor"><input type="hidden" name="quote">'+
        '<textarea name="body" required placeholder="这一段的批注"></textarea>'+
        '<span class="cnewfoot"><button type="submit">提交批注</button><button type="button" class="cx">取消</button></span>';
      box.querySelector('[name=csrf]').value=csrf;
      box.querySelector('[name=anchor]').value=a;
      box.querySelector('[name=quote]').value=(el.textContent||'').slice(0,80);
      box.querySelector('.cx').addEventListener('click',function(){box.parentNode.removeChild(box);box=null;});
      el.parentNode.insertBefore(box,el.nextSibling);
      box.querySelector('textarea').focus();
    });
    el.appendChild(btn);
  });
  // 从页面别处跳回来时把目标线程高亮一下。
  function flash(){
    var t=document.querySelector(location.hash?location.hash.replace(/([^A-Za-z0-9_-])/g,'\\$1'):'');
    if(t){t.classList.add('flash');}
  }
  window.addEventListener('hashchange',flash);flash();
})();
</script>{{end}}
<section class="blk box" id="comments">
  <h2>批注 · {{.CommentOpen}}</h2>
{{range $th := .Comments}}  <div class="cthread" id="a-{{$th.Anchor}}">
    <div class="cquote">「{{$th.Quote}}」 <span class="n">anchor:{{$th.Short}}</span>{{if $th.Orphan}} <span class="corp">段落已改动，靠引用文字对齐</span>{{end}}</div>
{{range $th.Items}}    <div class="citem{{if .Resolved}} done{{end}}" id="c{{.ID}}">
      <div class="chead"><span class="cauthor">{{.Author}}</span><span class="n">{{.When}}</span>{{if .Resolved}}<span class="ctag">已解决</span>{{end}}</div>
      <div class="cbody">{{.Body}}</div>
{{range .Replies}}      <div class="creply" id="c{{.ID}}"><div class="chead"><span class="cauthor">{{.Author}}</span><span class="n">{{.When}}</span></div><div class="cbody">{{.Body}}</div></div>
{{end}}{{if and $.LoggedIn (not .Resolved)}}      <div class="cact">
        <details class="creplybox"><summary>回复</summary>
          <form method="post" action="{{$.CommentURL}}">
            <input type="hidden" name="csrf" value="{{$.CSRF}}">
            <input type="hidden" name="anchor" value="{{$th.Anchor}}">
            <input type="hidden" name="quote" value="{{$th.Quote}}">
            <input type="hidden" name="parent" value="{{.ID}}">
            <textarea name="body" required placeholder="回一句"></textarea>
            <button type="submit">发送</button>
          </form>
        </details>
        <form method="post" action="{{$.PageURL}}/resolve">
          <input type="hidden" name="csrf" value="{{$.CSRF}}">
          <input type="hidden" name="anchor" value="{{$th.Anchor}}">
          <input type="hidden" name="id" value="{{.ID}}">
          <button type="submit">标记已解决</button>
        </form>
      </div>
{{end}}    </div>
{{end}}  </div>
{{else}}  <p class="empty">这一页还没有批注。选中段落右侧的加号可以留一条。</p>
{{end}}</section>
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
{{range .}}    <li>{{if .HasTarget}}<a href="{{.Href}}">{{.Ref}}</a>{{else}}{{.Ref}}{{end}}{{if .Broken}} <span class="n">broken-source</span>{{end}}{{if .Drifted}} <span class="n">fingerprint-mismatch 来源内容已变</span>{{end}}{{if .Weak}} <span class="n">未绑定内容指纹，可能已漂移</span>{{end}}</li>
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

// wikiEditTmpl 是 /wiki/{path}/edit 的正文：一块原样正文的 textarea + 隐藏的 base_hash。
const wikiEditTmpl = `{{define "body"}}
<div class="narrow editpage">
<div class="whead">
<h1>编辑 {{.Title}}</h1>
</div>
<p class="ehint">{{.Path}} · <span class="tag {{if .Draft}}draft{{else}}p{{end}}">{{.Status}}</span>保存后直接生效，冲突时会先把两个版本摆出来给你选。</p>
{{with .Notice}}<p class="enotice">{{.}}</p>{{end}}
<form method="post" action="{{.EditURL}}">
  <input type="hidden" name="csrf" value="{{.CSRF}}">
  <input type="hidden" name="base_hash" value="{{.Hash}}">
  <textarea name="body" spellcheck="false" autofocus>{{.Body}}</textarea>
  <div class="ebar">
    <button type="submit">保存</button>
    <a class="back" href="{{.PageURL}}">放弃并回到页面</a>
    <span class="n">base_hash {{.Hash}}</span>
  </div>
</form>
<form method="post" action="{{.PageURL}}/rename">
  <input type="hidden" name="csrf" value="{{.CSRF}}">
  <div class="ebar">
    <input type="text" name="new_path" value="{{.NewPath}}" spellcheck="false" aria-label="新路径">
    <button type="submit" data-confirm="改名会改写全库指向这一页的链接，继续？">改名 / 移动</button>
    <span class="n">旧路径默认留一个跳转页</span>
  </div>
</form>
</div>
{{end}}`

// wikiConflictTmpl 是 409 页的正文：两栏各摆一版正文，下方覆盖或放弃。
const wikiConflictTmpl = `{{define "body"}}
<div class="narrow">
<h1>这篇在你编辑期间被改过了</h1>
<p class="muted">{{.Path}} 的磁盘内容已与打开编辑页时不同{{if .ChangedBy}}（最后一次由 {{.ChangedBy}} 修改）{{end}}。左右两栏各是一份完整正文，选一份留下。</p>
<div class="conflict">
  <div class="cside mine">
    <h2>你的版本</h2>
    <pre>{{.Mine}}</pre>
  </div>
  <div class="cside theirs">
    <h2>当前磁盘版本<span class="chash">{{.CurrentHash}}</span></h2>
    <pre>{{.Theirs}}</pre>
  </div>
</div>
<div class="cacts">
  <form method="post" action="{{.EditURL}}">
    <input type="hidden" name="csrf" value="{{.CSRF}}">
    <input type="hidden" name="force" value="1">
    <textarea name="body" hidden>{{.Mine}}</textarea>
    <button type="submit" class="force" data-confirm="覆盖会把磁盘上的当前版本整体替掉，继续？">用我的覆盖</button>
  </form>
  <a class="back" href="{{.PageURL}}">放弃，回到页面</a>
  <a class="back" href="{{.EditURL}}">重新编辑（载入最新版本）</a>
</div>
<script nonce="{{.Nonce}}">
// 覆盖会整体替掉磁盘上的当前版本，提交前过一次确认。
Array.prototype.forEach.call(document.querySelectorAll('[data-confirm]'),function(f){
  f.addEventListener('submit',function(ev){if(!confirm(f.getAttribute('data-confirm'))){ev.preventDefault();}});
});
</script>
</div>
{{end}}`

// wikiHistoryTmpl 是 /wiki/{path}/history 的正文：commit 列表，点开渲染该 commit 对本文件的 diff。
const wikiHistoryTmpl = `{{define "body"}}
<div class="narrow">
<h1>{{.Title}} <span class="n">历史 · {{.Total}} 次提交</span></h1>
<p class="muted"><a href="/wiki/{{.Path}}">← 回到 {{.Path}}</a></p>
{{range .Commits}}<details class="diff hlog">
  <summary>
    <span class="ref">{{.Short}}</span>
    <span class="hsub">{{.Subject}}</span>
    <span class="stat"><span class="a">+{{.Add}}</span> <span class="d">−{{.Del}}</span></span>
    <span>{{.Author}}</span>
    <span class="hwhen">{{.When}}</span>
  </summary>
  <div class="diffbody">
{{if .Empty}}    <p class="empty" style="margin:8px">这个 commit 对该文件没有内容行（重命名或权限变更）。</p>
{{else}}    <div class="flines">
{{range .Diff}}{{range .Hunks}}      <div class="hunkhead">{{.Header}}</div>
{{range .Lines}}      <div class="lnrep {{.Class}}">
        <span class="no">{{if .Old}}{{.Old}}</span>{{end}}
        <span class="no">{{if .New}}{{.New}}</span>{{end}}
        <span class="sg">{{.Sign}}</span>
        <span class="tx">{{.Text}}</span>
      </div>
{{end}}{{end}}{{end}}    </div>
{{end}}  </div>
</details>
{{else}}<p class="empty">这个文件还没有提交记录。</p>
{{end}}</div>
{{end}}`

// reviewsTmpl 是 /reviews 的正文。
const reviewsTmpl = `{{define "body"}}
<h1>review <span class="n">共 {{.Total}} 条</span></h1>
{{if .Rows}}<ul class="rvlist">
{{range .Rows}}  <li class="{{.Status}} card">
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
<div class="narrow">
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
{{if .Error}}<p class="empty err" style="color:var(--bad)">{{.Error}}</p>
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
          <input type="hidden" name="csrf" value="{{$.CSRF}}">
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
    <input type="hidden" name="csrf" value="{{.CSRF}}">
    <div class="vrow">
{{range .Verdicts}}      <label><input type="radio" name="verdict" value="{{.Value}}"{{if eq .Value "comment"}} checked{{end}}> {{.Label}}</label>
{{end}}    </div>
    <textarea name="summary" placeholder="总体意见（可选）"></textarea>
    <div><button type="submit">提交 review</button></div>
  </form>
</section>
{{end}}</div>
{{end}}`

// inboxTmpl 是 /inbox 的正文：「需要你」置顶，「通知」其次，已读折叠在页尾。
const inboxTmpl = `{{define "body"}}
<h1>inbox</h1>
{{if .Error}}<p class="empty err" style="color:var(--bad)">{{.Error}}</p>
{{end}}<h2>需要你 · {{len .Action}}</h2>
{{if .Action}}<ul class="inbox">
{{range .Action}}  <li class="action card">
    <div class="ihead"><span class="sender">{{.Sender}}</span><span class="when">{{.When}}</span><span class="badge action">{{.Kind}}</span></div>
    <div class="ibody">{{.Body}}</div>
{{if .RefPage}}    <div class="iref"><a href="/wiki/{{.RefPage}}">wiki · {{.RefPage}}</a></div>
{{end}}{{if .RefSession}}    <div class="iref"><a href="/s/{{.RefSession}}">会话 #{{.RefSession}}</a></div>
{{end}}    <div class="ifoot">
      <details class="reply"><summary>回复</summary>
        <form method="post" action="/inbox/{{.ID}}/reply"><input type="hidden" name="csrf" value="{{$.CSRF}}"><textarea name="reply" required placeholder="回一句"></textarea><button type="submit">发送</button></form>
      </details>
      <form method="post" action="/inbox/{{.ID}}/read"><input type="hidden" name="csrf" value="{{$.CSRF}}"><button type="submit">已读</button></form>
    </div>
  </li>
{{end}}</ul>
{{else}}<p class="empty">没有等你处理的事。agent 发出需要你动手的请求时会出现在这里。</p>
{{end}}
<h2>通知 · {{len .Note}}</h2>
{{if .Note}}<ul class="inbox">
{{range .Note}}  <li class="note card">
    <div class="ihead"><span class="sender">{{.Sender}}</span><span class="when">{{.When}}</span><span class="badge note">{{.Kind}}</span></div>
    <div class="ibody">{{.Body}}</div>
{{if .RefPage}}    <div class="iref"><a href="/wiki/{{.RefPage}}">wiki · {{.RefPage}}</a></div>
{{end}}{{if .RefSession}}    <div class="iref"><a href="/s/{{.RefSession}}">会话 #{{.RefSession}}</a></div>
{{end}}    <div class="ifoot">
      <details class="reply"><summary>回复</summary>
        <form method="post" action="/inbox/{{.ID}}/reply"><input type="hidden" name="csrf" value="{{$.CSRF}}"><textarea name="reply" required placeholder="回一句"></textarea><button type="submit">发送</button></form>
      </details>
      <form method="post" action="/inbox/{{.ID}}/read"><input type="hidden" name="csrf" value="{{$.CSRF}}"><button type="submit">已读</button></form>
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
<html lang="zh" data-theme="{{.Theme}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>登录 · weave</title>
<style>{{.CSS}}</style>
</head>
<body>
<form class="login" method="post" action="/login">
  <h1>weave</h1>
  <p class="muted">输入 serve 的 token。</p>
  <input type="hidden" name="csrf" value="{{.CSRF}}">
  <input type="password" name="token" placeholder="token" autofocus aria-label="token">
  <input type="hidden" name="next" value="{{.Next}}">
  <button type="submit">进入</button>
{{with .Error}}  <p class="err">{{.}}</p>
{{end}}</form>
<footer>{{.Totals}}</footer>
</body>
</html>
`

// settingsTmpl 是主题设置页的正文：9 个选项，每个一块色卡预览。
const settingsTmpl = `{{define "body"}}
<h1>主题</h1>
<form class="themes" method="post" action="/settings/theme">
<input type="hidden" name="csrf" value="{{.CSRF}}">
{{range .Options}}  <button type="submit" name="theme" value="{{.Name}}" data-theme-opt="{{.Name}}"{{if .Active}} class="on"{{end}}>
    <span class="tn"><b>{{.Label}}</b><span>{{.Meta}}</span></span>
    <span class="chips"><i style="background:{{.Bg}}"></i><i style="background:{{.Panel}}"></i><i style="background:{{.Accent}}"></i><i style="background:{{.Ink}}"></i></span>
  </button>
{{end}}</form>
<p class="muted">选择后立即生效，写入 cookie 保存 30 天。“自动”跟随系统的深色/浅色偏好。</p>
{{end}}`

// artifactsTmpl 是 /artifacts 的正文：全部产物的列表。
const artifactsTmpl = `{{define "body"}}
<h1>产物 <span class="n">共 {{.Total}} 个</span>{{with .Name}} <span class="n">{{.}}</span>{{end}}</h1>
<p class="muted">agent 产出过的文件都收在这里。带脚本的 HTML / SVG 在沙箱里打开，拿不到登录态。</p>
<ul class="alist">
{{range .Rows}}  <li class="arow">
    <div class="a1"><a class="aname" href="/a/{{.ID}}">📄 {{.Name}}</a><span class="ameta">{{.Mime}} · {{.Size}}</span></div>
    <div class="a2"><span class="ainfo">{{with .Title}}{{.}} · {{end}}{{.When}}{{with .By}} · {{.}}{{end}}{{if .SID}} · <a href="/s/{{.SID}}">会话 #{{.SID}}</a>{{end}}</span><a class="adl" href="/a/{{.ID}}?download=1">下载</a><a class="aopen" href="/a/{{.ID}}">打开 →</a></div>
  </li>
{{else}}  <li class="empty">还没有产物。用 <code>weave artifact put ./report.html</code> 传一个。</li>
{{end}}</ul>
{{end}}`

// errTmpl 是 404/500 页面的正文。
const errTmpl = `{{define "body"}}
<h1>{{.Title}}</h1>
<p class="empty">{{.Message}}</p>
<p><a href="/">回到时间线</a></p>
{{end}}`

// hVar 是 5 个 harness 色的变量名，顺序与 brief 的约定一致。
var hVar = []string{"pi", "codex", "claude", "omp", "hermes"}

// hClass 把 harness 名映射成 ` h1`…` h5` 这样的类名后缀，
// 未知 harness 返回空串，标签退回默认配色。
func hClass(name string) string {
	for i, v := range hVar {
		if strings.EqualFold(v, name) {
			return " h" + strconv.Itoa(i+1)
		}
	}
	return ""
}

// 每个页面独立构造一个模板实例：外框 + 该页的 body。
func mustTmpl(body string) *template.Template {
	return template.Must(template.New("shell").
		Funcs(template.FuncMap{"hclass": hClass}).
		Parse(shellTmpl + body))
}

var (
	webTmplTimeline     = mustTmpl(timelineTmpl)
	webTmplSessions     = mustTmpl(sessionsTmpl)
	webTmplSession      = mustTmpl(segTmpl + sessionTmpl)
	webTmplSearch       = mustTmpl(searchTmpl)
	webTmplError        = mustTmpl(errTmpl)
	webTmplWikiIndex    = mustTmpl(wikiIndexTmpl)
	webTmplWikiPage     = mustTmpl(wikiPageTmpl)
	webTmplWikiEdit     = mustTmpl(wikiEditTmpl)
	webTmplWikiConflict = mustTmpl(wikiConflictTmpl)
	webTmplWikiHistory  = mustTmpl(segTmpl + wikiHistoryTmpl)
	webTmplReviews      = mustTmpl(reviewsTmpl)
	webTmplReview       = mustTmpl(reviewTmpl)
	webTmplInbox        = mustTmpl(inboxTmpl)
	webTmplArtifacts    = mustTmpl(artifactsTmpl)
	webTmplSettings     = mustTmpl(settingsTmpl)
	webTmplLogin        = template.Must(template.New("login").Parse(loginTmpl))
)
