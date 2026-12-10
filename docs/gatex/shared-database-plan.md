# GateX 与 AIStack 共用数据库方案

2026-12-10 决定：

- **A** 用户、团队以 AIStack 的表为准，GateX 靠齐；GateX 需要而 AIStack 没有的字段，补到 AIStack 的表上。
- **B** 同一个库、同一个 schema，GateX 的表用 `gatex_` 前缀区分。
- **C** Portal 菜单由接口按角色提供（已完成，见 portal-configuration.md 6.1）。

## 1. 结果长什么样

| 数据 | 合并后放哪 | 说明 |
|---|---|---|
| 用户 | AIStack `users` | 替掉 `gatex_users` |
| 团队 | AIStack `teams` | 替掉 `gatex_teams` |
| 团队成员 | AIStack `team_memberships` | 替掉 `gatex_members` |
| 网关账户 | GateX `gatex_gateway_users` | 就是 sub2api 原来的 `users`，改名保留 |
| 其余 GateX 表 | 加 `gatex_` 前缀 | |

网关账户不能并进 AIStack 的 `users`：一个人在每个团队各有一个网关账户，余额、密钥、用量都记在账户上。它和人不是一对一。

## 2. 补到 AIStack 的字段

草稿：AIStack `backend/migrations/dev/20261210175454006_add_gatex_identity_fields.sql`。

| 表 | 字段 | 用途 |
|---|---|---|
| 三张表 | `gatex_id` | 整数编号。主键仍是 uuid；GateX 的接口、页面地址和业务表全按整数引用，有它就不用改。迁数据时沿用原来的 id |
| `users` | `last_login_at`、`disabled_reason` | 最近登录、停用原因 |
| `teams` | `path`、`depth` | 团队层级。由触发器维护，AIStack 写入时不用管 |
| `teams` | `status` 增加 `disabled` | 可恢复的停用；AIStack 的 `dissolved`（解散）不可恢复，保留 |
| `team_memberships` | `status` | 成员停用 |
| `team_memberships` | `gateway_user_id` | 对应的网关账户；没用过网关的成员为空 |
| `team_memberships` | `created_by_gatex_id` | 谁添加的 |

已有、不用补：`teams.code/kind`、`users.must_change_password`、`users.status`。密码两边都是 bcrypt，直接沿用。

## 3. 两边规则不同的地方

| 点 | AIStack | GateX | 处理 |
|---|---|---|---|
| 平台管理员 | `users.system_role` | 根团队成员 | 以 `system_role` 为准 |
| 团队角色 | owner / admin / member | admin / member | owner 在 GateX 里按团队管理员处理 |
| 默认团队 | 每个用户都在 `system_default` 里 | 没有 | GateX 不显示；只在默认团队里的人不能进 GateX |
| 移除成员 | `deleted_at` | `status='removed'` | 用 `deleted_at` |
| 邮箱 | 可空（手机号注册） | 必填 | 没邮箱的人不能登录 GateX |
| 用户名 | 必填，唯一 | 没有 | GateX 建人时按 AIStack 的规则生成 `user_` + 12 位 |
| 建用户、建团队 | 同时建默认团队成员、钱包、GPUStack 账号任务 | 同时建网关账户 | 见 4.3 |

## 4. 风险

### 4.1 上游迁移会改到 AIStack 的表

GateX 启动时自动跑 sub2api 的迁移，里面写死旧表名（`users`、`audit_logs`）。在共用库里直接跑，`CREATE TABLE IF NOT EXISTS users` 会跳过，后面的 `ALTER TABLE users` 就改到 AIStack 的表上。

- 共用库不跑旧迁移：先在单独的库里迁好、改名，再导入；旧迁移全部标记为已执行。
- GateX 用单独的数据库账号，对 AIStack 的表只有读写数据的权限，没有改结构的权限。
- 合并上游时，新迁移先改表名再入库，用测试拦住没改的。

### 4.2 改名范围

两个真实库对比（预览环境），重名的表只有 **`users` 和 `audit_logs`** 两张。

| 方案 | 改名的表 | 代价 |
|---|---|---|
| 全部加前缀 | 96 张 | 约 145 个代码文件，每次合并上游都会冲突 |
| 只改重名的 | 2 张 | 约 30 个文件，其中 15 个换身份表时本来就要改；看表名分不出其余表是谁的 |

全部加前缀时还有两处撞名：`users` → `gatex_users`（改叫 `gatex_gateway_users`）、`subscription_plans` → `gatex_subscription_plans`（要另起名）。

### 4.3 两个系统写同一张表

AIStack 建用户时会顺带建钱包、GPUStack 账号任务；GateX 直接插表就会漏掉，反过来也一样。做法：**建人、建团队、加成员只在 GateX 做**，AIStack 的用户、团队管理入口关掉；AIStack 侧的连带动作，由 GateX 调 AIStack 的接口完成，或在首次进入 AIStack 时补建。

### 4.4 已经在跑的 GateX

DMZ 的 GateX 承接着正式流量，库里有真实用户和余额。身份表换掉后，它必须同样迁移，或者留在旧版本上。

## 5. 步骤

1. **补字段**：AIStack 迁移。草稿已写好并测试。
2. **GateX 换身份表**：读写 `gatex_users/teams/members` 的代码（23 个文件）改到 AIStack 的表。
3. **改表名**：按 4.2 选定的范围；重做一份共用库的建库脚本。
4. **预览环境合库**：备份 → 导入 → 按邮箱对上同一个人 → 验证登录、调用、计费。
5. **简化登录**：两边是同一个用户，AIStack 按用户编号直接认人，去掉首次访问建号。
6. **审计**：GateX 的管理操作写进 AIStack 的 `audit_logs`。该表现在对 category 没有数据库约束，不用改表；调用明细、运维日志不并入。
