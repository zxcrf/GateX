# 业务用量看板（Business Token Board）开发设计文档

> **已被取代（2026-12-29，#165 / #167）**：本看板升级为「运营报表」。后端已于 #167 移除
> `/business/rankings` 三榜与 v2 `col_dim` 交叉矩阵，新增 `task_category` 维度与共享体验语义层
> （见 `backend/internal/gatex/usage/business_metrics.go`）；`summary` 不再返回 `models` /
> `request_size_buckets`，`activity.daily[]` 改为按日 `ttft_ms`（右删失 TTFT 均值，#196）。本文档的接口章节
> （§4.4、§4.2 的模型明细/规模分桶）仅作历史参考，前端随之在 #168 重构。
>
> **文档状态**：v1.1 定稿待开发（已吸收首轮开发评审全部 6 项 P0、8 项 P1 与 2 处仓库遗漏；开发完成后依据第 9 节 Checklist 逐项验收）
> **UI 参考原型**：`docs/gatex/design/business-token-board-prototype.html`（本地设计产物，不入库；**方案 A · 运营工作台** 为默认实现基准；接口与布局解耦）
> **设计原则**：100% 网关真实硬数据 · 零猜测 · 零技术排障噪声 · 零业务表结构变更

---

## 1. 背景、定位与明确不做清单（Scope & Non-Goals）

### 1.1 目标角色与解决的问题

本页面面向 **业务运营人员、AI 推广负责人及部门管理者**，支持两种数据视角：

- **平台管理员（`platform_admin`）**：默认查看全平台，可切换任意部门/团队（含下级子树）。
- **团队管理员（`team_admin`）**：仅可查看所属团队及下级子树（遵循既有 `ScopeResolver` 权限边界，屏蔽上游 `role = 'admin'` 账号用量）。

页面只回答 4 个业务问题：

1. **整体用起来了吗？**（累计 Token、调用次数、可比周期环比、覆盖部门数、组织渗透率）
2. **到底谁在用、哪还没用？**（部门排行含高消耗与零用量可见的低渗透待推广、应用 / API Key 排行、活跃用户排行及 Top 5 / Top 10 集中度）
3. **大家怎么用的？**（主力模型占比、单次请求规模分布、Token 读写构成、周内与 24 小时时间规律）
4. **近期服务响应与可用率如何？**（平台视图展示不含客户端错误的可用率与平均响应；团队视图仅展示平均响应及样本数，不下无依据结论）

### 1.2 与现有页面的分工

| 页面 / 路由 | 目标角色 | 核心职责 | 与本页的边界 |
|---|---|---|---|
| `/platform/dashboard` | SRE / 平台运维 | 延迟分位、错误分布、南向供应商账号、实时在途排障 | 本页不展示技术排障与推理性能指标 |
| `/team/dashboard` | 团队管理员 | 单团队基础用量趋势与成员账单明细 | 本页侧重业务采用度、渗透率、读写构成与三榜联动 |
| `/pivot` | 分析/管理员 | 自由维度交叉透视与导出 | 本页为开箱即用的运营总览工作台 |
| `/platform/ops` | 运维管理员 | 实时监控、告警规则与事件处理 | 本页仅在平台视图底部保留一行可用率（不含运维跳链，避免业务视角被引向排障页） |
| **`/business-board`（本页）** | **业务运营 / 管理员** | **业务视角采用度、部门/应用/用户排行、读写/规模/时段形态** | 严格遵循下方「明确不做清单」 |

### 1.3 明确不做清单（评审红线）

开发过程中 **严禁引入** 以下内容，PR 评审直接退回：

1. **不做技术排障指标**：不展示 `TTFT`、`TPOT`、`P50/P90/P95/P99` 延迟分位、`Prefill`、`ISL/OSL`、峰值 RPM、HTTP `429/529` 错码分类明细、告警事件流水、南向供应商账号、队列状态。
2. **不做「对话轮次分布」**：`usage_logs.session_id` 仅在客户端显式传特定 Header 时落库（见 `backend/internal/service/session_id.go`），非全量可信。
3. **不做「业务场景分布」**：不开启二阶段小模型抽样分类，不使用一阶段规则猜测。
4. **不新增 API Key「备注」字段**：不修改 `gatex_api_key_apps` 表结构，仅复用现有 `app_name` 字段（最长 64 字符）。
5. **不做「业务价值参考 / 等效人天 / 文档页数」估算**。
6. **不做「汇报长图模式 / 深色大屏 / 打印 PDF 模式」**：统一使用 GateX 现有浅色/主站 Design System。
7. **不做主观推断式文案**：不得把单次 Token 规模命名为“长文与代码 / 超长深度”，不得给活跃档位贴“重度依赖”标签，不得在模型表加推测性的“适用定位”列，不得在无错误数据时写“运行平稳 / 未发生重大中断”。
8. **严禁硬编码或 Mock 演示数据**：不得效仿 `gatex-web/src/views/finops/finopsModel.ts`。

---

## 2. 总体架构与复用矩阵

### 2.1 数据流与分层

```text
gatex-web (/business-board)
  └── BusinessBoardBody.vue  (useServerZone 就绪后挂载，URL query 双向同步)
        ├── runPanel #1 ──▶ GET /api/v1/gatex/{admin/dashboard | team/teams/:id/usage}/business/summary
        ├── runPanel #2 ──▶ GET /api/v1/gatex/{admin/dashboard | team/teams/:id/usage}/business/activity
        ├── runPanel #3 ──▶ GET /api/v1/gatex/{admin/dashboard | team/teams/:id/usage}/business/rankings
        └── runPanel #4 ──▶ GET /api/v1/gatex/admin/dashboard/error-summary  (仅全平台视图复用，传同窗口与时区)
                                  │
                                  ▼
             httpapi (AdminAuth / TeamScope + Heavy + dashboardServe 30s single-flight cache, key 前缀 "biz:"; 团队视图先校验 scope 再查缓存)
                                  │
                                  ▼
             gatex/usage Service (只读 CQRS，readTx 15s 超时，参数化 SQL)
                                  │
                                  ▼
             PostgreSQL 既有表:
               usage_logs / gatex_teams / gatex_members / gatex_users /
               gatex_gateway_users / api_keys / gatex_api_key_apps / ops_error_logs
```

**分层与缓存失效约束**：
- 严格单向：`handler → service → repository/store`，`internal/service` 从不 import `internal/repository`。
- 全部只读查询集中在 `backend/internal/gatex/usage/`，不修改 `usage_logs` 写入路径，不修改上游业务表结构。
- 若新增任何导出 `Err*` 变量，**必须同步登记在 `backend/internal/gatex/httpapi/errors.go` 的 `errTable`**（`errors_test.go` 有强制断言）。
- **应用名编辑即刻生效**：在 `backend/internal/gatex/httpapi/dashboard_cache.go` 新增 `invalidatePrefix(prefix string)`；全平台与团队业务看板 6 个接口缓存 key 统一以 `"biz:"` 为前缀（团队路由先经 `CheckBusinessScope` 校验越界 404，key 含 `team_id` / `subtree` / `platform`）；`handlers_keys.go` 的 `putKeyApp` 成功写入后调用 `a.dash.invalidatePrefix("biz:")`。前端保存成功时清空 `rankings` 与 `summary` 的 `runPanel` `Memo` 缓存后立即重发请求。

### 2.2 既有能力复用清单

