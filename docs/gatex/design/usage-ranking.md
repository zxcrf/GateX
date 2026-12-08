# 用量排行（用户 / API Key）

2026-12-07 设计。设计稿由 Fable 只读代码后给出，主会话抽查了引用的代码，用户确认了三项决定。

## 需求

仪表盘的全平台视角和团队视角都要有「用户用量排行」和「API Key 用量排行」两张表：

- 每一列都能升序和降序排列，既能看出谁用得多，也能看出谁没怎么用。
- 窗口内零用量的成员和 Key 也要列出来。
- 具备企业控制台常见的能力：列设置、搜索、筛选、分页、跳到明细、导出。

## 用户的决定（2026-12-07）

1. Token 沿用仪表盘口径：总 Token = input + output + cache_creation + cache_read，和统计卡、趋势图一致。它不是 TPM 限流口径（只算 input + output），表头提示里写明含缓存。
2. 默认按总 Token 降序，并列时依次按请求数降序、id 升序。全平台原来默认按请求数，这次改掉。
3. CSV 导出这期做，放在最后一个切片。

## 现状

全平台视角：

- `PlatformDashboardBody.vue` 里的 `UserRanking`，数据来自 `/gatex/admin/dashboard/users-ranking`，对应 `usage.UserRanking`。
- 只能降序，排序项固定 4 个。
- 数据从 `usage_logs` 出发聚合，所以零用量的人不会出现。
- 没有 Key 维度。

团队视角：

- `TeamDashboardView.vue` 的成员表数据来自 `TeamUsage.by_member`，从成员表出发，零用量的人有行。
- 列可以在前端排序，但缺这些：默认排序、分页、搜索、Key 维度、排序状态写进地址栏。

## 页面

- 两种视角都在原来的位置放一张「用量排行」卡片，卡片内用分段控件切换「按用户 / 按 API Key」，地址栏参数为 `rank=users|keys`。
- 共享组件 `views/dashboard/parts/UsageRanking.vue`（新增）。表格用 `GxDataTable` 的 `server-side-sort` 模式。`Column` 新增可选字段 `defaultHidden`，用来设置默认隐藏的列。
- 地址栏记录排序：全平台页用 `sort_by` 和 `sort_order`；团队页的列表状态占用了这两个名字，改用 `rank_sort` 和 `rank_order`（见切片 3）。旧地址里的 `sort_by=requests|tokens|cost|ttft` 继续认。
- 零用量行：数字显示 0，延迟显示 `-`，整行用次要文字色。延迟列为空的行在升序和降序下都排在最后（`NULLS LAST`）。
- 卡片副标题显示「共 N 人，其中 M 人有用量」。
- 筛选：
  - 关键词：用户表搜邮箱和姓名，Key 表搜 Key 名称、成员邮箱和成员姓名。
  - 用量：全部 / 有用量 / 零用量。
  - 全平台视角跟随页面已有的模型筛选；团队视角跟随已有的团队和「含下级」筛选。
- 分页：服务端分页，默认每页 10 条，可选 10 / 20 / 50 / 100。
- 跳到明细：

  | | 全平台 | 团队 |
  |---|---|---|
  | 用户 | `/platform/dashboard/users/:userId` | `/usage/team?member=…` |
  | Key | `/platform/dashboard/users/:userId?key=…` | `/usage/team?key=…` |

- 导出：按当前筛选和排序一次读出全部行（一页，最多 5000 行），生成 CSV（见切片 4 实现记录）。
- 本期不做：行内操作、多列组合排序、保存视图、环比、全平台视角下的团队筛选、按模型展开。

### 列

用户表：

- 默认显示：#、成员、团队（只在全平台视角或勾选「含下级」时出现）、请求数、输入 Token、输出 Token、总 Token、费用、最近使用、首 Token、TPOT。
- 默认隐藏：缓存命中率、ISL、Prefill ISL、OSL。
- 首 Token 和 TPOT 显示卡片上「延迟分位」开关选中的分位（P50–P99，默认 P90），见 [user-performance.md](user-performance.md)。

Key 表：

- 默认显示：#、Key（名称加掩码值）、所属成员、团队、分组、状态、请求数、输入 Token、输出 Token、总 Token、费用、最近使用。
- 默认隐藏：首 Token、TPOT、ISL、Prefill ISL、OSL、创建时间。按其中一列排序时，该列会显示出来。
- 已删除的 Key 只要窗口内有用量就照常列出，并加「已删除」标签。

## API

两个新增接口，返回结构相同：

- 团队视角：`GET /gatex/team/teams/:id/usage/ranking`。挂在 `mgr` 组，带 `Heavy`。时间参数为 `start`、`end`、`timezone`，另有 `subtree`。窗口最长 93 天。
- 全平台视角：`GET /gatex/admin/dashboard/ranking`。挂在 `ad` 组，带 `Heavy`，走 dashboard 30 秒缓存（`page_size` 超过 100 的导出请求除外，见切片 4）。时间参数为 `start_time`、`end_time`、`timezone`，另有 `model`、`group_id`。

两个接口共用的参数：

