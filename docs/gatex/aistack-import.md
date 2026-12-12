# 从 AIStack 导入用户、API Key 和限流策略

`backend/cmd/gatex-import-aistack` 通过两边的 HTTP 接口，把 AIStack（`https://aistack.token-go.click/token`）的下列数据搬到 GateX：

| AIStack | GateX |
|---|---|
| 用户（状态 active，有邮箱） | 指定团队里的成员（team_member），新建的人拿到临时密码，首次登录必须改 |
| 个人钱包余额（CNY） | 成员余额，经「充值」写入，按 `-balance-rate` 换算 |
| API Key（状态 active） | 同一明文的 Key，挂在成员名下，分组由 `-group-id` 指定 |
| Key 配额（积分） | Key 的 quota，按 10000 积分 = 1 元，再乘 `-balance-rate` |
| 限流策略（API Key 流量策略） | 同名限流策略，规则原样照搬；`-default-policy`（默认 Tier1）设为 GateX 默认策略 |
| Key 绑定的策略 | Key 的限流绑定 |

不搬的内容：订阅套餐和订购记录、调用记录、团队（AIStack 没有）、用户级限流。套餐的专属 Key 按普通 Key 导入，以后从余额扣费，预演时会逐个列出。

## 前提

1. GateX 先部署带 `POST /api/v1/gatex/admin/members/:id/keys` 的版本。这是平台管理员专用的「用指定明文建 Key」接口，内部走上游自己的建 Key 流程。
2. 在 GateX 建好目标团队，记下团队 ID。
3. 选好 Key 的分组：一般用公共分组 `gatex-public`（每个成员都能绑），其他分组要先授权给团队。
4. 定好换算比例 `-balance-rate`：1 元人民币对应多少 GateX 余额单位。GateX 自 2026-12 起以人民币计价（界面显示 ¥），一般填 `1`。
5. 能写下面文件的目录，用来放报告和临时密码。

GateX 管理员令牌：平台管理员在网页登录、选定团队后，从浏览器取 access token；也可以在关闭登录验证码的环境里调 `/api/v1/gatex/auth/login` 和 `/auth/select-team` 拿。令牌默认 15 分钟有效，导入几十人用时远少于这个时间。

## 运行

```bash
export AISTACK_ACCOUNT='admin@...'  AISTACK_PASSWORD='...'  GATEX_TOKEN='...'
go run ./cmd/gatex-import-aistack -gatex-url https://gatex.example.com -team-id 4 -group-id 2 -balance-rate 1          # 只预演
go run ./cmd/gatex-import-aistack -gatex-url https://gatex.example.com -team-id 4 -group-id 2 -balance-rate 1 -apply -out ./aistack-import
```

- 不加 `-apply` 只读不写：打印要建的策略、人数、余额合计、Key 数量和所有警告。
- `-apply` 依次执行：建策略（同名同规则就沿用，同名不同规则直接停下）→ 建成员 → 充值 → 读 Key 明文并导入 → 绑定限流。
- 可以重复运行：成员按邮箱找，Key 按明文找，策略按名字找，充值带幂等键（`aistack-wallet-<钱包主人>-<序号>`）。已完成的步骤会跳过，失败的步骤改好后再运行一次即可。
- 余额超过 GateX 能存的上限（10¹²）的用户，余额整笔不导，只给警告。单次充值超过 10 亿时自动拆成多笔。
- `-skip-balances` 不导余额；`-default-policy ""` 不设默认策略。

## 输出

- `<out>/temp-passwords.csv`（权限 0600，追加写）：新建人员的邮箱和临时密码，只有这一处能拿到，发给本人后请删除。
- `<out>/report-<时间>.json`：AIStack ID 与 GateX ID 的对照（策略、成员、Key）、新建数量、失败项和警告。不含 Key 明文和密码。

## 注意

- 零星的 Key 不必跑本工具：成员可以在「密钥 → 新建密钥」里把「密钥」选为「手动填写」，粘贴原来的值（见 `custom-key-migration.md`）。两种方式的校验规则相同：16 至 128 位，只能包含英文字母、数字、下划线、连字符和点，全局唯一。
- GateX 的默认策略会套到**所有**没单独绑策略的成员（用户级），AIStack 的默认策略只是一个标签，不会自动生效。把 Tier1 设为默认后，每个成员都多了一层每分钟 2000 次、5000 万 Token 的用户级限制。
- 每读一个 Key 的明文，AIStack 都会在自己的审计日志里记一笔。
- 导入后 Key 能否调某个模型，由 GateX 的模型目录和模型授权决定：公开的模型都能调，其余要单独授权。
