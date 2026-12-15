# GateX 后续事项与已知限制

## 已知限制（已接受）

- **大范围变更的生效延迟**：停用团队、撤销分组授权、停用用户等操作先改 GateX，再逐行同步上游，每个成员行约 1.6 毫秒（空闲库实测：400 人 0.68 秒，5000 人 7.9 秒）。在这段时间里，尚未同步到的成员行仍保持旧状态。待同步队列保证每一行最终都会被处理，进程崩溃后由启动时和周期性的排空任务接着做。如果以后需要"停用即刻生效"，要在上游 API Key 鉴权的热路径上加团队状态检查。
- **已建立的 OpenAI WebSocket 会话**在重连前不受撤销授权和停用的影响（上游行为）。
- **上游开启"未分组 Key 调度"时**，未分组的 Key 不受分组授权约束，GateX 部署应关闭，启动自检会告警。
- **登出后仍有效的凭据**：上游访问令牌到期前有效（建议配置不超过 15 分钟）、MCP 授权 30 天、API Key 长期有效；成员行被停用或密码轮换时立即失效。
- **平台管理员不能通过 GateX 被停用、移除或降级**，后来在上游新建的管理员也不会自动映射到 GateX，需要显式操作（尚未实现）。
- **分组授权不沿团队树级联**，移动团队不重新校验授权。
- **团队用量只有费用**，上游的批量统计不返回请求数和 token 数。
- **`cmd/jwtgen`** 是上游自带的运维工具，可不经守卫签发管理员令牌，不要打进镜像。
- **运维监控的错误详情不记审计**（2026-11-23 负责人决定）：错误详情能看到请求和上游响应原文，读的是上游 Ops 错误日志表，前端直接调上游接口，不像调用明细的正文查看那样写审计。只有平台管理员能看。

## 待办

- B4 评审遗留（不阻塞）：再次攻击"事务闭包内禁止调用非事务感知依赖"的语法树规则（两层以上的辅助方法）；把评审的 `FastPathCrashWindow` 调度作为仓库内测试补上。
- 显式"把上游管理员映射为 GateX 平台管理员"的操作。
- 团队用量的请求数和 token 数（需要新的统计查询或汇总表）。
- 基础组件的间距与 AIStack 交互规范的差异（抽屉内边距、遮罩透明度、表格单元格内边距）。
- 前端偶发：`src/views/usage/__tests__/UsageScopes.spec.ts`「cursor paging: next sends the cursor of the page before…」在整套件负载下偶尔等待超时（单独跑 25 次全过）。
- 订阅分组不受团队授权限制（上游语义，已实测）：平台管理员分配订阅后，成员即使所在团队未被授权该分组也能使用。订阅页只提示不禁止（2026-11-23 定）。
- 改分组平台会让该分组下所有 key 立即 503 且不进运维错误日志；GateX 原生页面不开放改平台，控制台仍可改。
- 成员"我的账单"对方名字按当前状态判断（`82b4f5994`、`99f304fc5`）：对方当前是平台管理员或调用者团队及祖先团队的管理员时给显示名和角色，降级/移除后重新遮蔽。
- GxTooltip 悬停模式不能用键盘打开（目前只在 mouseenter 时打开；调用明细 Tokens 的 ⓘ 靠 `role="img"` + `aria-label` 让读屏读出明细）。按 WAI-ARIA tooltip 模式补上：`:focus-visible` 时打开；Esc 在捕获阶段处理，只在提示框打开时 `stopPropagation`；指针停在提示框上时不关闭。须覆盖三种场景（2026-11-30 评审发现的问题，用 focusin/focusout 的简单做法会出错）：① GxModal 里按 Esc 不能连对话框一起关掉（`overlayStack.ts:34` 先处理 Esc，PolicyFormDialog 会丢输入）；② 在提示框里选文字时（focusout 的 relatedTarget 为 null）不能关掉；③ 抽屉关闭后焦点回到触发元素时不能自己弹出。

## 2026-11-21 补充（S5 复核、B6 安全评审）

### 部署清单

- 反向代理后必须配置 `server.trusted_proxies`。GateX 登录限流和验证码按可信客户端 IP 计，不配置时所有用户共用一个 IP 桶（每窗口 30 次失败）。

### 已知限制

- 密钥到期时刻：创建接口只收 `expires_in_days`，后端按服务器时区的墙上时钟加天数。用户和服务器时区的夏令时规则不同时，到期时刻会偏一小时，约 0.35% 的情况落到相邻的本地日期。
- 工作台 7 日趋势：后端按服务器时区给每天打标签。用户时区与服务器不同时，每个桶会错位，范围前一天的桶在补零时被丢掉。
- 工作台"最近使用"最多取 100 行，从未使用的密钥超过 100 个时可能挡住用过的。
- 列表页浏览器后退或前进后，表头排序箭头不跟随 URL。
- 编辑密钥时，原本已过期的日期不改动也能保存。
- `go generate ./cmd/server` 直接跑会失败（`go.sum` 缺 `github.com/google/subcommands`），重新生成 `wire_gen.go` 需要用备用 modfile。
- 运行中的服务不能重试启动回填，出现"没有管理员"后需要重启。

### 待办

- 登录页的 label 缺 `for`、输入框缺 `id`（Chrome Issues 面板 4 条）。
- 基础组件：`GxInput`、`GxTextArea`、`GxSelect` 透传 `aria-invalid`、`aria-describedby`、`min`；`GxDataTable` 骨架行数跟随每页条数；抽屉与弹窗内边距、表格单元格内边距按 AIStack 规范调整。
- 前端接入真实接口时要改的契约差异：`scope_root` 含义、团队上下文的 `platform` 与 `native_user_id`、改密错误码 `INVALID_OLD_PASSWORD`、登录验证码流程（403 `GATEX_CHALLENGE_REQUIRED`）。

## 用户决定（2026-11-21）

| 问题 | 决定 |
|---|---|
| 管理员合规声明 | 初始化时直接确认；GateX 平台管理接口接上上游的合规拦截 |
| 合成邮箱格式 | 保持 `团队code-用户注册的邮箱` |
| 平台管理员数量 | 只有 1 个 |
| 成员使用上游充值和订单页面 | 暂不放行。企业内部由管理员做预算，很少自助充值 |
| 团队用量 | 必须显示请求数和 token 数，不只费用 |

### 2026-11-21 B7 与联调后补充

已知限制：
- 团队用量的请求数和 token 数统计所有用量记录，费用只统计 `actual_cost > 0` 的记录（与上游个人用量口径一致）。零费率分组或订阅计费的成员会显示"有请求、有 token、费用为 0"。
- 合规声明带版本（当前 `v2026.06.10`）。同步上游后版本升级时，平台管理员在 `/api/v1/gatex/admin/*` 和上游管理接口上会收到 423，需要重新确认；初始化只确认当时的版本。新前端需要一个确认页。
- 阿里云验证码在 GateX 登录中走不通（后端无对应请求字段，前端未实现）。只支持 Turnstile 和腾讯验证码。
- 登录验证码（第 50 次失败后要求）的真实流程只有单元测试覆盖：单 IP 第 6 次失败就先被限流。

待办：
- 腾讯验证码的 `region` 没有下发给前端；登录 429 `GATEX_TOO_MANY_ATTEMPTS` 没有 `Retry-After`。
- 合规确认的测试加强：在 bootstrap 测试里用上游的读取方法回读整行并逐字段断言；补"被跳过的管理员不写确认""回滚时确认一并撤销""旧版本确认保留"三个用例。
- 5000 人团队 93 天用量有一次 9.2 秒的离群值，未查明。

### 2026-11-21 B8 后更新

- 已完成：腾讯验证码 `region` 下发；登录 429 带 `Retry-After` 和 `metadata.retry_after_seconds`；合规确认测试加强。
- 阿里云验证码：后端已能接收（前端把 `captchaVerifyParam` 放在 `turnstile_token` 字段里发送，挑战体带 `scene_id`、`region`、`prefix`）。新前端的阿里云挑战组件还没做，启用阿里云的现场仍无法在被要求验证时登录。
- 登录验证码开关：`config.yaml` 的 `gatex.login_captcha`（或环境变量 `GATEX_LOGIN_CAPTCHA=true`，即现在的 `challenge`；**默认值已改为 `math`，见下一条**），改后需重启。关闭时 GateX 登录不要求也不校验验证码，不管上游配了哪家；逐 IP、逐（邮箱, IP）封禁、逐邮箱延迟和并发上限照常生效，也不再有"同一邮箱失败超过 50 次后整窗锁死"。打开后沿用上游配置的验证码（Turnstile、腾讯可用；阿里云前端组件未做，不要在启用阿里云的现场打开）。只影响 GateX 登录，上游控制台登录不受影响。
- **登录验证码改为内置算术验证码，默认开启（部署清单）**：`gatex.login_captcha`（环境变量 `GATEX_LOGIN_CAPTCHA`）取 `off`、`challenge`、`math`，**默认 `math`**；`true`/`false` 仍按旧义（`challenge`/`off`），其他值启动报错。`math`：每次 GateX 登录都要带算术验证码，题目渲染成 PNG（答案不在响应里，只以 HMAC 摘要存 Redis，一次性、`gatex.login_captcha_expire` 默认 2m、按可信客户端 IP 每分钟 30 张、每小时 300 张）。**依赖 Redis**：Redis 不可用时验证码生成返回 503 `GATEX_CAPTCHA_UNAVAILABLE`，登录也失败，不放行。`math` 下上游的 Turnstile/腾讯设置对 GateX 登录不起作用，压力触发的 403 `GATEX_CHALLENGE_REQUIRED` 不会出现（每次登录都已带验证码）；验证码缺失或错误不计入登录失败次数。接口：`GET /api/v1/gatex/auth/login-options`、`POST /api/v1/gatex/auth/captcha`，登录请求新增 `captcha_id`、`captcha_answer`，错误 `GATEX_CAPTCHA_REQUIRED`/`GATEX_CAPTCHA_INVALID`（400）、`GATEX_CAPTCHA_RATE_LIMITED`（429，带 `Retry-After`）、`GATEX_CAPTCHA_DISABLED`（404）、`GATEX_CAPTCHA_UNAVAILABLE`（503）。密钥由 JWT secret 派生，换 JWT secret 会让已发出的验证码失效（最多影响 2 分钟内的登录）。位图字体加噪声对机器识别不是强防护（与 AIStack 相同），防线是一次性、生成限流和登录节流。用接口脚本登录的环境（走查脚本、探针、监控拨测）要设 `GATEX_LOGIN_CAPTCHA=off`，或先取题。
  - **`gatex.login_captcha_expire` 必须带单位**，范围 30s 到 10m（如 `2m`、`90s`）；不设或 `0` 为默认 2m。不带单位的数字（YAML 里的 `120`、环境变量 `120`）会被 viper 当成 120 纳秒，验证码会立刻过期、所有登录失败且没有日志，所以现在启动时直接报错并点名这个键，范围外的值同样启动失败。
  - **升级影响**：以前没设过 `gatex.login_captcha` 的部署，升级后会从 off 变成 math（默认值变了），所以后端和新前端（带验证码的登录页）必须一起发布；只升后端会让旧登录页的每次登录都收到 400 `GATEX_CAPTCHA_REQUIRED`。想保持旧行为就显式设 `off`。
  - **`server.trusted_proxies` 配错的后果**：验证码的限流按可信客户端 IP 计。反向代理后若 `server.trusted_proxies` 配错，所有客户端都会共用代理的 IP，math 模式下整个平台每分钟只能生成 30 张验证码（每小时 300 张），表现为大量 429 `GATEX_CAPTCHA_RATE_LIMITED`。上线前确认审计日志里记录的是真实客户端 IP。
  - **上游登录对平台管理员已封（所有验证码模式 off/challenge/math 都封）**：GateX 登录是唯一的正式入口。以前平台管理员行（以及没有成员记录的上游管理员行）能直接走上游 `/api/v1/auth/login` 绕过 GateX 验证码；现在 GateX 的令牌守卫（`authsvc.NewGuard` 带 `BlockPlatformAdmin`，模块启动时安装）对真正的平台管理员行、以及没有成员记录的 role=admin 上游行（在上游用管理员接口创建或提升出来、GateX 不认识的行）也拒绝登录式发令牌，**答案与密码错误完全一样**（还是 `INVALID_CREDENTIALS`，没有单独的错误码）：若给管理员一个专门的错误，正确密码和错误密码的响应就不同，上游登录会变成管理员密码的探测口（上游这条路没有 GateX 验证码，只有 20 次/分钟/IP 的限流）；OAuth 绑定登录里守卫在密码检查之前，专门的错误还会暴露哪个邮箱是管理员。真实原因只写日志（只记 user_id，不记邮箱）。覆盖上游所有登录式发令牌路径（密码、2FA、LinuxDo/GitHub/Google/微信/OIDC 等 OAuth、通行密钥、邮箱验证码相关的 OAuth 流程）：这些路径本来就都带 `GATEX-HOOK` 守卫调用，**没有改动任何上游文件**。不受影响：GateX 登录与 select-team 签发的会话（带会话家族，守卫不拦）、该会话的刷新（`/auth/refresh`，同家族）、控制台访问（`/console/` 由 GateX 会话带入令牌；控制台自己的登录页被 `console-guard.js` 重定向到 GateX 登录）。成员行（合成邮箱）一直是被拒的，错误同样是"账号或密码错误"。**规则**：没有成员记录的 role=admin 行被拒；没有成员记录的 role=user 行（上游自己的普通用户）照旧放行，不受影响。运维影响：平台管理员不能再用上游密码接口换令牌（脚本请用 GateX 登录流程取令牌）；GateX 没有"忘记密码"流程，平台管理员的密码重置在 GateX 用户管理里做（平台管理员调 `POST /api/v1/gatex/admin/users/:id/reset-password`），上游的忘记/重置密码流程对这些行静默失效。
  - **上线步骤（先后顺序）**：①升级之前先调对账 `POST /api/v1/gatex/admin/reconcile`，查看响应里的 `admin_rows`（每个上游 role=admin 的行，可疑的标 `suspicious`）和 `admin_row_anomalies`：没有成员记录的管理员行升级后会失去所有登录入口，先清理（降为普通用户或让它成为 GateX 成员）。②升级之后，对平台管理员本人做一次强制下线：`POST /api/v1/gatex/admin/users/:id/force-logout`（`:id` 是平台管理员那个 GateX 人员的 id，即 `GET /api/v1/gatex/admin/users` 里的人员 id；服务层是 `authsvc.ForceLogout` → `RevokeAllUserSessions`）。原因：升级之前用上游登录拿到的管理员会话，其刷新令牌带着已存的会话家族，守卫不拦家族刷新，所以会一直续下去；强制下线会吊销该行所有刷新令牌，管理员重新通过 GateX 登录即可。已签发的访问令牌（平台管理员行不轮换密码哈希）在到期前仍有效，所以请把 `jwt.access_token_expire_minutes` 设到 15 分钟以内（预检里已有这条告警）。
  - 提示（信息，不是缺口）：管理员 API Key（`x-api-key`）和受限管理密钥（`adm_sc_` 开头）是长期有效的管理员凭据，在 GateX 之外，也不受强制下线影响；它们的发放和轮换在上游控制台的设置里管理，应按高权限凭据保管。