| 参数 | 说明 |
|---|---|
| `dim` | `user` 或 `key` |
| `q` | 搜索关键词 |
| `usage` | `all`、`active` 或 `idle` |
| `sort_by` | 只接受白名单里的列 |
| `sort_order` | `desc` 或 `asc` |
| `page`、`page_size` | 卡片翻页最多 100；`page_size` 上限 5000，供导出一次读完 |

返回：`{ dim, items, total, all, active, page, page_size, sort_by, sort_order, totals, unlisted }`。其中 `totals` 是所有匹配行的合计，不只是当前页；`all` 和 `active` 不受用量筛选影响（见切片 2 的 Fable 评审）。Key 只返回掩码值，明文不出库。

权限：

- 团队接口：先 `GetTeamByIDRaw` 取团队，再用 `domain.InScope` 判断调用者能否访问。不在作用域内的一律返回 404，和团队不存在时一样。普通成员在 `RequireTeamAdmin` 这一步就得到 403。非平台调用者看不到上游管理员。
- 全平台接口：`AdminScope`。

## 查询

新增 `backend/internal/gatex/usage/ranking.go`，整个排行一条 SQL：

1. `base`：先取出要列出的主体，也就是成员或 Key，按团队或团队子树和关键词过滤。
2. `agg`：对窗口内的 `usage_logs` 按 `user_id` 或 `api_key_id` 聚合。
3. 用 `base` 左连接 `agg`，用窗口函数算出 `total`、`active` 和合计，然后排序（列名只从白名单映射里取）、分页。

全平台视角的 `base` 还要并上窗口内有用量、但没有在册成员的上游用户，这些行的 `known=false`。

不新增索引，现有的 `idx_usage_logs_user_created`、`idx_usage_logs_api_key_created_at`、`idx_usage_logs_created_at` 已经够用。语句超时取 `DashboardQueryTimeout`。

如果大窗口下的 EXPLAIN 不达标，退路是分两段查：先只算求和、排序和分页，再只对当前页的 id 补算延迟。

## 切片

1. 后端：`usage.Ranking` 加团队接口，包括单元测试和集成测试（零用量、双向排序、空值排序、筛选、越权返回 404 或 403、Key 不泄露明文、合计与 `TeamUsage` 一致）。
2. 全平台接口，加共享组件 `UsageRanking.vue` 和 `defaultHidden`，并替换 `PlatformDashboardBody` 里的 `UserRanking`。
3. 团队页接入：成员表换成共享组件，`teamUsageFields` 加上 `key`。
4. CSV 导出。

旧接口 `users-ranking` 先保留一个版本，等没有调用方了再删（已于 2026-12-07 删除，见下文「删除旧接口」）。

## 切片 1 实现记录（2026-12-07）

后端：`usage/ranking.go` 的 `TeamRanking`，接口 `GET /gatex/team/teams/:id/usage/ranking`（`httpapi/handlers_ranking.go`）。`store.maskedKeyExpr` 已导出为 `store.MaskedKeyExpr`。

实现时定下的细节：

- 列出的主体和 `TeamUsage.ByMember` 相同：在册成员的所有状态（含已移出），团队未软删。软删成员和软删团队成员的用量放在返回值的 `unlisted` 里，不受筛选影响。无筛选时 `totals + unlisted` 等于 `TeamUsage` 的合计（测试覆盖）。
- `total` 和 `active` 都按当前全部筛选（关键词和用量）计算。`totals` 也一样。
- 「最近使用」取上游 `api_keys.last_used_at`，不受时间窗口限制；用户行取其所有 Key 中最晚的一个。
- 缓存命中率 = 缓存读 ÷（输入 + 缓存写 + 缓存读），没有输入时为空。
- 每行带 `rank`，即在整个排序结果里的名次（从 1 开始），前端「#」列直接用。
- `sort_by` 白名单：
  - 两种维度共用：`requests`、`input_tokens`、`output_tokens`、`cache_creation_tokens`、`cache_read_tokens`、`total_tokens`、`cost`、`cache_hit_rate`、`last_used_at`、`ttft_p50`、`ttft_p75`、`ttft_p90`、`ttft_p95`、`ttft_p99`、`tpot_p50`、`tpot_p75`、`tpot_p90`、`tpot_p95`、`tpot_p99`、`isl`、`prefill_isl`、`osl`、`member`、`team`。其中 P75、P95、P99 与 ISL 三项是 12-07 补上的，见 [user-performance.md](user-performance.md)。
  - 只有 Key 维度：`key`、`group`、`key_status`、`key_created_at`。
  - 旧名 `tokens`、`ttft`、`actual_cost` 分别映射到 `total_tokens`、`ttft_p90`、`cost`。
  - 可为空的列在两个方向上都排在最后。并列时依次按总 Token 降序、请求数降序、id 升序。
- 页码超出范围时，`items` 为空，但仍返回计数和合计。`page_size` 超过上限时按上限处理（切片 4 起上限为 5000）。
- 参数不合法时返回 400，错误为 `usage.ErrInvalidRanking`。`q` 的校验和成员搜索相同：最多 100 个字符，不能有 NUL，必须是合法 UTF-8。
- 已删除的 Key：上游删除时会把 Key 值改写成墓碑串，所以这类行的 `masked_key` 为空。
- 排行查询和「未列出」合计在同一个只读事务里执行，用的是同一个快照。

