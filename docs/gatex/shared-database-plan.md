# GateX 与 AIStack 共用数据库

2026-12-10 决定：

- 用户、团队、成员以 AIStack 的表为准，GateX 靠齐；缺的字段补到 AIStack 的表上。
- 同一个库、同一个 schema，只给重名的两张表改名：`users` → `gatex_gateway_users`，`audit_logs` → `gatex_audit_logs`。
- 建人、建团队、加成员只在 GateX 做。
- 全部在测试环境测好后再升级生产（DMZ）。
- Portal 菜单由接口按角色提供（见 portal-configuration.md 6.1）。

图文说明：https://claude.ai/artifact/JCXz6Ws9dXNpqWD5rE6mLr

## 1. 结构

| 数据 | 存在哪 | GateX 怎么读写 |
|---|---|---|
| 用户 | AIStack `users` | 视图 `gatex_users` |
| 团队 | AIStack `teams` | 视图 `gatex_teams` |
| 团队成员 | AIStack `team_memberships` | 视图 `gatex_members` |
| 网关账户 | `gatex_gateway_users`（sub2api 原来的 `users`） | 直接 |

- 网关账户不能并进 `users`：一个人在每个团队各有一个，余额、密钥、用量都记在上面。
- 三个视图是只列字段的简单视图，可直接增删改、可加行锁，所以 GateX 原有的 SQL 基本没动。
- 两边不同的写法（uuid 与整数编号、root 与 system_root、removed 与 deleted_at 等）由表上的触发器保持一致，AIStack 现有代码不用改。
- 字段和触发器的定义有两份，内容必须一致：AIStack 的 `*_add_gatex_identity_fields.sql`，和 GateX 的 `gatex_0033_shared_identity.sql`（GateX 单独部署时自带这三张表）。

## 2. 合库步骤

脚本在 `deploy/shared-db/`，要求两个库在同一个 PostgreSQL 15+ 上。

1. 停掉两个应用，备份两个库。
2. 两边升级到新版本各启动一次，跑完各自的迁移，再停掉。
3. 在数据库管理员账号下运行 `merge.sh`。它按邮箱对人、按编码对团队，合并后逐条核对，不一致就回滚；GateX 的编号不变，所以密钥和链接都不变。
4. GateX 的数据库连接改为 AIStack 的库和 `merge.sh` 建的账号，启动。

`merge.sh` 不改 GateX 原来的库，回退就是把连接改回去；合库之后产生的数据会丢。

GateX 的账号只能读写 AIStack 那三张表的数据，不能改表结构，也看不到 AIStack 的其他表。

## 3. 要注意的

- **上游迁移**：sub2api 以后的迁移仍写旧表名，在共用库里会改到 AIStack 的表。合并上游时改成 `gatex_NNNN_*.sql` 并用新表名，测试 `TestMigrationsAfterTheRenameUseTheNewNames` 会拦住没改的。
- **AIStack 改这三张表的字段类型**会被视图挡住，要先删视图再重建；加字段不受影响。
- **同级团队不能重名**（AIStack 的规则）。迁移时重名的会在后面加上编码。
- **停用成员**（`gatex_status = 'disabled'`）只在 GateX 生效，AIStack 仍视为有效成员。共用登录状态后普通成员也能调 AIStack 的接口（菜单不显示），所以这里会有差别。
- 升级不能滚动进行：旧版本读旧表名，必须先停。

## 4. 进度

| 步骤 | 状态 |
|---|---|
| 补字段、改表名、换身份表 | 完成 |
| 测试环境合库 | 完成（2026-12-10，GateX `b3ba2b525`、AIStack `488b24f96`） |
| 建人只在 GateX：AIStack 关入口、补建钱包和 GPUStack 账号 | 未做 |
| 登录：两边共用登录状态，去掉单点登录（portal-deployment.md 5.7） | 测试环境已部署（GateX `3547216ed`、AIStack `5983b35cf`），待人工登录验证 |
| 审计：GateX 的管理操作写进 AIStack 的 `audit_logs` | 未做 |
| 生产（DMZ） | 等测试环境跑稳 |