| 能力 | 既有实现位置 | 复用方式 |
|---|---|---|
| API Key 应用名编辑 | `backend/internal/gatex/httpapi/handlers_keys.go` (`putKeyApp`)、`backend/internal/gatex/teamsvc/key_apps.go` (`SetKeyApp`)、`gatex-web/src/api/teamKeys.ts` (`setKeyApp`)、`gatex-web/src/views/keys/KeyAppCell.vue` | 直接复用 `PUT /api/v1/gatex/team/keys/:id/app` 与 `KeyAppCell.vue`，服务端成功后主动清 `"biz:"` 缓存 |
| 服务可用率错误数据 | `backend/internal/gatex/usage/error_summary.go` (`ErrorSummary`)、`backend/internal/gatex/usage/model_providers.go` (`Availability` 口径) | 仅全平台视图调用 `GET /api/v1/gatex/admin/dashboard/error-summary`，**必传** `start_time`、`end_time`、`timezone`、`granularity=day` |
| 周期与窗口底层计算 | `backend/internal/gatex/usage/pivot.go` (`PeriodWindow` / `CustomWindow`)、`backend/internal/gatex/httpapi/handlers_dashboard.go` (`dashboardRange`)、`backend/internal/gatex/httpapi/httputil.go` (`strictLocation`) | handler 的 `businessWindow(c)` 只解析参数；裁切与等长前缀在 `usage.BusinessWindowOf`（不直接复用 `pivotWindow`，因本页缺省 `month`、拒绝 `day`、且需处理进行中周期截断） |
| 30s 并发去重缓存 | `backend/internal/gatex/httpapi/handlers_dashboard.go` (`dashboardServe`)、`backend/internal/gatex/httpapi/dashboard_cache.go` | 全平台与团队 6 接口均走 `dashboardServe`（key 以 `"biz:"` 开头；团队路由先做 `CheckBusinessScope`），新增 `invalidatePrefix` 供 `putKeyApp` 主动失效 |
| 模糊搜索转义 / Key 脱敏 | `backend/internal/gatex/usage/records.go` (`likeEscape`, `readTx`)、`backend/internal/gatex/store/upstream_views.go` (`MaskedKeyExpr`) | SQL 必须使用 `store.MaskedKeyExpr`，严禁明文 Key 离开数据库 |
| 数字/比例格式化 | `gatex-web/src/components/house/format.ts` (`formatCompact`, `formatHitRate`, `formatNumber`, `formatMoney`) | 全页统一复用 `formatCompact`（`K/M/B`）与 `formatHitRate`（保留 1 位小数，仅精确 0/100 才显示 `0%`/`100%`），严禁自造 `万/亿/M` 混用规则 |
| 折线图与趋势 | `gatex-web/src/components/charts/LineChart.vue`、`BarChart.vue`、`DonutChart.vue` | `LineChart.vue` **原生支持 `dashed: true` 多系列**，日均线直接作为第二条虚线系列传入，峰值日信息放在卡片副标题栏，**零改动 `LineChart.vue`** |
| 前端状态机与时区 | `gatex-web/src/views/dashboard/panel.ts` (`runPanel`)、`gatex-web/src/views/dashboard/useServerZone.ts`、`gatex-web/src/utils/serverZone.ts` (`withZone`)、`gatex-web/src/utils/exportFile.ts` | 独立 loading/error/retry，切窗口 abort 旧请求 |

---

## 3. 核心指标口径与边界契约（Single Source of Truth）

### 3.1 时间窗口与进行中周期处理（P0-1）

参数解析由 `handlers_business_board.go` 的 **`businessWindow(c)`** 完成（只负责 `period` / `date` / `start_time` / `end_time` 与错误映射）；**裁切、等长前缀与 `elapsed_days` 计算集中在 `usage.BusinessWindowOf(period, start, end, prevStart, prevEnd, now, loc)`**，便于复用与单测：
- `period` 缺省值为 **`month`**，仅允许 `month` \| `week` \| `custom`（显式拒绝 `day`，返回 `400 GATEX_INVALID_REQUEST`；这与 `pivotWindow` 缺省 `custom` 且允许 `day` 不同，故不直接复用 `pivotWindow`）。
- 基于 `usage.PeriodWindow` / `usage.CustomWindow` 算出自然周期 `[start, end)` 与 `[prev_start, prev_end)` 后，与快照时刻 `now`（`time.Now().In(loc)`）比较：
  - **进行中周期（`is_partial = true`，即 `end.After(now)` 且 `start.Before(now)`）**：
    - `effective_end = now`（所有当前周期聚合 SQL 的上界为 `effective_end`，而非 `end`）。
    - `elapsed_days`：`start` 至 `now` 在 `timezone` 下的已过自然日数（含今天，例如 10 月 3 日查本月至今，`elapsed_days = 3`）。
    - **对比窗口改为等长前缀**：`prev_effective_end = min(prev_end, prev_start.Add(effective_end.Sub(start)))`（注意跨月天数不同如上月 28 天而本月第 30 天时用 `min` 截断）；前端环比文案显示「**较上月同期**」/「**较上周同期**」。
    - **日均计算**：`daily_avg = total / elapsed_days`（而非整月 30/31 天）。
    - **`daily` 数组**：仅补齐 `start` 到 `now` 当天的已过自然日，**绝不补出未来零值柱子**。
    - **快照按分钟截断**：`effective_end = now.Truncate(time.Minute)`（窗口开始晚于该分钟、或截断落到本地当天 `00:00:00` 时退回精确 `now`），使同一窗口的缓存键稳定、30s 缓存可命中且午夜首分钟不漏算当天；`elapsed_days` 仍按自然日计算。
  - **已结束完整周期（`is_partial = false`，即 `!end.After(now)`）**：
    - `effective_end = end`，`prev_effective_end = prev_end`。
    - `elapsed_days` = 完整自然日数；前端环比文案显示「较上月」/「较上周」/「较上期」。
  - 若自定义窗口 `start >= now`（纯未来窗口）：返回 `400 GATEX_INVALID_RANGE` 或全零空态（约定：禁止 `start >= now` 以外的非预期对比，约定返回 `400 GATEX_INVALID_RANGE` 更清晰）。
- **范围上限**：`[start, end)` 与 `[prev_start, prev_end)` 均受 `usage.MaxRange`（**93 天**）约束。
- **时区强制对齐**：所有日期桶、周几（`ISODOW 1..7`）、小时桶（`0..23`）和用户活跃自然日统一使用 `timezone` 参数，**禁止**直读 UTC 预聚合表 `usage_dashboard_daily` / `usage_dashboard_hourly`。

### 3.2 权限隔离与唯一成员谓词（P0-4）

核实仓库现状：
- `RemoveMember`（`backend/internal/gatex/store/members.go`）移除成员时仅执行 `UPDATE gatex_members SET status = 'removed'`，**不会**写 `deleted_at`。
- `gatex_members.deleted_at` 实际映射自 `public.team_memberships.purged_at`（`backend/migrations/gatex_0033_shared_identity.sql`）。

因此，必须抽出**唯一**的「在编 / 历史兜底」SQL 谓词常量，供 **部门榜、组织渗透率、活跃频率三档** 三处共同使用：

```sql
-- 在编有效成员（Onboarded / Listed）：
--   m.id IS NOT NULL AND m.deleted_at IS NULL AND m.status <> 'removed' AND t.deleted_at IS NULL
--   （团队视图且 !platform 时，另加：NOT EXISTS (SELECT 1 FROM gatex_gateway_users ua WHERE ua.id = m.native_user_id AND ua.role = 'admin')）
--
-- 历史 / 未归属兜底（Fallback）：
--   上述条件的严格补集（明确包含 m.status = 'removed'、无 member 行、purged 成员、已软删团队）。
```

- **全平台视角（`platform_admin`）**：`usage_logs` 范围覆盖全量记录（含上游 admin 与兜底账号），保证 `在编各部门 + 兜底行` 在全量无截断无搜索时严格等于全平台总计。
- **团队视角（`team_admin` 或 `platform_admin` 切团队）**：
  - 校验 `domain.InScope(actorScopePath, team.Path)`，越界返回 `domain.ErrNotFound`（`404 GATEX_NOT_FOUND`）。
  - `subtree=1`（默认）：`t.path LIKE likeEscape(team.Path) || '%'`；`subtree=0`：`m.team_id = team.ID`。
  - `!platform` 时剔除上游 `role = 'admin'` 的用量与成员行。

### 3.3 部门归属（当前态）、零用量部门与兜底行（P0-2 & P0-3）

- **归属策略**：`usage_logs` 不存储请求发生时的 `team_id`，按成员**当前**所在团队归属；页面口径说明显式标注。
- **从团队/在编成员出发（解决零用量部门遗漏）**：部门榜必须以范围内未软删 `gatex_teams`（按直接子团队子树聚合）及其在编 `gatex_members` 作为主集合，再 **`LEFT JOIN`** 窗口内的 `usage_logs` 聚合结果。因此 `total_members > 0` 但 `requests = 0`、`penetration = 0` 的活部门**必须**出现，并在 `dept_sort=low_penetration` 下排在最前。
- **兜底项**：存在兜底用量（补集）时，额外追加 1 条 `is_fallback = true` 行（`team_id = 0`）。
- **守恒与截断分离**：
  - `rankings.departments` 返回独立字段 `totals`（当前范围全量，不受 `dept_limit` 和 `q` 影响）、`total_departments`（命中的具名部门数，随 `q` 变化、不含兜底行）、`truncated`（是否因 `dept_limit` 截断）、`others`（仅当 `q == ""` 且 `truncated == true` 时汇总被截断部门的 `{ team_count, requests, total_tokens, cost }`，否则为 `null`）。
  - **守恒公式**：仅当 `q == ""` 时满足 `SUM(items) + COALESCE(others, 0) === departments.totals === summary.totals`；带 `q` 搜索时严禁宣称与全量总计守恒。

