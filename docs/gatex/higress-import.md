# Higress 迁移：把用户、API Key 和模型权限迁入 GateX

> 日期：2026-12-08。状态：已实现，未在客户现场运行过。

平台管理员在控制台「系统 → Higress 迁移」里配置对方的 MySQL 连接，点「抽取」把数据读进暂存表，处理被标记的 Key，再点「同步」写入正式数据。调用方不用换 Key。

## 开关（默认关闭）

这个功能默认关闭：控制台不显示「Higress 迁移」菜单，直接打开 `/platform/higress-import` 是「页面不存在」，`/api/v1/gatex/admin/higress-import` 下的接口不挂载（404）。要做迁移的现场打开配置项再重启：

- `config.yaml`：`gatex.higress_import.enabled: true`
- 或环境变量：`GATEX_HIGRESS_IMPORT_ENABLED=true`
- k8s：在 `upgrade.env` 里写一行 `GATEX_HIGRESS_IMPORT_ENABLED=true`，执行 `./upgrade.sh`（写进 ConfigMap `gatex-config`，滚动重启）

打开后每个 Pod 启动时有一行日志 `gatex.higress_import: enabled`，可以这样确认：

```bash
kubectl -n gatex logs -l app=gatex --prefix --tail=-1 | grep higress_import
```

菜单只对平台管理员显示。已经登录的平台管理员刷新一下页面就能看到。迁完把值改成 `false` 再重启即可收起：菜单消失、接口 404；暂存表和连接配置留在库里，再打开可以接着用；已经同步进来的成员、Key 和授权是正式数据，不受影响。

## 流程

1. **配置**：填 Higress 的 MySQL 地址、端口、库名、账号、密码，选迁入团队和 Key 分组，保存。「测试连接」会连上去并把取数 SQL 跑一行，不保存任何东西。
2. **抽取**：执行取数 SQL，按规则归并成「一个 Key 一行」写进暂存表，有问题的标记出来。可以反复抽取。
3. **处理**：被标记的 Key 状态是「待处理」，不会被同步。逐个打开，页面会说明问题是什么、怎么解决，改好后选「迁移」或「不迁移」。
4. **同步**：把「待同步」的 Key 写入 GateX：建成员、按原值导入 Key、授权模型。每个 Key 的结果写回暂存表，成功是「已迁移」，失败是「失败」并带原因和处理办法。
5. **重试**：失败项处理后点「重试失败项」放回待同步，再同步一次。

## 归并规则

| Higress | GateX |
|---|---|
| 一个手机号 | 一个成员。邮箱 `<手机号>@139.com`（后缀可配置），显示名取用户名 |
| 一个 Key 值 | 同一明文的 Key，挂在该成员名下。名称取应用名称，没有则取消费者名称，最长 100 字 |
| Key 所在的模型路由 | 成员的模型授权（该成员所有 Key 的模型取并集） |

GateX 的模型授权是按成员给的，不是按 Key。同一个人的多个 Key 模型范围不同时，不能原样搬过来，这些 Key 会被标记出来等待决定。

## 取数 SQL

默认是 Higress 控制台自己的导出 SQL（`higressimport.DefaultQuery`），可以在页面的「取数 SQL」里改。结果按列的别名读取，顺序不限，必须有：`模型名称`、`APIKey`、`用户名`、`号码`；`消费者名称`、`应用名称`、`创建人` 可以没有。

默认 SQL 跨两个库：`higress`（`higress_plugin_key_auth`、`higress_route_tbl`、`higress_plugin_auth_consumer`）和 `maas`（`external_apikey_user_relation`，按 `apikey_name = 消费者名称` 关联出用户名和手机号）。表名都带库名，所以连接里填的「数据库名」只是默认库，填 `higress` 即可；**MySQL 账号需要对这两个库都有 `SELECT` 权限**，缺一个「测试连接」就会报出 MySQL 的原始错误。结果里多出的列（如 `route_id`）会被忽略。

限制：只能是一条 `SELECT`；带写操作关键字（`insert`、`update`、`delete`、`drop` 等）或中间有 `;` 的会被拒绝；执行时用只读事务。连接超时 10 秒，一次抽取最多 3 分钟、50 万行。建议给迁移单独建一个只读的 MySQL 账号。

## 状态和标记

| 状态 | 含义 |
|---|---|
| 待处理 `hold` | 被标记，等待决定，不会同步 |
| 待同步 `ready` | 下次同步会处理 |
| 失败 `failed` | 上次同步在它这里失败，原因在行上；点「重试失败项」后才会再试 |
| 已迁移 `done` | 已写入，带成员 ID 和 Key ID，不能再改 |
| 不迁移 `skip` | 决定不迁 |

