# API Key 的 IP 白名单：管理员配置与部署要求

本文说明平台管理员如何给成员的 Key 设 IP 白名单，以及部署时必须满足的条件。来源：[managed-mode-plan.md](managed-mode-plan.md) 第 2.1 节（S1，issue #57）。

## 1. 网关怎么判断

- 白名单和黑名单是 Key 上的两个列表，每项是单个 IP 或 CIDR（IPv4、IPv6 都可以）。规则沿用上游：每一项必须能被解析，否则 400 `INVALID_IP_PATTERN`；上游对条数和单条长度没有另设上限，GateX 也不另设（能解析的单项本身最长几十个字符，请求体另有大小上限）。
- 白名单非空时，只有来源地址在名单内的请求能用这个 Key；在黑名单里的地址一律拒绝。拒绝时网关返回 403 `ACCESS_DENIED`（提示里带网关看到的来源地址）。
- 白名单存在网关的鉴权缓存里。管理员改名单后，接口会立即失效这个 Key 的缓存（本实例和通过 Redis 广播的其他实例），下一个请求就按新名单判断，不用等缓存过期。

## 2. 管理员接口

全部在 `/api/v1/gatex/admin` 下，只有平台管理员能调（团队管理员和普通成员收到 403 或 404，范围外或不存在的 Key、不属于任何成员的 Key 一律 404）。每次调用写审计，动作名如下；审计里的请求体会把 `key` 字段抹成 `***`，日志行记录改了哪些字段以及 IP 列表的前后值，任何地方都不记 Key 的值。

| 接口 | 作用 | 审计动作 |
|---|---|---|
| `POST /admin/members/:id/keys` | 给成员新建 Key。`key` 可选：不填由服务端生成，生成的值只在这次 201 响应的 `key` 字段里返回一次；填了则按导入处理（201 新建，200 表示该成员已有这个值，此时不改动它）。可选字段：`expires_at`（RFC3339，必须在将来）、`ip_whitelist`、`ip_blacklist`、`quota`、`rate_limit_5h`、`rate_limit_1d`、`rate_limit_7d`。 | `gatex.key.create` |
| `PATCH /admin/keys/:id` | 改名称、分组、额度、有效期、IP 白名单和黑名单、三档限额。没传的字段不动；IP 列表传空数组表示清空；`expires_at` 传 `""` 表示永不过期。校验走上游的 Key 更新（IP 格式、数值上限、分组按 Key 主人判断能否绑定）。不改状态（停用和启用仍走 `PATCH /team/keys/:id`），也不改 Key 的值。 | `gatex.key.update` |
| `DELETE /admin/keys/:id` | 删除成员的 Key（上游软删除）。被管理员停用锁住的 Key 也能删：锁只约束 Key 的主人。 | `gatex.key.delete` |

成员在自己的「API 密钥」页照常能看到并复制这些 Key（与现在一致）。

## 3. 部署要求（使用 IP 白名单前必须确认）

网关判断来源地址有两种方式，由 `SECURITY_TRUST_FORWARDED_IP_FOR_API_KEY_ACL`（`security.trust_forwarded_ip_for_api_key_acl`）决定：

- `true`：直接采信请求头里的 `X-Forwarded-For`、`X-Real-IP`、`CF-Connecting-IP`。**调用方自己就能写这些头，伪造一个白名单内的地址即可绕过白名单。** 程序的默认值是 `true`。
- `false`：按 `SERVER_TRUSTED_PROXIES`（`server.trusted_proxies`）的可信代理链取地址：只有直连的对端是可信代理时，才采信它转发的头。

所以使用 IP 白名单时：

1. `SECURITY_TRUST_FORWARDED_IP_FOR_API_KEY_ACL` 必须是 `false`。`deploy/k8s/gatex-k8s.yaml` 默认已经是 `false`；没有走这个模板的部署（自己写的配置文件、docker-compose 等）要显式设置。
2. `SERVER_TRUSTED_PROXIES` 填前置 nginx（或负载均衡）的地址，多个用逗号分隔。客户端直连 Pod 时（模板默认的 NodePort + `externalTrafficPolicy: Local`）保持为空。填错的后果：填得太宽（例如整个网段），网段内的任何机器都能伪造转发头；漏填前置代理，所有请求的来源地址都会变成代理地址，白名单要么全放行要么全拒绝。
3. 前置 nginx 按常规写法转发即可：`proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;` 和 `proxy_set_header X-Real-IP $remote_addr;`。GateX 从 `X-Forwarded-For` 的最右边往左找第一个不是可信代理的地址，客户端自己伪造在左边的部分不会被采用。
4. 上线前验证：从白名单外的机器带 `X-Forwarded-For: <白名单内地址>` 调一次，应得到 403 `ACCESS_DENIED`；从白名单内的机器调用应正常。网关的拒绝提示里会带它看到的来源地址，可以用来核对。

启动自检（`GET /api/v1/gatex/admin/preflight`）在「信任转发头为 `true`，同时库里有设了 IP 白名单的 Key」时给出告警 `forwarded_ip_trusted_with_ip_whitelist`，`count` 是设了白名单的 Key 数。

## 4. 不在本次范围

- 全局或团队级的统一 IP 白名单（只做按 Key 的白名单）。
- 管理后台登录的 IP 限制。