### 3.4 组织渗透率

- **在编总成员数 `total_members`**：满足 3.2 节唯一「在编有效成员」谓词的去重 `native_user_id` 数。
- **在编活跃成员数 `active_members`**：上述在编集合中，窗口 `[start, effective_end)` 内至少有 1 条 `usage_logs` 的去重 `native_user_id` 数。
- **窗口内全部活跃账号 `active_users_total`**：窗口内范围内去重 `ul.user_id` 总数（含兜底账号，仅作核对说明，**不作渗透率分子**）。
- **渗透率**：`penetration = active_members / total_members`；`total_members == 0` 时返回 `null`（前端显示 `—`，**禁止**显示 `0%`）。

### 3.5 Token 读写构成（P0-5：严格区分两个复用指标）

所有单条与汇总记录均满足恒等式：

```text
total_tokens         = input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens
total_input_tokens   = input_tokens + cache_creation_tokens + cache_read_tokens
new_input_tokens     = input_tokens + cache_creation_tokens   （前端：新输入内容）
context_reuse_tokens = cache_read_tokens                       （前端：上下文复用）
output_tokens        = output_tokens                           （前端：模型生成输出）
```

必须 **严格分开** 以下两个字段名与前端文案，禁止混用：

| 字段名 | 公式 | 用途 | 文档样例值 |
|---|---|---|---|
| **`context_reuse_rate`**（**输入复用率**） | `cache_read_tokens / total_input_tokens`（分母 0 返回 `null`） | KPI 卡片副信息、模型明细表（使用 `formatHitRate` 渲染） | `3480.12M / 6600.62M = 0.5272` → **`52.7%`** |
| **`context_reuse_share`**（**复用 Token 占总量**） | `cache_read_tokens / total_tokens`（分母 0 返回 `0`） | **仅用于**「Token 读写构成」三段条（`new_input_share + context_reuse_share + output_share === 100%`） | `3480.12M / 7047.12M = 0.4938` → **`49.4%`** |

### 3.6 使用轻重程度（单次请求规模分桶）

对每条 `usage_logs` 计算 `req_tokens = ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens`（**全部采用中性规模文案，不猜用途**）：

| 桶 key | 条件 | 前端中性文案 |
|---|---|---|
| `light` | `1 <= req_tokens <= 2000` | `≤ 2K` |
| `medium` | `2001 <= req_tokens <= 10000` | `2K–10K` |
| `heavy` | `10001 <= req_tokens <= 50000` | `10K–50K` |
| `ultra` | `req_tokens > 50000` | `＞ 50K` |
| `zero_token_requests` | `req_tokens = 0` | 单独计数提示（不计入四档百分比分母） |

- **守恒校验**：`light + medium + heavy + ultra + zero_token_requests === totals.requests`。

### 3.7 活跃频率三档分布（P1：三档阈值，消除 8–9 天空桶）

统计每个满足 3.2 节「在编有效成员」谓词的用户在 `[start, effective_end)` 内的去重活跃自然日数 `active_days`（按 `timezone` 切日），按 `elapsed_days` 选择档位（统一中性文案）：

| 模式 | 窗口已过天数 `elapsed_days` | 低频 (`low`) | 常规 (`regular`) | 高频 (`high`) |
|---|---|---|---|---|
| `short` | `<= 7` | `1` 天 | `2–3` 天 | `≥ 4` 天 |
| `medium` | `8..14` | `1–2` 天 | `3–5` 天 | `≥ 6` 天 |
| `standard` | `>= 15` | `1–2` 天 | `3–9` 天 | `≥ 10` 天 |

- **守恒校验**：`low.users + regular.users + high.users === active_members`。

### 3.8 费用与零计费自适应

- 费用沿用 GateX 上游口径：`cost = COALESCE(SUM(ul.actual_cost) FILTER (WHERE ul.actual_cost > 0), 0)`。
- 前端计算 `hasCost = totals.cost > 0 || prev_totals.cost > 0`；为 `false` 时隐藏费用 KPI 卡与表格费用列，并在口径说明注明「当前为内部零计费环境，费用列已自动隐藏」。

### 3.9 服务健康度（P0-6：诚实口径 + 排除客户端 4xx）

- **`avg_duration_ms`**：`AVG(ul.duration_ms) FILTER (WHERE ul.duration_ms > 0)`（无样本为 `null`）；样本数 `duration_sample_count` 为 `int64`，无样本时为 `0`。
- **平台视图**：并发调用既有 `GET /api/v1/gatex/admin/dashboard/error-summary`，**必须传齐全参**：
  - `start_time = window.start`
  - `end_time = window.effective_end`
  - `timezone = response.timezone`
  - `granularity = day`
  - 仅当 `errors.available === true` 时，**排除客户端错误**（对齐 `model_providers.go` 的 `Availability` 定义）：
    - `service_failed = classes.upstream + classes.upstream_429 + classes.upstream_529 + classes.platform`（即 `sla - classes.client`）
    - `denominator = totals.requests + service_failed`
    - `availability = denominator > 0 ? totals.requests / denominator : null`
  - 当 `errors.available === false` 时显示「可用率暂不可用」，**绝不显示 `100%`**；**不提供**「查看运维详情 →」快捷链接（运维入口在侧栏「运维监控」，运营页不引导排障）。
- **团队视图**：**不请求** `error-summary`；底部仅展示 `平均响应 Xs（基于 N 次调用）`（无样本显示 `—`），**不展示**“运行平稳 / 未发生重大中断”文案，**不展示**任何运维跳转入口。

---

## 4. 后端详细设计（API 契约 + SQL + 性能护栏）

### 4.1 路由与公共参数

共 6 条只读路由，均挂 `a.d.Heavy` 限流且均经 `a.dashboardServe`（缓存 key 前缀 `"biz:"`，30s TTL，single-flight，`putKeyApp` 统一失效）；全平台路由位于 `ad` 组，团队路由位于 `mgr` 组（`TeamScope` + `RequireTeamAdmin`，查缓存前必先调用 `CheckBusinessScope` 防止越界读热缓存，key 含 `team_id` / `subtree` / `platform`）。

| 路由 | 权限 | 用途 |
|---|---|---|
| `GET /api/v1/gatex/admin/dashboard/business/summary` | `platform_admin` | 全平台概览、对比期、规模分桶、模型明细 |
| `GET /api/v1/gatex/admin/dashboard/business/activity` | `platform_admin` | 全平台日趋势、DAU、活跃三档、周几与 24h |
| `GET /api/v1/gatex/admin/dashboard/business/rankings` | `platform_admin` | 全平台部门 / 应用·API Key / 用户三榜 |
| `GET /api/v1/gatex/team/teams/:id/usage/business/summary` | `team_admin` / `platform_admin` | 团队（或子树）概览、对比期、规模分桶、模型明细 |
| `GET /api/v1/gatex/team/teams/:id/usage/business/activity` | `team_admin` / `platform_admin` | 团队（或子树）日趋势、DAU、活跃三档、周几与 24h |
| `GET /api/v1/gatex/team/teams/:id/usage/business/rankings` | `team_admin` / `platform_admin` | 团队（或子树）部门 / 应用·API Key / 用户三榜 |

**公共查询参数（由 `businessWindow(c)` 校验）**：

| 参数 | 必填 | 默认值 | 说明 |
|---|---|---|---|
| `timezone` | 否 | `UTC` | IANA 时区名（`strictLocation`） |
| `period` | 否 | `month` | 仅允许 `month` \| `week` \| `custom`（拒绝 `day`） |
| `date` | 否 | 当天 | `YYYY-MM-DD`，`period=month\|week` 时使用 |
| `start_time` / `end_time` | 条件必填 | — | `period=custom` 时必填，半开区间 `[start, end)` |
| `subtree` | 否 | `1` | 仅团队路由生效，`1` 含下级子树、`0` 仅本团队 |

