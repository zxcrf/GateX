# 请求任务类型打标

2026-12-14 设计并实现第一级。参照 OpenRouter 的「Top models by task」，给每个网关请求打上任务类型，用来按任务统计费用和模型。

## 做法

分两级：

1. **第一级：规则打标（已实现，默认开启）。** 请求结束、应答已经发出后，网关旁路在 `recordResponse`（`internal/gatex/reqlog/response_tap.go`）里读取已预读的请求体，用 gjson 取几个字段，按规则打标。不调用模型，不保存正文，不需要打开请求体日志（ES）。
2. **第二级：LLM 分类（只预留配置和接入点）。** 规则判不出细类的请求交给 `tasktag.Escalator`，由小模型异步分类。本版本不实现；配置打开时只会在启动日志里提示。

标签和响应 ID 一起写进 `gatex_response_ids`（迁移 `gatex_0035_request_task_tags.sql`），按 `request_id` 与 `usage_logs` 关联。

## 分类树

大类对齐 OpenRouter：

| 大类 | 细类 |
|---|---|
| software 编程 | implementation、debugging、code_review、testing、security、infrastructure、architecture、unknown |
| data 数据 | evaluation、classification、extraction、unknown |
| information 信息 | grounded_qa、research、planning、math、summarization、unknown |
| writing 写作 | drafting、editing、translation、unknown |
| assistance 助理 | customer_service、unknown |
| creative 创意 | roleplay、storytelling、unknown |
| media 媒体 | image_generation、video_generation、audio、unknown |
| retrieval 检索 | embedding、rerank |
| unknown 未知 | unknown |

标签写成 `大类:细类`，例如 `software:debugging`。定义在 `internal/gatex/tasktag/taxonomy.go`。

## 规则

规则在 `internal/gatex/tasktag/rules.go`，按以下顺序匹配，第一条命中的生效：

1. **只看接口**：embeddings、rerank 归检索；images、videos、tts/stt/realtime 归媒体；独立搜索接口归「信息 · 调研」；聊天请求要求输出图像的，归图像生成。
2. **编码 agent**：客户端是**已核实的**编程工具（见下文「客户端对照表」：Claude Code、Codex、ZCode、CodeBuddy、OpenCode、Antigravity、Orca、T3 Code），或者系统提示开头是 Claude Code / Codex / OpenCode 等编码 agent，或者工具里有两个以上编码工具（Bash、Edit、apply_patch、read_file 等），归编程。细类按用户最新一条**亲手输入**的消息里的关键词判断；工具结果和 `<system-reminder>` 不算。没有命中关键词的记为 `software:unknown`。
3. **角色扮演**：已核实的角色扮演客户端，或者系统提示里有 `{{char}}`、「角色扮演」等标记。
4. **关键词**：看系统提示的**开头 400 字节**和最新的用户消息，依次判断分类、评估、抽取、翻译、总结、改写、起草、客服、基于资料问答（有搜索或检索工具，或者系统提示开头有「根据以下资料」这类提示）、数学、规划、故事。只看系统提示开头，是因为单一用途的提示会在开头写明任务，而长的 agent / 产品提示里什么词都有（第 1 版在 DMZ 上把大量请求误判成「信息抽取」「总结」）。只要求结构化输出、没命中关键词的，不再记为 `data:unknown`（第 1 版的做法）。
5. **都没命中**：已核实的聊天客户端记为 `assistance:unknown`，其他记为 `unknown:unknown`。

### 客户端对照表（User-Agent → 产品）

在 `internal/gatex/tasktag/clients.go`，每条是「UA 片段 → 产品名、客户端类别、是否核实、出处」。

- **已核实**：UA 确实属于该产品（源码、抓包，或 UA 首段就是产品名），并且产品用途有官方资料。只有已核实条目的类别会参与打标。
- **未核实**：只翻译出产品名，规则不用它判断任务，请求标记为待抽样（`Features.Sample`），交给第二级。包括查不到资料的（traex、pi、trae-relay、Yunce 等）、DMZ 没出现过且 UA 写法未核实的常见客户端，以及所有 HTTP 库（Go-http-client、hertz、httpx、curl、OpenAI SDK 等）：库只说明用了什么库，不说明背后是什么应用。
- 不认识的 UA 也标记为待抽样。

DMZ 2026-12-08 至 12-14 共 348 种 UA、约 365 万次请求：已核实 4.3%，库或未核实 95.7%（Go-http-client 65.8%、hertz 15.4%、python-httpx 7.1%、curl 4.0%）。也就是说靠 UA 只能认出很小一部分流量，其余要靠抽样（像 OpenRouter 的应用归属那样）才能知道是什么应用、什么任务。重新审计：`GATEX_UA_TSV=ua.tsv go test -tags=uaaudit -run TestUAAudit -v ./internal/gatex/tasktag/`（导出语句见 `uaaudit_test.go`）。

只读取文本的前 2KB。请求体超过 16MB 时不解析，只按接口和 User-Agent 判断。实测 430KB 的 Claude Code 请求体打标一次约 0.5ms（`BenchmarkTagClaudeCode`）。

规则带版本号 `tasktag.Version`，和标签一起存进 `task_version`。改规则时要把版本号加一。

