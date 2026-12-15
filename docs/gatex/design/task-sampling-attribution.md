# 任务抽样分类与应用归属：调查与设计

2026-12-15。接在 `task-tagging.md`（第一级规则打标）之后，定第二级：按比例抽样、小模型分类，以及「这个请求来自哪个应用」的归属。

## 1. 起因：DMZ 上第一版打标效果差

d55dd9c70 在 DMZ 上线后（2026-12-14 23:20），「任务类型」卡片的问题：

- 细类未知 58.7%；「数据 · 信息抽取」占费用 31.7%，全部来自一个调用方（TokenGo，UA `Go-http-client/1.1`）。原因是关键词在整段系统提示里做子串匹配，长 agent 提示里什么词都有。
- 只认 UA 判断客户端，DMZ 上大量编程工具（traex、Codex Desktop、ZCode、pi、CodeBuddy…）没认出来。

第 2 版规则（分支 `feat/tasktag-rules`，提交 be81b1279）已经：系统提示只看开头 400 字节；只要求结构化输出不再算 `data:unknown`；新增 UA 对照表 `tasktag/clients.go`，每条写明是否核实与出处，未核实的只翻译名字、不参与规则，标记 `Features.Sample`。

## 2. DMZ 数据：靠 UA 认不出应用

`usage_logs.user_agent` 2026-12-08 至 12-14，348 种 UA、约 365 万次请求，用对照表审计（`uaaudit_test.go`）：

| 类别 | 占请求 |
|---|---|
| 已核实的产品（Claude Code、Codex、ZCode、WorkBuddy、DeepSeek Harness、OpenCode…） | 4.3% |
| HTTP 库或未核实（Go-http-client 65.8%、hertz 15.4%、python-httpx 7.1%、curl 4.0%…） | 95.7% |

HTTP 库只说明用了什么库，不说明背后的应用。例如 hertz 是字节 CloudWeGo 的 Go 客户端，可能是豆包类产品，但无法确认。

## 3. DMZ 现在记录了哪些请求头

| 来源 | 记录的头 | 结论 |
|---|---|---|
| `usage_logs` | `user_agent`（另有 `ip_address`、`session_id`） | 只有 UA |
| GateX 请求体日志（ES，`reqlog`） | 白名单写死在 `reqlog/redact.go`：content-type、accept、user-agent、anthropic-version、anthropic-beta、openai-beta、`x-stainless-*` | DMZ 没开；开了也没有 Referer / Title |
| `ops_error_logs` | 原有 `request_headers`，上游迁移 136 已删除 | 无 |
| nginx `access.log`（.193，默认 combined 格式，11-19 起） | Referer、User-Agent | 548.5 万次 `/v1` 请求中 99.87% 没有 Referer；有的 7,159 次基本是 `http://36.103.247.165:9001/v1/chat/completions` 这种请求地址本身 |

结论：**目前没有任何头可以做应用归属**。要从现在开始让调用方声明，并且记录下来。

## 4. OpenRouter 怎么做（官方披露）

OpenRouter 有三件互相独立的事：

1. **排行榜的任务分类**（论文 State of AI 第 2.2 节，及官方 Data Collection 文档）
   - 随机抽取约 **0.25%** 的提示和回复；分类器 GoogleTagClassifier，底层是 Google Cloud Natural Language 的 classifyText，部署在 OpenRouter 内部隔离服务。
   - 只看**提示的前 1,000 个字符**；置信度低于 0.5 的类别丢弃；可以多标签；把 Google 的分类树映射到自己的大类（`/Computers & Electronics/Programming` → 编程，`/Games/Roleplaying Games` → 角色扮演…）。
   - 只保留类别，处理在内存中完成，结果只做汇总，不关联用户。**样本怎么推算到全量没有公开。**
   - 是否需要用户同意，两份官方材料说法不一致（论文说需同意并以折扣换取；隐私文档说未同意用户也会被抽，只是匿名保存）。GateX 的决定：**不需要告知或同意**（2026-12-15 定）。
2. **自定义分类器**（官方 Custom Classifiers 文档）：抽样比例可配；请求完成后异步入队，不加延迟，失败不打标签、不影响原请求；输入把对话序列化成 `SYSTEM / TOOLS / USER / ASSISTANT / TOOL_CALL / TOOL_RESULT` 文本，工具只给名字，每轮截到 5,000 字符；用小模型（Haiku、Flash）加结构化输出，限定在声明的类别里。
3. **应用归属**（官方 App Attribution 文档）：完全靠调用方**自己声明**。`HTTP-Referer` 是应用标识（必填），`X-OpenRouter-Title`（旧名 `X-Title`）是显示名；不带就不进应用排行。**不从 UA 推断应用。**

