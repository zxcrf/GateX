# 上游网关账号与 API Key 同步接口规范（内部设计与落地版）

> 状态：已按 v1.2 定稿实现（分支 `feat/external-sync`，同步接口加密、推理链路保持明文不变）。  
> 对外文档：`AIStack上游网关账号同步接口文档.md`（独立交付给上游研发团队，统一品牌为 AIStack，不含内部存储与配置说明）。  
> 适用范围：任意外部上游网关（不仅限于 Higress）向 AIStack/GateX 推送团队、用户及加密 API Key 信息的全量与增量同步。

---

## 1. 概述与架构定位

- **上游网关（唯一写入口）**：面向客户端管理套餐、计费、配额、权限及账号/Key 生命周期；有变更推增量、初始化推全量，均调用 `POST /api/v1/external-sync`；转发推理请求时仍按原有明文 `Bearer <api_key>` / `x-api-key` / `x-goog-api-key` 携带。
- **GateX / AIStack（全放行转发与治理引擎）**：同步成员统一为普通成员 `team_member`；推理热路径零改动；依托自然键原地更新，保住 `api_key_id`、`gatex_user_id`、`team_id` 上绑定的 QoS 队列、VIP 与路由策略。

---

## 2. 接口协议摘要（v1.2）

- **唯一接口**：`POST /api/v1/external-sync`（`delta` / `full` 共用），挂载于根路由（不走 `/api/v1/gatex` 的人工 JWT 鉴权），默认关闭返回 `404 SYNC_DISABLED`。
- **传输协议**：`HTTP / HTTPS` + JSON（Go 后端监听 HTTP，HTTPS 由前置反向代理终结），响应统一带 `Cache-Control: no-store`。
- **鉴权头**：`Authorization: Bearer <sync_token>`（支持每 source 多 Token 数组轮换，`subtle.ConstantTimeCompare` 校验），可选 `X-Request-Id`。
- **限额**：`1 <= len(teams) + len(users) + len(keys) <= 200`，请求体上限 `1 MiB`；按认证来源 `source` 独立限流（`rate_limit_rpm` 默认 `120` RPM，Redis 异常 Fail-Open，超限返回 `429 SYNC_RATE_LIMITED` 与 `Retry-After`）。
- **API Key 加密（§2.3）**：
  - `keys[*].api_key` 在 `upsert` / `disable` / `delete` 下均只收 AES-256-GCM 密文：`enc:v1:<Base64(IV || ciphertext || tag)>`。
  - 32 字节 Base64 密钥（与 `sync_token` 独立，支持新旧密钥数组轮换），12 字节随机 IV，固定 AAD `external-sync:v1`，128 bit tag。
  - 解密失败返回单条 `KEY_DECRYPT_FAILED`，`failed[*].id` 固定为 `"enc:v1:****"`（绝不写完整密文或明文到响应和日志）。
  - 解密后明文校验 `^[A-Za-z0-9_.-]{16,128}$`，以明文执行去重与后续操作。
- **精简响应（方案 B）**：
  - `summary`: `{ total, succeeded, failed }`（`total` 等于顶层 `len(teams)+len(users)+len(keys)`，内嵌 `user`/`team` 不重复计入）。
  - `succeeded`: `{ teams: code[], users: account[], keys: masked[] }`。
  - `failed`: `[{ entity, index, id, error_code, error_message }]`（`index` 为原请求数组 0-based 下标）。
- **HTTP 错误码**：`400 SYNC_INVALID_REQUEST`、`401 SYNC_UNAUTHORIZED`、`404 SYNC_DISABLED`、`413 SYNC_BODY_TOO_LARGE`、`429 SYNC_RATE_LIMITED`、`500 INTERNAL_ERROR`、`503 SERVICE_UNAVAILABLE`。
- **单条明细错误码**：`INVALID_FIELD`、`INVALID_TEAM_CODE`、`BAD_KEY_FORMAT`、`KEY_DECRYPT_FAILED`、`KEY_OWNER_CONFLICT`、`KEY_NOT_FOUND`、`TEAM_NOT_FOUND`、`USER_NOT_FOUND`、`TEAM_DEPTH_EXCEEDED`、`TEAM_DISABLED`、`MEMBER_REMOVED`、`INTERNAL_ERROR`。

---

## 3. 自然键与内部服务复用