### Fable 评审（2026-12-07）

已修复：
- `q` 未校验，传 NUL 时返回 500；
- 已删除 Key 的掩码取自墓碑串；
- 两条语句不在同一个快照；
- 按分组排序时，没有分组的 Key 排到了前面；
- 作用域参数的编号靠注释约定，改为通过同一个 `param` 函数统一编号。

已补测试：
- 子树、平台身份、已软删的目标团队三种情况下，与 `TeamUsage` 的对账；
- 最近使用、分组、TPOT 三列的排序；
- HTTP 响应体里不含 Key 的明文。

### 性能实测（`TestMeasureRanking`，`GATEX_MEASURE=1`）

数据规模：根团队子树 5000 名成员，各有一个 Key，共 200 万行用量，全部是流式请求、带首 Token 时间；另有 100 万行非成员用量。

| 查询 | 耗时 |
|---|---|
| 首次查询（冷） | 约 4.5 s |
| 按总 Token 排序 | 1.8 s |
| 按 TTFT P90 排序 | 2.2 s |
| 翻到第 300 页 | 1.7 s |
| Key 维度 | 2.3–2.6 s |
| `TeamUsage`（对照） | 2.4–3.1 s |

结论：远低于 15 s 的超时，暂时不采用「分两段查」的退路。用户维度带关键词时，聚合只读命中的成员。

## 切片 2 实现记录（2026-12-07）

后端：`usage.PlatformRanking`，接口 `GET /gatex/admin/dashboard/ranking`（`httpapi/handlers_ranking.go`），走仪表盘的 30 秒缓存。缓存键包含全部排行参数。

- 列出的范围：全平台所有在册成员（任何状态，含上游管理员），所在团队未软删；再加上窗口内有用量、但不属于任何在册成员的上游用户（Key 维度则是这类 Key），这些行标 `known=false`。软删成员的用量也走这条路，显示为上游用户，所以全平台的 `unlisted` 恒为 0，`totals` 等于窗口内全部用量。
- 筛选：`model` 按原始 `model` 列过滤，与当时的 `UserRanking`（已删除）一致；`group_id` 按用量行的分组过滤。筛选只作用于用量；在册行即使没有匹配的用量也照常列出，未知行只在有匹配用量时出现。
- 每行新增 `known` 字段；团队视角下恒为 `true`。
- 用户维度并列时的 tie-break 改为按上游用户 id（native_user_id），不再用 member_id，两种维度统一。
- 按团队排序时，没有团队的行在两个方向上都排在最后。

前端：
- `api/usageRanking.ts`：类型定义，`getPlatformRanking` 和 `getTeamRanking`。
- 共享组件 `views/dashboard/parts/UsageRanking.vue`：
  - 维度分段控件；
  - 关键词搜索（防抖）、用量筛选（全部 / 有用量 / 零用量）；
  - `GxDataTable` 服务端排序；
  - 分页，每页 10 / 20 / 50 / 100；
  - 零用量行用次要文字色，副标题显示「共 N 人，其中 M 人有用量」。
- 地址栏：`rank=keys` 表示 Key 维度，`sort_by` 和 `sort_order` 记录排序，旧名 `tokens`、`ttft` 仍然认。组件只在用户改动时写地址栏，挂载时不写，避免和页面自己的写入互相覆盖。页面重写地址时会保留这三个参数。
- `GxDataTable` 新增两个属性：
  - `Column.defaultHidden`：列第一次出现时默认隐藏，之后以用户在「列设置」里的选择为准；
  - `rowClass`：设置整行样式，行被设为次要色时，单元格也跟着变色。
- `PlatformDashboardBody` 改用 `UsageRanking`，不再逐行查询成员信息。删掉了 `UserRanking.vue`、`getUsersRanking` 和相关类型。后端的旧接口 `users-ranking` 保留一个版本。
- 跳转：点成员打开 `/platform/dashboard/users/:native_user_id`；点 Key 打开同一页面，带 `?key=`。
- mock：`api/mock/rankingData.ts` 是通用排行引擎；`dashboardData.ts` 新增全平台排行路由；`teamData.ts` 的 `rankDirectory` 提供在册成员和 Key 的名录。

验证：
- 后端：`TestPlatformRanking`（服务层）和 `TestPlatformDashboardOverHTTP`（权限、筛选、缓存命中）都通过。
- 前端：`pnpm typecheck` 和 eslint 都通过。全平台仪表盘的 63 项测试通过，其中排行有 8 项新测试；`GxDataTable` 的单元测试也通过。
- 全量前端测试：2475 项中有 5 项失败。
  - `OpsView` 的 3 项：在 main（d77a2077c）上同样失败，是原来就有的问题。
  - `ProvidersView` 的 2 项：单独重跑时通过。
- 用 mock 后端在浏览器里看过两种维度的显示效果。

### 切片 2 的 Fable 评审（2026-12-07）

没有高危问题。以下几条已修，并改动了上面切片 1、2 记录里的几处口径：