| 标记 | 含义 | 怎么解决 |
|---|---|---|
| 模型范围不一致 `scope_differs` | 同一手机号下的几个 Key 可访问的模型不同 | 接受并集就直接「迁移」；要保持区分，把其中的 Key 改成另一个邮箱，成为单独的成员 |
| 未关联用户 `no_user` | 关联不到任何用户 | 填邮箱和显示名后迁移，或不迁移 |
| 缺少手机号 `no_phone` | 有用户名没有手机号，生成不了邮箱 | 同上 |
| 手机号无效 `bad_phone` | 号码不是 11 位手机号 | 同上 |
| 关联多个用户 `multi_owner` | 同一个 Key 关联了多个手机号 | 定一个归属，填邮箱和显示名 |
| 用户名不一致 `name_conflict` | 同一个手机号有多个用户名 | 定一个显示名 |
| Key 格式不符 `bad_key` | 值不符合 GateX 规则（16 至 128 位，只含字母、数字、`_`、`-`、`.`） | 只能不迁移，调用方换新 Key |

常见的同步失败：

| 错误里有 | 含义 | 怎么解决 |
|---|---|---|
| `already exists` | 这个 Key 值在 GateX 已属于别的成员 | 改成对应的邮箱，或不迁移 |
| `removed member` | 该邮箱是迁入团队里已移除的成员 | 先在团队里恢复，或换邮箱 |
| `grant model` | 成员和 Key 已建，模型授权没成功 | 确认模型已发布且可用范围是「指定成员」后重试 |
| `group` | 成员不能用所选的 Key 分组 | 把分组授权给迁入团队，或改用公共分组 |

## 模型

- 只有可用范围为「指定成员」（`granted`）的模型需要授权。可用范围为「全部」的模型所有人都能调，同步不处理，行上会提示「未授权的模型：…」。目录里根本没有的模型也是这个提示，同步前要核对。
- 模型名对不上（旧模型换成了新模型）时，在「模型名对照」里每行写一条 `Higress 模型名=本平台模型编码`；等号后留空表示这个模型不迁移。不分大小写。

## 重复执行

- **抽取**：新出现的 Key 会加入；还没处理过的会按最新数据重新分析；已迁移、不迁移、失败、或管理员改过的 Key 不会被覆盖。
- **同步**：成员按邮箱找，Key 按值找，授权已有的不重复加，所以重复同步不会建出第二份。一轮最多处理 200 个人（8 个并发），页面会自动一轮一轮跑到没有待同步为止，中途可以点「停止」，之后接着同步。
- 同一个实例上，抽取和同步同时只能跑一个；多实例部署时不要两个人同时点同步（后点的会有一部分 Key 失败，重试即可）。

## 数据量

2026-12-08 在本机（8 核，Postgres 和 Redis 在 Docker 里）用 5418 行、5216 个 Key、4407 个人实测：

| 步骤 | 耗时 |
|---|---|
| 抽取 | 约 3 秒 |
| 列表翻页、批量处理 1402 个待处理项 | 不到 0.1 秒 |
| 同步 5108 个 Key（新建 4407 个成员、5308 条授权） | 约 130 秒，零失败 |

同步的时间几乎都在建成员上：8 个并发下每个成员约 0.17 秒，合计每秒约 30 人。关掉数据库提交时的落盘等待后耗时不变，所以瓶颈不在磁盘。具体是密码哈希、团队锁还是别的，还没有做性能剖析。要更快需要改建成员本身（比如批量建成员的专用路径），这次没有做。

待处理项多时不用逐个点：在筛选里选中一个问题，右侧会出现「全部迁移（N）」和「全部不迁移（N）」。「全部迁移」只对「模型范围不一致」「用户名不一致」提供（这两种不需要补信息），而且只处理没有其他问题的 Key；其余问题需要逐个补邮箱，批量只能「全部不迁移」。

## 临时密码

同步新建的成员会得到临时密码，首次登录必须修改。密码只出现在同步接口的返回里，页面在同步结束后一次性显示，可以复制或下载 CSV，关闭后无法再查看，服务端不保存。合成的 139 邮箱收不到邮件，只能线下发给本人。

## 安全

- MySQL 密码存在 `settings` 表的 `gatex_higress_import` 一行里（明文，与邮件服务器密码同样的存法），接口和页面都不返回。
- 暂存表 `gatex_higress_import_keys` 里有 Key 明文（`api_keys` 表也是明文）。列表和详情接口只返回掩码（前 4 位和后 4 位）。迁移结束后可以清空这张表。
- 所有接口只有平台管理员能调，写操作都进审计日志（`gatex.higress_import.*`）。

## 不迁的内容

