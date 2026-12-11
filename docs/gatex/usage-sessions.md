# 调用明细 · 会话：按会话 ID 查看连续多轮对话

> 日期：2026-12-11。状态：已实现。Mock 和集成测试已覆盖，未在真实客户端流量上验证。

客户端在请求头里带上会话标识（`session_id`、`X-Session-Id`、`X-Client-Id` 之类）时，GateX 把它记成这次调用的「会话 ID」。在调用明细里可以按会话 ID 筛选，也可以打开「会话详情」，按时间先后查看这个会话的全部调用。查看的人有请求内容权限时，还能逐轮看到每轮新增的提问和模型的回复。

## 会话 ID 从哪来

每次调用按下面的顺序读请求头，取第一个有效值。有效值的条件：去掉首尾空白后不为空、不含控制字符、不超过 255 个字符。超长的值整个丢弃，不截断，以免两个不同的 ID 截成同一个。

1. 上游已经识别的头：`session-id`、`session_id`、`conversation_id`、`X-Session-Affinity`、`X-Session-Id`、`X-OpenCode-Session`、`X-Conversation-ID`、`X-Claude-Code-Session-Id`，以及 Grok 请求的 `X-Grok-Conv-Id`。Codex CLI、Claude Code、OpenCode 这类编程客户端通常会带其中一个。
2. 上面都没有时，读 GateX 的补充列表，默认是 `X-OpenWebUI-Chat-Id`、`X-Client-Id`、`Client-Id`。Open WebUI 打开「转发用户信息请求头」（`ENABLE_FORWARD_USER_INFO_HEADERS=true`）后会带 `X-OpenWebUI-Chat-Id`。自建客户端可以带 `X-Session-Id` 或 `X-Client-Id`。

会话 ID 只用于记录和查询，不影响路由、选号、计费和上游缓存。

### 补充列表的配置

`config.yaml` 的 `gatex.session_headers`，或者环境变量 `GATEX_SESSION_HEADERS`（逗号分隔）：

```yaml
gatex:
  session_headers:
    - X-OpenWebUI-Chat-Id
    - X-Client-Id
    - Client-Id
    - X-My-Chat-Id
```

- 不写时用默认列表；写了就整体替换默认列表；写 `[]` 表示只读第 1 步的那些头。
- 最多 16 个；名字必须是合法的 HTTP 头名，否则进程启动失败，日志会指出是哪一个。
- 改完要重启才生效（k8s：写进 `upgrade.env` 后执行 `./upgrade.sh`）。只影响之后的调用，已记录的调用不会补上会话 ID。

## 控制台

- **会话 ID 列**：三个列表（我的、团队、全平台）都有这一列，默认隐藏，在表头「列设置」里勾选显示。点击会话 ID 打开「会话详情」，旁边的按钮复制完整 ID。
- **筛选**：团队列表在「更多筛选」里，全平台列表在筛选行里（放不下时也在「更多筛选」里）。按会话 ID 精确匹配，按「搜索」生效。筛选后表格上方会提示，并提供「按会话查看」。「我的调用」走上游的 `/usage`，上游接口不支持按会话筛选，所以这里没有这个筛选项。要看自己的会话，可以点会话 ID 列，或从调用详情进入。
- **调用详情**：基本信息里的「会话 ID」可以点击，点击后转到会话详情。
- **会话详情**（抽屉）：
  - 最多回溯 365 天，按调用时间从早到晚排列。顶部是整段会话的汇总：轮次、Token 总数、实际费用、平均耗时，以及起止时间。
  - 每一轮显示序号、时间、模型、状态码、输入/输出 Token、缓存命中率、首字和总耗时、费用。团队和全平台列表还会显示是谁调用的。
  - 两次调用间隔 30 分钟以上时，中间插一条「间隔 X」分隔线。
  - 每页 100 轮，「加载更多」继续往后读。打开时会多读一天，打开期间新产生的调用也能加载到。
  - 范围跟随列表：团队列表取当前选中的团队，并且总是包含下级团队；全平台列表不限团队；我的调用只含本人。列表上的其他筛选条件（模型、Key 等）不带进来，会话总是完整显示。
  - 「详情」在会话之上再打开一层调用详情，关掉后会话保持原样。
  - 「查看对话」只在有请求内容权限时出现，规则和调用详情相同：请求日志已开启，看自己的调用，或者是可读团队请求内容的管理员。点开时读取这一轮保存的请求和返回，每次读取都记审计日志，也受读取额度限制，所以只在点开时读，不会批量预读。同一轮收起后再展开不会重复读取。显示的内容：
    - 本轮新增的消息，即最后一条模型回复之后的内容（第一轮包含系统提示），并注明此前的上下文共有多少条消息。
    - 模型的回复。流式返回会先拼接还原。
    - 支持 OpenAI Chat Completions、OpenAI Responses、Anthropic Messages 和 Gemini 格式。思考过程默认折叠，工具调用和工具返回单独标注，图片、文件、音频只显示一个标签。
    - 请求被截断、格式无法识别或内容没有保存时，会说明原因，原始内容到「详情」里看。
- **导出 CSV**：每个列表都多了「会话ID」列，位于请求 ID（以及响应 ID、状态码）之后。

## 接口

| 接口 | 说明 |
|---|---|
| `GET /api/v1/gatex/team/teams/:id/usage-records` 及 `/summary` | 新增参数 `session_id`（精确匹配） |
| `GET /api/v1/gatex/admin/usage-records` 及 `/summary` | 新增参数 `session_id` |
| `GET /api/v1/gatex/team/me/usage-records` 及 `/summary` | 新增。调用者本人的调用记录，参数、分页、返回格式与团队列表相同，忽略 `member_id`，不需要团队管理员身份 |

- 返回的每条记录多了 `session_id` 字段，没有会话 ID 时为 `null`。
- `session_id` 最长 255 个字符，超过返回 400 `GATEX_INVALID_REQUEST`。
- 带 `session_id` 时，时间范围上限从 93 天放宽到 370 天，超过返回 400 `GATEX_RANGE_TOO_LARGE`。

## 数据库

迁移 `gatex_0033_usage_logs_session_index_notx.sql` 建一个部分索引：

```sql
idx_gatex_usage_logs_session_at ON usage_logs (session_id, created_at, id) WHERE session_id IS NOT NULL
```

- 用 `CREATE INDEX CONCURRENTLY` 建，不锁表，大表上需要一些时间。
- 只收录有会话 ID 的行。按会话查询、按会话筛选的列表和汇总都走这个索引，与时间范围长短无关。

## 局限

- 只有客户端带了会话标识的调用才能按会话归并。不带的调用在会话 ID 列显示 —，也不会出现在任何会话里。
- 会话 ID 由客户端决定。客户端所有请求都用同一个 ID 时，这些请求会被当成一个会话；客户端每轮都换新 ID 时，每轮都是一个单独的会话。
- 上游识别的那些头，在上游迁移 187 之后就开始记录了。GateX 补充列表里的头，从升级到包含本功能的版本之后才开始记录。
- 能否看到对话内容取决于请求日志：没开启、没采集到或已超过保留期的调用，只能看到用量，看不到内容。