- `FastPathCrashWindow` 用例未补：评审当时的调度描述不在仓库里，无法照原样重建。提交后崩溃的收敛已有 `TestDrainPendingConvergesAfterCrash` 和 `queue_test.go` 覆盖。
- 前端待接：登录限流提示里显示等待秒数；腾讯验证码按 `region` 选 SDK（前端已支持该字段）。

## 请求体日志（ES，AIStack 格式）

请求的元数据仍然在 PostgreSQL：计费请求在 `usage_logs`，失败请求在 `ops_error_logs`。请求体和响应体写进 Elasticsearch，文档格式、查询方式和前台展示都与 AIStack 的网关请求体日志一致，两边按客户端请求号对上。索引名 2026-12 起默认是 GateX 自己的 `gatex-body-log-{yyyy.mm}`（此前与 AIStack 同名 `sub2api-gateway-body-log-{yyyy.mm}`，见 `index_pattern`）。代码在 `backend/internal/gatex/reqlog`。

### 配置

`config.yaml` 的 `gatex.request_log.*`，或环境变量 `GATEX_REQUEST_LOG_*`（如 `GATEX_REQUEST_LOG_ES_URL`）。启动时读一次，改后需重启。

| 键 | 默认 | 说明 |
|---|---|---|
| `enabled` | `false` | 总开关。开了但地址为空或不合法：启动打一条错误日志，功能保持关闭，网关照常启动 |
| `es.url` | 空 | `http(s)://主机[:端口][/前缀]`，不能带账号密码和查询串 |
| `es.username` / `es.password` | 空 | Basic 认证 |
| `es.api_key` | 空 | API Key 认证，设置后优先于 Basic |
| `es.tls_skip_verify` | `false` | 打开时启动会告警 |
| `es.ca_file` | 空 | 自签 CA 的 PEM 文件 |
| `es.proxy_url` | 空 | 只有这里配了才走代理；环境变量 `HTTP(S)_PROXY` 一律不用 |
| `es.manage_template` | `true` | 关闭后 GateX 不写索引模板，映射由运维负责（正文字段不能被索引，`@timestamp` 必须是日期类型） |
| `es.number_of_replicas` | 不设 | 写进索引模板的副本数，0 到 10。不设时模板不带这个设置，用 ES 的默认值 1。单节点 ES 设 `0`。`manage_template` 关闭时无效 |
| `es.number_of_shards` | 不设 | 写进索引模板的主分片数，1 到 64。不设时模板不带这个设置，用 ES 的默认值 1。按月建索引，一个月的量放进一个主分片会远超 ES 建议的单分片大小（几十 GB），量大时按「每月总量 ÷ 30～50 GB」估算，并取数据节点数的整数倍。只对写入模板之后新建的索引生效。`manage_template` 关闭时无效 |
| `index_pattern` | `gatex-body-log-{yyyy.mm}` | 按月索引：小写前缀（以 `-` 结尾）加 `{yyyy.mm}`，月份取文档 `@timestamp` 的 UTC 月份。没设过这一项的部署，升级后新文档写进新名字，旧默认名 `sub2api-gateway-body-log-*` 里的文档仍然能在调用明细里查看，也按「日志清理」的保留期删除，但不再写入；显式设置了这一项（哪怕设成旧名）就只用设置的名字 |
| `queue_size` | `2048` | 待写队列长度，满了丢新文档 |
| `max_request_bytes` | `20971520`（20 MB） | 请求正文保留上限，与 AIStack 的 `gateway.body_log.max_entry_mb: 20` 一致。硬上限 32 MB，配得更大按 32 MB |
| `max_response_bytes` | `20971520`（20 MB） | 响应正文开头保留上限；流式响应另留最后 16 KB。硬上限 32 MB |
| `inflight_budget_bytes` | `268435456`（256 MB） | 采集中和排队中的原始正文的内存上限。超出时该请求不留正文（`body_omitted_reason` 为 `budget`）。两份正文都满 20 MB 的请求占 40 MB，默认能同时容纳 6 个；正文按实际到达的字节占用，普通请求远用不到。写入器批次里的编码后文档另有自己的预算（不配置：max(`bulk_max_bytes`, 90 MB)，即一个批次或一个单独发出的最大文档），所以已经采到的文档不会因为网关同时又采了很多而在编码时丢正文。读取也另有预算（见「读取」）。写入侧内存最多约为本值 + 90 MB + 一个 `bulk_max_bytes` 的重试副本。硬上限 4 GB |
| `flush_interval` | `1s` | 批量写入间隔 |
| `bulk_max_bytes` | `4194304` | 单次批量写入大小上限（64 KB 到 64 MB）。单个文档比它大时，先把已攒的批次发掉，这个文档单独一个请求发出，不丢 |
| `capture_errors` | `true` | 关闭后不记录状态码 ≥ 400 的请求 |
| `team_admin_read` | `true` | 团队管理员能否查看范围内成员的请求体。关闭后只有本人和平台管理员能看 |

旧的 `index_prefix`（按天建的 `gatex-reqlog-YYYY.MM.DD`）不再使用：配了会在启动时告警并被忽略。旧的按天索引不再读取，运维确认不需要后可以直接删掉（`DELETE /gatex-reqlog-*`）。

正文上限为什么这样定（2026-11-30，原来是 256 KB / 硬上限 8 MB，没有记录理由）：

- 预览上的真实请求里，智能体会话一次带 16 万 token 的上下文，请求正文 500 KB 以上，256 KB 会被截断。默认值改成 AIStack 的 20 MB。
- 一个文档同时带请求和响应两份正文，经过 JSON 转义后至少要放进一次 `_bulk` 请求，而 ES 默认 `http.max_content_length` 是 100 MB。硬上限 32 MB：两份都满是 64 MB 原文，给转义和元数据留三分之一。
- 转义最坏能把一个字节变成 6 个（控制字符）；声明为文本但不是合法 UTF-8 的字节每个写成 U+FFFD（3 字节）。编码前就精确算出编码后的大小（正文直接从采到的字节转义写进批次缓冲，不先复制成字符串，也不经过 JSON 编码器的缓冲），先按这个大小占内存预算，占不到就不带正文写（`budget`）。编码后的文档超过 90 MB 时，先截编码后更大的那份正文，截掉的正好是超出的编码字节数（误差不超过一个字符），不够再截另一份；截的是采到的原始字节的前缀，停在字符边界上，非法字节照样保留并写成 U+FFFD，标记截断，`*_bytes` 仍是网关看到的大小。元数据本身就超过 90 MB 时正文都不存，`body_omitted_reason` 为 `too_large`。所以单个 `_bulk` 请求永远不超过 90 MB。
- 单独发出的大文档（不小于 `bulk_max_bytes`）被 ES 拒收时，只丢它的正文：不拿原样再试，计入 `rejected`，然后不带正文重发一次（`body_omitted_reason` 为 `too_large`，成功的同时计入 `written`），不算失败批次，不暂停采集。拒收指：整个请求回 413（比 `http.max_content_length` 大）或 429（超过 indexing pressure）；请求收下了、但这一条回 413/429（多节点集群里主分片所在节点压力大）；或者正文没发完连接就被断开（broken pipe / connection reset，ES 回 413 后关连接时会这样）。这次重发如果也失败，才按 ES 出问题处理。普通批次的 429/5xx 照旧重试，最后放弃并暂停采集。
- 写入超时随请求大小放宽：10 秒加上按每秒 4 MB 传完所需的时间（90 MB 的文档约多给 22.5 秒），大文档不会因为固定的 10 秒被当成 ES 挂了而暂停采集。
- 读取时接受的应答上限是 min(6 × 两份正文上限, 90 MB) + 1 MB（默认 91 MB）。读取超时 5 秒起，再按应答已到和将到的字节数以每秒 4 MB 放宽（与写入一致；卡住不动的应答仍在 5 秒多一点后超时）。
- 读取另有内存预算：每次读取按应答大小的 3 倍占用（应答本身、解出来的文档、详情接口再编码一遍），边读边占，详情接口把应答编码完就归还，不等写给客户端；预算是 3 × 应答上限（默认约 273 MB），正好装下一个最大的读取，普通读取可以同时很多个。占不到的读取立刻失败，接口回 503 `GATEX_REQUEST_LOG_BUSY`（带 `Retry-After`），稍后重试即可。解析时直接解进文档结构，不再先复制一份原始 JSON。
- 写给客户端这一步不占预算，网速慢的人不会让别人读不了。它还拿着编码好的应答，所以另有三条限制：正在写的应答合计不超过一个与读取预算同样大的应答预算（默认约 273 MB，装得下 3 个最大的应答），装不下的回 503 `GATEX_REQUEST_LOG_BUSY`（带 `Retry-After`，不写审计，审计只记真正交出去的读取）；必须在 10 秒 + 每 MB 1 秒内写完，否则断开连接（服务器每次写各自的超时管不住总时长）；同一个用户同时最多 2 个详情读取（含正在写的），第 3 个回 503 `GATEX_REQUEST_LOG_BUSY`。详情应答不再把 `<`、`>`、`&` 转成 `\u003c` 这类写法（JSON 内容不变），以免标记多的正文编码后膨胀到 6 倍。

### 写入（与 AIStack 的差别只在通道）

AIStack 是网关写 `bodylogs/*.ndjson`、Filebeat 送进 ES；GateX 由网关进程异步直写（原生 `net/http` 调 `_bulk`），不需要部署 Filebeat。写进去的东西和 AIStack 一样：

- 索引：`index_pattern` 的按月索引，按请求完成时间（UTC）分月。
- 文档 `_id` 是**不带前缀的客户端请求号**（`ops_error_logs.client_request_id`；`usage_logs.request_id` 是 `client:` 加它）。
- 字段（AIStack 的字段名）：`@timestamp` / `created_at`（完成时间）、`started_at`、`client_request_id`、`request_id`（服务端请求号，即响应头 `X-Request-Id`）、`user_id`、`api_key_id`、`group_id`、`account_id`、`platform`、`method`、`path`、`model`、`requested_model`、`upstream_model`、`status_code`、`response_id`（发给客户端的应答里的 id，见下文「响应 ID 与状态码」；没有时不写这个字段）、`stream`、`client_aborted`、`duration_ms`、`request_header`、`response_header`（对象）、`request_content_type`、`request_body`、`request_body_bytes`、`request_body_truncated`、`response_body`、`response_body_bytes`、`response_body_truncated`，以及 GateX 多出的 `response_body_tail`（截断的流式响应最后 16 KB）、`path_truncated`、`body_omitted_reason`。
- token 和费用不写进 ES，以 PostgreSQL 为准。
- 索引模板（`es.manage_template` 打开时）：名字是 `gatex-` 加前缀（去掉末尾的 `-`）；默认名的模板是 `gatex-body-log`。显式设置的名字沿用以前的模板名（如 `gatex-reqlog-{yyyy.mm}` 仍是 `gatex-gatex-reqlog`），否则同一组索引会有两个同优先级的模板，ES 会拒绝。旧默认名的模板 `gatex-sub2api-gateway-body-log` 升级后留在集群里，只匹配旧索引，可以手动删，匹配 `前缀*`，优先级 200，`dynamic: false`；请求号、模型、平台是 keyword，各种 id 是 long，正文 `index: false`，请求头/响应头 `enabled: false`（只存不索引）。同一个集群里如果已有别的管道给同样的索引建了同优先级的模板，ES 会拒绝 GateX 的模板（日志里能看到），这时关掉 `manage_template`，用已有的映射。

已定的做法：

- 由配置开关控制，默认关闭。关闭时网关链路与上游完全一致。
- 只记录带 API Key 的 HTTP 请求，成功和失败的都记（`capture_errors`）。WebSocket、视频、音频、实时语音、独立联网搜索的用量记录没有对应的请求详情。
- 正文原样保存，不做脱敏；请求头只保留白名单（内容类型、`user-agent`、`anthropic-*`、`openai-beta`、`x-stainless-*` 等），任何凭据类请求头都不写，读出时再过一遍白名单。
- 请求和响应正文各保留 20 MB（与 AIStack 一致），超出截断并标记；二进制和 multipart 正文只记大小和类型。
- 支持 Elasticsearch 7.8+、8.x 和 OpenSearch；认证用 Basic 或 API Key。默认不走代理。
- ES 出问题不影响网关：写入超时一次（10 秒）就暂停采集 30 秒，期间的请求不记录，只计数。