- **已移除的成员不再显示成「上游用户」。** 全平台视角下，软删成员和软删团队的成员仍是 `known=false` 行，但要带上本人的姓名、邮箱和团队。新增 `member_purged`、`team_deleted` 两个字段说明属于哪种情况，与 `store.ResolveNativeUsers` 的约定一致。前端标签分别是「已移除」「团队已删除」。只有从来没有成员行的上游账号，才显示「上游用户」并用上游地址。搜索也覆盖本人的邮箱和姓名。`unlisted` 仍恒为 0。
- **「输入 Token」改为含缓存的总输入**，这是用户 2026-11-30 定的全站口径。新增排序键 `total_input_tokens`，即输入、缓存写和缓存读之和，前端「输入 Token」列按它显示和排序。`input_tokens` 仍可用作排序键。
- **表头提示**：`Column.help` 用作表头的悬停说明，表头文字加虚线下划线。输入、总 Token、最近使用和三个延迟列都加了说明。
- **「成员」列按显示的内容排序**：先按姓名排，没有姓名的按邮箱。
- **已删除 Key** 的状态列显示「—」。
- **默认隐藏列与排序**：地址栏里的排序列即使默认隐藏也会显示出来。两种维度各保留一张表，用 `v-show` 切换，所以各自的「列设置」切换维度后不会丢。
- **列首次点击的方向**：`Column.firstSort` 决定点表头第一次按哪个方向排。排行里数值列先降序，文字列先升序。
- **计数口径**（问题 2）：返回值新增 `all`。`all` 和 `active` 只受关键词影响，不受用量筛选影响；`total` 仍按全部筛选计算，用于分页；`totals` 也仍按全部筛选。副标题「共 N 人，其中 M 人有用量」用 `all` 和 `active`。这一条改掉了切片 1 记录里「`total` 和 `active` 都按全部筛选」的说法。
- **缓存键**：先规范化查询（补默认值、把旧排序名映射成新名），每个字段用 `%q` 拼接。这样 `sort_by=tokens` 和默认排序共用同一条缓存，`q` 也不会和其他字段串在一起。
- **刷新按钮**：点刷新后，要等排行也读完才停止转圈。排行自己的搜索和翻页不会让刷新按钮转圈。
- `rowClass` 不再写死某一种颜色：设了行样式的行，单元格一律继承行的颜色。

补的测试：
- 从来不是成员的账号、软删团队的成员、关键词和模型筛选同时使用；
- 全平台 Key 排行的响应里没有 Key 明文；
- 缓存键规范化；
- 翻页时切换每页条数；
- 已删除 Key 和已移除成员的显示；
- 切换维度后列设置还在；
- 改时间窗口后排序仍然保留；
- `firstSort` 和 `help` 两个新属性的单元测试。

全平台（宽模式）实测，数据同上：3M 行窗口内全量聚合约 2.1–2.9 s；带关键词时仍要聚合整个窗口，约 1.4 s（团队视角带关键词只要 60 ms）。离超时很远，暂时不做「按窗口缓存未分页结果」的优化。

没有修的两条：
- 评审提到的「请求被取消后查询仍会跑完」，是仪表盘缓存的单飞机制本来就这样设计的。
- 团队管理员频繁点击可能触发 `Heavy` 限流（每人每分钟 60 次）。这条到切片 3、4 再看。

验证：
- 后端：`usage`、`store`、`gatex` 三个包的集成测试全部通过。
- 前端：类型检查和 eslint 都通过，全量 2479 项测试全部通过（`OpsView` 这次也通过了）。

## 切片 3 实现记录（2026-12-07）

团队页 `TeamDashboardView` 的成员表换成了共享组件 `UsageRanking`。统计卡、趋势、模型分布、「费用最高的成员」图和团队表都不变，仍然读 `GET /usage`。

- **请求参数**：排行用的团队、日期范围和「含下级」与统计卡完全一致。两边都不自己指定 `timezone`，由 `api/http.ts` 统一补上浏览器的时区，所以按同样的日期边界取数，合计能对上；测试检查了每个成员行的数字都和 `by_member` 相同。（最初记录写成「不传时区、按服务器时区」，是错的，已改正。）
- **团队列**：只在勾选「含下级」时显示。
- **未列出合计**：「已移除成员」这一行改用排行接口返回的 `unlisted`，通过组件新增的 `footer` 插槽显示在卡片底部。
- **成员状态标签**：组件新增了状态标签，已移出或已停用的在册成员会显示，两个视角都适用。原来团队表里有这个标签。
- **地址栏**：这个页面的列表状态已经占用了 `sort_by` 和 `sort_order`，所以排行在这里改用 `rank_sort` 和 `rank_order`（组件新增 `sortKeys` 属性）；维度参数仍然是 `rank`。
  - `useListPage` 新增 `quietKeys` 选项：列出的参数会在地址栏规范化时保留下来；只有这些参数变化时，不会重新读取列表，也不会改写地址栏。
  - 实现时发现：`useListPage` 原来的路由监听返回的是新数组，所以地址栏任何参数变化都会触发回调。