| 实体 | 唯一去重键 | 内部实现 |
|---|---|---|
| Team | `code`（`^[a-z][a-z0-9_-]{1,63}$`，≠ `root`） | 不传团队归入 `default_team_id` / `default_team_code`；不存在时调用 `teamsvc.CreateTeam` 自动创建（非公共分组时调 `SetTeamGroups`）；更新调 `RenameTeam` / `MoveTeam` / `SetTeamStatus`；`delete` 调 `DeleteTeam`，有成员/子团队/余额时降级为 `disabled`。 |
| User | `account`（1~128B UTF-8，无空白控制字符，不区分大小写；无 `@` 追加 `@<email_domain>` 默认 `@aistack.com`） | 调 `store.GetUserByEmail` 查重；新用户/新成员调 `teamsvc.CreateMember`（统一 `team_member`）；新成员且 `initial_balance > 0` 时调 `teamsvc.Mint`（有 admin native ID 时带幂等键 `extsync-init-<memberID>`）；`disable` 按团队或全人禁用；`delete` 按 `team_code` 或默认团队移除成员。 |
| API Key | 解密后的 `api_key` 明文（`16~128` 字节 `[A-Za-z0-9_.-]`） | `apiKeys.GetByKey` 查重；不存在时调 `teamsvc.ImportKey`（新成员投影延迟自动重试最多 3 次）、`SetKeyApp`、`SetKeyStatus`；已存在时核验归属（跨人/跨团队报 `KEY_OWNER_CONFLICT`），原地调 `apiKeys.Update`（名称）、`SetKeyApp`、`SetKeyStatus`；`delete` 先清理 `gatex_key_locks` 再调 `apiKeys.Delete` 释放明文。 |

---

## 4. 存储与配置（零改动核心业务表）

- **仅新增 1 张表**：`backend/migrations/gatex_0043_external_sync_logs.sql`（`gatex_external_sync_logs`：`id`, `request_id`, `source`, `mode`, `total`, `succeeded`, `failed`, `errors JSONB`, `elapsed_ms`, `created_at`）。不存明文或完整密文；后台每小时按 `log_retention_days`（默认 `30` 天，`-1` 关闭）分批自动裁剪（`FOR UPDATE SKIP LOCKED` 多节点安全）。
- **配置项（`config.yaml` / `GATEX_EXTERNAL_SYNC_ENABLED=true`）**：

```yaml
gatex:
  external_sync:
    enabled: true
    rate_limit_rpm: 120               # 每 source 每分钟请求上限（默认 120，上限 6000）
    log_retention_days: 30            # 同步日志留存天数（默认 30，-1 关闭自动清理）
    sources:
      - name: "upstream-gw"
        tokens:
          - "sync_<openssl rand -hex 32>"
        encryption_keys:
          - "<base64 of 32 random bytes, newest first for rotation>"
        default_team_id: 2
        # default_team_code: ""
        # default_parent_team_id: 0
        # group_id: 0                 # 留空自动使用公共分组 gatex-public
        email_domain: "aistack.com"
        initial_balance: 100000000    # 默认 1e8，避免 standard 模式下 403 INSUFFICIENT_BALANCE；显式设为 0 可关闭
```

- **Fail-Closed 校验**：`enabled: true` 时若缺 `sources`、`tokens`、`encryption_keys`、或 AES 密钥不是合法 32 字节标准 Base64、或缺默认团队，服务启动直接报错退出。

---

## 5. 实现文件清单

- `backend/migrations/gatex_0043_external_sync_logs.sql`
- `backend/internal/gatex/externalsync/crypto.go`
- `backend/internal/gatex/externalsync/config.go`
- `backend/internal/gatex/externalsync/types.go`
- `backend/internal/gatex/externalsync/logstore.go`
- `backend/internal/gatex/externalsync/service.go`
- `backend/internal/gatex/externalsync/*_test.go`
- `backend/internal/gatex/httpapi/handlers_external_sync.go`
- `backend/internal/gatex/httpapi/handlers_external_sync_test.go`
- `backend/internal/gatex/httpapi/api.go`
- `backend/internal/gatex/module.go`
- `backend/internal/gatex/wire.go`
- `deploy/config.example.yaml`

---

## 6. GateX 侧部署核对

1. **保持 `run_mode: standard`**（不要切 `simple`，否则 `wire.go` 会禁用复合分组导致模型目录无法发布）。
2. 模型目录单价配 `0`（不扣费）配合默认 `initial_balance: 100000000`（新建成员自动划拨），保证永不因余额拦截返回 `403 INSUFFICIENT_BALANCE` 且全部监控指标（请求数、Token、TTFT/TPOT/总耗时、实时并发、QoS、路由、排行）100% 完整。
3. 所有已发布模型可用范围设为 `all`，对同步入库的 Key 全放行。