### 读取（按请求号查，与 AIStack 一致）

查询和 AIStack 的 `esBodyLogQuery` 一样：在行的创建时间所在的月索引上 `_search`，`client_request_id` / `request_id`（及 `.keyword`）任一等于请求号，按 `@timestamp` 倒序取一条；行的时间离月界不到一天时把相邻的月索引也带上。索引不存在不算错误。请求号从 PostgreSQL 的那一行取，客户端传不进来；拿到的文档要再核对属于这一行（同一个 `user_id`，行上有 Key 时还要同一个 `api_key_id`），对不上按"不存在"处理。

两个入口，凭团队登录后的访问令牌调用，成员也能调，走重查询限流：

- `GET /api/v1/gatex/team/usage-records/:id/body`：`:id` 是用量记录（`usage_logs.id`）。
- `GET /api/v1/gatex/team/error-records/:id/body`：`:id` 是失败请求（`ops_error_logs.id`，就是上游 `/usage/errors` 和 `/admin/ops/request-errors`、`/upstream-errors` 列表里的 id）。以前失败请求的正文虽然写进了 ES 却查不回来，现在可以了。

谁能看（两个入口一样，按顺序判断）：

1. 平台管理员：任何记录。
2. 本人：记录属于调用者在当前团队的那个上游账号。同一个人在两个团队有两个账号，互相看不到。
3. 团队管理员：记录的账号是自己范围内（本团队和下级团队）的成员，且 `team_admin_read` 为开。上游管理员角色的账号对团队管理员不可见，与用量记录列表一致。
4. 其余一律 404，返回内容和"记录不存在"完全一样。没有归属用户的失败请求（没通过鉴权的）只有平台管理员能看到它"没有详情"。

返回字段（AIStack `AdminUsageBodyData` 的字段名）：`client_request_id`、`request_id`、`created_at`、`started_at`、`duration_ms`、`method`、`path`、`path_truncated`、`status_code`、`response_id`（没有时为空串）、`stream`、`client_aborted`、`model`、`request_header`、`response_header`、`request_content_type`、`request_body_bytes`、`request_body`、`request_body_truncated`、`response_body_bytes`、`response_body`、`response_body_truncated`、`response_body_tail`、`body_omitted_reason`。正文原样返回字符串，流式响应由前端拼装。上游账号和上游模型不经这里返回（行上能不能看由用量记录自己的规则决定）。

错误：

| 状态 | reason | 含义 |
|---|---|---|
| 404 | `GATEX_NOT_FOUND` | 记录不存在、无权查看，或存储的文档不属于这条记录 |
| 404 | `GATEX_REQUEST_LOG_DISABLED` | 功能没开 |
| 404 | `GATEX_REQUEST_LOG_NO_DETAIL` | 这类请求没有详情（WebSocket、视频、音频、实时语音、独立联网搜索；没有请求号或归属用户的失败请求） |
| 404 | `GATEX_REQUEST_LOG_NOT_RECORDED` | 没有记录到（被丢弃、刚写入还查不到——写入到可查约 2 秒，或已被清理） |
| 503 | `GATEX_REQUEST_LOG_UNAVAILABLE` | ES 不可用或超时（5 秒），带 `Retry-After` |
| 503 | `GATEX_REQUEST_LOG_AUDIT_FAILED` | 审计记录写不进去，正文不返回 |

后三个 404 和 503 只对有权看这条记录的人返回，不会多透露什么。

审计：每次成功查看在上游的审计日志表 `audit_logs` 里写一条，动作名 `gatex.usage_records.body.read`。记录操作者（账号、邮箱、角色、IP、UA）、时间；`extra` 里 `source` 是 `usage_record` 或 `error_record`，用量记录写 `usage_record_id` / `usage_request_id` / `usage_created_at`，失败请求写 `error_record_id` / `error_request_id` / `error_created_at`，另有被查看者的账号 id、查看身份（`self` / `team_admin` / `platform`）和操作者的成员与团队。审计是同步写的，写失败就不返回正文。失败的查看不写审计。前台一打开详情就加载正文（AIStack 的做法），所以每打开一次就是一条审计。

界面用的标记：`GET /api/v1/gatex/team/context` 的 `request_log: {enabled, can_read_team}`。`enabled` 表示功能已开且可读；`can_read_team` 表示调用者能看别人的请求体（平台管理员，或 `team_admin_read` 打开时的团队管理员）。自己的请求体只要 `enabled` 就能看。

运行状态：`GET /api/v1/gatex/admin/request-log/stats`，仅平台管理员。返回 `enabled`、`enqueued`、`dropped_full`、`dropped_circuit`、`dropped_budget`、`written`、`rejected`、`failed_batches`、`inflight_bytes`（`inflight_budget_bytes` 的占用：采集中和排队中的原始正文）、`queued`、`circuit_open`，以及响应 ID 表的 `response_ids_written`、`response_ids_dropped`（只在请求体日志开着时返回；关着时这张表照写，计数不在这里）。计数从进程启动算起，重启清零。

### 响应 ID、状态码与客户端中断（调用明细的列和筛选）

与 AIStack 调用明细的「响应 ID」一致：发给客户端的应答里带的 id，Chat Completions 的 `chatcmpl-…`、Anthropic 的 `msg_…`、Responses 的 `resp_…`、Gemini 的 `responseId`。

- 怎么取：网关旁路在写给客户端的字节上边转发边解析（`backend/internal/gatex/reqlog/response_id.go`，移植自 AIStack 的 `internal/pkg/responseid`，规则和预算相同）。普通 JSON 取顶层 `id`，没有再取顶层 `responseId`；SSE 按完整事件判断：`response.*` 取 `response.id`（没有再取顶层 `response_id`），`message_start` 取 `message.id`，不带类型的事件取 `responseId` 或 chat completion（chunk）的顶层 `id`，第一个取到的为准。SSE 的 `id:` 行、输出项和工具调用的 id 一律不取。值超过 1 KB、嵌套超过 64 层就当没有。取的是协议转换之后真正发给客户端的那个 id，不是被重试掉或转换掉的上游 id。压缩过的应答、二进制应答和 `/v1/live` 这类不存正文的路由不解析。JSON 应答拿到顶层 `id` 后就不再往下解析。
- 状态码：网关写给客户端的 HTTP 状态（gin 的 ResponseWriter），是实测值。处理链返回时什么都没写出、状态还是 gin 默认的 200（通常是客户端已经走了），就记为 null，不当成 200；处理链设了别的状态但没写正文（如 204），gin 随后会照这个状态回，照记。用量记录基本是成功的请求（上游在转发成功后才写 `usage_logs`），但流式请求开始后中途失败也是 200，个别情况可能不是 2xx，所以照实返回，不推断。
- 客户端中断（`client_aborted`）：处理链返回时请求的 context 已经取消，或者写给客户端失败，记 TRUE，否则 FALSE；与请求体日志文档里的 `client_aborted` 是同一个判断（`reqlog/response_tap.go` 的 `clientLeft`）。流式请求开始输出后客户端断开，状态码已经是 200，不会变成 499（499 只在什么都还没写出时才标）；网关仍把上游读完（断开后最多 180 秒，`DefaultUpstreamDrainTimeout`）以拿到用量，这一行用量就是实际扣的费用，其中可能有客户端没收到的部分。处理链要读完上游才返回，所以中途任何时候离开都算；客户端收完最后一个字节、处理链还没返回时立刻断开，也会记成 TRUE。迁移 `gatex_0033` 之前写下的行为 NULL。
- 存在哪：GateX 自己的表 `gatex_response_ids`（迁移 `gatex_0016_response_ids.sql`、`gatex_0033_response_client_aborted.sql`），键是 `usage_logs.request_id` 的形式（`client:` 加客户端请求号），另存 `api_key_id`、`response_id`（没有为 NULL）、`status_code`（没有为 NULL）、`client_aborted`、完成时间。网关旁路把每个带 API Key 的请求交给一个异步批量写入器（队列 8192、每 500 毫秒或 500 条写一次，满了丢弃并计数，不阻塞网关）。不论文档本身怎样（ES 不可用、内存预算用尽、路由不存正文、`capture_errors` 关闭），这一行都照写。保留期跟着用量记录走（不跟请求体日志的保留天数）：删掉比 `usage_logs` 最老一行还早一天以上的行，`usage_logs` 为空时什么都不删。清理在自己的 goroutine 里跑，不会拖住写入：启动 1 分钟后第一轮，每轮按 5000 行一批从最老的删起，至少一批、最多跑 2 分钟；删完了 6 小时后再来，没删完或出错（比如一批超过 5 秒）1 分钟后接着来，直到追上。实测（本机 PostgreSQL，40.5 万行里删 18.9 万行）约 50 毫秒一批、每秒 9.5–11 万行，一轮能删约一千万行，持续每秒数万次调用以下都追得上。写入器和清理不依赖请求体日志（ES）：只要 GateX 有数据库就运行。请求体日志开着时由它的旁路写这张表；没开或配置不可用时，装一个不存正文的旁路（`reqlog.ResponseTap`）专门写这张表，只解析响应 ID，不缓存正文，不连 ES。ES 文档里也写 `response_id`（keyword）。
- 列表：`GET /api/v1/gatex/team/teams/:id/usage-records`、`GET /api/v1/gatex/team/usage-records/:id`、`GET /api/v1/gatex/admin/usage-records` 的每一行多了 `response_id: string | null`、`status_code: number | null` 和 `client_aborted: boolean | null`。都是 null 表示这次调用没被观察到（这张表不依赖请求体日志之前、请求体日志又没开时的调用，WebSocket，强制 id 形式的用量行）；只有 `response_id` 是 null 表示应答里没有 id（比如错误应答）；只有 `client_aborted` 是 null 表示这行写于 `gatex_0033` 之前。前端在「状态码」列下标「中断」，详情里列「客户端中断」，导出 CSV 多一列「客户端中断」（是 / 否 / 空）。与表里 `request_id` 相同但 `api_key_id` 不同的行不会连上。
- 「我的调用」（上游原样的 `GET /api/v1/usage`，不改上游）另取：`GET /api/v1/gatex/team/me/usage-extras?request_ids=a,b,c`，回 `{"items":[{"request_id","response_id","status_code","client_aborted"}]}`（外层是 GateX 通常的 `code/message/data` 包装）。和 `/team/me/transfers` 同一组守卫（JWT、后端模式、限流、团队身份），成员也能用，但只认调用者自己的上游用户（`usage_logs.user_id`）的行，团队管理员和平台管理员也一样；不是自己的、不存在的请求号直接不出现在 `items` 里，是自己的但没被观察到的两个字段为 null。请求号用逗号分隔（参数也可以重复写），裸号和 `client:` 形式都行，`request_id` 原样回显所传的值；去重后最多 100 个（一页），超过、为空、单个超过 255 个字符都是 400。每个值用 `idx_usage_logs_request_id_api_key_unique` 查两次（原样、加 `client:`），再按主键读 `gatex_response_ids`；40.5 万行时 100 个请求号约 1 毫秒（执行计划），接口端到端 5–18 毫秒。
- 请求号筛选（GateX 的两个列表）：`request_id` 仍是精确匹配，但原样和加 `client:` 前缀两种都认（行里存的是 `client:<uuid>`，界面显示和复制的是裸 uuid），走同一个唯一索引（`request_id = ANY(两个值)`，约 0.3 毫秒）。
- 平台列表 `GET /api/v1/gatex/admin/usage-records` 也接受 `stream=true|false`（`1`/`0` 同义），与团队列表同一个"实际是否流式"的判断；与 `request_type` 同时给时两个都生效。
- 筛选：两个列表都接受 `response_id`，不区分大小写的子串匹配（`ILIKE '%…%'`，`%`、`_`、`\` 按字面匹配），空串等于不筛，最长 255 个字符。先在 `gatex_response_ids` 上按 pg_trgm 的 GIN 索引（`idx_gatex_response_ids_response_id_trgm`）找出匹配的请求号（再限定在查询时间段前后各一天），再用上游的 `idx_usage_logs_request_id_api_key_unique` 连回用量行。实测（30 天、每天 1.35 万条，共 40.5 万行）：8 个字符的片段第一页约 5–8 毫秒（计划是 trigram 位图扫描 + 唯一索引嵌套循环，约 2 毫秒）；整条 id 约 25–30 毫秒；`chatcmpl` 这种几乎全中的片段走 `created_at` 倒序扫描，第一页约 8 毫秒，带总数的第一页约 350 毫秒。团队列表（同一份数据，团队 20 个成员）：带响应 ID 筛选时不用"按成员分别取"的查询形式（那样 trigram 搜索要每个成员重复一次：整条 id 约 430 毫秒、8 个字符约 40 毫秒），一律走单次扫描，整条 id 约 28 毫秒、8 个字符约 8 毫秒、`chatcmpl` 约 7 毫秒。pg_trgm 装不上时迁移跳过这个索引，筛选照常可用，只是扫整张表。测量代码 `backend/internal/gatex/usage/response_id_measure_test.go`（`GATEX_MEASURE=1`）。
- 客户端中断筛选：两个列表和它们的汇总卡片（`.../usage-records/summary`）都接受 `client_aborted=true|false`（`1`/`0` 同义，空串等于不筛，别的值 400）。`true` 只列 `gatex_response_ids` 记为 TRUE 的调用，`false` 只列记为 FALSE 的；没有记录的调用（网关没观察到、WebSocket、`gatex_0033` 之前写下的行）两边都不在。`true` 走部分索引 `idx_gatex_response_ids_aborted`（迁移 `gatex_0034_response_ids_aborted_index_notx.sql`，`(created_at) WHERE client_aborted`，在线建索引不阻塞写入），与响应 ID 筛选一样先在范围内（前后各放宽一天）找出中断的记录再按 `request_id` 连到用量行，所以按用户筛时也不走逐用户的查询形式；实测（`TestMeasureClientAbortedFilter`，`GATEX_MEASURE=1`，40.5 万行、30 天、每行都有记录，其中一成是 NULL）：每 200 次调用有 1 次中断时，全平台一页约 80 毫秒（规划器沿时间倒查、逐行按主键核对），团队列表（20 人）约 20 毫秒；每 2000 次 1 次及更少时规划器改走部分索引，两个列表都在 2–5 毫秒。团队列表按「是」若走逐人形式会慢到约 3 倍（68 对 22 毫秒）。「否」：全平台约 5 毫秒，团队列表（逐人形式）约 35 毫秒。`false` 是逐行按主键查一次（几乎所有调用都是 FALSE，没有可缩小范围的索引可用）。这个迁移文件只要没跑完就会重跑，所以先 `DROP INDEX CONCURRENTLY IF EXISTS` 再建：中途失败留下的无效索引会被换掉，不需要改上游的迁移执行器。前端：团队列表的「更多筛选」里有「客户端中断：全部 / 是 / 否」，选了立即生效；全平台列表在「更多筛选」里有「客户端中断」（客户端中断 / 未中断），点搜索生效；URL 键是 `aborted=1|0`。
- 与 AIStack 的差别：AIStack 当前的调用明细按响应 ID 是精确匹配（它的运维文档写明片段不匹配），GateX 按约定做子串匹配。

已知限制：

- 不再依赖请求体日志：响应 ID、状态码和客户端中断只要有数据库就记录。此前只在 `gatex.request_log` 打开时记录，那时请求体日志没开的调用这几个字段仍是 null。
- 「我的调用」的行本身不带这两个字段，前端要按页另调上面的 `usage-extras` 补上；这个列表也不能按响应 ID 筛选（要改上游的 handler 和仓储，没做）。按响应 ID 筛选只在团队列表和平台列表上有。
- 进程崩溃时队列里还没写出的行会丢；请求结束到可查之间有最多约半秒延迟。
- 已经存在的月索引没有 `response_id` 的映射（`dynamic: false`），这个字段照样存进 `_source`，只是不能在 ES 里按它查；GateX 不在 ES 里查它。下个月的新索引带映射。

### 清理（与 AIStack 的调用日志清理一致）

- 策略在 系统设置 →「日志清理」：自动清理开关（默认开）、日志保留时长（天，1–3650，默认 7）。接口 `GET/PUT /api/v1/gatex/admin/request-log/retention`（仅平台管理员；PUT 的 `enabled` 和 `retention_days` 都必填），存在 GateX 自己的表 `gatex_request_log_retention`（迁移 `gatex_0015_request_log_retention.sql`，一行）。
- 每天北京时间 02:00（固定 UTC+8，与主机时区无关）执行一轮，只在 02:00 那一分钟内启动，错过不补跑。多实例时靠 PostgreSQL advisory 锁，同一时刻只有一个实例动手；每轮的开始时间存在表里，重启不会重跑。
- 一轮的做法与 AIStack 相同：列出 `前缀*` 下名字正好是 `前缀 + yyyy.mm` 的索引（有关闭的索引就不做），确认 `@timestamp` 是日期类型并统计没有 `@timestamp` 的文档数（这些永远不会被删），然后对这些索引异步执行一次 `_delete_by_query`（`@timestamp < 现在 − 保留天数`，`conflicts=proceed`，限速每秒 1000 条），带 `X-Opaque-Id`；之后每 15 秒查一次任务，完成后把删除条数存下来。
- 提交时网络断了、不知道任务建没建：下次检查按 `X-Opaque-Id` 在 `_tasks` 里找回。找不到或任务没了：本轮记为"结果无法确认"，第二天照常执行（重复删除过期文档没有副作用）。这一点与 AIStack 不同，AIStack 会暂停清理等人工核对。
- 页面上能看到：运行中/等待下一轮/已关闭、最近开始、最近完成、最近成功、本轮清理截止时间、最近一轮删除条数、缺少日志时间的条数、错误说明。
- 请求体日志没开时，策略照样能保存，开了以后生效。

### 已知限制

- 进程崩溃时，队列里还没写出的文档会丢；正常停止时最多等 3 秒把队列写完。
- 记录的请求正文是网关转发给处理器的那份，不是客户端发来的原始字节：压缩已解开，合成分组的模型名已改写成上游模型。
- `/v1/live` 和 `/backend-api/codex/realtime/calls` 的正文一律不存（SDP 里有 ICE 凭据），只留元数据。
- 用量记录只有 `request_id` 是 `client:` 形式的（普通转发请求）才对得上文档；上面列的几类对不上。
- `_search` 不是实时的：请求结束后大约 2 秒（写入批次 1 秒 + ES 刷新 1 秒）才能查到。
- 索引模板、查询和清理只在测试里用假的 ES 验证过，还没在真实的 ES 或 OpenSearch 上验证。
- 上游的审计服务没有注入到 GateX 模块里（要改 `wire.go` 和生成的 `wire_gen.go`），所以审计是直接按上游的表结构写 `audit_logs`。上游改这张表时这里要跟着改。
- `can_read_team` 只反映权限，不代表功能已开，界面要同时看 `enabled`。

## 现场日志镜像（Higress `ai_model_log` 格式）

移植自 AIStack 的「现场日志镜像」（`gateway.body_log_mirror`）：每个网关请求往**客户自己的** ES 多写一条文档，`_source` 与客户现有 Higress/MSE AI 网关索引 `ai_model_log_YYYYMM` 一致（字段名、顺序、类型：token 是字符串、正文 base64、`sTime` 去掉末尾的 0、`uuid` 是 32 位十六进制请求号加 `-YYYYMM`、未鉴权请求的 `routeName` 是 `-` 且响应头只有 `:status`、出错且没有用量时 token 为空串、只有非流式带 `modelMessageId`）。代码在 `backend/internal/gatex/logmirror`。与上面的请求体日志互相独立，可以只开其中一个。

### 配置

部署配置是 `config.yaml` 的 `gatex.log_mirror.*`，或环境变量 `GATEX_LOG_MIRROR_*`（`URLS` 逗号分隔）。启动时读一次。凭据、`raw_credentials`、TLS 只能在部署配置里改；开关、地址、索引前缀、时区、routeName 模板管理台可以在运行时改（见下）。

```yaml
gatex:
  log_mirror:
    enabled: false                      # 默认关；管理台可以随时打开
    urls: ["http://es-a:9200", "http://es-b:9200"]   # 依次轮询，429/5xx/网络错误换下一个
    username: ""                        # Basic 认证
    password: ""
    api_key: ""                         # 设了优先于 Basic。配了任一凭据，管理台只能用这里的地址（urls_locked）
    index_prefix: "ai_model_log_"       # 索引名 = 前缀 + YYYYMM（按 timezone）
    timezone: "Asia/Shanghai"           # 镜像里没有 tzdata 时用固定 UTC+8
    route_name_template: "{group}"      # 占位符 {group} {model}；现场 Higress 形如 ai-route-{group}.internal
    raw_credentials: false              # true 时写明文 API Key 和认证头，仅在客户书面确认后开启
    insecure_skip_verify: false
    queue_size: 4096                    # 满了丢新文档并计数
    batch_size: 200
    flush_interval: 1s
    timeout: 10s                        # 单次 _bulk 超时
    max_request_bytes: 10485760         # 每份正文保留上限 10 MB，硬上限 16 MB
    max_response_bytes: 10485760        # 超出的流式响应另留最后 64 KB 只用来取用量
    inflight_budget_bytes: 268435456    # 采集中和排队中的正文内存上限 256 MB，超出该请求不记、计入 dropped