- **刷新**：点「搜索」时排行也会重新读取；改团队、日期范围或「含下级」时，排行跟着刷新。
- **跳转**：点成员打开 `/usage/team`，带上 `member`、`team`、`subtree` 和日期范围；点 Key 再加上 `key`。
  - `teamUsageFields` 新增 `key` 参数，请求时作为 `api_key_id` 传给后端。后端原来就支持按 Key 过滤，不用改。
  - 调用明细（团队）的筛选栏新增「API Key」下拉框，选了成员（或者链接里带了 Key）才出现，选项是该成员的 Key（`GET /members/:id/keys`）。不在列表里的 Key 显示为「密钥 #id」。换成员、换团队或切换「含下级」时，Key 筛选会被清掉。
- **mock**：新增 `GET /gatex/team/teams/:id/usage/ranking`，复用团队用量路由的 `by_member`，所以两边数字一致。Key 维度下，每个成员的用量都记在他的第一个 Key 上。
  - mock 的调用记录用的 Key id 和 `keysOf` 的 Key id 不是同一套，所以在 mock 里从排行点 Key 打开明细时可能是空的。真实后端没有这个问题。
- 删掉了已经不用的 `dash.users` 文案。

验证：
- 类型检查和 eslint 都通过，全量前端测试 2481 项全部通过。
- 团队页排行的测试重写了，覆盖：
  - 与 `/usage` 的数字对账；
  - 输入 Token 含缓存，表头有说明；
  - 点表头由服务端排序，地址栏写 `rank_sort`，不会重新读取统计卡；
  - 维度和排序可以从地址栏读出；
  - 点成员和 Key 的跳转；
  - 已移出成员的标签和未列出合计；
  - 「含下级」时显示团队列；
  - 点「搜索」后重新读取。
- 调用明细新增了 Key 筛选的测试。
- 用 mock 后端在浏览器里看过团队页的排行，并试过从 Key 跳到明细。

### 切片 3 的 Fable 评审（2026-12-07）

没有高危问题。已修：

- **`quietKeys` 测试**：
  - 补了组件级测试：页面挂载、`apply`、`search`、`reset` 之后这些参数都还在；只改它们不会重新读取列表，也不会改写地址栏；和列表自己的参数一起改时，只读取一次。
  - 补了页面级测试：在排行里排好序后，再勾选「含下级」，地址栏里的排序参数还在。
  - 另外修了一处：只改 quiet 参数时，组件记录的「期望地址」没有同步更新，导致下一次写地址栏时多写一次重复地址。
- **「重置」**：「重置」现在也会让排行重新读取。原来筛选条件本来就是默认值时，点重置只刷新了统计卡。
- **卡片跟随地址栏**：卡片原来只在挂载时读一次地址栏。现在地址栏在卡片外被改掉时（比如点「团队」标签回到不带参数的地址，或浏览器前进、后退），卡片会跟着恢复默认排序并重新读取；卡片自己写入的地址不会当成外部变化。
- **加载中不能点旧行**：新结果回来之前，变暗的旧行不能点击，避免拿新的筛选条件去打开旧结果里的成员。
- **错误提示**：读取失败时显示服务端的原因，比如触发 Heavy 限流返回的 429，而不再一律显示「加载失败」。
- **卡片与统计卡解耦**：团队页的排行卡片移到了统计卡的错误分支之外。`/usage` 读取失败时，排行和它的搜索、翻页、列设置照常保留。
- **时区说明**：注释、测试和本文里关于时区的说法已改正，见上。
- 其他：
  - 删掉了不再使用的 `team.usage.empty` 和 `team.usage.col.*` 文案；
  - 修正了过时的注释；
  - mock 先检查权限和日期范围，再校验排行参数，顺序与服务端一致；
  - 成员清空后，Key 下拉框不再一直显示加载中；
  - 补了测试：切换团队后排行重新读取，`/usage` 失败时卡片仍在，全平台页显示成员状态标签。

**Heavy 限流（每人每分钟 60 次）的决定**：这次不改限额，只把 429 的原因显示出来。

团队页每次改筛选会发 4 个 Heavy 请求；之后在排行里每排一次序、翻一页、搜一次，各再发 1 个。正常使用远到不了上限。

切片 4 的导出原计划按每页 100 行逐页读，5000 行要 50 个请求，接近每分钟的上限。实际改成一次读完（见切片 4 实现记录），只占 1 个请求；碰到 429 仍按 `Retry-After` 等待后重试。

没有修的，留给以后：

- **从排行跳到调用明细后，成员可能显示成「成员 #id」**：调用明细的成员下拉框只认得搜索结果前 20 名里的人，要按 id 查到名字，需要一个「按 id 取成员」的接口。以前用深链接打开时就是这样，不是这次引入的。
- **「列设置」不跨访问保存**：同一个页面内切换维度不会丢，但刷新或重新进入页面后会恢复默认。原团队表默认显示的缓存命中率、首 Token P50、TPOT P50 现在默认隐藏，与本文「列」一节的约定一致。
- **数字显示**：数字改为紧凑格式（如 464.4K），精确值在悬停提示里；同名成员靠悬停看邮箱来区分。

## 切片 4 实现记录（2026-12-07）

动手前请 Fable 评估了方案，按它的意见改了三处：

