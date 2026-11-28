# weave

多机 + 多 harness 的 agent 会话索引。M1 只做索引层：把本机 5 种 harness 的 JSONL 会话旁路入库，
提供全文检索，每条命中都能回跳到原始文件的行号。源文件只读，不修改。

## 用法

```
go build -o weave ./cmd/weave

./weave index [--force] [--harness pi,omp] [--machine m]
./weave stats
./weave search "<query>" [--limit 20] [--machine m] [--harness h] [--kind k] [--json]
./weave show <id>:<seq> [--radius 3]
```

库文件默认 `/home/wxb24/.weave/weave.db`（WAL），可用 `WEAVE_DB` 覆盖；机器标识默认取主机名，
可用 `WEAVE_MACHINE` 覆盖。

## 数据模型

`store.go` 的 `DDL` 定义三张表：`sessions` 存会话（对外整数 `id`，内部键 `sid=machine:harness:native_id`），
`events` 存事件（`PRIMARY KEY(sid, seq)`，`line` 是原始 JSONL 行号），`events_fts` 是
`content='events'` 的外部内容 FTS5 表，`tokenize='trigram'`。

增量规则：`src_path + src_mtime + src_size` 未变就跳过；变了就整体重写该会话的事件与 FTS 行，
`sessions.id` 只更新不重建，对外 id 稳定。

## 检索的两条路径

`trigram` tokenizer 要求查询至少 3 个字符（按 rune 计），短于 3 个字符切不出 token。
因此 `weave search` 对 >=3 字符的查询走 `events_fts MATCH`，对 1–2 个字符的查询退化为
`events.text LIKE '%q%'`。中文子串（如 `请求超时`）走 FTS，短查询（如 `超时`）走 LIKE，两条路径都返回结果。

## harness 目录

| harness | 目录 |
| --- | --- |
| claude | `~/.claude/projects/*/*.jsonl` |
| codex | `~/.codex/sessions/*/*/*/*.jsonl` |
| hermes | `~/.hermes/sessions/*.jsonl` |
| omp | `~/.omp/agent/sessions/*/*.jsonl` |
| pi | `~/.pi/agent/sessions/*/*.jsonl` |

另可放跨机归档：`~/.weave/raw/<machine>/<harness>/**.jsonl`。

omp 与 pi 结构相同，共用同一个适配器；两者的 `message` 行按参考实现压平成一条 `kind=message`
事件（`toolResult` 角色经 `roleMap` 归一成 `tool/tool_result`）。