**错误码约定（对齐 `backend/internal/gatex/httpapi/errors.go`）**：
- `400 GATEX_INVALID_REQUEST`：`period`/`date`/`timezone`/`dept_sort`/`key_mode`/`limit`/`q` 非法
- `400 GATEX_INVALID_RANGE`：`end <= start` 或 `start >= now`
- `400 GATEX_RANGE_TOO_LARGE`：当前或对比窗口超过 93 天
- `404 GATEX_NOT_FOUND`：团队不存在或不在 `actorScopePath` 范围内
- **`503 GATEX_USAGE_QUERY_TIMEOUT`**：`readTx` 超过 `DashboardQueryTimeout`（15s）（`usage.ErrQueryTimeout` 在 `errors.go` 映射为 HTTP `503`，非 504）

---

### 4.2 接口 1：`business/summary`

```json
{
  "window": {
    "period": "month",
    "start": "2026-09-01T00:00:00+08:00",
    "end": "2026-10-01T00:00:00+08:00",
    "effective_end": "2026-10-01T00:00:00+08:00",
    "prev_start": "2026-08-01T00:00:00+08:00",
    "prev_end": "2026-09-01T00:00:00+08:00",
    "prev_effective_end": "2026-09-01T00:00:00+08:00",
    "is_partial": false,
    "elapsed_days": 30
  },
  "timezone": "Asia/Shanghai",
  "snapshot_at": "2026-09-30T10:00:00Z",
  "totals": {
    "requests": 145639,
    "total_tokens": 7047120000,
    "new_input_tokens": 3120500000,
    "context_reuse_tokens": 3480120000,
    "output_tokens": 446500000,
    "context_reuse_rate": 0.5272,
    "new_input_share": 0.4428,
    "context_reuse_share": 0.4938,
    "output_share": 0.0634,
    "cost": 12450.32,
    "avg_duration_ms": 12340.5,
    "duration_sample_count": 145400
  },
  "prev_totals": {
    "requests": 117900,
    "total_tokens": 5708100000,
    "cost": 10085.10
  },
  "adoption": {
    "active_members": 111,
    "total_members": 163,
    "active_users_total": 114,
    "penetration": 0.681,
    "covered_teams": 15,
    "active_keys": 28,
    "named_keys": 19,
    "distinct_apps": 12
  },
  "request_size_buckets": {
    "light": 68800,
    "medium": 11900,
    "heavy": 26900,
    "ultra": 37800,
    "zero_token_requests": 239
  },
  "models": [
    {
      "model": "DeepSeek-V4-Flash-1M",
      "requests": 24124,
      "call_share": 0.1656,
      "total_tokens": 2654000000,
      "token_share": 0.3766,
      "avg_tokens_per_request": 110014.9,
      "context_reuse_rate": 0.562,
      "cost": 4777.20,
      "avg_duration_ms": 21400.2
    }
  ]
}
```

- `models` 按 `total_tokens DESC, requests DESC, model ASC` 排序，使用原始列 `usage_logs.model`；**不包含**推测性的定位描述字段。
- `avg_tokens_per_request` 仅基于有 Token 的请求还是全部请求需固定：统一为 `total_tokens / requests`（`requests == 0` 返回 `null`）。

---

### 4.3 接口 2：`business/activity`

```json
{
  "window": { "...": "同 4.2" },
  "timezone": "Asia/Shanghai",
  "daily": [
    { "date": "2026-09-01", "requests": 1240, "total_tokens": 68200000, "cost": 122.4, "dau": 18 }
  ],
  "peak_dau": 38,
  "peak_date": "2026-09-15",
  "activity_tiers": {
    "mode": "standard",
    "tiers": [
      { "key": "low",     "min_days": 1,  "max_days": 2,    "users": 30, "share": 0.2703 },
      { "key": "regular", "min_days": 3,  "max_days": 9,    "users": 46, "share": 0.4144 },
      { "key": "high",    "min_days": 10, "max_days": null, "users": 35, "share": 0.3153 }
    ]
  },
  "weekdays": [
    { "dow": 1, "requests": 18200, "total_tokens": 970000000 }
  ],
  "hours": [
    { "hour": 0, "requests": 320, "total_tokens": 12400000 }
  ],
  "peak_hour": 15
}
```

- `daily` 仅补齐 `start` 至 `effective_end` 所在自然日之间的已过日期（升序零填充，进行中周期**不补未来日期**）。
- `peak_hour`（`*int`）：当窗口内 `total_tokens == 0` 时返回 **`null`**（绝不把 0 点当成峰值）；`peak_date`（`*string`）同理全零时返回 `null`。
- `peak_date`：窗口内 `total_tokens` 最大的自然日（与 `peak_hour` 同口径），不是 `peak_dau` 所在日。
- `weekdays` 固定输出 7 项（`dow = 1..7`，1=周一..7=周日）；`hours` 固定输出 24 项（`hour = 0..23`）。

---

### 4.4 接口 3：`business/rankings`

**独有查询参数**：

| 参数 | 默认值 | 枚举/范围 | 说明 |
|---|---|---|---|
| `dept_sort` | `tokens` | `tokens` \| `low_penetration` | `tokens` 按消耗降序（兜底行置底）；`low_penetration` 从在编部门出发按渗透率升序（0% 零用量部门排最前，排除兜底行） |
| `dept_limit` | `20` | `1..100` | 部门榜返回条数上限 |
| `key_mode` | `key` | `key` \| `app` | `key` 按单个 API Key；`app` 按 `btrim(app_name)` **区分大小写精确匹配**合并（未命名 Key 各自独立成行） |
| `key_limit` | `20` | `1..100` | 应用/Key 榜返回条数上限 |
| `user_limit` | `20` | `1..100` | 活跃用户榜返回条数上限 |
| `q` | `""` | ≤ 100 字符 | 可选关键词，过滤展示名/邮箱/Key 名/应用名 |

**部门榜层级上卷与零用量可见性**：
- 视图根节点为：平台视图取 `kind = 'root'`；团队视图取所选 `teamID`。
- 按根节点的**直接子团队**做子树聚合（团队视图 `subtree=0` 或无子团队时仅展示自身）。
- **根节点直属成员单独成行**：视图根自身的直属成员/用量输出为 1 行（`is_self = true`），否则平台管理员（根团队成员）的用量会丢失、`SUM(items) + others == totals` 不成立。
- **必须**先取范围内全部未软删子团队及在编成员（含 0 请求团队/成员），再 `LEFT JOIN` 用量聚合，确保零用量部门 `requests = 0, total_tokens = 0, penetration = 0`（`total_members > 0`）进入结果集并排在 `low_penetration` 首位。
- `is_fallback` 兜底行在所有排序下都追加在末尾且不参与渗透率排序（它没有在编成员）；它不占 `dept_limit`、不计入 `total_departments`。
- `q` 非空时只过滤有名字的部门/应用/用户，兜底行不输出（`others = null`，不宣称与全量守恒）；兜底行本身没有可搜索的名称。
- 截断时返回 `truncated = true`，当 `q == ""` 时填充 `others`（被截断部门合计，含兜底行规则明确：`dept_sort=tokens` 时兜底行仅在未搜索状态下若超限归入 `others` 或固定置底不占 `dept_limit`；约定：**兜底行独立在末尾输出且不占 `dept_limit` 配额**，这样正常部门严格取前 `dept_limit` 个，剩余正常部门进 `others`）。

响应体：