```

### 管理台接口（仅平台管理员）

- `GET /api/v1/gatex/admin/log-mirror` → `{source, enabled, urls, index_prefix, timezone, route_name_template, deployment: {raw_credentials, auth_mode, insecure_skip_verify, urls_locked}, status: {active, urls, dropped, failures}}`。`source` 是 `runtime_setting`（管理台保存过）或 `deployment_config`。`status` 是**响应这次请求的那个实例**的状态，`dropped`/`failures` 从该进程启动算起（换过的写入器的也算在内）。
- `PUT /api/v1/gatex/admin/log-mirror` `{enabled, urls, index_prefix, timezone, route_name_template}`（`enabled`、`index_prefix`、`timezone` 必填）→ 同上。不合法 400 `GATEX_INVALID_REQUEST`（打开时必须有地址、最多 10 个、只收不带账号密码/查询串的 http(s) 地址、索引前缀小写且不含 ES 禁止的字符、时区是 IANA 名、模板不超过 128 字节；`urls_locked` 时地址必须等于部署配置的地址）。
- `DELETE /api/v1/gatex/admin/log-mirror` → 删掉管理台设置，回到部署配置，返回同上。
- `POST /api/v1/gatex/admin/log-mirror/test` `{urls}`（空数组或不传：测部署配置里的地址；`urls_locked` 时前端就这样发）→ `{results: [{url, ok, version, error}]}`，`GET /` 读 ES 版本；`error` 只给分类（`invalid_url`、`timeout`、`unreachable`、`http_<状态码>`、`invalid_response`），不回 ES 的应答正文；部署凭据只发给部署配置里的地址，不跟随重定向。
- 保存在上游 `settings` 表，键 `gatex_log_mirror`（JSON）。保存的实例立刻生效；其他实例每 15 秒读一次，读失败或值不合法时保持当前输出；读和应用与 PUT/DELETE 串行，不会把刚保存的值改回旧值。启动时读不到（数据库不可用）先保持关闭，等下一次读到再按设置（没有设置则按部署配置）生效，不会越过管理员的「关」。部署凭据只认一条规则：有 `api_key` 用 API Key，否则有用户名或密码就用 Basic（用户名去首尾空白），三者任一存在即 `urls_locked`。换配置时先切到新的写入器，旧的在后台最多 5 秒写完队列，过时丢弃并计数，网关请求不等。PUT/DELETE/test 设置审计动作 `gatex.log_mirror.update` / `.reset` / `.test`，并打一条 `audit=true` 的日志。

### 字段从哪来（与 AIStack 的差别）

- **token**：GateX 的请求上下文里没有用量，从发给客户端的应答里解析：非流式取顶层 `usage`（OpenAI `prompt_tokens`/`completion_tokens`；Responses 与 Anthropic `input_tokens`/`output_tokens`，Anthropic 另有 `cache_read_input_tokens`/`cache_creation_input_tokens`）或 Gemini `usageMetadata`（`promptTokenCount`，输出 = `candidatesTokenCount` + `thoughtsTokenCount`）；流式取 Anthropic `message_start`/`message_delta`、OpenAI 带 `usage` 的最后一块、Responses `response.completed`、Gemini 每块的 `usageMetadata`，各字段取出现过的最大值。`promptTokens` 与 AIStack 同口径：Anthropic 是 输入 + 缓存读 + 缓存写；OpenAI 的 `prompt_tokens` 和 Responses 的 `input_tokens` 本来就含缓存，不再加。应答超过正文上限时，用另留的最后 64 KB 找结尾的用量。**应答里没有用量时成功请求的 token 写 `"0"`**（与现场成功记录都是数字串一致；只有出错且没有用量时才是空串）：例如上游是 Gemini、客户端走 Chat Completions 流式但没开 `stream_options.include_usage`，或流在最后的用量事件之前断了。这些解析在写入协程里做，不占用请求路径。
- **首次写出时间**（AIStack 的 `ClientFirstWriteMs`）：从网关旁路开始到第一次给客户端写出正文（或刷新响应头）的毫秒数，用作 `duration`/`req-cost-time`，也用作 `tokenDelay`（GateX 不记首 token 时间；流式时是首 token 时间的近似，心跳或提前刷新响应头会让它偏早）。`x-envoy-upstream-service-time` 不知道，不写。
- **身份**：分组名、Key 名来自鉴权后的 API Key；`apiKey` 默认是 AIStack 产品日志的掩码（前 4 位...后 4 位:sha256:12 位摘要），`raw_credentials` 时是明文。客户端 IP 是 gin 的 `ClientIP()`（按 `server.trusted_proxies`）。
- **脱敏**（`raw_credentials` 关时）：`authorization`、`proxy-authorization`、`x-api-key`、`api-key`、`apikey`、`x-goog-api-key`、`x-auth-token`、`cookie`、`set-cookie` 的值写成 `[redacted]`；`:path` 查询串里 `key`、`api_key` 等参数的值同样替换（Gemini `?key=`；参数名先解码再比较，`%6Bey=` 也算）。
- **客户端提前断开**：什么都没写出且请求已取消时记为 499，只有请求侧（与现场一致）。AIStack 在取消后 100 毫秒先补一条的做法没有移植：文档在处理链返回时提交。
- `/v1/live`、`/backend-api/codex/realtime/calls` 不存正文（与请求体日志相同）。WebSocket 升级不记录。

### 已知限制

- 关着时网关每个请求只多一次原子读，不缓冲任何东西。开着时每个请求按实际字节占内存预算，正文写完 ES 前一直占着。
- 进程崩溃时队列里的文档会丢；正常停止时在关机时限内尽量写完。
- 只在测试里用假的 ES 验证过，还没对客户真实的 ES 验证映射和索引权限。

## 2026-11-22 补充（B10–B13）

### 对上游的改动清单

合并上游新版本后逐项复查。代码里的改动点都带 `GATEX-HOOK` 标记（`grep -rn GATEX-HOOK backend deploy`），`backend/internal/service/gatex_tripwire_test.go` 按文件登记了标记数量，数量对不上测试就失败。

上游文件里的改动：

| 文件 | 用途 |
|---|---|
| `backend/cmd/server/main.go` | 启动时要求令牌守卫已安装（未安装一律拒绝签发）；`/console/` 下的初始化向导；退出时先停 GateX 模块 |
| `backend/cmd/server/wire.go`、`wire_gen.go` | 注入 GateX 模块；用 `gatex.ServerProviderSet` 替换 `server.ProviderSet`，保证守卫先于路由 |
| `backend/internal/service/auth_service.go`（6 处） | 登录、刷新、重置密码等签发令牌的路径先过令牌守卫：成员行不能直接登录上游 |
| `backend/internal/service/auth_oauth_email_flow.go`（2 处）、`auth_email_oauth_auto.go`、`passkey.go` | 同上（OAuth 邮箱流程、自动登录、通行密钥） |
| `backend/internal/handler/auth_handler.go`、`auth_oauth_pending_flow.go`（2 处）、`auth_wechat_oauth.go` | 同上（处理器里直接签发的路径） |
| `backend/internal/service/api_key_service.go`（2 处） | `Update` 改状态前、`Delete` 删除前问密钥守卫（管理员锁，见下） |
| `backend/internal/setup/setup.go` | 初始化时在同一事务里建管理员行和 GateX 根团队、用户、成员；默认管理员邮箱固定为 `admin@aistack.gatex`（上游是随机地址） |
| `backend/internal/server/router.go` | 两个前端同时提供（新前端在根路径，上游控制台在 `/console/`） |
| `backend/internal/server/routes/gateway.go` | 网关链路上挂请求体日志的采集点 |
| `deploy/Dockerfile` | 前端构建内存上限改为构建参数；上游控制台按 `/console/` 构建并校验；增加 gatex-web 构建阶段 |

放在上游包里的 GateX 自有文件（上游没有，合并时不会冲突，但依赖上游的内部符号）：`backend/internal/service/gatex_hook.go`（三个守卫的定义与安装）、`gatex_hook_testonly.go`、`backend/internal/server/middleware/gatex_hook.go`、`backend/internal/web/gatex_frontend.go`、`gatex_frontend_off.go`、`gatex_routes.go`、`gatexdist/`，以及这些包里 `gatex_*_test.go` 的测试。

数据库：

- `gatex_0005_key_lock_trigger.sql` 在上游的 `api_keys` 表上建触发器 `gatex_key_lock_keep_off`（`BEFORE UPDATE OF status`）：被管理员锁住的密钥，写入 `active` 时改存 `inactive`。只在写 `status` 列的语句上触发，计费热路径不经过它。上游改 `api_keys.status` 的取值或改表名时要跟着改。
- `gatex_0001_core.sql` 的外键指向上游的 `users(id)` 和 `groups(id)`。
- 其余迁移只动 `gatex_*` 表。

不带标记、但依赖上游表结构或处理器行为的地方：

- 直接读上游表：`users`（余额、冻结余额、并发、RPM）、`api_keys`、`user_platform_quotas`、用量表。
- 直接写上游表：`api_keys.status`（管理员锁定和解锁，为了和锁记录在同一事务里）、`audit_logs`（请求体查看审计）。
- 平台限额写入照搬上游处理器 `UpdateUserPlatformQuotas`、`ResetUserPlatformQuotaWindow` 的步骤（校验规则、`UpsertForUser` / `ResetExpiredWindow`、清缓存）。上游改这两个处理器时，`teamsvc/people_admin.go` 的 `quotaRecords` 和 `projector.go` 的 `writeRowQuotas` 要对照着改。

### 密钥的管理员锁

- 管理员在 GateX 里把**别人的**密钥停用（`PATCH /team/keys/:id {status: inactive}`），会同时记一把锁（表 `gatex_key_locks`），列表里 `admin_locked: true`。
- 谁能锁、谁能解：范围内的任何团队管理员和平台管理员。管理员之间不分级，谁锁的不重要。
- 密钥的主人解不了锁，走哪条路都不行：在上游自己的密钥页启用返回 403 `GATEX_KEY_ADMIN_LOCKED`；主人自己是团队管理员、在 GateX 里启用自己被锁的密钥，同样 403。
- 主人也不能删除被锁的密钥（同一个 403）。否则删掉再用原来的值新建，就得到一个没锁的同值密钥。
- 数据库触发器兜底：被锁的密钥无论谁写 `active`（包括上游"重置配额后自动恢复"），存下来都是 `inactive`。
- 主人自己停用自己的密钥不产生锁，可以自己再启用。
- **不拦新建密钥**：被锁的人仍可以新建别的密钥继续用。要切断某人的访问，停用成员，不要只锁密钥。

### 余额规则

- 移除成员时，该成员上游行的正余额在同一事务里回收到**执行操作的管理员**自己的行，流水备注 `gatex:removed_member`，接口返回 `reclaimed_amount`。
- 冻结余额（上游对进行中批量任务的预扣）不为 0 时不能移除成员：409 `GATEX_MEMBER_HAS_FROZEN_BALANCE`，等预扣结算后再操作。
- 持有余额时拒绝删除：删除团队 409 `GATEX_TEAM_HAS_BALANCE`，删除用户 409 `GATEX_PERSON_HAS_BALANCE`，都在 `data.held` 里列出成员、余额 `balance` 和冻结余额 `frozen`。负余额和冻结余额同样算"持有"。删除团队先确认所有成员都可清除才动手，有一个不行就什么都不删。
- 已移除成员仍可被回收余额（`POST /team/members/:id/balance`，`direction: reclaim`），不能再发放。
- 平台结算 `POST /api/v1/gatex/admin/members/:id/settle`（仅平台管理员，仅已移除的成员，团队已删除或清除中断的也可以）：正余额回收到平台管理员在根团队的行；**负余额由一笔增发补平，等于核销欠款，系统里的钱会多出这一笔**。两种都记流水，备注 `gatex:settle`。冻结余额不为 0 时拒绝。
- 清除中断（已标记、上游行还在）的成员不会丢：重复删除操作或对账会接着做完；期间这个成员不能被重新加入，余额只能用平台结算处理。
- 平台充值与扣减（用户管理）：充值即发放 `POST /api/v1/gatex/admin/members/:id/mint`；扣减 `POST /api/v1/gatex/admin/members/:id/deduct {amount, notes}`（迁移 `gatex_0014_ledger_deduct.sql`），都仅平台管理员、仅在册成员、支持 `Idempotency-Key`。扣减是发放的反向：钱离开系统（对应上游控制台的"退款"），流水 `kind=deduct`、`from` 是该成员、没有 `to`；扣到 0 为止，超过余额 409 `GATEX_MEMBER_BALANCE_INSUFFICIENT`，什么都不动。两者都给上游写一条余额调整记录（扣减记负数），上游控制台的余额历史里也能看到。一个人有几个团队成员身份就有几个上游账户，充值和扣减都针对其中一个成员身份；`GET /admin/users` 每行的 `balance` 是这个人所有在册成员身份的余额合计。

### 部署清单（追加）

- `jwt.access_token_expire_minutes` 不超过 15。启动自检有两档告警：超过 15 分钟报 `ACCESS_TOKEN_LIFETIME`，超过 60 分钟再报一条更重的 `ACCESS_TOKEN_LIFETIME_EXCESSIVE`。这个键没配（≤ 0）时按 `jwt.expire_hour × 60` 算，上游默认 24 小时，两条都会报。登出、停用后旧访问令牌最长还能用这么久。
- 请求体日志用单节点 Elasticsearch 时，配置 `gatex.request_log.es.number_of_replicas: 0`（或环境变量 `GATEX_REQUEST_LOG_ES_NUMBER_OF_REPLICAS=0`），改后重启。不设时模板不带副本设置，用 ES 的默认值 1，单节点上副本分配不出去，索引一直是黄色。这个设置只对写入模板之后新建的索引生效（按月建索引，即从下个月起）；已有的索引要运维手工改一次。保留期在 系统设置 →「日志清理」里设（默认 7 天），GateX 每天 02:00 自己清理，不需要 ILM。
- 上游设置 `allow_user_view_error_requests`（默认关）控制上游接口 `GET /api/v1/usage/errors` 和 `/usage/errors/:id`：关闭时返回 403，读设置失败也按关闭处理。成员的"错误请求"页签用的就是这两个接口，要显示就得打开。
- 上游设置 `model_plaza_enabled`（默认关）控制 `GET /api/v1/model-plaza`：关闭时返回 404，模型目录页拿不到数据。另有 `model_plaza_require_auth` 决定未登录能否访问。
- 迁移 `gatex_0005` 在 `api_keys` 上建触发器时要短暂拿表锁，设了 5 秒 `lock_timeout`，被长事务挡住会直接失败，重跑即可。

### 新增接口（B13）

- `PATCH /api/v1/gatex/team/members/:id/limits` 接受 `platform_quotas`（原来的 501 已去掉）。给了就**整体替换**该成员的全部平台限额：没列出的平台、或三档都没填的平台被删除，累计用量一并丢弃（上游的语义）；空数组清空全部；`null` 或不传表示不改。
- `POST /api/v1/gatex/team/members/:id/limits/reset-quota {platform, window}`：把一个平台一个窗口（`daily` / `weekly` / `monthly`）的用量清零并重新起算。
- `GET /api/v1/gatex/team/teams/:id/balances?subtree&page&page_size`（B14）：余额总览，范围内每个团队一行（本团队成员的人数、余额合计、冻结合计、负余额人数、已移除但仍有余额的人数），外加整个范围的 `totals`。按团队分页，`totals` 不随分页变。已移除成员不进合计。
- `GET /api/v1/gatex/admin/transfers?start&end&kind&team_id&page&page_size`（B14）：全平台划拨流水，仅平台管理员，不做遮蔽。
- `GET /api/v1/gatex/admin/leftovers?page&page_size`（B15）：平台管理员的待处理清单。列出已移除或清除中断的成员（任何团队，含已删除的团队），条件是上游行还在，并且有余额或冻结余额、或清除没做完。有余额的用平台结算处理，清除没做完的重复删除操作或跑对账。清单非空时 `/admin/preflight` 多一条告警，代码 `leftovers_pending`，带 `count`。
- 三个流水列表（`/team/teams/:id/transfers`、`/team/members/:id/transfers`、`/team/me/transfers`）都支持 `kind=transfer|reclaim|mint|deduct`（B15；`deduct` 是平台扣减）。
- `GET /api/v1/gatex/admin/native-users/resolve?ids=1,2,3`：平台管理员把上游用户 id 换成真实的人和团队，逗号分隔，一次最多 200 个。是读接口，不写审计。

### 已知缺口

- 锁密钥不拦新建密钥（见上）。
- 管理员之间不分级：下级团队管理员可以解开上级管理员在其范围内加的锁（主人自己除外）。
- 主人的启用请求和管理员的锁定同时到达时，主人可能收到"已启用"的应答，而实际存的是 `inactive`，刷新后才对。
- 被锁的密钥经管理员路径删除后，锁记录留在 `gatex_key_locks` 里（无外键，不影响功能）。
- 并发、RPM 与平台限额是两次写入，不在一个事务里：前一个成功、后一个失败时，以随后读到的为准。
- 限额写入后清缓存失败只记错误日志，新限额最迟 1 小时生效（与上游一致）。
- 团队管理员不能改自己的并发、RPM 和平台限额，只能由上级或平台管理员改。
- 并发上限不能设为 0（上游把 0 当作不限）；并发和 RPM 除了 100 万的合理性上限外不设业务上限。
- 平台管理员新建用户时必须选团队，建完即可用；失去最后一个团队的人是停用状态（原因 `no_team`）。自助注册一律关闭，不看 `registration_enabled` 设置。
- 密钥列表不返回 `last_used_ip`。
- 平台结算因冻结余额被拒时，`held` 里的 `team_code` 为空。
- 上游全平台用量和工作台页面还没接 `native-users/resolve`，仍显示合成邮箱。
- 这次 `wire_gen.go` 是手工改的一行（给 `gatex.ProvideModule` 多传两个已有的依赖），原因见上文 `go generate` 的限制；下次能跑 wire 时重新生成核对一遍。
- B10–B13 没跑 `golangci-lint`（开发机没装）。

## 2026-11-25 南向供应商分布（model-providers、error-summary、active-members）

仅平台管理员，Heavy 限流，30 秒缓存。代码在 `backend/internal/gatex/usage/model_providers.go`、`error_summary.go`（类别与原因在 `error_reasons.go`）、`active_members.go`。2026-12-04 起 `error-days` 换成 `error-summary`（见下文「错误分布」）。

### 失败怎么数（成功率是近似值）

- 成功率 = 已服务请求 /（已服务请求 + 失败尝试）。已服务请求来自 `usage_logs`，失败尝试只存在于 `ops_error_logs`（每个失败请求一行，另有"已恢复"行，状态码 < 400，类型 `upstream_error`），尝试明细在每行的 `upstream_errors`（带账号 id）。
- 不计入失败尝试：`error_owner = 'client'` 的行（客户端自己的错：坏请求、无效密钥等）、业务限流行（额度、并发、计费）、`is_count_tokens` 的行、没有 `account_id` 的事件（选账号之前的失败不属于任何账号）。
- 模型可用率的"最终失败"用同一规则：状态码 >= 400，不含业务限流，不含客户端自己的错（这比上游 SLA 少算客户端错）。
- 已恢复但没有事件的行：只计入"已恢复"，不归到任何账号。
- 每个请求的事件队列有上限，丢掉的更早尝试记在 `errors.dropped_attempts`，此时成功率偏高。账号重试也算尝试。
- 错误日志按有效保留期清理：上游每次清理都会重新读 `settings.ops_advanced_settings.data_retention`，它覆盖配置（`ops.cleanup.*`）。本接口同样读它：`cleanup_enabled` 取设置值，天数取设置值（缺省 30，负数沿用配置）；天数为负表示不清理，窗口一律可用；0 天表示每次清空，窗口一律不可用。窗口早于保留期时 `errors.available=false`，原因 `before_retention`。
- 监控开关只看当前值（配置 `ops.enabled` 和运行时设置 `ops_monitoring_enabled`）。**不检测窗口内曾经关过监控**：窗口中有一段时间关着监控，这段时间的失败没有记录，成功率和可用率会偏高。不做缺口检测，以后要做需要记录开关历史。
- 模型匹配：`ops_error_logs.model` 与 `requested_model` 在所有写入点都相同（`handler/ops_error_logger.go`），都是客户端请求的模型；`usage_logs.model` 是转发结果的 `Model`，即客户端原始模型（`service/gateway_forward_as_*.go`、`gateway_usage_billing.go`）。所以 ops 行只按 `model` 匹配。若某条路径在记录前改写了模型名，那一路的失败会对不上。

### 查询代价（没加索引）

- 窗口上限 31 天（`GATEX_PROVIDERS_RANGE_TOO_LARGE`），因为每次对一个模型的整个窗口读一遍。`error-summary` 仍是 93 天（按小时最多 7 天，按分钟最多 24 小时）。
- 列表和详情各只扫一遍 `usage_logs`（一个 `MATERIALIZED` CTE，之后的聚合共用它）、一遍 `ops_error_logs`。`usage_logs` 走 `idx_usage_logs_model_created_at`；`ops_error_logs` 走 `created_at` 索引，`model` 只是过滤条件，没有索引。
- 读事务为只读、REPEATABLE READ：同一个答案里的多条查询看同一个快照。

### 其他

- 缓存命中率 = 缓存读取 /（输入 + 缓存创建 + 缓存读取），与仪表盘卡片一致。
- `active-members` 的"本月"是对整月 `usage_logs` 的 `COUNT(DISTINCT user_id)`，较重，靠 Heavy 限流和 30 秒缓存。
- 供应商分布的"已恢复"仍按"状态码 < 400 且类型 `upstream_error`"数，会把流中失败的行（见下文 `stream_failed`）也算进去；错误分布已改用 `Recovered ` 前缀，这里还没改。

### 错误分布（error-summary，2026-12-04）

`GET /gatex/admin/dashboard/error-summary`：全平台仪表盘和运维监控页的「错误分布」卡片共用。

- 参数：`start_time`、`end_time`、`timezone`（与仪表盘其它接口相同）；`granularity` 取 `day`（缺省）、`hour` 或 `minute`，取值和窗口上限与其它趋势共用（`httpapi.queryGranularity`、`usage.granularityFormat`）：按小时最多 7 天（`GATEX_HOURLY_RANGE_TOO_LARGE`），按分钟最多 24 小时（`GATEX_MINUTE_RANGE_TOO_LARGE`），其它取值 400；可选 `group_id`、`platform`（转小写比较，同上游概览）、`model`（原始 `ops_error_logs.model`，同仪表盘的模型筛选）。
- 返回：`total`、`sla`、`classes`（八个类别的数）、`recovered`（`total`、`upstream`、`upstream_429`、`upstream_529`）、`reasons[]`（`key`、`count`、`sla`、`codes`、`classes`，按次数降序）、`trend[]`（每个桶的 `start`、`total`、`classes`、`recovered`，桶键与其它趋势相同）、`errors`（`available`、`reason`、`retention_days`、`dropped_attempts`）。监控关闭或窗口早于保留期时 `errors.available=false`，计数为 null、列表为空，页面显示「—」和原因，不显示 0。
- 读哪些行：窗口内全部 `ops_error_logs`，不含 `is_count_tokens`。
- 类别（与上游概览 `repository/ops_repo_dashboard.go` 对账，集成测试 `TestErrorSummaryMatchesOpsOverview`、`TestErrorSummaryRealRows`）：
  - 状态码 ≥ 400：业务限制 → `business_limited`；其余按 `error_owner`：`provider` 按 `COALESCE(upstream_status_code, status_code)` 分 `upstream_429`、`upstream_529`、`upstream`；`client` → `client`；`platform`、空、未知 → `platform`（同上游迁移 038）。前五类计入 SLA。
  - 状态码 < 400：`error_message` 以 `Recovered ` 开头的上游行（只有 `logOpsRecoveredUpstream` 写这个前缀）→ `recovered`，重试后成功，不算错误；其余 `cyber_policy` 行 → `stream_blocked`；其余 → `stream_failed`（回答开始后失败：流已开始，比如排队时发过 ping，所有账号都失败、排队已满或没有可用账号时只能在流里返回错误）。
  - 对账：概览 `business_limited` = `business_limited`；`error_sla` = 五个 SLA 类之和；`error_total` = `total` − `stream_failed` − `stream_blocked`；`upstream_excl` = `upstream` + `recovered.upstream` + `stream_failed` 的上游部分（429、529 同理）。
  - `stream_failed` 不计入 SLA：上游按线上状态 200 记这类行，`error_sla` 只数状态码 ≥ 400 的行；处理器用 `MarkOpsStreamFailure` 标为计入的，记的是原意状态码（≥ 400），落在上面的类别里。
- 原因：`error_reasons.go` 按类别、状态码、`error_phase`、`error_type` 和消息关键词（`error_message`、`upstream_error_message` 各取前 300 字，转小写）给每行一个原因键；页面给每个键一个中文名和一句话解释，未知键显示「其他（HTTP 码）」。`error_phase` 单独不可靠：上游对所有 `MarkOpsClientBusinessLimited` 的拒绝写 `auth`，对本地模型配置拒绝写 `routing`。
- 状态码列：`COALESCE(upstream_status_code, status_code)`；状态码 < 400 的行只带上游的失败码，没有就显示「—」。
- 点开错误明细（运维监控页）：按原因的状态码、所在视图（计入 SLA / 不计入 / 全部），原因只属于一个负责方时再带上负责方。上游的请求错误列表只含状态码 ≥ 400 和 `cyber_policy` 的行，所以只含 `stream_failed` 的原因不给链接。
- 代价：消息关键词在 `CROSS JOIN LATERAL (… OFFSET 0)` 里每行转一次小写，`recovered` 和 `stream_blocked` 行不搜。1M 行 / 7 天（`GATEX_MEASURE=1` 跑 `TestMeasureErrorSummary`）：按小时 `EXPLAIN ANALYZE` 8.5 秒，接口按小时 9.3 秒、按天 8.9 秒（改前 17.8 秒，超过 15 秒截止）。查询是单线程的整窗口扫描，窗口内行数到约 150 万时接近 15 秒截止，93 天窗口在这种量级下会超时。

## 2026-11-26 上游控制台隐藏、系统设置、高级调度默认开启

### 部署清单（追加）

- **上游控制台默认关闭**：配置 `gatex.console`（环境变量 `GATEX_CONSOLE`），默认 `false`。关闭时 `/console` 和 `/console/*` 一律 404（GET、HEAD、POST 都是；`/console%2Fadmin` 先解码再判断，同样 404；`//console/`、`/Console/` 不是控制台路径，由 GateX 前端处理），原来转发进控制台的上游路径（`/admin/*`、`/payment/*`、`/setup` 等）交给 GateX 前端。需要临时用控制台（例如误开了 `backend_mode_enabled` 要关掉）时设 `true` 并重启。**设成 `true` 也不会在 GateX 界面里出现任何控制台入口**（产品决定：全部隐藏），运维直接在地址栏输入 `/console/`。登录后的 `redirect` 参数指向 `/console…` 时一律不跟随，落到本角色的仪表盘。没有打包 GateX 前端（降级模式）时控制台照常提供，不看这个开关。初始化向导是安装前单独起的服务，不受影响。
- **高级调度默认开启**：迁移 `gatex_0007_sys_openai_scheduler_default.sql` 把 `openai_advanced_scheduler_enabled` 写成 `true`：键不存在时插入，值仍是 `false`（上游迁移 111 的种子值）时改掉，其他值不动。每个库只执行一次，之后管理员再改不会被覆盖。调度器按 TTL 懒加载这个值，迁移在服务启动前跑完，不需要额外重启。
- **发布说明（高级调度迁移）**：升级前有人特意存了 `false` 的库也会被改成 `true` 一次，没有办法区分"上游种子值"和"管理员选的关"。GateX 还没有正式部署过，目前只影响开发库。首次正式部署之后这个迁移文件不能再改；以后若要改默认值，另写新迁移。确实要保持关闭的库，升级后要再关一次：系统设置不提供这个开关，需要临时打开 `gatex.console` 在上游控制台关掉，或直接改 `settings` 表的这一行。
- 迁移编号按分支预先分配（b-rate 0006、fe-sys 0007、fe-usage 0008、b-catalog 0009），合并时核对顺序。
- **运维监控的硬开关**：配置 `ops.enabled=false` 时运维监控无论设置是什么都关闭。系统设置页把这个开关显示为关闭、不可操作（悬停提示"已被服务器配置关闭"）；接口在 `locked` 里列出它。通过接口仍可写入设置值，等配置重新打开后生效。

### 已知限制（追加）

- **上游生成的链接落到 GateX 前端**：控制台关闭后，上游发出的链接（重置密码邮件、邮箱验证、OAuth 回调、支付结果页等，路径如 `/auth/*`、`/payment/*`）不再进控制台，而是由 GateX 前端的兜底路由处理（显示 404 页或回到登录）。GateX 没有自助注册、没有 OAuth 登录、成员不能直接登录上游，这些链接在正常使用中不会产生，接受这个限制。若以后要开放其中某项，需要在 GateX 前端实现对应页面，或在控制台开启时使用。
- **与上游整对象写入的竞争**：上游的 `PUT /admin/settings` 在客户端是"读整对象、改、写整对象"。控制台打开时，如果有人在控制台页面加载之后、保存之前在系统设置里改了开关，控制台保存会把旧值写回（后写者胜）。控制台默认关闭，不同时在两处改即可。

### 系统设置

- 页面 `/platform/settings`（仅平台管理员），开关：模型广场 `model_plaza_enabled`、运维监控 `ops_monitoring_enabled`、成员查看错误请求 `allow_user_view_error_requests`。
- 接口 `GET`/`PATCH /api/v1/gatex/admin/settings`：只接受这三个键的布尔值，只写请求里给出的键，不走上游整对象的 `PUT /admin/settings`。写入后刷新上游的设置缓存（`refreshCachedSettings`），改运维监控时立即刷新运维的运行时开关。审计动作 `gatex.settings.update`，另有 slog 记录前后值。
- 没放进来的：`backend_mode_enabled`（打开会挡住所有成员，只在系统状态里只读显示）、`payment_enabled` 和 `risk_control_enabled`（对应页面只在控制台里）、注册类开关（GateX 没有自助注册）。

### 对上游的改动清单（追加）

- 放在上游包里的 GateX 自有文件：`backend/internal/service/gatex_settings.go`（按键写设置并调用上游未导出的 `refreshCachedSettings`，带 `GATEX-HOOK` 标记，已登记到 `gatex_tripwire_test.go`）。上游改 `refreshCachedSettings` 的名字或签名时要跟着改。
- 数据库：`gatex_0007` 写上游 `settings` 表的一行（见上）。

## 2026-11-26 限流策略（RPM/TPM）

代码在 `backend/internal/gatex/ratelimit/`，迁移 `gatex_0006_rate_policies.sql`（表 `gatex_rate_policies`、`gatex_rate_bindings`），接口在 `/api/v1/gatex/admin/rate-policies`、`/rate-bindings`、`/rate-limits/effective`（仅平台管理员，走管理员审计链）。

### 对上游的改动（都带 `GATEX-HOOK`，已登记在 `gatex_tripwire_test.go`）

| 文件 | 用途 |
|---|---|
| `backend/internal/service/billing_cache_service.go` | `CheckBillingEligibility` 在上游 RPM 检查之后调限流器（最后一步）：计一次请求，并检查 Token 窗口是否已用完。被上游 RPM 拒绝的请求不消耗限流策略的额度；反过来，被限流策略拒绝的请求已经计入了上游 60 秒 RPM 计数（接受） |
| `backend/internal/service/gateway_usage_billing.go`（2 处） | `applyUsageBilling` 计费落地后（统一计费仓储路径和旧兜底路径各一处）累加本次 Token；重复请求号不再累加 |
| `backend/internal/handler/gateway_handler.go` | `billingErrorDetails`：拒绝按上游 RPM 的样子回 429 `rate_limit_exceeded`，`Retry-After` 取超限窗口的剩余秒数 |
| `backend/internal/handler/openai_gateway_handler.go`（2 处） | OpenAI WebSocket：首轮由建连时的 `CheckBillingEligibility` 计数，被限流策略拒绝时以 TryAgainLater（1013）和 `rate limit policy exceeded` 关闭（上游其他资格失败仍是 PolicyViolation「billing check failed」）；后续轮次（第 2 轮起）在 `BeforeTurn` 里计数，拒绝方式相同。同轮重试和故障转移重放会以新一轮代理的第 1 帧发出，该帧已计过，不重复计数。实现在 `handler/gatex_rate_ws.go` |
| `backend/internal/handler/ops_error_logger.go` | 运维错误日志把消息以 `rate limit policy exceeded` 开头的拒绝算作本地业务限流（与上游 RPM 一致），不算供应商失败 |

钩子的定义在 `service/gatex_hook.go`（`GatexRateLimiter`、`SetGatexRateLimiter`、`ErrGatexRateLimited`）。

### 语义

- 绑定对象：成员（GateX 成员 id，执行时按其上游 user_id 计数）或 API Key（上游 key id）。一人多团队是多条成员行，各算各的。
- 成员和 Key 同时生效，任一窗口超限即拒绝；被拒绝的请求不计数。
- 默认策略：至多一条 `is_default`，只作用于没有绑定、且背后有未移除 GateX 成员行的上游用户；没有成员行的上游账号不受默认策略限制。Key 不回落到默认策略。绑定一个没有规则的策略等于豁免默认策略。没有团队默认（v1 不做）。注意：初始化时上游管理员账号也会得到一条成员行，所以平台管理员自己的调用同样受默认策略限制，需要时把它绑定到一个没有规则的策略。
- 已移除成员和已删除 Key 的绑定在快照里被忽略。移除成员不会立即触发重载，最长 60 秒后（或下一次策略改动时）生效。
- 存库的规则无法解析或不合法（手工改库）的策略按「没有规则」加载，每个版本记一条错误日志，其余策略照常加载。
- `PUT /rate-policies/:id` 不带 `is_default` 时保持原来的默认标记；两个策略同时抢默认标记时，后提交的一方得到 409 `GATEX_RATE_DEFAULT_CONFLICT`。
- Token 数 = 输入 + 输出 + 缓存创建 + 缓存读取（`UsageLog.TotalTokens`，不含图片输出 Token），在计费落地后累加，所以越线的那一次放行，之后的请求被拒绝。
- 固定窗口按 Unix 纪元对齐，用本机时钟（多实例只需 NTP 级同步）；86400 秒窗口在 UTC 0 点（北京时间 8 点）重置。
- Redis 故障一律放行（每 30 秒最多一条告警日志）。热路径的 Redis 调用最多等 200 毫秒（`AdmitTimeout`），超时同样放行。上游共享的 Redis 客户端没有打开 `ContextTimeoutEnabled`，上下文截止时间对阻塞的读写不起作用，所以限流计数用一个按相同配置另建、打开了该选项的客户端（多一个连接池）。
- 策略改动提交后，发布变更（递增变更计数、本实例重载）用独立于请求的 5 秒上下文，客户端中途断开不影响。
- 热路径不查库：策略和绑定在进程内快照里。本实例改动后立即重载；其他实例每 2 秒看一次 Redis 里的变更计数，另外每 60 秒无条件重载一次。
- 简易模式（`run_mode: simple`）下上游跳过所有计费资格检查（包括它自己的 RPM），限流策略同样不执行，只能管理。

### 已知缺口

- 计数点是 `CheckBillingEligibility`：凡是走它的网关入口都覆盖（Claude messages、OpenAI chat/responses、Gemini、embeddings、图片、搜索、count_tokens 等），没走它的入口（异步图片任务、批量图片）不受限。count_tokens 也计一次请求（与上游 RPM 一致）。
- Antigravity 超长提示回退到兜底分组时会再调一次 `CheckBillingEligibility`，这一次请求计两次（上游 RPM 同样）。
- 计费失败（`Apply` 报错）的请求不累加 Token。

### 前端

- 「限流策略」菜单下新增页签「限流策略」（`/team/limits/policies`，仅平台管理员）：上半部分是策略列表（新建、编辑、设为默认、删除；有绑定的策略不能删），下半部分是绑定列表（按类型、策略、关键词筛选；绑定成员或密钥、更换策略、解绑）。绑定对话框选中对象后显示它当前生效的策略（绑定 / 默认 / 不限）。
- 「成员限额」页签：并发、每分钟请求数（上游 `users.rpm_limit`）和平台费用限额仍由团队管理员维护，与限流策略同时生效。每行只读显示其生效的限流策略（列表接口的 `rate_policy`，取自本实例快照）。
- 页面没有展示实时用量；`/rate-limits/effective` 已返回各窗口的已用量和重置时间，需要时可在绑定对话框或成员详情里展示。

## 2026-11-26 模型目录 S3：成员级模型授权

### 对上游的改动（都带 `GATEX-HOOK`，已登记在 `gatex_tripwire_test.go`）

- `routes/gateway.go`：`groupModelAllowlist := middleware.GatexModelGrants(middleware.GroupModelAllowlist())`。所有网关链路都用这个变量，所以都被覆盖。
- `openai_gateway_handler.go`：Responses WebSocket 后续每一轮的白名单检查改为按当前快照重新投影（`middleware2.GatexProjectGroup(apiKey.Group, apiKey.UserID)`），撤销在下一轮生效，连接以 1008 关闭。

### 语义

- 公共分组（`gatex-public`）上的请求：包装中间件复制一份 APIKey 和 Group（不改缓存里的对象），白名单设为「所有已发布的 access=all 模型 + 该成员被授权的已发布模型」，`/v1/models` 随之按成员过滤。其他分组原样放行。
- 公共分组按 id 或按名字 `gatex-public` 认（两者任一命中即算）：id 过期或读不到时仍按公共分组处理，不会放行。快照未加载、id 还没读到、或数据源没装时，公共分组返回 503。
- 模块注册路由时若数据源没装（`!GatexModelGrantSourceInstalled()`），`RegisterRoutes` 返回 `ErrGrantSourceNotInstalled`，进程不启动（与 `ErrGuardNotInstalled` 同法）。
- 发布也为 access=granted 的模型写路由、定价和账号绑定，但**分组白名单只列 access=all 的编码**（失败即关闭）：钩子缺席或被绕过（直接读分组白名单的上游列表）时授权模型不在白名单里。SetAccess 因此仍要对账（白名单随 access 变）：先提交、立刻重载快照，再对账；对账失败时 502 `GATEX_MODEL_PUBLISH_FAILED` 带回模型，其 access 已生效，前端提示「可用范围已生效，兜底白名单待重新对账」。
- 变体冲突（`-thinking`、推理强度后缀等互为变体且 access 不同的编码）三层防守：Publish 和 SetAccess 在检查前先 `SELECT … FOR UPDATE` 公共网关行（消除写偏斜）；有发布进行中（pending_action=publish）的模型不能改编码；对账时对整个目标集合做两两检查，冲突的授权一方被剔出目标并记 `last_publish_error`。
- `/antigravity/models` 读的是请求上下文里的原分组白名单（现在只含 access=all 的编码），不列授权编码。模型广场（`/model-plaza`）见已知缺口下的「已修复」一条。
- 授权按成员行：`gatex_model_grants(model_id, member_id, granted_by_member_id, created_at)`，(model_id, member_id) 唯一（迁移 `gatex_0012_model_grants.sql`）。成员被移除（status=removed 或 deleted_at）时触发器删掉其授权。
- 谁能授权 / 撤销：平台管理员对任何成员；团队管理员只对本团队及下级团队成员，且只能转授自己持有的模型（转授），不能对自己或上游管理员行操作（`GATEX_ROOT_RESERVED`）。撤销范围相同，重复撤销返回 `removed:false`。
- 「没持有」和「不存在」对团队管理员一律 404 `GATEX_GRANT_MODEL_NOT_FOUND`（不再有 `GATEX_GRANT_NOT_HELD`）；持有人列表里范围外的授权人显示为「上级管理员」。
- 加锁：成员按 id 升序锁，链与团队服务一致（GateX 用户行 FOR UPDATE → 团队行 FOR NO KEY UPDATE → 成员行 FOR SHARE，并发 MoveTeam 会等待）；团队管理员路径对自己的授权行 FOR SHARE，撤销它的并发请求会先后顺序化。批量授权出错时错误的 `metadata.member_id` 指出停在哪个成员，前端在对话框里标出。
- 授权行在模型 access 改成 all 后保留；改回 granted 时原授权自动恢复。目录列表和详情带 `grant_count`，前端确认框显示「并恢复 N 条原授权」。
- **不级联**：团队管理员失去自己的授权后，他发出的授权保留；他不能再转授或撤销这些授权，需要平台管理员处理。
- 成员、所在团队或任一上级团队停用，或上游用户停用：快照里该用户什么都没有（包括 access=all 的模型）。授权保留，列表里显示为未生效。
- 快照刷新：本实例的授权改动和目录改动（发布、下架、access 变更）立即重载并递增 Redis 计数 `gatex:grants:version`；每个实例每 2 秒看一次计数和变更日志指纹，变了就重载；另外每 30 秒无条件重载。这沿用限流策略的「计数 + 轮询」做法，不是 Redis pub/sub（设计文档 §1 已改成这个说法）。
- 变更日志（迁移 `gatex_0013_grant_changes.sql`）：追加表 `gatex_grant_changes`，语句级触发器在快照读取的列变化时追加一行（授权增删、成员和团队的状态/归属/路径、GateX 用户和上游 `users` 的 status/deleted_at、模型的 access/status/code、公共分组 id）。指纹是该表的 `count(*)` 和 `max(id)`：不含余额、登录时间这类热点列（`users.updated_at` 随每笔计费变化的问题就此消失）；删除也会改变它；事务开始时间早于已可见变更的情形，提交时 count 会增加。追加不抢行锁，写入方不会互相排队；旧于一天的行偶尔顺带清理（清理只多触发一次重载）。
- 重载不在请求路径上排队：`Changed` 用 `TryLock`，已有重载在跑时标脏位并唤醒后台循环再跑一次；循环每个 tick 带 20 秒超时。
- 写操作（授予、撤销）由 `/team` 组的审计中间件记录：`gatex.team.model_grants.members.create` / `.delete`。读接口不审计（与其他 `/team` 读接口一致）。

### 已知缺口

- 异步任务（任务提交时只在准入检查一次，之后异步完成）和 WebSocket 首帧之后的会话：只在准入或每轮检查时按当时的快照判断，撤销不会中断已经受理的异步任务（评审安全 L6，本切片不修）。
- 快照重载没有合并和去抖：密集变更时每次变更各重载一次（评审 I2，本切片不修）。
- ~~「模型广场」：授权模型有渠道定价，而广场代码不看分组白名单，配好广场分组后它可能向所有能看到公共分组的登录用户露出授权模型的名字和价格。~~ **已修复**（映射切片，安全评审中2）：缺口确实存在，开广场后公共分组会把授权模型的编码和映射名连同价格列给所有人，`require_auth` 关闭时匿名访客也能看到。修法：`ModelPlazaHandler.Get` 加一行 GATEX-HOOK，调用 `middleware.GatexPlazaGroups`。公共分组只保留调用者能调的名字，按名字精确比较：登录用户按自己的投影（access=all 的已发布编码、自己持有的授权编码，以及它们的映射名）；匿名访客只保留 access=all 的已发布编码和指向它们的映射名。快照未加载、公共分组 id 未读到、没有数据源时，整个公共分组不列（失败即关闭）。其他分组不变。测试见 `server/middleware/gatex_plaza_groups_test.go` 和 `gatex/model_aliases_visibility_integration_test.go`。
- **已修复**（映射切片，安全复核 S-a）：「可用渠道」页（`GET /api/v1/channels/available`，上游开关 `available_channels_enabled` 打开后）同样把公共分组渠道的全部定价名连同价格列给每个登录用户。修法同广场：`AvailableChannelHandler.List` 加一行 GATEX-HOOK，调用 `middleware.GatexAvailableChannels`。绑定公共分组的渠道只保留调用者投影里的名字（与广场共用 `gatexCallerNames`），没有数据源、快照未加载、id 未读到或过滤后为空时整条渠道不列。测试见 `server/middleware/gatex_available_channels_test.go` 和同一个集成测试。
- **已修复**（映射切片，安全复核 S-b）：两类入口不经组合路由检查（`GatexResolvedAllowed`）：平台强制的 `/antigravity/v1/*`、`/antigravity/v1beta/*`（直接调度到 antigravity 账号），和 Gemini 显式缓存 `/v1beta/cachedContents`（模型在创建请求体里，没有组合中间件解析它）。公共分组不需要这两类入口：`GatexModelGrants` 对公共分组的这些请求一律 404（各协议的 model_not_found 形状，文案 `Model is not available for this group`），不论模型、不论快照是否就绪、没有数据源时也一样。缓存的查、改、删一并拒绝（记录只能经创建产生）。其他分组不变。测试见 `server/middleware/gatex_unserved_endpoints_test.go` 和 `server/routes/gatex_model_grants_routes_test.go`（真实路由链，覆盖 `/antigravity/v1`）。
- 触发器写在上游 `users` 表上（仅 `UPDATE OF status, deleted_at` 与 DELETE，语句级）：上游升级若重建该表需重跑迁移。
- 直接改库且不碰上述列的变化（例如手工改 `gatex_members.role`）不会进变更日志，只能等 30 秒无条件重载；快照不读这些列，所以不影响授权结果。

### 前端

- 「团队」下新增「模型授权」（`/team/model-grants`，团队管理员和平台管理员）：选模型（只列自己可转授的 access=granted 模型），看范围内的持有人，按范围搜索成员添加、确认后移除。
- 「模型目录」（`/platform/models`）access=granted 的行多一个「授权成员」操作，跳到该页并选中该模型（`?model=<id>`）。

## 2026-12-04 模型目录映射（兼容名称）

设计见 `models-catalog-design.md` §2a。

### 部署清单

- 变体规则收紧了：两个在服务中的模型，名字（编码和映射名）互为变体时，只要不是都对所有人开放就算冲突（以前只查 granted 对 all）。升级后的第一次对账会把冲突里授权的一方剔出网关，两方都是授权时两方都剔除，`last_publish_error` 写明另一方的名字（模型目录行内和「并发 / 排队」卡片来源的「未生效」提示里可见）。
- 部署前对要升级的库跑一次只读扫描（一个只读事务，只有 SELECT；0024 迁移前的库也能跑，那时没有映射名）。通过表示第一次对账不会剔除任何模型；失败会列出每一对冲突和会被剔除的模型：

  ```
  cd backend
  GATEX_SCAN_DATABASE_URL='postgres://USER:PASSWORD@HOST:PORT/DBNAME?sslmode=disable' \
    go test -tags gatexscan -count=1 -run TestScanVariantConflicts -v ./internal/gatex/catalog/
  ```

  DSN 必须写库名。2026-12-04 对本地预览副本 `gatex_preview`（11-30 的快照）跑过：3 个在服务模型（deepseek-v4.1-flash-1017 all，glm-5.3、glm-5.3-flash granted），没有冲突。

### 已知缺口（复核后决定本切片不做）

- 复核小问题 2（`catalog.aliasState`）：映射的状态只分「生效」（目标模型在服务，且最近一次对账已把这个名字指向它的编码）和「待对账」（目标在服务或待发布，其余情况），另有目标草稿、目标已下架。目标模型自己发布失败、或因变体冲突被剔出网关时，映射也只显示「待对账」，没有单独的失败状态；原因看目标模型行上的 `last_publish_error`。
- 并发竞争没有专门的测试：映射写入与发布、改 access、改编码、另一条映射写入同时发生时，靠同一把锁串行（`lockTargets` 锁模型行，`lockNames` 锁公共网关行，检查都在锁内），对账时 `dropConflicts` 再兜底；但没有像 `TestAccessChecksSerialise` 那样对映射写入做并发压测。
- 多副本时上游渠道定价缓存有毫秒级滞后：改指向（中3）时本实例按「先保留两边的较高价 → 换路由 → 再写新价」的顺序写，但其他副本的定价缓存各自刷新，换路由后的极短时间内，别的副本上的调用可能仍按旧价计费。

## 2026-12-04 仪表盘 / 运维监控九项改动的遗留

- 运维监控顶部筛选栏选了平台后，分组下拉不列组合分组（gatex-public），公共分组只能从「并发 / 排队」卡片点进去。
- 「并发 / 排队」卡片自己读 `/dashboard/live?latency=0`（随页面 30 秒刷新），与页面上实时在途每 5 秒的轮询是两份读；要共用需改 `OpsView.vue`。
- 公共分组的模型权限快照没加载好时返回 503「model access is not loaded yet」，这类行不带业务限制标记，计入 SLA（按「平台暂时不可用」处理，已确认可接受）。
- 区间指标下钻页（模型 / 用户 / Provider 详情）没有单独做第二阶段排版，只跟着公共组件变化；图例点选隐藏序列没做。
- 仪表盘筛选条在 1280px 宽时折成两行（粒度和刷新在第二行），1440px 起一行。

## 2026-12-05 暂态暂停的探测恢复（账号 30 秒探测）

代码在 `backend/internal/gatex/pauseprobe/`（`classify.go` 分类、`worker.go` 调度、`store.go` Redis、`models.go` 选模型、`source.go` 查库），模块接线在 `gatex/module_pauseprobe.go`。没有迁移，没有开关：模块拿到 Redis、账号测试服务和限流服务就启动。

### 哪些暂停会探测

| 来源 | 写入字段 | 默认时长 | 要不要探测 |
|---|---|---|---|
| 上游回 529（过载） | `overload_until` | 10 分钟（`rate_limit.overload_cooldown_minutes` 或系统设置） | 探测 |
| 临时不可调度规则命中（账号级） | `temp_unschedulable_until` / `_reason`（JSON，`rule_index` ≥ 0） | 规则里管理员设的时长 | 探测 |
| 流超时 | 同上（`matched_keyword=stream_timeout`） | 5 分钟（功能默认关） | 探测 |
| OpenAI API Key 健康熔断 | 同上（`matched_keyword=openai_apikey_health_breaker`） | 5 分钟（功能默认关） | 探测 |
| 上游传输错误（代理 / 网络） | `temp_unschedulable_until`，原因以 `upstream transport error (proxy/network):` 开头 | 10 分钟 | 探测 |
| 429 没带重置时间（兜底冷却） | `rate_limited_at` / `rate_limit_reset_at`，另由 GATEX-HOOK 在 Redis 记一条「这是兜底」 | 5 秒（设置可调，最长 7200 秒） | 探测 |
| 临时不可调度规则命中（模型级） | `extra.model_rate_limits[模型]` | 规则里的时长 | 探测（只解这个模型） |
| Bedrock 限流 429 | `extra.model_rate_limits[模型]`，`reason=bedrock_throttling` | 同 429 兜底冷却 | 探测（只解这个模型） |
| OpenAI 按账号 + 模型的内存冷却（`openai_account_model_transient.go`） | 进程内存，不落库 | 10 秒 / 45 秒 | 不探测（已经比 30 秒短） |
| 上游给了重置时间的 429 / 额度窗口（5h/7d、Codex、Gemini、Grok 等） | `rate_limit_reset_at`（无兜底记录）、`extra` 里各平台窗口 | 上游给的 | 不探测 |
| `status=error` / 停用、手动暂停（`schedulable=false`）、账号过期、账号额度用完、影子账号 | `status`、`schedulable`、`expires_at`、`extra` 额度 | — | 不探测 |
| 其他 `temp_unschedulable` 原因（调度阈值等带 `source` 的 JSON、不认识的文本） | `temp_unschedulable_reason` | — | 不探测，且整个账号不探测 |
| 混合：账号级同时有可探测和不可探测的暂停 | — | — | 整个账号不探测（探测解不掉留下的那个） |

不认识的原因一律不探测，上游改名时失败即安全。模型级的不可探测限制不影响账号级探测，但探测不会选这些模型。

### 怎么探测

- 每个副本每 5 秒扫一次（`ScanInterval`），另外在已知的下一次探测到点时立刻扫，所以探测按时跑，不落到下一个 5 秒格子上。扫描只看 active + schedulable 且有未到期暂停的账号（最多 1000 个）。
- 暂停开始 30 秒后第一次探测（`FirstProbeAfter`）。行里有开始时间的（兜底 429 的 `rate_limited_at`、规则命中的 `triggered_at_unix`、模型限制的 `rate_limited_at`）从它算；过载和传输错误的行里没有开始时间，从任一副本第一次扫到时算（Redis 共享），所以是 529 之后 30–35 秒。
- 探测复用 `AccountTestService.RunTestBackground`，单次 20 秒超时（`ProbeTimeout`），每副本最多 4 个并发（`MaxConcurrent`）。每个账号一把 Redis 锁（`SET NX PX`，30 秒），三副本同一时刻只有一个在探。
- 成功：只清这次探测证伪的那几类暂停（逐类比较原值后再写，探测期间新写入的暂停不动）。模型级暂停只在探测用的模型覆盖它时才清。失败：暂停原样保留，30 秒后（`RetryAfter`，从上一次探测结束算）再试；探测绝不延长暂停，暂停到期照常结束。
- 选模型：先用这个账号在已发布目录里的来源模型，没有再用账号原始 `model_mapping`（不含通配符）；优先选能覆盖最多到期模型级暂停的那个。都没有时不探测，记一次失败（原因「没有可用来探测的模型」），30 秒后再看。不会回落到平台默认模型。
- 每个账号每轮只探一次；不同模型上的几个模型级暂停轮流探。
- 每次探测一条 `gatex_pause_probe` 日志：`account_id`、`platform`、`model`、`upstream_model`、`kinds`、`classes`、`scopes`、`paused_for_ms`、`result`、`latency_ms`、`cleared`，失败带 `reason`，还有下一次时带 `next_at`。

### 对上游的改动（都带 `GATEX-HOOK`，已登记在 `gatex_tripwire_test.go`）

- `service/gatex_pause_probe.go`（GateX 自有文件）：四个清除方法（过载、临时不可调度、兜底 429、模型限制），各自重读账号、原值没变才写，并通知调度器；另有兜底 429 的记录钩子 `SetGatexFallback429Note`。
- `service/ratelimit_service.go`：`apply429FallbackRateLimit` 写完冷却后调一次记录钩子（区分「兜底冷却」和「上游给的窗口」）。

### 探测流量不算用户流量

- `RunTestBackground` 不写 `usage_logs`、不写 `ops_error_logs`，也不计费（集成测试和本地端到端都核对过：两张表里没有探测的行）。所以不进调用明细的用户统计、SLA 和错误分布。
- 它失败时打一条 `account_test.failed` 警告日志，会进系统日志，不进错误分布。
- 探测会向上游发一个真实的小请求，由供应商计费；每个暂停中的账号最多每 30 秒一次。

### 已知缺口和决定

- Grok 不探测：Grok 的测试失败时自己会写一段临时不可调度，可能比被探测的暂停更长，违反「绝不延长暂停」。
- 探测时上游回 401/403，账号测试会把账号置为 `error`（上游原有行为，接受：探测只是让凭据问题早一点暴露）。OpenAI 探测遇到带重置时间的 429 会写上游窗口（之后按窗口处理、不再探测），同样接受。
- 兜底 429 的默认冷却是 5 秒，30 秒的探测赶不上，只有管理员调长冷却后才有用。Bedrock 同理。
- 兜底 429 靠 Redis 里的记录认出来；记录丢了（Redis 清空）就当成上游窗口不探测，失败即安全。
- 探测状态存在 Redis `gatex:pauseprobe:status:{id}`（24 小时），Provider 列表和详情接口带 `probe` 字段（`last_at`、`last_ok`、`last_reason`、`last_model`、`next_at`）；下一次时间已过期太久（超过一次探测加两次扫描）或暂停已结束时不返回 `next_at`。
- 没有开关，也没有按平台或按账号排除探测的设置。需要时加一个系统设置。

## 2026-12-06 composite 分组上 OpenAI 专属入口缺 model 时回 400

预览实例 e2e（F3、F5、G3）：Key 绑在公共分组（composite）上时，`/v1/embeddings`、`/v1/rerank` 的请求体里没有 model 或者不是 JSON，返回的是 404「… API is not supported for this platform」，不是 handler 的 400。原因是 composite 分组要靠请求体里的 model 解析目标平台；取不到 model 就解析不出平台，入口的平台闸门（`isOpenAIOnlyEndpointGatewayPlatform`）只认 openai，于是直接回 404，请求到不了 handler 的校验。

### 对上游的改动（带 `GATEX-HOOK`，已登记在 `gatex_tripwire_test.go`）

- `routes/gateway.go`：`isOpenAIOnlyEndpointGatewayPlatform` 多一个条件 `middleware.GatexCompositeModelUnreadable(c)`（GateX 自有文件 `server/middleware/gatex_composite_model.go`）。

### 语义

- 只有同时满足下面三条的请求才放给 handler：分组是 composite；平台没有解析出来；请求体已经由合成路由中间件缓存。请求体还必须是这三种之一：空、不是 JSON、没有非空的字符串 `model`。handler 对这三种请求体分别回 400：`Request body is empty`、`Failed to parse request body`、`model is required`。这一步发生在调度、计费和转发之前。
- 其他情况保持原样：composite 分组解析到别的平台（比如 gemini）仍回 404；非 composite、非 openai 的分组仍回 404；成员没有权限的 model 仍由白名单准入回 404 `model_not_found`。
- 判断条件照抄 `OpenAIGatewayHandler.embeddingsLike` 开头的校验；Embeddings 和 Rerank 都走这个函数，所以 `/v1/embeddings`、`/embeddings`、`/v1/rerank` 一起修好。以后再挂到这道闸门后面的入口，它的 handler 必须在做任何别的事之前，对这三种请求体回 400；否则就要改判断条件，不能直接复用。
- 测试：`server/routes/gatex_composite_model_test.go`（走真实的 `RegisterGatewayRoutes`，覆盖 embeddings、rerank 两个入口，以及公共分组加成员授权的情况）和 `server/middleware/gatex_composite_model_test.go`。
- 同一次合并顺带补登了 rerank（f5f1415）加的 GATEX-HOOK 标记。那次提交没有登记，`TestGatexTripwire_HookMarkerTable` 因此失败，`make test-unit` 过不了：
  - `routes/gateway.go` 新增 3 处（文本请求体上限、`/v1/rerank` 路由、合成路由入口归类）。表里写的是 5，实际是 8，加上这次的 1 处，现在登记为 9。
  - `handler/endpoint.go` 1 处、`handler/openai_embeddings.go` 1 处、`service/openai_embeddings.go` 2 处，都是新登记的。

## 2026-12-07 只有 system 时补空 user 消息（供应商开关）

Qwen3.5 及以后的模板拒绝没有 user 的对话（`No user query found in messages`）。供应商上新增开关，默认关，打开后对缺 user 的 Chat Completions 请求补一条空 user。语义、接口和验证见 `docs/gatex/fill-missing-user.md`。

### 对上游的改动（带 `GATEX-HOOK`，已登记在 `gatex_tripwire_test.go`）

- `service/openai_gateway_chat_completions.go`：`forwardAsChatCompletions` 开头调用 `gatexFillMissingUser`（GateX 自有文件 `service/gatex_fill_user.go`）。

### 已知限制

- 只处理 `/v1/chat/completions` 入站；`/v1/responses`、`/v1/messages` 入站的缺 user 请求不处理。
- 只对 openai 平台的供应商提供；国产厂商原生平台（kimi、zhipu、deepseek、minimax）没有这个开关。
- Qwen 模板也会在所有 user 消息都是 `<tool_response>` 包裹的工具结果时报同样的错，这种情况不处理（有 user 消息，开关不生效）。