来源：
- https://openrouter.ai/docs/guides/features/rankings-methodology
- https://openrouter.ai/docs/app-attribution
- https://openrouter.ai/docs/guides/features/classifiers
- https://openrouter.ai/docs/guides/privacy/data-collection
- https://openrouter.ai/privacy
- https://arxiv.org/html/2601.10088v1

## 5. 决定（2026-12-15）

| 项 | 决定 |
|---|---|
| 告知 / 同意 | 不需要 |
| 抽样比例 | 可配置，**默认 0.25%**（对齐 OpenRouter）；DMZ 打算用 1% |
| Key 应用名 | 加，管理员和 Key 所有者可填 |
| 声明应用的请求头 | 头名可配置，默认 `X-AIStack-Title`、`X-Title`（显示名）和 `HTTP-Referer`、`Referer`（应用地址）；**不用** `X-OpenRouter-Title` |
| 原则 | 能配置的都做成配置（部署默认值 + 平台管理员运行时修改），不写死 |

## 6. 设计

### 6.1 配置分两层（照 `logmirror`）

- **部署配置**：`config.yaml` 的 `gatex.task_tag.*` / 环境变量 `GATEX_TASK_TAG_*`，启动时读，作为默认值。
- **运行时配置**：平台管理员在「系统设置」里改，存在上游 settings 表的一行 JSON（例如 `gatex_task_tag`），各实例定时轮询生效，界面显示当前生效值来自哪一层。凭据（分类模型的 API Key）只走部署配置，不进运行时设置、不回显。

可配置项：

| 配置 | 默认 | 说明 |
|---|---|---|
| `enabled` | true | 第一级规则打标 |
| `attribution.title_headers` | `["X-AIStack-Title","X-Title"]` | 按顺序取第一个非空 |
| `attribution.referer_headers` | `["HTTP-Referer","Referer"]` | 只保留 scheme + host（去掉路径和查询串）；值等于本网关地址的忽略 |
| `sample.rate` | 0.0025 | 0–1；按 `request_id` 的哈希决定，同一请求结果固定 |
| `sample.max_per_minute` | 60 | 分类调用上限，超出直接放弃 |
| `sample.turn_chars` | 1000 | 每轮截断字符数 |
| `sample.total_chars` | 8000 | 序列化文本总上限 |
| `llm.base_url` / `llm.model` / `llm.api_key` / `llm.timeout` | 空 / 10s | 空时沿用「用量审计」的模型设置；凭据只在部署配置 |

### 6.2 Key 应用名

GateX 自己的表（不改上游 `api_keys`，照 `gatex_api_key_qos_bindings`）：`gatex_api_key_apps(api_key_id PK, app_name, updated_by, updated_at)`。长度上限 64，去首尾空格，空值即删除。Key 所有者和平台管理员可改；「API 密钥」页面和平台的 Key 管理页可编辑、可显示。

### 6.3 记录声明的头

`gatex_response_ids` 新增可空列 `app_title`、`app_referer`（各截到 128 / 256 字节，去掉控制字符）。在现有的 response tap 里，按 6.1 的头名读取，与 task 标签一起写入。

**应用名的取值顺序**（查询时合成，不落一列）：Key 应用名 → `app_title` → `app_referer` 的域名 → UA 对照表翻译（`tasktag.LookupClient`）→ 「未声明」。

### 6.4 抽样分类（第二级）

- 范围：**全部流量**按比例抽，与第一级是否认出无关（不再只抽 unknown）。
- 时机：应答发出后异步入有界队列，满了丢弃；不加延迟；失败不写结果。
- 输入：照 OpenRouter 自定义分类器序列化为 `SYSTEM / TOOLS（只给名字）/ USER（首条）/ … / USER（最新）`，每轮按 `turn_chars` 截断、总长按 `total_chars` 截断。正文只在内存里，**不落盘、不写日志**。
- 输出：结构化输出限定在 `tasktag.Taxonomy` 内，`{macro, sub, confidence}`；置信度低于 0.5 记为 unknown（对齐 OpenRouter）。
- 存储：独立表 `gatex_task_samples(request_id PK, api_key_id, rule_tag, llm_tag, llm_conf, client_name, app_name_snapshot, model, created_at)`，**不覆盖**第一级标签，这样能直接比对规则与模型（混淆矩阵），用来改规则。
- 推算：按「应用」分组，用组内样本的任务分布乘以该组的 Token / 费用得到估计值；样本数太少的组标注「样本不足」，不给估计。

### 6.5 GateX 原生 ES（请求体日志）配置调整

- 请求头白名单改为可配置：`gatex.request_log.request_headers`（默认现有列表）、`gatex.request_log.request_header_prefixes`（默认 `["x-stainless-"]`）；6.1 的声明头自动并入白名单。**敏感名过滤（key、token、secret、auth、cookie、password、credential、session）保持写死、不可配置。**
- 新增 `gatex.request_log.body_scope`：`all`（默认，现状）或 `sampled`（只为第二级抽中的请求存正文，用于人工复核分类准确率）。
- 不能破坏 `gatex-logsink`（PR #93）读取 ES 文档的字段。

