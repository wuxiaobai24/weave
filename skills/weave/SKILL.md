---
name: weave
description: 当需要翻查自己或其它机器上 agent 的历史会话、把结论沉淀成可回跳的 wiki 页面、或对某段改动发起评审时使用。
---

# weave

全部设备、全部 harness（claude / codex / omp / pi / hermes）的会话都在同一个库里，每条命中都能回跳到原始 JSONL 的行号。

## 检索

```
weave search "请求超时" --limit 5            # 全文检索，返回 <id>:<seq> 与文件行号
weave search "e2e" --machine mac-mini --harness pi
weave show 44:120 --radius 3                 # 展开命中前后的上下文；weave stats 看总量
```

## 沉淀

```
weave wiki ls --prefix topics/                # 列页；weave wiki read <path> 读正文
weave wiki write topics/retry-scheme --file page.md --sources 44:120-160,51:88 --agent
weave wiki patch topics/retry-scheme --replace "旧句" --with "新句" --base-hash <hash>
weave wiki links topics/retry-scheme
```

`--sources` 是可回跳的证据：把你依据的 sid:seq 一起写下，读者点得回原文。不带 `--sources` 的页面只能停在 `draft`（Web 带「未验证」徽章）；`--agent` 只能改 auto 标记之间。

## 评审

```
weave review open --repo /abs/path --range HEAD~1..HEAD   # 得到 id 与 diff
weave review show 7                            # comment add / submit / reply / done 同族
weave review submit 7 --verdict request_changes --summary "…"
```

## 通知

```
weave send "索引慢了 3 倍，因为 FTS 全表重写" --page topics/retry-scheme
weave send "要不要回滚到上一个版本？" --action    # 需要人决断时才用 --action
weave msg ls --unread                          # weave msg read 12 标记已读
```

## 产出文件

做完图表、报告、HTML demo 后，把文件交给 weave，人才能在浏览器里直接看：

    weave artifact put ./report.html --title "11 月用量报告"

把返回的 http://... 链接写进你的最终答复。
不要只在回答里贴代码块——人能点开的文件比代码块有用。
单文件上限 20MB；HTML / SVG 在沙箱里打开，脚本能跑，拿不到登录态。
`weave artifact ls --session <id>` 看这次会话产出过哪些文件，`weave artifact rm 7` 删掉。

## 规则

- 搜到内容要用 `weave show` 展开原文确认，不要凭记忆或摘要复述；写页面必须带 `--sources`。
- `weave send` 用来报告进展和捞出需要人拍板的选择，不用来给人派活。
- 开工前不需巡视收件箱；反馈跟着内容走（页面批注、评审批注）。提交计划后等明确的「做」再动手。
