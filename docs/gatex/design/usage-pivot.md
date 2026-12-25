# 用量透视（多维探索与异动归因）

把一个时间窗口内的 `usage_logs` 按六个一致维度之一分组，同时可按其余维度任意组合过滤；每行附带它在上一周期的名次、绝对增量、对大盘变化的贡献度和效率比率。下钻就是把点中的行加入过滤条件，再换一个维度分组——标签是彼此独立、可单独移除的筛选芯片，不再是一条只能从尾部回退的路径。

只列出**两个窗口里任一有用量**的行：上期有用量、本期归零的行以「已清零」出现（`dropped`），不会凭空消失，因此各行上期之和与顶部上期总计始终对得上。

## 维度与过滤

| 维度 `dim` | 分组列 | 过滤参数 | 行的展示 |
|---|---|---|---|
| `model` | `usage_logs.model`（原始列，与仪表盘一致） | `model` | 模型名（`key` 即模型名） |
| `team` | 用户**当前**成员行的 `team_id`，无成员行为 0 | `team_id`；`unassigned=1` 选团队 0 | 团队名称、团队代码 |
| `app` | `gatex_api_key_apps.app_name`（Key 的应用名），无记录为 `''` | `app`；`app_unnamed=1` 选未标注应用；两者互斥 | 应用名（`key` 即应用名，未标注为 `0`） |
| `user` | `usage_logs.user_id` | `user_id` | 显示名（无则邮箱）、邮箱、团队 |
| `api_key` | `usage_logs.api_key_id` | `api_key_id` | Key 名称、掩码、所属用户与团队；附带 `app_name` |
| `group` | `usage_logs.group_id`，未分组为 0 | `group_id`；`no_group=1` 选未分组；两者互斥 | 分组名称（`groups` 表只有 `name`，无 `code`，故 `detail` 为空） |

其余可选筛选：`q`（≤100 字符、合法 UTF-8、禁 NUL 字节）在**当前维度的展示标签与其 detail** 上做大小写不敏感子串匹配。

`team_id` 只匹配该团队本身，下级团队各自成行。

已知限制：

- `usage_logs` 不记录请求发生时的团队，团队按用户当前所在团队计算（`gatex_members.native_user_id` 唯一），调换过团队的成员，历史用量计入新团队（三期做事件快照 / SCD2）。
- 应用名不是 Key 的固有属性而是 GateX 的标注（`gatex_api_key_apps`，`api_key_id` 为主键），改标注只影响之后的透视结果，不改变历史用量本身。

## 时间窗口与同期对齐

- 日历周期：`period=day|week|month` + `date=YYYY-MM-DD`（缺省为今天），按 `timezone` 计算；周从周一开始，月为自然月。对比窗口为上一个同类周期（上个月按其自身天数）。
- 自定义：`start_time`、`end_time`（同仪表盘的读法，半开区间，也接受 `YYYY-MM-DD`），对比窗口为紧邻其前、同样长度的一段。
- **进行中周期按已流逝时长对齐**（复用业务看板的 `BusinessWindowOf`）：快照时刻按分钟截断（保留午夜首分钟保护），本期截断到快照时刻，上期按等长流逝时长截断并受上期自身末端约束。窗口类外新增 `effective_end`、`prev_effective_end`、`is_partial`、`elapsed_days`。
- **纯未来窗口拒绝**（`400 GATEX_INVALID_RANGE`）：没发生的时段不返回 0 对 0 的假对比。
- 两个窗口都受 93 天上限约束。

## 指标

可加指标：请求数、输入（未命中缓存）、缓存写入、缓存读取、输出、总输入（`total_input_tokens` = 输入 + 缓存写入 + 缓存读取，与「仪表盘用量排行」口径一致）、总 token（四者之和）、花费（`actual_cost`，只计 >0 的行）。

每行另外给出：

- `token_share` / `request_share` / `cost_share`：相对**当前切片合计**的占比，不受 `q` 与 `presence` 影响。
- `context_reuse_rate`（缓存读取 / 总输入）、`avg_tokens_per_request`（总 token / 请求数）、`cost_per_million_tokens`（花费 / 总 token × 1e6）：分母为 0 时为 `null`，前端显示 `—`，排序时两个方向都排最后。
- `delta_requests` / `delta_tokens` / `delta_cost`：本期减上期。
- `token_contribution` / `cost_contribution`：`(本期 - 上期) / (切片本期合计 - 切片上期合计)`，分母为 0 时为 `null`；正值为同向拉动，负值为逆向对冲。
- `prev`：上期名次（同一排序下、上期有用量的行中的名次；上期无用量为 `null`）、上期请求数、总 token、花费。
- `member_id`（行用户的 GateX 成员 id，Key 维度为 Key 属主的）：供团队「调用明细」穿透使用。
- `dropped`：上期有用量、本期归零。

## 消费项（清零项）与 presence