- **一次读完，不逐页读。** 每次排行请求都要把整个窗口聚合一遍，耗时与每页条数无关（第 300 页和第 1 页一样慢）。所以导出只发一个请求：`page=1&page_size=5000`。好处是只做一次聚合、只占一个 Heavy 名额、数据来自同一个快照，不会出现翻页时行在页间移动导致的漏行或重复。
- **以服务端实际返回的行数为准。** 服务端会把过大的 `page_size` 静默压到上限，并在返回里写明实际用的值。文件行数少于 `total` 时，在卡片里说明「共 N 行，文件只含按当前排序的前 M 行」。
- **筛选变了就取消导出。** `load` 读的是页面当前的时间窗口和团队。导出过程中如果改了窗口、团队、含下级，或者点了刷新、改了排序、维度、搜索、用量筛选，导出就取消，不会生成混了新旧条件的文件。

后端：

- `usage.MaxRankPageSize` 从 100 改为 5000，新增 `MaxRankViewPageSize = 100`（卡片翻页用）。
- 全平台接口在 `page_size > 100` 时不走仪表盘缓存，直接用请求自己的 context 查。原因有两个：缓存里的读取不会因为调用方取消而停下；几千行的结果会在缓存里占到下一次清扫。
- 测试：两个接口都验证 `page_size=9999` 时按 5000 读，并在返回里写明；全平台导出两次都不命中缓存。`TestMeasureRanking` 加了 5000 行一页的两条测量（没有跑，需要 `GATEX_MEASURE=1`）。

前端：

- `utils/exportFile.ts`：从调用明细导出里抽出的公共部分，包括单元格转义（防公式注入）、BOM、CRLF、下载、限流等待。`usageExport.ts` 改为引用这里，对外接口不变。
- `views/dashboard/parts/rankingExport.ts`：
  - `readRankingExport` 读一次；遇到 429 等待后重试，连续 5 次被拒就放弃；可取消。
  - `rankingRows` 生成 CSV 行，规则如下：
    - 写出该维度的全部列，不只是表格里显示的列；
    - 数字写原始值，时间写本地时间；
    - Key 名称先还原 HTML 转义；
    - 延迟和命中率在表头注明单位（ms、%）。
  - 团队页的「已移除成员」用量写成最后一行，不带排名。只在没有搜索、用量筛选为「全部」时才写，因为这一行不受筛选影响。合计行不写，避免透视表重复计算。
- `UsageRanking.vue`：
  - 新增 `exportLabel` 属性，宿主页面传了才显示导出按钮。
  - 导出按钮在筛选行右侧，导出期间换成「取消导出」，两者宽度相同。
  - 进度和限流等待的提示放在表格状态之上。
  - 导出有自己的状态和 AbortController，不影响卡片的加载状态和刷新按钮。
  - 卡片正在加载或没有数据时，导出按钮不可用。
- 文件名：`用量排行-{用户|API Key}-{label}.csv`，`label` 由宿主页面给出：
  - 全平台：窗口精确到分钟，加上模型，例如 `2026-11-20 00-00至2026-11-21 00-00-gpt-5`；
  - 团队页：团队编码、日期范围，勾选含下级时加「包含下级团队」。
  - 文件名里的 `:` `/` 等字符换成 `-`。
- mock 的 `page_size` 上限同步改为 5000。

验证：

- 后端：usage 包和 gatex 集成测试全部通过。DSN 为 `gatex_test`。gatex 包第一次全量运行有一项失败，没有截到是哪一项；随后全量重跑通过，仪表盘、用量、排行相关测试连跑 3 次也都通过。
- 前端：vue-tsc 和 eslint 都没有报错。全量测试 2499 项全部通过，其中新增 13 项：
  - 导出逻辑 8 项：一次读、429 等待重试、连续被拒后放弃、取消、两种维度的列、已移除成员行、截断判断、文件名清理；
  - 团队页 4 项：按当前排序导出、搜索时不写已移除成员行、429 时提示等待、改筛选时取消；
  - 全平台 1 项：带上模型、按分钟命名。
- 浏览器：用 mock 打开团队页，点导出，检查了下载文件的名字和内容。

### 切片 4 的 Fable 评审（2026-12-07）

结论是可以合并，只有低危问题。核实后修了以下几处：

- **限流等待的提示会停在原地**：等待结束、重新读取时，提示仍然显示「N 秒后重试」。现在等待一结束就换回「正在读取」。
- **取消后仍可能写文件**：读取返回后没有再检查是否已取消。axios 和 mock 被取消时都会直接报错，所以目前碰不到；现在加了检查，取消后一律不写文件。
- **改每页条数会取消导出**：导出总是一次读 5000 行，和卡片每页显示几条无关。现在改每页条数只重读卡片，不影响正在进行的导出。
- **文件里的时间和文件名不在同一个时区**：全平台的文件名按仪表盘时区写时间窗口，文件里的「最近使用」和「创建时间」却按浏览器时区写。现在文件里的时间也按文件名所用的时区写，并在表头注明，例如「最近使用(UTC+8)」。时区由宿主页面传入：全平台用仪表盘时区，团队页用浏览器时区，与它请求数据时用的时区一致。
- **文件名**：控制字符一律替换掉，宿主给的标签最长 120 个字符，因为模型名来自地址栏，可能是任意内容。
- 其他小问题：
  - 导出状态的初始化移进了 `try`；
  - 注释和测试里「out of the cache」的说法改成「bypasses」；
  - 本文 API 一节注明导出请求不走缓存；
  - `usageCsv` 改用公共的 `csvText`。