IP 白名单（Higress 上没有，迁移后另行配置）、限流和配额、调用记录、已删除的 Key 和消费者。

## 接口

都在 `/api/v1/gatex/admin/higress-import` 下，只在开关打开时挂载：

| 方法 | 路径 | 作用 |
|---|---|---|
| GET | `` | 配置（不含密码）和各状态、各标记的数量 |
| PUT | `` | 保存配置；不带 `password` 表示保留原密码 |
| POST | `/test` | 用表单里的值连接并把 SQL 跑一行，不保存 |
| POST | `/extract` | 抽取 |
| GET | `/keys` | 暂存的 Key，可按 `status`、`issue`、`q` 筛选，分页 |
| PATCH | `/keys/:id` | 处理一个 Key：`status`（`ready`/`skip`/`hold`）及名称、邮箱、显示名、模型、说明 |
| POST | `/keys/bulk` | 对某个标记下所有待处理的 Key 统一处理：`issue` + `status`（`ready`/`skip`） |
| POST | `/retry` | 把失败项放回待同步 |
| POST | `/sync` | 同步一轮，返回本轮结果、新成员的临时密码和剩余数量 |

错误码：`GATEX_HIGRESS_IMPORT_INVALID`（400，`data.field` 指出字段）、`GATEX_HIGRESS_IMPORT_SOURCE`（502，Higress 数据库的报错原文）、`GATEX_HIGRESS_IMPORT_BUSY`（409）、`GATEX_HIGRESS_IMPORT_NOT_CONFIGURED`（409）。

## 实现

- `backend/internal/gatex/higressimport`：`analyze.go`（归并和标记）、`config.go`（配置、校验、SQL 检查）、`source.go`（MySQL 取数）、`store.go`（暂存表）、`service.go`（抽取、处理、同步）。
- `backend/internal/gatex/httpapi/handlers_higress_import.go`：接口；`module.go` 里接线，只在 `Options.HigressImport`（`wire.go` 读 `gatex.higress_import.enabled`）打开时构造服务、挂载接口。
- 控制台从 `GET /api/v1/gatex/team/context` 的 `higress_import` 得知开关（只有平台管理员、且开关打开时为 `true`），据此显示菜单和放行路由（`meta.feature`）；本地存的值是旧的时，打开该页面前会再问一次服务端。
- `backend/migrations/gatex_0026_higress_import.sql`：暂存表。
- 同步不直接写正式表，走 `teamsvc.CreateMember`、`teamsvc.ImportKey`、`grants.Grant`，与手工操作是同一条路径。
- 新增直接依赖 `github.com/go-sql-driver/mysql`（v1.9.0，原本已是间接依赖）。
- 控制台：`gatex-web/src/views/platform/higress/`，菜单「系统 → Higress 迁移」，路由 `/platform/higress-import`。

## 验证（2026-12-08）

- 单测（`higressimport`）：每种标记、邮箱和显示名的生成、名称截断、SQL 检查（注释和引号里的关键字不算）、配置校验和密码保留、按别名读列；服务层用假的团队和授权服务跑通抽取 → 处理 → 同步，覆盖 Key 被拒、授权失败、重试、已移除成员、新成员投影未完成时的重试、重复抽取不覆盖已处理项。
- 集成（真实 PostgreSQL 17）：迁移建表；暂存表的每条语句；配置在 `settings` 表里的读写。
- 集成（真实 MySQL 8.0，一次性容器）：按现场的两个库（`higress`、`maas`）和表结构建表，用默认 SQL 原样取数，中文别名、多余的 `route_id` 列、已删除的行和关联记录；库不存在时报出 MySQL 原始错误；密码错误和连不上时的报错里不含密码。这一步发现并修掉了一个问题：连接参数里设 `charset` 会被 MySQL 8 拒绝。
- 集成（真实的团队、Key、授权服务，经 HTTP）：`TestHigressImportOverHTTP`，同步后两个 Key 在同一个上游用户名下、值和分组正确、网关的模型白名单里有授权的模型；已属于他人的 Key 失败且原主不变；处理待处理项后并入已有成员；重复同步不重复创建；非管理员被拒；返回里没有 Key 明文和 MySQL 密码。
- 前端：`HigressImportView.spec.ts`（配置保存和密码不回显、测试连接的报错、抽取后的数量和标记、抽屉里的说明和校验、格式不符只能不迁移、同步后的临时密码和失败说明、重试、筛选）。
- 浏览器走查（本机实例 + 本机 MySQL 造数）：配置、测试连接、抽取、处理、批量处理、同步、失败说明、重试在页面上点过一遍，据此修了状态筛选被挤压、已迁移行仍显示问题标签、失败原因难读三处。
- 没验证：真实的 Higress 库和数据；多实例同时同步。