- `presence=active`（默认）| `all` | `dropped`。
- 无论取何值都返回 `dropped_count`（上期有用量、本期为 0 的实体数）与 `dropped_prev_totals`（这些实体的上期请求、token、花费合计）。
- `totals` / `prev_totals` 恒等于「当前切片（维度筛选内）未施加 `q`、未施加 `presence`」的全量总计，保证搜索或切清零态时占比分母不失真；`total` 是施加 `presence` 与 `q` 后命中的行数。
- 名次：本期有用量的行按当前排序赋 `rank >= 1`，清零行 `rank = 0`（前端显示 `—`）。名次只在本期有用量的行中计算，与 `presence` / `q` 无关。

## 排序

`sort_by` 可选 `requests`、`input_tokens`、`output_tokens`、`cache_creation_tokens`、`cache_read_tokens`、`total_tokens`（默认）、`total_input_tokens`、`cost`、`delta_requests`、`delta_tokens`、`delta_cost`、`context_reuse_rate`、`avg_tokens_per_request`、`cost_per_million_tokens`；`sort_order` 默认 `desc`。可空比率列两个方向都 `NULLS LAST`；并列时按总 token 降序、请求数降序、键升序，服务端与内存排序使用同一套并列规则。

服务端分页（默认每页 20），`page_size` 上限 5000 供 CSV 导出一次读取。

## 缓存

- 全平台与团队接口统一接入仪表盘的 30 秒 single-flight 缓存，键前缀 `pivot:`，键含 scope（`team_id` / `subtree` / 平台管理员标志）、窗口（含 `effective_end`、`prev_effective_end`）、维度与全部筛选，但**不含排序、翻页、`q`、`presence`**。
- 常规列表（`page_size` ≤ 100）缓存的是整个切片（单切片行数上限 5000）：翻页、改排序、搜索、切清零态都在内存里完成，零 SQL 命中。
- 切片超过 5000 行，以及导出（`page_size` > 100）改由 Store 排序、过滤、分页，不占缓存槽位；导出沿用请求 context，调用方取消即可中断查询。
- 团队接口先校验范围（越界 `404 GATEX_NOT_FOUND`）再查缓存，取不到他队的热缓存。
- 应用名一旦成功落库（`teamsvc.SetKeyApp`，覆盖 `PUT /team/keys/:id/app` 与外部同步的批量导入/改名/清空），立即清理 `biz:` 与 `pivot:` 两个前缀。失效由服务层回调触发、`gatex.Module` 装配（`team.SetOnKeyAppChanged(m.api.InvalidateKeyAppCache)`），与写入来源无关。

## 接口

- 全平台：`GET /gatex/admin/dashboard/pivot`，仅平台管理员，`Heavy`。
- 团队：`GET /gatex/team/teams/:id/usage/pivot?subtree=1`，团队管理员（平台管理员亦可）。范围与 `TeamUsage` 的合计一致：团队（或其子树）内所有成员行（含已软删除）的用户，同一只读事务内先解析成员 `native_user_id` 数组再以 `= ANY(...)` 过滤；非平台管理员看不到上游管理员的用量。团队不在调用者范围内返回 404。任何过滤都只在范围内生效，越界过滤得到空结果，`filter_labels` 也不会回填他队名称。

参数错误返回 400 `GATEX_INVALID_REQUEST`（`ErrInvalidPivot`），区间错误沿用 `GATEX_INVALID_RANGE`、`GATEX_RANGE_TOO_LARGE`，超时沿用 `GATEX_USAGE_QUERY_TIMEOUT`。

## 前端

`/pivot`（菜单「用量与计费 → 用量透视」，团队管理员和平台管理员可见）。平台管理员可在「全平台 / 团队」间切换；团队管理员只看自己的团队（可含下级）。页面提供：日/周/月/自定义窗口（自定义在发请求前预校验倒置、超 93 天、起始日晚于今天）、进行中窗口的截断时刻与「较上期同期」文案、六个维度的独立筛选芯片（可单独移除，展示名优先取服务端 `filter_labels`）、维度内防抖关键词搜索、「本期活跃 / 含清零项 / 仅看清零 (N)」切换、列设置（缓存细分、输入复用率、单次均耗、每百万 Token 成本、增量贡献度默认隐藏）、随排序指标族联动的占比条与增量列、零计费环境自动隐藏费用卡与费用列、行内指定维度下钻与「查看调用明细」穿透、以及带 429 退避重试与条件变化自动中止的 CSV 导出。全部状态保存在地址栏（`views/pivot/pivotState.ts`），可刷新、可分享，旧 `path=` 链接继续可用。

## 代码

- 后端：`backend/internal/gatex/usage/pivot.go`（契约与聚合）、`usage/pivot_page.go`（排序、presence、关键词、比率与标签）、`httpapi/handlers_pivot.go`
- 测试：`usage/pivot_test.go`（集成）、`usage/pivot_window_test.go`（单元）、`gatex/pivot_integration_test.go`（HTTP）
- 前端：`gatex-web/src/api/usagePivot.ts`、`views/pivot/`、mock `api/mock/pivotData.ts`