**实测（`TestMeasureRanking`）**：每页 5000 行和每页 10 行耗时相当，证实「一次读完不比读一页贵」。数据规模与上面「性能实测」相同。

| 窗口 | 维度 | 每页 10 行（团队 / 全平台） | 每页 5000 行（团队 / 全平台） |
|---|---|---|---|
| 7 天 | 用户 | 2.6 s / 2.7 s | 1.8 s / 2.2 s |
| 7 天 | Key | 2.3 s / 2.8 s | 3.0 s / 2.4 s |
| 30 天 | 用户 | 2.1 s / 2.6 s | 1.7 s / 2.3 s |
| 30 天 | Key | 3.1 s / 2.4 s | 2.5 s / 2.3 s |
| 93 天 | 用户 | 2.3 s / 2.2 s | 2.1 s / 2.3 s |
| 93 天 | Key | 2.8 s / 2.7 s | 2.3 s / 3.1 s |

没有修的一条：取消导出时，后端会把被取消的请求记成 503。这是因为导出请求用的是请求自己的 context，而团队接口一直都是这样。只有按 5xx 报警时才会受影响。

补的测试：

- 后端：全平台接口 `page_size=100` 会命中缓存，`page_size=101` 不走缓存。
- 前端：
  - 取消后马上再导出，只生成一个文件；
  - 结果被截断时，提示会出现，卡片条件一变就消失；
  - 导出失败时提示原因，不生成文件，卡片保持原样；
  - 等待结束后提示复位；
  - 时间按指定时区写出；
  - 文件名里的控制字符被替换、标签过长时截断。

## 删除旧接口 `users-ranking`（2026-12-07）

PR #28 合并后，GateX 的 `GET /gatex/admin/dashboard/users-ranking` 已没有调用方，本次删除。上游 sub2api 自带的 `/api/v1/admin/dashboard/users-ranking` 不动。

- 后端删掉了：
  - 路由和处理函数 `dashboardUserRanking`；
  - `usage.UserRanking`、`RankedUser`、`rankOrder`、`RankBy*`、`DefaultRankingLimit`、`MaxRankingLimit`；
  - `ErrInvalidSortBy`、`ErrInvalidLimit` 及其错误映射。
- 前端删掉了 mock 里的这个接口和不再使用的 `desc`。
- 原来基于 `UserRanking` 的测试改用 `PlatformRanking`：
  - 排序、每人的 Token 拆分、延迟和合计：`TestPlatformRankingOnDashboardRows`；
  - 模型下钻的合计一致性；
  - 卡住的流按耗时计入 TTFT。
- 和上游 `GetUserSpendingRanking` 逐行对比的测试随之删除：新查询不再照抄上游，合计改由原始 SQL 核对（`ranking_test.go`）。
- 集成测试改测 `/dashboard/ranking`，并确认旧地址返回 404。

Fable 评审后补的测试：
- 集成测试固定排行响应的字段名：行、顶层、`totals`、`unlisted`，`dim=key` 的 Key 字段；
- 服务层忽略筛选里的 `UserID`、`APIKeyID`；
- 行数，以及模型和分组的组合筛选。

发布顺序：截至删除时，没有任何发布 tag 包含 PR #28；DMZ 在跑的 `gatex-9ccd079f1` 和最新的 `gatex-d77a2077c` 的前端都还在调旧接口。如果本次删除和新前端在同一个版本里发布，滚动升级期间旧页面的排行卡片会得到 404，刷新后恢复。

## 交接（2026-12-07 14:10，从 newapi 会话转过来）

### 当前状态

- 工作树 `/Users/qqz/work/ai-workspace/DIG/GateX-wt-ranking`，分支 `wip/usage-ranking`，基于 main `d77a2077c`。
- （交接时的状态，已过时）当时只有这份文档，代码未写。切片 1 的进展见上文「切片 1 实现记录」。
- 本地 main 已 fast-forward 到 `origin/main`（`d77a2077c`）。
- 用户的三项决定见上文。按 GateX 现行做法：主会话自己实现，不开子代理；每个切片验收后本地提交，不推送。

### 主会话已核对过的代码事实

以下路径相对 `backend/internal/gatex/`。行号和符号是 12-07 14:10 的状态；其中 `UserRanking`、`rankOrder`、`users-ranking` 和 `parts/UserRanking.vue` 都已删除。