```json
{
  "window": { "...": "同 4.2" },
  "timezone": "Asia/Shanghai",
  "model_palette_order": [
    "DeepSeek-V4-Flash-1M",
    "GLM-5",
    "DeepSeek-V4-Flash",
    "Qwen3-27B"
  ],
  "departments": {
    "totals": { "requests": 145639, "total_tokens": 7047120000, "cost": 12450.32 },
    "total_departments": 24,
    "truncated": true,
    "others": { "team_count": 4, "requests": 1200, "total_tokens": 42000000, "cost": 65.2 },
    "items": [
      {
        "team_id": 12,
        "team_code": "nmc",
        "team_name": "网管中心",
        "path": "/1/12/",
        "depth": 1,
        "is_self": false,
        "is_fallback": false,
        "requests": 84200,
        "total_tokens": 4120000000,
        "token_share": 0.5846,
        "cost": 7120.5,
        "active_members": 24,
        "total_members": 32,
        "penetration": 0.75,
        "top_users": [
          { "native_user_id": 101, "display_name": "曾为民", "email": "zeng@example.com", "total_tokens": 2032000000 }
        ]
      },
      {
        "team_id": 29,
        "team_code": "legal",
        "team_name": "法务合规部",
        "path": "/1/29/",
        "depth": 1,
        "is_fallback": false,
        "requests": 0,
        "total_tokens": 0,
        "token_share": 0,
        "cost": 0,
        "active_members": 0,
        "total_members": 12,
        "penetration": 0,
        "top_users": []
      }
    ]
  },
  "keys": {
    "mode": "app",
    "unnamed_key_count": 3,
    "total_items": 14,
    "truncated": false,
    "items": [
      {
        "key_id": 0,
        "key_ids": [101, 111],
        "key_count": 2,
        "key_name": "",
        "key_names": ["nmc-alarm-main", "nmc-report-gen"],
        "masked_key": "",
        "app_name": "监控日志分析助手",
        "owner_count": 2,
        "owner_user_id": 0,
        "owner_name": "",
        "owner_email": "",
        "team_count": 1,
        "team_id": 15,
        "team_name": "监控室",
        "requests": 11501,
        "total_tokens": 1345000000,
        "cost": 2390.5,
        "editable": false,
        "model_breakdown": [
          { "model": "DeepSeek-V4-Flash-1M", "total_tokens": 578000000 },
          { "model": "GLM-5", "total_tokens": 412000000 },
          { "model": "__other__", "total_tokens": 355000000 }
        ]
      }
    ]
  },
  "users": {
    "total_users": 114,
    "truncated": true,
    "top5_token_share": 0.734,
    "top10_token_share": 0.833,
    "items": [
      {
        "native_user_id": 101,
        "member_id": 55,
        "display_name": "曾为民",
        "email": "zeng@example.com",
        "team_id": 15,
        "team_name": "监控室",
        "is_fallback": false,
        "active_days": 26,
        "model_count": 4,
        "requests": 12721,
        "total_tokens": 2032000000,
        "avg_tokens_per_request": 159735.8,
        "cost": 3560.2,
        "model_breakdown": [
          { "model": "DeepSeek-V4-Flash-1M", "total_tokens": 780000000 },
          { "model": "GLM-5", "total_tokens": 620000000 },
          { "model": "__other__", "total_tokens": 632000000 }
        ]
      }
    ]
  }
}
```

**合并应用行与编辑权限契约**：
- 跨负责人/跨部门合并：`owner_count`、`team_count` 为去重计数；当 `owner_count == 1` 时填单值 `owner_user_id`/`owner_name`/`owner_email`，否则前端渲染 `M 人`；`team_count` 同理。合并多 Key 行展示 `N 个 Key · M 人 · K 个部门`。
- `editable` 严格对齐 `teamsvc/key_apps.go:SetKeyApp`：
  - `key` 模式：`true` 当且仅当 `api_keys.deleted_at IS NULL` 且 Key 所有者有有效在编/未 purge 成员行位于调用者 scope 内（平台管理员可改任意成员 Key；无成员行账号 Key 为 `false`）。
  - `app` 模式：`key_count == 1` 时继承该单 Key 的 `editable`；`key_count > 1` 时**强制为 `false`**，前端不显示编辑按钮并提示「切回『按单个 API Key』逐个编辑」。

---

### 4.5 核心 SQL 设计要点（纯 `HashAggregate` + 124 位日期位图，零 `COUNT(DISTINCT)` 排序）

- **团队范围预解析**：所有接口先查 `gatex_members` + `gatex_teams`（含 `removed`/软删行与 `gatex_gateway_users.role = 'admin'`），在 Go 侧算出排序去重的 `native_user_id[]`，查询 `usage_logs` 时统一使用 `ul.user_id = ANY($p::bigint[])` 替代相关子查询与 `NOT EXISTS` 反连接，便于命中窗口覆盖索引 / `idx_usage_logs_user_created`。空成员团队直接跳过 `usage_logs` 扫描。
- **窗口覆盖索引**：`gatex_0049_usage_logs_business_board_cover_index_notx.sql` 建 `idx_usage_logs_biz_board_cover ON usage_logs (created_at) INCLUDE (user_id, api_key_id, model, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, actual_cost, duration_ms)`，看板三类扫描只读该索引（`Index Only Scan`，`Heap Fetches: 0`），不再回表。
- **124 位日期位图（`businessDayBitmasks`）**：利用 `MaxRange = 93` 天，用两个非负 62 位 `bigint`（`BIT_OR(1::bigint << diff)`，分别覆盖偏移 `0..61` 和 `62..123`）替代 `COUNT(DISTINCT day)` 与 `(user_id, day)` 交叉分组，消除 PostgreSQL 在低 `work_mem` 下的 `external merge Disk` 排序溢出。`diff` 仍为 `((ul.created_at AT TIME ZONE $tz)::date - $start_date::date)`：实测（500k 行、`work_mem=4MB`）整数偏移写法 `FLOOR(EXTRACT(EPOCH FROM ul.created_at - $start_utc)/86400)::int` 需 449–463ms，而日期相减仅 238–276ms（`EXTRACT(EPOCH FROM interval)` 是任意精度 numeric），故不采用整数偏移，DST 也继续精确。

1. **`summary` 单次当前窗口扫描**（上界 `$2 = effective_end`，对比期用 `prev_start, prev_effective_end`）：
   - 1 次 `GROUPING SETS ((ul.model), (ul.user_id), (ul.api_key_id))` 纯 `HashAggregate`（零 `COUNT(DISTINCT)`），同步算出模型表、总量、时长（`duration_ms::bigint` 防溢出）、规模四档+零 Token、活跃用户集合与活跃 Key 列表；
   - `total_members` / `active_members` / `covered_teams` 在 Go 侧由成员表与活跃用户集合求交；
   - `named_keys` / `distinct_apps` 仅按活跃 Key ID 查 `gatex_api_key_apps`（不扫 `usage_logs`）；
   - 对比期保留 1 次简单聚合扫描。
2. **`activity` 两次单 `GROUP BY` 扫描**（零 `COUNT(DISTINCT)`、零多集合 `Sort`）：
   - Query 1：`GROUP BY date_trunc('hour', ul.created_at AT TIME ZONE $tz)`（最多 `93×24 = 2,232` 组），在 Go 侧同时汇总 `daily`、ISO 周几与 24h；
   - Query 2：`GROUP BY ul.user_id` + 124 位 `BIT_OR` 位图，在 Go 侧同时得出每名用户的去重活跃天数与每日 `DAU`。
3. **`rankings` 单次纯 `HashAggregate` 扫描 + 快照/塑形解耦**：
   - 仅对基础列做 `GROUP BY ul.user_id, COALESCE(ul.api_key_id, 0), ul.model`，一次遍历在 Go 侧同时上卷出账号榜、Key 榜与 `model_palette_order`，并附带 124 位 `BIT_OR` 位图算出每名用户的 `active_days`（`api_key_id = 0` 保留无 Key 记录用于 `model_palette_order`）；
   - `BusinessRankingsSnapshot` 一次性读出扫描结果、成员/团队/Key 元数据与兜底邮箱；`ShapeBusinessRankings` 在内存完成排序（`dept_sort`）、按应用合并（`key_mode`）、关键词过滤、截断与 `others` 计算，30s 缓存 key 只含 scope + window，切换这些参数零 DB 重扫；
   - 部门榜从活团队 + 在编成员出发在 Go 侧按 `path` 前缀上卷，补集归入 `is_fallback = true`；
   - `top5_token_share` / `top10_token_share` 的分母为当前范围全量 `total_tokens`，不受搜索框 `q` 影响。

### 4.6 性能与安全护栏

- 全部读查询走 `s.readTx(ctx, DashboardQueryTimeout, ...)`（`15s` 超时，超限返回 **`503 GATEX_USAGE_QUERY_TIMEOUT`**）。
- 全部 6 条路由挂 `a.d.Heavy` 并走 dashboard 的 30s 缓存（key 以 `"biz:"` 为前缀，single-flight + `putKeyApp` 主动失效；团队路由先经 `CheckBusinessScope` 校验 404）。`summary` / `activity` 缓存完整答案；`rankings` 缓存 `BusinessRankingsSnapshot`，同一 scope + window 的不同 `dept_sort` / `key_mode` / 限额 / `q` 命中同一快照。
- `q` 经 `likeEscape(q)` + `ILIKE $p ESCAPE '\'`；Key 脱敏强制走 `store.MaskedKeyExpr`。
- 越界 `team_id` 返回 `404 GATEX_NOT_FOUND`。

---

## 5. 数据库与菜单迁移（最小改动）