## 存储

`gatex_response_ids` 新增以下列，都可以为空：

- `task_macro`
- `task_tag`
- `task_source`：`rule` 或 `llm`
- `task_version`
- `task_conf`：第二级用，规则打标时为空

以下请求没有这一行，统计时记为「未打标」：

- 打标上线之前的请求；
- 打标关闭时的请求；
- 没有客户端请求号的请求，包括 WebSocket 轮次、批量和异步图片结算、使用强制 id 的路由（见 `reqlog.DocumentID`）。

## 查看 unknown 占比

接口：`GET /gatex/admin/dashboard/tasks`，只对平台管理员开放，参数与其他仪表盘接口相同，即时间窗口加上 `model`、`user_id`、`api_key_id`、`group_id` 筛选。实现在 `usage.TaskStats`。返回内容：

- `total`、`labelled`、`unlabelled`：请求数、Token、实付费用；
- `unknown.sub_unknown`：细类未知的请求，包括大类未知；
- `unknown.macro_unknown`：大类未知的请求；
- `macros`；
- `tags`：按费用排序，每个任务附带费用最高的 5 个模型。

页面：仪表盘 · 全平台，「任务类型」卡片，位于用量排行上方。卡片顶部有三格数字：

- **细类未知**：占已打标请求的比例，另附按费用算的比例；
- **大类未知**：同上；
- **已打标**：占打标上线后请求的比例（分母是 `since_tagging`），下方注明打标起始时间（`tagging_since`）。

卡片下方是面积图：面积表示费用，颜色表示大类，细类未知的方块颜色更浅。点一个方块，下面会展开三块排行：

- **模型**：这类任务打到了哪些模型，点模型进入模型详情页；
- **用户**：谁在调用，附所属团队，点用户进入用户详情页；
- **团队**：可以切换「直属团队」和「一级团队」（汇总到根下第一层）。

再点同一个方块或点「全部任务」就收起。

下钻接口：`GET /gatex/admin/dashboard/tasks/breakdown?tag=software:debugging&by=model|user|team[&level=0..8]`，筛选参数同上，实现在 `usage.TaskBreakdown`。按费用排序，列出前 20 组，其余合计在 `others`。团队按调用人**当前**的成员记录归属：换过团队的人，过去的花费也会算到新团队；没有成员记录的调用人算作「无团队」（`key` 为 `"0"`）。`level` 大于 0 时，比这一层更深的团队会汇总到它在这一层的上级。

**判断是否开启第二级**：上线一段时间后看「细类未知」。如果按费用算的占比较高，说明规则判不细的花费多，值得开启 LLM 分类；如果占比低，就不需要。

## 配置

配置分两层（详见 [task-sampling-attribution.md](task-sampling-attribution.md) 6.1 与第 8 节）：部署配置写在 `gatex.task_tag.*` 下，也可以用环境变量 `GATEX_TASK_TAG_*`（列表用逗号分隔）；平台管理员可在「系统设置 · 任务打标」里改运行时配置（上游 settings 表 `gatex_task_tag` 一行 JSON，各实例 15 秒内生效），页面显示每项的来源。

| 键 | 默认 | 说明 |
|---|---|---|
| `enabled` | true | 第一级规则打标；声明头和抽样都跟着它 |
| `attribution.title_headers` | `X-AIStack-Title, X-Title` | 应用名称头，取第一个非空 |
| `attribution.referer_headers` | `HTTP-Referer, Referer` | 应用地址头，只留 scheme + host |
| `sample.rate` | 0.0025 | 抽样比例，按请求号哈希，所有实例一致 |
| `sample.max_per_minute` | 60 | 每个实例每分钟最多分类次数 |
| `sample.turn_chars` / `sample.total_chars` | 1000 / 8000 | 送去分类的文本截断 |
| `sample.min_samples` | 30 | 按应用估计所需的最少样本，少于此数显示「样本不足」 |
| `sample.queue_size` | 256 | 分类队列长度（只在部署配置） |
| `llm.base_url`、`llm.model` | 空 | OpenAI 兼容接口；留空沿用用量审计的模型设置 |
| `llm.api_key` | 空 | 只在部署配置，不进运行时设置、不回显 |
| `llm.timeout` | 10s | 单次分类超时 |

上一版预留的 `llm.enabled`、`llm.sample_rate`、`llm.session_cache_ttl`、`llm.max_input_chars` 已删除，设置了也不再读取。

## 第二级（抽样分类）

已实现，见 [task-sampling-attribution.md](task-sampling-attribution.md)。与上一版预留的设计不同：

- 抽样范围是**全部流量**，不再只抽 unknown，也不按会话去重；
- 结果写独立表 `gatex_task_samples`，**不回写** `gatex_response_ids.task_*`（`task_source` 仍只有 `rule`，`task_conf` 仍为空），这样能直接比对规则与模型；
- 统计接口增加了 `tagging_since`（最早一条已打标请求的时间）和 `since_tagging`（窗口内此后的请求，作为「已打标」占比的分母），以及按应用的接口 `GET /gatex/admin/dashboard/tasks/apps`（`usage.TaskApps`）。
