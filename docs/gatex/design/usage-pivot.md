# 用量透视（多维下钻）

把一个时间窗口内的 `usage_logs` 按一个维度分组，同时可按其余维度任意组合过滤；每行附带它在上一周期的名次和用量。下钻就是把点中的行加入过滤条件，再换一个维度分组。

## 维度与过滤

| 维度 `dim` | 分组列 | 过滤参数 | 行的展示 |
|---|---|---|---|
| `model` | `usage_logs.model`（原始列，与仪表盘一致） | `model` | 模型名 |
| `api_key` | `usage_logs.api_key_id` | `api_key_id` | Key 名称、掩码、所属用户与团队 |
| `user` | `usage_logs.user_id` | `user_id` | 显示名（无则邮箱）、邮箱、团队 |
| `team` | 用户**当前**成员行的 `team_id`，无成员行为 0 | `team_id`；`unassigned=1` 选团队 0 | 团队名称、代码 |

另保留 `group_id`（分组）过滤。`team_id` 只匹配该团队本身，下级团队各自成行。

已知限制：`usage_logs` 不记录请求发生时的团队，团队按用户当前所在团队计算（`gatex_members.native_user_id` 唯一），调换过团队的成员，历史用量计入新团队。

## 时间窗口

- 日历周期：`period=day|week|month` + `date=YYYY-MM-DD`（缺省为今天），按 `timezone` 计算；周从周一开始，月为自然月。对比窗口为上一个同类周期（上个月按其自身天数）。
- 自定义：`start_time`、`end_time`（同仪表盘的读法，半开区间），对比窗口为紧邻其前、同样长度的一段。
- 两个窗口都受 93 天上限约束。

## 指标与排序

每行：请求数、输入/输出/缓存写入/缓存读取 token、总 token（四者之和）、花费（`actual_cost`，只计 >0 的行，与用量排行一致）、token 占比与花费占比（相对窗口合计），以及 `prev`：上期名次（同一排序下，仅在上期有用量的行中排名；上期无用量为 null）、上期请求数、总 token、花费。

`sort_by` 可选 `requests`、`input_tokens`、`output_tokens`、`cache_creation_tokens`、`cache_read_tokens`、`total_tokens`（默认）、`cost`；`sort_order` 默认 `desc`。并列时按总 token 降序、请求数降序、键升序。服务端分页（默认每页 20），`page_size` 上限 5000 供 CSV 导出一次读取。

只列出窗口内有用量的行（与用量排行"从成员出发、零用量也列出"不同）。

## 接口

- 全平台：`GET /gatex/admin/dashboard/pivot`，仅平台管理员，`Heavy`，页大小 ≤100 时走仪表盘 30 秒缓存。
- 团队：`GET /gatex/team/teams/:id/usage/pivot?subtree=1`，团队管理员（平台管理员亦可）。范围与 `TeamUsage` 的合计一致：团队（或其子树）内所有成员行（含已软删除）的用户；非平台管理员看不到上游管理员的用量。团队不在调用者范围内返回 404。任何过滤都只在范围内生效，越界过滤得到空结果。

参数错误返回 400 `GATEX_INVALID_REQUEST`（`ErrInvalidPivot`），区间错误沿用 `GATEX_INVALID_RANGE`、`GATEX_RANGE_TOO_LARGE`。

## 前端

`/pivot`（菜单"用量与计费 → 用量透视"，团队管理员和平台管理员可见）。平台管理员可在"全平台 / 团队"间切换；团队管理员只看自己的团队（可含下级）。顶部切换日/周/月并前后翻周期，面包屑显示下钻路径，每一级可点回；表格显示名次及升降、占比条、环比，可按指标列在服务端排序，支持 CSV 导出。全部状态保存在地址栏（`views/pivot/pivotState.ts`），可刷新、可分享。

## 代码

- 后端：`backend/internal/gatex/usage/pivot.go`、`httpapi/handlers_pivot.go`
- 测试：`usage/pivot_test.go`（集成）、`usage/pivot_window_test.go`（单元）、`gatex/pivot_integration_test.go`（HTTP）
- 前端：`gatex-web/src/api/usagePivot.ts`、`views/pivot/`、mock `api/mock/pivotData.ts`