- **业务表零改动**：不新增业务表/列。压测后仅新增 1 个读覆盖索引迁移 `backend/migrations/gatex_0049_usage_logs_business_board_cover_index_notx.sql`（`_notx` + `CONCURRENTLY` 幂等写法，见 4.5）。
- **新增 1 个 Portal 菜单迁移**：`backend/migrations/gatex_0046_portal_menu_business_board.sql`（参照 `gatex_0040_portal_menu_usage_pivot.sql`，`sort_order = 5` 置于 `dashboard` 与 `p-ops` 之间）：

```sql
INSERT INTO portal_menu_items (parent_id,key,labels,icon,description,app,path,roles,path_for,active_for,capability,sort_order,enabled)
SELECT id,'business-board','{"zh-CN":"业务用量看板","en":"Business Board"}','chartBar','面向业务运营的 Token 采用度、部门/应用/用户排行与使用形态看板','gatex','/business-board','["platform_admin","team_admin"]','{}','["/business-board"]','',5,TRUE
FROM portal_menu_items
WHERE key = 'overview'
ON CONFLICT (key) DO NOTHING;
```

- **同步两处测试与夹具**（遗漏必挂 CI）：
  1. `backend/internal/gatex/httpapi/portal_menu.json` 的 `overview.children` 插入同构菜单项。
  2. **`backend/migrations/gatex_portal_menu_test.go`** 的 `seedSQL` 追加读取 `gatex_0046_portal_menu_business_board.sql` 并拼入 `seedSQL`。

---

## 6. 前端详细设计（`gatex-web/`）

### 6.1 路由、菜单与数字格式

- `gatex-web/src/router/routes.ts` 新增 `/business-board`（`roles: TEAM_ROLES`, `layout: 'app'`）；`gatex-web/src/navigation/menu.ts` 在 `overview.children` 紧跟 `dashboard` 添加菜单项。
- **统一格式化函数**（复用 `gatex-web/src/components/house/format.ts`）：
  - Token 与大整数：`formatCompact`（`K / M / B`）与 `formatNumber`
  - 输入复用率 / 渗透率：`formatHitRate`（`null` → `—`）
  - 费用：`formatMoney`
  - 严禁另造混用中文「亿/百万」与英文「M」的私有格式化函数。

### 6.2 组件与目录规划

- `gatex-web/src/api/businessBoard.ts`：TS 类型与 6 个 API 客户端函数（统一 `withZone`）。
- `gatex-web/src/components/charts/StackedBar.vue`（并从 `index.ts` 导出）：纯 SVG/CSS 多段横向堆叠条，props 含 `segments[]`、`ratio`（支持 `sqrt(v/max)` 与 `v/max`），零重型图表库依赖。
- `gatex-web/src/i18n/businessBoard-zh-CN.ts`（并在 `i18n/index.ts` 挂载，同时在 `zh-CN.ts` 补 `nav.businessBoard` / `navDesc.businessBoard`）。
- `gatex-web/src/views/business/BusinessBoardView.vue`：等 `useServerZone().ready` 后挂载 `BusinessBoardBody.vue`。
- `gatex-web/src/views/business/BusinessBoardBody.vue`：URL query 同步 + 4 路独立 `runPanel` 并发请求（`summary`、`activity`、`rankings` 及仅平台视图的 `errorSummary`，后者必传 `start_time`、`end_time: window.effective_end`、`timezone`、`granularity: 'day'`）。
- `gatex-web/src/views/business/businessBoardState.ts`：纯函数层（URL 读写、周期切换、姓名脱敏 `maskDisplayName`、**纯事实型自动速览生成器**、CSV 拼装）。
- `gatex-web/src/views/business/parts/`：
  1. `BoardFilterDock.vue`：范围选择、周期切换（本月至今/上月/本周至今/自定义）、姓名脱敏、复制速览、导出 CSV。
  2. `BoardBriefing.vue`：可折叠纯数字事实型速览（仅输出可由字段直接计算出的句子）。
  3. `BoardKpiStrip.vue`：4 格（零计费）或 5 格（有计费）；Token 副信息展示 **`输入复用率`**（`context_reuse_rate`）与日均（`total / elapsed_days`）；环比文案根据 `is_partial` 区分「较上月同期」/「较上月」。
  4. `BoardTrends.vue`：左 7 列复用 **`LineChart.vue`**（主折线 + `dashed: true` 日均虚线系列，峰值日期与数值放卡片副标题栏，**不改 `LineChart.vue`**）；右 5 列 `BarChart.vue` 展示 DAU + 三档活跃频率（`低频 / 常规 / 高频`）。
  5. `BoardRankings.vue`：三 Tab（`部门排行` | `应用 / API Key 排行` | `活跃用户排行`）：
     - 部门：支持 `高消耗` / `低渗透待推广`；截断时显示 `展示 Top N / 共 M 个部门` 与 `其他部门合计` 行；`total_members === 0` 显示 `—`。
     - 应用 / API Key：支持 `按单个 API Key` / `按应用合并`；**仅** `editable === true` 的单 Key 行渲染 `KeyAppCell.vue`（无备注），`@saved` 后清空 `rankings` 和 `summary` 的前端 memo 并重新拉取（服务端 `putKeyApp` 已清 `"biz:"` 缓存，零延迟生效）；多 Key 合并行显示 `N 个 Key · M 人 · K 个部门`，不渲染编辑按钮。
     - 未标注应用的单 Key 行以 **Key 名称**作标题并加「待标注应用」标签（不再显示「未填写」）；Key 名称也缺失时回退为「负责人 的 API Key」，再退到脱敏 Key；负责人/部门仍由独立列展示。
     - 活跃用户：顶部展示 `Top 5 / Top 10` 占比，支持 `均衡缩放 / 线性缩放` 与 `StackedBar`。
  6. `BoardModelAndProfile.vue`：左「模型占比环 + 明细表」（列：模型 / 调用数 / Token / 单次均耗 / **输入复用率** / 费用可选，无「适用定位」）；右「请求规模分布（`≤2K / 2K–10K / 10K–50K / ＞50K`）+ Token 读写构成三段条（`新输入内容 / 复用占比 / 模型生成输出`，精确求和 = 100%）+ 周几 & 24h」。
  7. `BoardFooter.vue`：平台视图显示 `可用率 XX%（不含客户端错误）· 平均响应 Xs（基于 N 次调用）`（`errors.available === false` 时显示「可用率暂不可用」），**不渲染运维跳链**；团队视图**仅**显示 `平均响应 Xs（基于 N 次调用）`，不写状态结论。底部自动输出数据口径说明。

### 6.3 空态、加载、错误与 `null` 展示规范

| 状态 / 值 | 渲染规范 |
|---|---|
| 整板无流量（`summary.totals.requests === 0`） | KPI 显示 `0`（比率/均值/渗透率按下方 `null` 规则），趋势/模型/排行区域展示统一空态提示「当前范围与周期内暂无调用记录」，但低渗透部门榜仍展示 0% 在编部门 |
| 单面板加载中 | 面板内部骨架屏，不影响其他面板 |
| 单面板失败（含 `503 GATEX_USAGE_QUERY_TIMEOUT`） | 仅该面板清空旧数据并显示错误说明与独立重试按钮 |
| `null` 数值（`penetration`/`context_reuse_rate`/`avg_duration_ms`/`peak_hour`/`prev === 0` 环比） | 统一显示 `—`，严禁回退为 `0%` 或 `100%` 或 `0:00` |
| 榜单截断（`truncated === true`） | 面板头显示 `展示 Top N / 共 M`，部门榜末尾附 `其他 K 个部门合计`（仅无搜索时） |

---

## 7. 开发文件清单总览

