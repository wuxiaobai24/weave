---
name: weave
description: 当需要翻查自己或其它机器上 agent 的历史会话、把结论沉淀成可回跳的 wiki 页面、或对某段改动发起评审时使用。
---

# weave

全部设备、全部 harness（claude / codex / omp / pi / hermes）的会话都在同一个库里，
每条命中都能回跳到原始 JSONL 的行号。

## 检索

```
weave search "请求超时" --limit 5            # 全文检索，返回 <id>:<seq> 与文件行号
weave search "e2e" --machine mac-mini --harness pi
weave show 44:120 --radius 3                 # 展开命中前后的上下文
weave stats                                  # 各 harness 的会话数、事件数、时间跨度
```

## 沉淀

```
weave wiki ls --prefix topics/                # 列页；weave wiki read <path> 读正文
weave wiki write topics/retry-scheme --file page.md --sources 44:120-160,51:88 --agent
weave wiki patch topics/retry-scheme --replace "旧句" --with "新句" --base-hash <hash> --agent
weave wiki links topics/retry-scheme
```

`--sources` 是可回跳的证据：把你依据的 sid:seq 一起写下，读者点得回原文。
不带 `--sources` 的页面只能停在 `draft`（CLI 打 `warn: 无 sources，页面标为 draft（未验证）`，Web 带「未验证」徽章）；
sources 全部合法才是 `published`，`--force-publish` 显式跳过，存量用 `weave wiki lint --fix` 降级。
`--agent` 只能改 `<!-- weave:auto:start -->` 与 `<!-- weave:auto:end -->` 之间。

## 评审

```
weave review open --repo /abs/path --range HEAD~1..HEAD   # 得到 id 与 diff
weave review show 7
weave review comment add 7 --path x.go --line 12 --side new --disposition blocking --body "…"
weave review submit 7 --verdict request_changes --summary "…"
weave review reply 7 --comment 3 --status resolved --note "已改"
weave review done 7
```

## 通知

```
weave send "索引慢了 3 倍，因为 FTS 全表重写" --page topics/retry-scheme
weave send "要不要回滚到上一个版本？" --action    # 需要人决断时才用 --action
weave msg ls --unread
weave msg read 12
```

## 规则

- 搜到内容要用 `weave show` 展开原文确认，不要凭记忆或摘要复述。
- 写页面必须带 `--sources`；没有来源的论断不写进 wiki。
- `weave send` 用来报告进展和捞出需要人拍板的选择，不用来给人派活。
- 开工前不需巡视收件箱，也不需要 `msg ls` 打卡；反馈跟着内容走（页面批注、评审批注）。
- 提交计划或评审结论后不要自己开干，等明确的「做」再动手。