**现有排行和团队用量**
- `usage/dashboard.go:386 UserRanking`：从 `usage_logs LEFT JOIN users` 出发聚合，所以没有零用量行。排序白名单 `rankOrder`（`:371`）全是 DESC。
- 延迟列：用 `userLatencyColsNamed`（`:240`）在 CTE 里命名为 `ttft_samples, ttft_p50, ttft_p90, tpot_samples, tpot_p50, tpot_p90`，再用 `UserLatency.dest()` 扫描，新查询可以直接复用。
- 筛选：`DashboardFilter.where(args, "ul.model")`（`:62`）按编号追加参数。
- `usage/usage.go:145 TeamUsage`：先 `GetTeamByIDRaw`，再 `domain.InScope(actorScopePath, team.Path)`，不在作用域内返回 `domain.ErrNotFound`。新的团队排行照抄这段前置检查。
- `usage/records.go:338 scopeIDs` 是同样的授权写法，也可以参考。

**查询和事务的工具函数**
- `usage/records.go:618 readTx(ctx, limit, fn)`：只读的 REPEATABLE READ 事务，带 `statement_timeout`，超时返回 `ErrQueryTimeout`。
- `usage/trend.go:97 eachRow(ctx, tx, fn, query, args...)`
- `usage/records.go likeEscape`：转义 LIKE 通配符，配合默认转义符 `\` 使用。
- 时间窗口检查：用同包里的 `checkRange`；团队接口的窗口最长是 `MaxRange`，即 93 天。

**store 包里的私有函数，usage 包用不了，要在 SQL 里自己写**
- `store.ListOpts.cond()`（`store/members.go:327`）是私有的。它在 SQL 里的等价写法是 `AND NOT EXISTS (SELECT 1 FROM users ua WHERE ua.id = m.native_user_id AND ua.role = 'admin')`。`usage/records.go:741` 的 `recordScopeQuery` 用 `($n OR NOT EXISTS …)` 带了一个 platform 参数，可以照这个写。
- `store.maskedKeyExpr`（`store/upstream_views.go:19`）也是私有的。Key 维度需要掩码，二选一：把它导出成 `store.MaskedKeyExpr`（GateX 自有文件，可以直接改）；或者在 usage 包里复制一份。复制的话要加测试，保证和 `teamsvc.MaskKey` 一致，现有的对照测试可以参考。推荐导出。
- 团队子树的条件：`t.path LIKE $n || '%'`；单个团队：`m.team_id = $n`。成员和团队都要加 `deleted_at IS NULL`。

**表结构（`backend/migrations/gatex_0001_core.sql`）**

| 表 | 字段 |
|---|---|
| `gatex_users` | `id, email, display_name, status, deleted_at` |
| `gatex_teams` | `id, code, name, parent_id, kind, status, path, depth, deleted_at`；`path` 形如 `/1/5/` |
| `gatex_members` | `id, gatex_user_id, team_id, role, native_user_id, status(active/disabled/removed), deleted_at` |

- 成员连 Key：`api_keys k JOIN gatex_members m ON m.native_user_id = k.user_id`，同 `store/upstream_views.go:74 scopedKeyFrom`。分组名用 `LEFT JOIN groups g ON g.id = k.group_id` 取；`api_keys` 上有 `last_used_at`。

**路由（`httpapi/api.go`）**
- 团队用量接口挂在 `mgr` 组，在 `:197` 到 `:200`，例如 `mgr.GET("/teams/:id/usage", a.d.Heavy, a.teamUsage)`。新的 `/teams/:id/usage/ranking` 加在这里。
- 全平台的 `ad.GET("/dashboard/users-ranking", …)` 在 `:296`，新的 `/dashboard/ranking` 加在它旁边。

**前端**
- 全平台排行：`gatex-web/src/views/dashboard/PlatformDashboardBody.vue:28`（挂载）、`:78`（从地址栏读 `sort_by`）、`:139` 到 `:159`（加载与分页）；组件是 `parts/UserRanking.vue`。
- 团队成员表：`gatex-web/src/views/team/TeamDashboardView.vue:87` 到 `:112`；列定义在 `:332` 到 `:344`，目前是前端排序。
- `GxDataTable` 的服务端排序：参考 `views/keys/KeysView.vue:58` 到 `:61`。

### 口径提醒

- 费用：团队页现在用的是上游 batch stats 的口径（`actual_cost > 0`）；全平台排行用的是 `SUM(actual_cost)`。新查询统一用 `SUM(ul.actual_cost) FILTER (WHERE ul.actual_cost > 0)`，同 `usage/trend.go:74`。同时写测试，核对新接口的合计与 `TeamUsage` 的 `TotalCost` 和 `Metrics` 相等。
- 软删除成员的用量：`TeamUsage` 把它们单独计入「未列出」行（`UnlistedCost` 和 `UnlistedUsage`），不出现在成员列表里。新排行的 `base` 只取在册成员，所以 `totals` 会比 `TeamUsage` 的总计少「未列出」这部分。两种处理都可以，但必须二选一：要么接口返回值里单独给出 `unlisted` 合计，要么测试按「在册部分」去对比。推荐单独返回 `unlisted`，团队页的「未列出」行就能直接读它。

### 建议的第一步

切片 1，先写 `usage/ranking.go` 和集成测试。集成测试库用本机 PG 的 `gatex_test`，超级用户是 `qqz`；夹具每个测试建一个 `gx_` 前缀的临时库。注意 DSN 必须带上库名，否则会连到用户自己的 sub2api 库并在上面跑迁移。