| 端 | 动作 | 文件路径 | 职责 |
|---|---|---|---|
| DB | 新增 | `backend/migrations/gatex_0046_portal_menu_business_board.sql` | 新增 `business-board` Portal 菜单项 |
| 后端测试 | 修改 | `backend/migrations/gatex_portal_menu_test.go` | 将 `0046` 并入 `seedSQL` |
| 后端 | 修改 | `backend/internal/gatex/httpapi/portal_menu.json` | 同步 `overview.children` 菜单夹具 |
| 后端 | 修改 | `backend/internal/gatex/httpapi/dashboard_cache.go` | 新增 `invalidatePrefix(prefix string)` |
| 后端 | 修改 | `backend/internal/gatex/httpapi/handlers_keys.go` | `putKeyApp` 成功后调用 `a.dash.invalidatePrefix("biz:")` |
| 后端 | 新增 | `backend/internal/gatex/usage/business_board.go` | `BusinessWindowOf` 窗口裁切、`BusinessSummary` / `BusinessActivity` / `BusinessRankings` 查询、唯一在编谓词与 DTO |
| 后端 | 新增 | `backend/internal/gatex/httpapi/handlers_business_board.go` | `businessWindow` 薄封装 + 6 个 handler + `"biz:"` cache key |
| 后端 | 修改 | `backend/internal/gatex/httpapi/api.go` | 注册 6 条路由 |
| 后端 | 修改 | `backend/internal/gatex/httpapi/errors.go` | 若新增导出 `Err*` 则登记映射 |
| 后端测试 | 新增 | `backend/internal/gatex/usage/business_board_test.go` | 口径、守恒、边界、零用量部门与复用率测试 |
| 后端测试 | 新增 | `backend/internal/gatex/business_board_integration_test.go` | HTTP 权限隔离、越界 404、缓存命中与失效测试 |
| 前端 | 新增 | `gatex-web/src/api/businessBoard.ts` | TS 类型与 6 个 API 客户端函数 |
| 前端 | 新增 | `gatex-web/src/components/charts/StackedBar.vue` | 轻量多段堆叠横向条组件（不改动 `LineChart.vue`） |
| 前端 | 修改 | `gatex-web/src/components/charts/index.ts` | 导出 `StackedBar` |
| 前端 | 新增 | `gatex-web/src/i18n/businessBoard-zh-CN.ts` | 页面中文文案 |
| 前端 | 修改 | `gatex-web/src/i18n/index.ts`、`gatex-web/src/i18n/zh-CN.ts` | 挂载文案与导航词条 |
| 前端 | 修改 | `gatex-web/src/router/routes.ts`、`gatex-web/src/navigation/menu.ts` | 注册 `/business-board` 路由与侧栏菜单 |
| 前端 | 新增 | `gatex-web/src/views/business/BusinessBoardView.vue` | 时区就绪外壳 |
| 前端 | 新增 | `gatex-web/src/views/business/BusinessBoardBody.vue` | 主编排、URL 同步与缓存清理 |
| 前端 | 新增 | `gatex-web/src/views/business/businessBoardState.ts` | 纯函数（状态/脱敏/事实型速览/CSV） |
| 前端 | 新增 | `gatex-web/src/views/business/parts/*.vue` | 7 个业务展示子组件 |
| 前端测试 | 新增 | `gatex-web/src/views/business/__tests__/businessBoardState.spec.ts` | 纯函数单测 |
| 前端测试 | 新增 | `gatex-web/src/views/business/__tests__/BusinessBoardView.spec.ts` | 组件交互、权限隔离与降级测试 |

---

## 8. 测试策略、性能验收与验证命令

### 8.1 后端必测用例（16 项）

1. **进行中周期截断（MTD/WTD）**：当月第 3 日查询时，`is_partial = true`、`elapsed_days = 3`、`daily` 仅 3 个日期无未来零值、环比为上月等长前缀（前 3 日）。
2. **完整周期对比**：查询上月整月时，`is_partial = false`，环比对比再上一个整月。
3. **窗口参数与裁切边界**：缺省 `period` 为 `month`；传 `period=day` 返回 `400`；自定义纯未来窗口返回 `400`；超 93 天返回 `400 GATEX_RANGE_TOO_LARGE`；`BusinessWindowOf` 单测覆盖整月/进行中/自定义/未来/94 天/本地午夜首分钟（`00:00–00:59` 不漏当天）。
4. **零用量部门可见性**：存在在编成员但 `0` 请求的活部门必须出现在 `dept_sort=low_penetration` 首位（`penetration = 0`）。
5. **部门截断与搜索守恒边界**：无搜索且 `dept_limit=1` 时，`SUM(items) + others == departments.totals == summary.totals`、`truncated = true`；带 `q` 搜索时不错误宣称与全量守恒、`others = null`。
6. **`removed` 成员统一归入兜底**：仅有 `status = 'removed'`（`deleted_at IS NULL`）的成员用量必须进入 `is_fallback = true`，不出现在在编部门榜和 `total_members` 分母中。
7. **Token 读写恒等式与双复用率校验**：使用非对称输入输出样例（如文档样例 `3120.50M` 新输入 / `3480.12M` 复用 / `446.50M` 输出），断言 `context_reuse_rate ≈ 0.5272`（`52.7%`）、`context_reuse_share ≈ 0.4938`（`49.4%`），且三项 `share` 之和为 `1.0`。
8. **请求规模分桶守恒**：`light + medium + heavy + ultra + zero_token_requests == totals.requests`；覆盖边界 `0 / 2000 / 2001 / 10000 / 10001 / 50000 / 50001`。
9. **活跃三档 7/8/9/10/14/15 天边界**：三档模式（`short` / `medium` / `standard`）下，`low + regular + high == active_members`，8–9 天窗口 `high` 为 `>= 6` 天（不会恒为 0）。
10. **渗透率零除与兜底**：`total_members == 0` 返回 `null`；存在历史账号时 `active_members <= total_members` 且 `penetration <= 1.0`。
11. **全零流量 `peak_hour` / `peak_date`**：均返回 `null`，不返回 `0` 点。
12. **Key 模式 vs App 合并模式**：同 `app_name`（`btrim` 区分大小写精确匹配）正确合并 Token/调用/模型分段，跨人跨部门准确返回 `key_count`/`owner_count`/`team_count`；`key_count > 1` 时 `editable = false`。
13. **真实 `model_breakdown` 折叠**：`SUM(model_breakdown[].total_tokens) == item.total_tokens`，超 Top 4 折入 `"__other__"`。
14. **集中度分母不变性**：带 `q` 搜索后 `top5_token_share` / `top10_token_share` 仍基于全量计算。
15. **时区对齐**：跨 UTC 午夜数据（如北京时间 `00:30` / `23:30`）落入正确 `daily`、`weekdays`、`hours` 桶。
16. **权限、脱敏、缓存命中与失效**：越界 `team_id` 返回 `404`；非平台剔除上游 admin；无明文 Key；全平台重复读返回 `X-Dashboard-Cache: hit`；`putKeyApp` 成功后下次请求返回 `miss` 且看到新 `app_name`。

### 8.2 前端必测用例（10 项）

1. **进行中周期文案**：`is_partial = true` 时环比显示「较上月同期」/「较上周同期」，日均按 `elapsed_days` 显示。
2. **零计费自适应**：`totals.cost === 0 && prev_totals.cost === 0` 时隐藏费用 KPI 卡与费用列。
3. **可用率口径与降级**：平台视图调用 `error-summary` 必带 `start_time`、`end_time`、`timezone`、`granularity=day`；计算可用率排除 `classes.client`；`errors.available === false` 显示「可用率暂不可用」。
4. **团队视图诚实边界**：不请求 `error-summary`，不出现可用率、“运行平稳”、“未发生重大中断”及运维入口；平台管理员切换到团队视图时同样按「当前视图」而非角色判断；平台视图也不渲染运维跳链。
5. **单一面板失败隔离**：`activity` 返回 `503` 时展示错误与重试，不影响 `summary` 和 `rankings`。
6. **原地编辑 `app_name` 与清缓存**：单 Key 且 `editable === true` 可打开 `KeyAppCell`，保存后清除前端 memo 并刷新 `rankings` 与 `summary`；合并多 Key 行不显示编辑按钮。
7. **姓名脱敏**：开启后页面姓名、无显示名账号的邮箱回退，以及导出 CSV 的姓名与邮箱列均脱敏（邮箱保留域名）。
8. **复用率与占比标签区分**：KPI/模型表使用 `context_reuse_rate`（`52.7%`），三段条使用 `context_reuse_share`（`49.4%`）。
9. **空态与 `null` 展示**：`total_members === 0` 显示 `—`；`peak_hour === null` 显示 `—`；`truncated === true` 显示 `展示 Top N / 共 M`。
10. **URL 状态回放与统一格式化**：刷新保留全部筛选状态；统一走 `formatCompact` / `formatHitRate`。

> 说明：搜索关键词 `q` 为页内状态，不写入 URL（页面刷新或切换 Tab 后清空），因此不属于「URL 回放」范围；`dept_sort` / `key_mode` / `scale` / `mask` / 窗口与范围仍全部回放。

### 8.3 性能验收标准与验证命令

