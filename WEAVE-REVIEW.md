# Weave 项目锐评与竞品调研

评估日期为 2026 年 12 月 2 日，基于 `9ba394b` 和当时的未提交工作区。

**Weave 已经是个扎实的个人工具，但光靠「跨机搜历史」很难赢。** 自托管同步、跨 agent 检索和会话迁移已有成熟替代。最值得做的是把一次排障变成可核对、可批注、能被下一个 agent 复用的工程结论。当前这条流程卡在两处：远端 CLI 默认读本机库，源日志重写后旧引用还可能悄悄指向另一条消息。 [项目 README](README.md)

最有机会的首批用户是同时用多台机器、多个 coding agent，经常碰到类似工程问题的开发者。出站式 edge 能覆盖中心不便主动连接的机器，命令源能接只有查询 CLI 的环境，Git 版控 Wiki 则能保留结论的修改过程和人的批注。这几个能力放在同一个排障复用流程里才有价值。 [多机部署与命令源](README.md#多机)

## 竞品比较

| 竞品 | 已有能力 | 对 Weave 的影响 |
| --- | --- | --- |
| **Motif** | 自托管跨机采集、上传前脱敏、按项目控制可见性。MCP 召回附引用，团队决策经人工审定才进入召回，冲突和过期均有状态。 | **最直接的竞品**。它已经串起采集、审定与复用。Weave 可以从人工维护的 Markdown、段落讨论和命令源覆盖的环境切入。 [项目文档](https://github.com/motif-Labs/motif) |
| **AIAssets** | 自托管 Hub、轻客户端双向同步，支持 10 种 agent 的会话迁移，以及成员权限、受控分享和异地备份。 | 用户只想换台机器继续原对话时，AIAssets 更贴题。自托管多机同步已有直接替代。 [项目文档](https://github.com/NanYuJun/AIAssets) |
| **CASS** | 30 多种会话来源、SSH/rsync 跨机归档、混合检索，以及供 agent 使用的结构化输出。 | 有 SSH 的用户已经能跨机检索。Weave 的出站采集更适合中心不便主动连接的环境。 [项目文档](https://github.com/Dicklesworthstone/coding_agent_session_search) · [远端来源指南](https://github.com/Dicklesworthstone/coding_agent_session_search/blob/main/SKILL.md) |
| **AgentsView** | 支持 50 多种 agent，提供 Web 浏览、成本分析、语义检索、PostgreSQL 同步和可读远端归档的 MCP。 | 想看、搜、统计会话时，它的产品深度更高。继续堆通用统计面板，会打进对方最强的地方。 [项目文档](https://github.com/kenn-io/agentsview) · [同步](https://www.agentsview.io/docs/pg-sync/) · [MCP](https://www.agentsview.io/docs/mcp/) |
| **SpecStory** | 会话落本地 Markdown，云端按项目或时间搜索和分享，CLI 支持搜索、续接和凭据脱敏。 | 对习惯在项目目录里找资料的人，它的上手路径很短。Weave 得让整理后的结论比会话导出更容易找到和核对。 [搜索文档](https://docs.specstory.com/cloud/search-and-organization) · [CLI 文档](https://docs.specstory.com/integrations/terminal-coding-agents/usage) |
| **Entire / sessionwiki** | Entire 将会话和 Git commit 绑定，可检索 checkpoint。sessionwiki 能从文件反查历史会话，源工具清理日志后仍保有归档。 | 用户常从「这段代码为什么长这样」开始查。Weave 目前主要从关键词或 Wiki 出发，从代码反查决策的路径更弱。 [Entire CLI](https://github.com/entireio/cli) · [sessionwiki](https://github.com/youdie006/sessionwiki) |
| **Docmancer / deja-vu** | Docmancer 将可编辑 Markdown、来源证据和按任务召回接起来。deja-vu 有 MCP、SSH 同步和决策撤销或过期标记。 | 「人维护 Markdown」和「agent 会查过去」各有对手。Weave 得让用户更顺手地查看原话、讨论具体段落、确认哪版还有效。 [Docmancer 工作流](https://docmancer.dev/docs/how-it-works) · [deja-vu](https://github.com/vshulcz/deja-vu) |
| **Plannotator + Obsidian** | Plannotator 已做计划、diff、HTML 原型批注，收件箱回复能送回活跃会话，计划能保存到 Obsidian。Obsidian 已有块链接、双链和同步。 | 评审、收件箱和双链各有成熟入口。Weave 的段落批注价值在于修订一条以后还会被复用的结论。 [Plannotator](https://plannotator.ai/) · [Inbox](https://plannotator.ai/inbox/) · [Obsidian 块链接](https://obsidian.md/help/links) |

## 实测发现

### 跨机采集跑通了，跨机使用还断着

两个模拟 edge 分别上传 Claude Code 和 Codex 会话后，Hub HTTP 和 Hub 本机 CLI 都能搜到。使用独立数据目录模拟远端客户端，即使配置了 token，`weave search` 仍打开本机 SQLite，返回 `no hits`。`wiki write` 同样直接开本地库。更容易误导人的是，`artifact put --hub-base` 在独立数据目录里可以打印一个带 Hub 地址的链接，打开却是 404。对一个主打让 agent 自己查、自己写的产品，这是首要断点。 [搜索实现](cmd/weave/main.go#L166) · [Wiki 写入](cmd/weave/wiki.go#L159) · [产物实现](cmd/weave/artifact.go#L54)

### 旧引用会悄悄换内容

把一条会话写成 Wiki 来源后，发布页能准确回跳。随后在源日志中插入一条消息并重传，页面仍显示原链接，同一个 `id:seq` 却打开了新消息。重建索引会按新顺序编号，来源校验只看指定范围内是否存在任意事件。当前 `published` 表达的是来源校验通过。页面越像一条值得依赖的工程记录，这种静默漂移越严重。 [事件重建](store_write.go#L43) · [发布判定](wiki.go#L514) · [来源校验](wiki.go#L919)

### 短语检索漏掉多词线索，长会话放大写入成本

合成样本里，「连接超时」和「超时」分别命中 3 条，「超时 连接池」命中 0 条。搜索把输入视作连续短语，结果按时间倒序。Edge 按增量传输，Hub 在收到最新内容后重建整条会话的索引。以下为本机回环实验，每档追加一条事件、重复 5 次所得的耗时中位数。 [搜索实现](query.go#L82) · [采集与索引](ingest.go#L129)

| 追加前事件数 | 追加一条的耗时中位数 |
| ---: | ---: |
| 1,000 | 0.04 秒 |
| 10,000 | 0.50 秒 |
| 50,000 | 3.38 秒 |

### 多身份署名仍共享一个信任域

默认文件采集递归扫五个 harness 的会话目录，并按原始字节上传。`users.tsv` 把 token 映射到作者。个人的几台机器适合这套模型。让同事接入前，得明确哪些项目能上传、哪些内容在设备上脱敏、采集凭据能读写什么。Motif 已经把项目选择和上传前脱敏做进产品，这会直接影响用户敢不敢导入真实历史。 [采集范围](edge.go#L49) · [上传](edge.go#L358) · [身份模型](auth.go#L41) · [Motif 隐私设计](https://github.com/motif-Labs/motif#privacy-and-security)

## 下一版优先级

1. **先打通双机查写。** 机器 A 的 Claude 把故障原因和两条证据写进 Wiki，人批注补齐验证条件。机器 B 的 Codex 只配置 Hub 地址和凭据，就能查到该页、批注和原文。把产物上传与回链也接入同一条路径。
2. **固定引用并记录确认状态。** 引用绑定事件身份和内容版本。重传、索引重建、备份恢复后，旧引用要么打开当时的片段，要么明确显示来源已变化。把「有出处」和「人已确认」做成两个状态，方便后续 agent 判断该信哪版。
3. **优先解决搜索和采集边界。** 补仓库范围、中文多词检索和已确认结论优先。采集补项目白名单和凭据权限。通用 Review 和 Inbox 作为辅助入口，开发重点放在结论怎么更新和复用。
4. **用 10 个真实旧问题验收。** 让另一台机器上的 agent 在新会话里查。记录它有多少次找到当前结论、打开正确原文、绕开已被否决的方案。这个结果比支持多少个 harness 更能说明项目值不值得继续做。

## 验证范围

`go test`、`go test -race`、`go vet` 均已通过。本机合成数据覆盖双 edge 采集、Wiki 来源回跳、段落批注、沙箱产物和备份恢复。性能数字来自 Weave 的本机实验，竞品功能依据公开文档和源码。