### 6.6 仪表盘

- 「任务类型」卡片：标明打标起始时间；「已打标」占比的分母只算打标上线后的请求。
- 新增按应用分组的视图：应用 → 规则标签分布、抽样估计分布、样本数。
- 「系统设置」新增「任务打标」区块：6.1 的运行时配置项。

## 7. 成本估计（DMZ）

DMZ 约 60 万次请求 / 天。0.25% ≈ 1,500 次分类 / 天；1% ≈ 6,000 次 / 天。每次输入约 1.5K token，用 deepseek-v4.1-flash（目录价 ¥1 / 百万输入）：1% 约 ¥9 / 天，高峰时段价格翻倍。

## 8. 实现说明与偏差（#95）

按第 6 节实现，以下是设计没写到或与设计不同的地方。

**配置**

- 新增两个键：`sample.min_samples`（默认 30，按应用估计所需的最少样本，可在页面改）和 `sample.queue_size`（默认 256，只在部署配置）。
- 部署配置不合法时（比如抽样比例大于 1），任务打标整体关闭并记一条错误日志，服务照常启动；平台管理员可以在页面改好后打开。
- 部署配置里设了 `llm.api_key` 时，页面不能改 `llm.base_url`：密钥只发往运维配置的地址。没设密钥时页面可以改地址，此时请求不带密钥（适合内网无鉴权的模型）。
- 运行时配置是整行替换：页面只保存与部署配置不同的项，其余继续跟随部署配置，所以每项的来源标注是真实的。PUT 里出现未知字段（例如 `llm_api_key`）直接 400。

**声明头（6.3）**

- 「指向本网关的 Referer」按三条判断：主机等于请求的 Host；主机等于 `X-Forwarded-Host`；路径是 API 地址（`/v1`、`/v1/…`、`/v1beta/…`、`/v1alpha/…`，覆盖反向代理改写了 Host 的情况）。任一成立即视为未声明。
- 标题截到 128 字节、地址截到 256 字节，按字符边界截断。

**抽样分类（6.4）**

- 只有配置了分类模型（本节配置或用量审计的模型设置）才会真正调用；没有模型时抽中的请求计为「放弃」，不写任何东西。
- 模型回答先读 `content`；为空时读 `reasoning_content`（再 `reasoning`）。DMZ 上 `deepseek-v4.1-flash-1017` 的推理解析器把结构化输出放在 `reasoning_content`、`content` 为空，已实测（2026-12-15）。
- 置信度低于 0.5 时 `llm_tag` 记为 `unknown:unknown`，`llm_conf` 保留模型给的原值。
- 表的列名是 `app_name`（不是 `app_name_snapshot`），存的是抽样当时合成的应用名，只作记录；按应用的统计在查询时用 Key 应用名、`app_title`、`app_referer` 和 User-Agent 重新合成，和规则标签的分组口径一致。
- `gatex_task_samples` 跟 `gatex_response_ids` 一起清理：早于 `usage_logs` 最老一行前一天的样本在同一轮删除。
- 计费：分类请求直接发往模型地址（不经过网关、不走代理、不跟随重定向），用的是 `gatex.task_tag.llm.api_key`，没有则用用量审计的密钥；费用记在该密钥在模型服务商处的账户，不计入被抽样调用方的账单。见 `tasktag/sampler.go` 文件头注释。
- 发给模型的文本和模型的回答只在内存里，不写库、不写日志；日志里只有失败原因（超时、HTTP 状态），不含正文和密钥。

**ES 请求日志（6.5）**

- 声明头只在任务打标开启时并入白名单。
- 读取已存文档时用同一份白名单过滤（含声明头之外的配置项），敏感名过滤同样写死。
- `body_scope=sampled` 时，未抽中的请求只存元数据和正文大小，`body_omitted_reason` 为新值 `not_sampled`；任务打标关闭时没有请求被抽中，所以不存任何正文。文档字段没有增删，`gatex-logsink` 不受影响。
- 未抽中请求的应答正文在请求进行中仍会先缓冲（请求号要等到链路跑完才知道），结束时丢弃并释放预算。

**仪表盘（6.6）**

- 「打标起始时间」取 `gatex_response_ids` 里最早一条已打标记录的时间（被清理后会后移），服务端缓存一小时。
- 按应用的视图列出费用前 50 的应用，其余合计；规则标签按请求数占比显示，抽样估计按样本占比显示，并据此折算该应用已打标请求的请求数、Token 和费用。

**Key 应用名（6.2）**

- 团队管理员可以改其管辖范围内成员的 Key；无权限时返回 404（与 Key 不存在相同），不暴露 Key 的归属。