- **性能验收基准**（在代表性测试库如 `usage_logs` 百万行级、并发 5 路请求下验证，而非仅靠 15s 超时兜底）：
  - 对 3 个接口执行 `EXPLAIN (ANALYZE, BUFFERS)`，确认命中 `created_at` / `user_created` / `api_key_created_at` 索引。
  - 目标响应时间：30 天窗口 P95 < **1.5s**，93 天窗口 P95 < **5s**。若不达标，单独评审补复合索引迁移。
- **已完成的内网画像基准与 `EXPLAIN (ANALYZE, BUFFERS)` 实测**（开发机 Docker PostgreSQL 17，`usage_logs` **30 万行** / 100 天 / **400 名成员（含 120 人大部门子树）** / **450 个 Key** / **6 个模型**，`ANALYZE usage_logs` + 保守 `work_mem = '4MB'`，优化前 vs 优化后同机对照）：
  - **93 天单次**：全平台 `summary` 375ms→**340ms**、`activity` 1.159s→**191ms（−84%）**、`rankings` 248ms→**229ms**；120 人团队 `summary` 293ms→**91ms（−69%）**、`activity` 273ms→**101ms（−63%）**、`rankings` 218ms→**102ms（−53%）**。
  - **30 天单次**：全平台 `summary` 134ms→**104ms**、`activity` 167ms→**70ms（−58%）**、`rankings` 117ms→**83ms（−29%）**；120 人团队 `summary` 106ms→**64ms**、`activity` 79ms→**59ms**、`rankings` 67ms→73ms（容器抖动量级，且团队路由已接入 30s 缓存）。
  - **93 天 5 路并发（Service 层直打 DB）**：全平台 `summary` 797ms→**513ms**、`activity` 1.24s→**451ms（−64%）**、`rankings` 475ms→**396ms**；120 人团队 `summary` 455ms→**155ms（−66%）**、`activity` 418ms→**292ms**、`rankings` 343ms→**170ms（−50%）**。
  - **`EXPLAIN (ANALYZE, BUFFERS)`（`work_mem = '4MB'`）**：7 条核心查询（全平台 + 120 人团队）全部走 **`HashAggregate` / `Parallel HashAggregate`（`Batches: 1`，内存 45 kB–1.8 MB）**，**零 `external merge Disk` 磁盘溢出**（`temp read=0 written=0`）；团队查询命中 `idx_usage_logs_user_id`（`Bitmap Index Scan`）。此前版本在 `activity` 与初版 `(user_id, day)` `rankings` 上曾分别产生 17.2 MB 与 21.6 MB 临时磁盘排序，现已彻底消除。
  - **历史百万行参考**（PR #127 时期，20 成员 / 5 模型单次冷读）：30d 337–502ms、93d 1.23–1.78s（优化前）。
  - 复现：`cd backend && GATEX_MEASURE=1 go test -tags=integration -run TestMeasureBusinessBoard -v ./internal/gatex/usage/`（可用 `GATEX_MEASURE_ROWS` 覆盖行数，未设置 `GATEX_MEASURE` 时自动跳过）。
- **#153 覆盖索引与快照实测**（本机 Homebrew PostgreSQL 18.4，`usage_logs` **50 万行** / 100 天 / 400 成员（含 120 人大部门子树）/ 450 Key / 6 模型，`work_mem = '4MB'`，`VACUUM (FREEZE, ANALYZE)` 两遍后同机对照，`GATEX_MEASURE_ROWS=500000`）：
  - 堆 95.3MB / `idx_usage_logs_biz_board_cover` 42.8MB；7 条核心查询全部 **`Index Only Scan`（`Heap Fetches: 0`，`Batches: 1`）**：`summary`、`rankings`、`activity` 小时桶走覆盖索引，只取 `user_id` 的 `activity` 日位图走既有 `idx_usage_logs_user_created`；团队 `ul.user_id = ANY(...)` 查询同样零回表，未误走全历史堆扫。
  - 93 天单次：全平台 `summary` 359→**313ms**、`activity` 433→**295ms（−32%）**、`rankings` 332→**250ms（−25%）**；120 人团队 `summary` 156→**150ms**、`activity` 196→**147ms（−25%）**、`rankings` 162→**136ms（−16%）**。
  - 93 天 5 路并发：全平台 `summary` 410→**334ms**、`activity` 481→**298ms（−38%）**、`rankings` 366→**284ms（−22%）**；120 人团队 `activity` 229→**160ms（−30%）**、`rankings` 169→**150ms（−11%）**。
  - 排序 / 按应用合并 / 关键词 / 限额由 `ShapeBusinessRankings` 在内存完成，30s 缓存 key 只含 scope + window，UI 切参零 DB 重扫（`TestBusinessRankingsCacheSharedAcrossShaping`）。
  - 注：本机 `postgresql.conf` 关闭了 `track_counts`，普通 `VACUUM` 不会写可见性映射，`ANALYZE` 后仍需 `VACUUM (FREEZE)` 才可复现 `Index Only Scan`；生产由 autovacuum 维持可见性映射。
- **验证命令**：

```bash
git fetch origin && git checkout -b feature/business-token-board origin/main
make test-backend
cd backend && golangci-lint run ./...
make test-gatex-web
make build-gatex-web
```

> 个人偏好文件（`AGENTS.md` / `codemap.md` / `.slim/`）与原型文件（`docs/gatex/design/business-token-board-prototype.html`）勿混入生产功能 PR。

---

## 9. 代码评审 Checklist（开发完成后逐项验收）

### 架构、安全与仓库约定
- [ ] 所有新增只读查询在 `backend/internal/gatex/usage/`，未改动 `usage_logs` 写路径及上游业务表结构，未新增 `remark` 字段。
- [ ] 超时映射遵循 `503 GATEX_USAGE_QUERY_TIMEOUT`；新增 `0046` 迁移同时更新了 `portal_menu.json` 与 `gatex_portal_menu_test.go` 的 `seedSQL`。
- [ ] 全平台接口经 `dashboardServe`（key 前缀 `"biz:"`）+ `Heavy`，`putKeyApp` 成功后调用 `invalidatePrefix("biz:")` 主动失效。
- [ ] 团队接口严格校验 `domain.InScope`（越界 404）并剔除上游 `role = 'admin'`；Key 强制使用 `store.MaskedKeyExpr`；搜索经 `likeEscape`。

### 口径与数据正确性
- [ ] 严格执行「明确不做清单」与零猜测红线（无延迟分位/RPM/错码/对话轮次/业务场景/备注/价值人天/汇报长图/Mock/推测性定位文案）。
- [ ] `businessWindow` 正确处理进行中周期截断（无未来零值、等长前缀环比、已过天数日均）且拒绝 `period=day`。
- [ ] 唯一在编谓词含 `status <> 'removed'`，`removed` 成员统一进入兜底；部门榜从在编团队出发 `LEFT JOIN` 用量，零用量部门进入低渗透首位。
- [ ] `departments` 含 `totals` / `truncated` / `others`，仅无搜索时声明守恒。
- [ ] `context_reuse_rate`（输入侧）与 `context_reuse_share`（总 Token 侧）严格区分；活跃三档覆盖 7/8/9/10/14/15 天；全零 `peak_hour` 为 `null`。
- [ ] 平台健康度传同窗口/时区调用 `error-summary` 并排除客户端 4xx，`errors.available=false` 不显示 100%，且不渲染运维跳链；团队视图（含平台管理员切到团队）无可用率、“运行平稳”及运维入口。
- [ ] 姓名脱敏同时覆盖页面邮箱回退与 CSV 邮箱列；`peak_date` 全零时为 `null`、前端显示「—」。

### 前端体验与规范
- [ ] 零计费自动隐藏费用；`null` 与零成员渗透率统一显示 `—`；截断显示 `Top N / 共 M`。
- [ ] 复用 `LineChart.vue`（虚线日均系列，未改动共享组件）、`formatCompact` / `formatHitRate`、`KeyAppCell.vue`（多 Key 合并行不可编辑）及 `@/components/base` barrel；零新增图表库依赖。
- [ ] 保存应用名后清前端 `memo` 并刷新 `rankings` / `summary`；4 个面板通过 `runPanel` 独立加载/失败/重试。

### 测试、性能与构建
- [ ] 后端 16 项、前端 10 项必测用例全部通过；已完成 100 万行 30d/93d 响应时间实测（§8.3），`EXPLAIN (ANALYZE, BUFFERS)` 与并发 5 路验收在预发库补跑。
- [ ] `make test-backend`、`golangci-lint`、`make test-gatex-web`、`make build-gatex-web` 全部通过，无夹带无关文件。
