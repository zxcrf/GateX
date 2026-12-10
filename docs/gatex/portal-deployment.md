# GateX × AIStack Portal 开发测试与生产部署

> 2026-12-10。配套文档：`portal-configuration.md`（配置分层）、`portal-microfrontend-plan.md`（方案）。

## 目录约定（机器无关）

- `<GATEX_REPO>`：GateX 仓库根目录，包含 `gatex-web/`、`backend/`、`docs/gatex/`。
- `<AISTACK_REPO>`：AIStack 仓库根目录，包含 `frontend/`。
- 文中相对路径都以对应仓库根为基准；**不要假设两台机器上的绝对路径相同**。
- 示例中的域名、端口、仓库名、账号都是占位/示例，使用时替换为真实值。

## 1. 环境概览

| 项 | 开发环境 | 生产环境 |
|---|---|---|
| GateX 前端 | Portal Host Vite dev `:3001` + GateX micro UMD preview `:3012` | 构建后嵌入 Go 二进制 |
| AIStack micro | `vite preview`，端口 3002 | 独立静态产物 `/remotes/aistack` |
| 登录 | 开发自动登录（env 开关） | GateX 签票、AIStack 验票（5.7） |
| 配置 | `.env.local` + `portal.config.json` | `portal.config.json` 本地覆盖 |

## 2. 开发环境搭建

前置：Node ≥ 20、pnpm、npm，PostgreSQL/Redis 或远端后端代理可用。

### 2.1 安装依赖

```bash
cd gatex-web && pnpm install --frozen-lockfile
cd <AISTACK_REPO>/frontend && npm ci
```

### 2.2 配置

```bash
cd gatex-web
cp .env.example .env.local
```

编辑 `.env.local`（示例值）：

```bash
VITE_DEV_PROXY_TARGET=https://aistack.token-go.click/gatex
VITE_AISTACK_PROXY_TARGET=https://aistack.token-go.click
VITE_DEV_PORT=3001
VITE_GATEX_MICRO_PREVIEW_PORT=3012

AISTACK_DEV_AUTO_LOGIN=1
AISTACK_DEV_ACCOUNT=<开发账号>
AISTACK_DEV_PASSWORD=<开发密码>
```

### 2.3 启动

终端一：AIStack micro 预览（qiankun 需要 UMD）：

```bash
cd <AISTACK_REPO>/frontend
npm run build:micro
npx vite preview --config vite.micro.config.ts --port 3002
```

终端二：GateX Portal + GateX micro：

```bash
cd gatex-web
pnpm dev
```

`pnpm dev` 一次启动三项流程：构建 GateX micro UMD → `vite preview` 提供 micro 产物（默认 `:3012`）→ 启动 Portal Host Vite dev（默认 `:3001`）。浏览器只访问 Host。

常用脚本：

```bash
pnpm build:micro-gatex   # 只重新构建 GateX micro UMD 到 micro-gatex-dist/
pnpm dev:micro-gatex     # 只启动已有产物的 micro preview
```

需要独立启动 micro preview 时，先执行 `pnpm build:micro-gatex`，再执行 `pnpm dev:micro-gatex`；端口由 `VITE_GATEX_MICRO_PREVIEW_PORT` 配置（默认 3012）。micro preview 无 HMR，改代码后需重新构建并刷新浏览器。

访问：

```text
http://localhost:3001/portal/                → Portal landing（跳 GateX 仪表盘）
http://localhost:3001/portal/gatex/keys      → GateX API 密钥
http://localhost:3001/portal/aistack/admin/gpu-instances → AIStack GPU 实例
```

### 2.4 开发登录联调

GateX 与 AIStack 是两套独立认证体系，开发环境分别打通：

```text
GateX 子应用
  → 浏览器手动登录 GateX 一次
  → 会话写入 localStorage（gatex:session、auth_token 等）
  → Portal session.restore() 恢复

AIStack 子应用
  → 首次打开 /portal/aistack/*
  → GateX Vite 开发中间件自动登录
  → POST /token/api/v1/auth/login
  → 转发 HttpOnly Cookie 到 3001 同源
  → AIStack SessionBootstrap 用 Cookie 拉取 users/me
```

AIStack micro 代码运行在 Portal 的 3001 页面里，集成 API 请求走：

```text
http://localhost:3001/portal/aistack/api/v1/...
  ↓ GateX Vite proxy（routePrefix → /token）
AIStack 后端 /token/api/v1/...
```

Cookie 设置在 3001，不需要把 3002 的登录状态复制过来。

自动登录由 `<GATEX_REPO>/gatex-web/src/micro/devAutoLogin.ts` 实现，依赖：

```env
AISTACK_DEV_AUTO_LOGIN=1
AISTACK_DEV_ACCOUNT=<AIStack 开发账号>
AISTACK_DEV_PASSWORD=<AIStack 开发密码>
```

逻辑：拦截配置 Portal context 下的页面 GET（兼容旧 `/app/*`），自动登录 AIStack 并转发 Set-Cookie；micro 资源与 API 不触发。

GateX 目前没有自动登录中间件，开发时需手动登录一次。

验证方式（浏览器 Network）：

```text
POST /portal/aistack/api/v1/auth/login      200
GET  /portal/aistack/api/v1/users/me        200
GET  /portal/aistack/api/v1/config/public   200
GET  /portal/aistack/api/v1/inbox/messages  200
```

## 3. 开发环境测试清单

### 3.1 自动化测试

```bash
# GateX
cd gatex-web
pnpm run check:i18n
pnpm run typecheck
pnpm run lint:check
pnpm run test:run

# AIStack
cd <AISTACK_REPO>/frontend
npm run test:run -- src/micro/routes.test.tsx src/micro/navigation.test.tsx src/micro/next-link.test.tsx src/micro.test.tsx
npm run check:architecture
npm run build:micro
npm run build
```

### 3.2 浏览器验收清单

| 项 | 期望 |
|---|---|
| Portal 只有一个菜单 | 无 GateX/AIStack 双菜单 |
| Portal landing `http://localhost:3001/portal/` | 跳转 `/portal/gatex/dashboard`，菜单正常 |
| GateX 集成页 | 头部标题/描述正确，页面对应菜单高亮 |
| AIStack 四模块 | 推理服务、GPU、Benchmark、资源均可进入并显示数据 |
| AIStack 深链接 | `/portal/aistack/admin/gpu-instances` 直接访问不跳根 `/login` |
| 自动登录 | 首次进入 AIStack 页面不再出现登录跳转 |
| 页面刷新 | Portal/子应用深链接刷新可用 |
| 布局 | 侧栏与内容不重叠，micro 容器高度铺满 |
| 提示 | 头部 ⓘ tooltip 不超出屏幕，箭头方向正确 |
| favicon | 标签页显示图标，站点标题正确 |

## 4. 生产部署架构

```text
浏览器
  ↓ HTTPS
网关（Caddy / Ingress）
  ├─ /、/app/*        → GateX Go：Portal（不论 GATEX_CONTEXT_PATH，固定在站点根下）
  ├─ /gatex/*         → GateX Go：GateX
  ├─ /api/*           → GateX Go：GateX API
  ├─ /token/api/*     → AIStack Go：AIStack API
  ├─ /remotes/aistack/* → AIStack micro 静态产物
  └─ /v1/*            → GateX Go：LLM 网关 API
```

要点：

- Portal 与 GateX 构建在同一份 `gatex-web` 产物，嵌入 Go 二进制。
- AIStack micro 静态产物独立发布，**不复制进 GateX 镜像**。
- 同一域名、同一公网端口，无新增 Portal 服务。

## 5. 生产部署步骤

### 5.1 构建 GateX + Portal

```bash
cd gatex-web
pnpm install --frozen-lockfile
pnpm run build
```

产物：

```text
backend/internal/web/gatexdist/
├── index.html
├── portal/index.html
├── portal.config.json
└── assets/
```

### 5.2 构建 Go 后端（嵌入前端）

```bash
cd backend
go build -tags embed -o bin/server ./cmd/server
```

### 5.3 构建 AIStack

```bash
cd <AISTACK_REPO>/frontend
npm ci
npm run build:micro     # micro-dist/
npm run build           # Next standalone
```

将 `micro-dist/` 发布到：

```text
/remotes/aistack/
├── micro.html
├── aistack-micro.js
└── token-ops-frontend.css
```

可通过：

- Caddy 静态目录
- AIStack 现有服务托管
- 对象存储/CDN 并映射同域路径

### 5.4 运行时配置覆盖

生产修改 `portal.config.json`：

```text
backend/data/public/portal.config.json
```

加载优先级：本地覆盖 > 内嵌文件。

派生前缀模式下（设置了 `PORTAL_CONTEXT_PATH`/`AISTACK_CONTEXT_PATH`）写覆盖必须同时满足两点，否则深链接会退回 GateX 独立页或空白页：覆盖文件里要含与 env 一致的 `portal.contextPath` 与派生后的 `routePrefix/apiPrefix`；且必须设置对应的 env（前缀真源是 env，本地覆盖只做微调）。

必须保证与网关一致：

- `apps.gatex.prodEntry` = `/gatex/`
- `apps.aistack.prodEntry` = `/remotes/aistack/micro.html`
- `apps.aistack.apiPrefix` = `/token/api`
- `apps.aistack.basePath` = `/token`

### 5.5 环境变量（生产）

```bash
AISTACK_DEV_AUTO_LOGIN=0       # 必须关闭
GATEX_CONTEXT_PATH=/gatex      # GateX 独立站前缀，与网关一致
PORTAL_CONTEXT_PATH=/portal    # Portal 基座前缀（设置后启用派生前缀，可省略保持旧 /app）
AISTACK_CONTEXT_PATH=/aistack  # AIStack 应用段前缀（同上）
TOKEN_OPS_API_BASE_URL=...     # AIStack 后端（按部署）
```

派生结果（Go 生成 portal.config.json，前端零改动）：

```text
/portal/gatex       GateX 集成路由
/portal/gatex/api   GateX 集成 API
/portal/aistack     AIStack 集成路由
/portal/aistack/api AIStack 集成 API（不含 /token，网关回写 /token）
```

- 只设置其中任意一个新变量即启用派生前缀；都不设置时保持现有 `/app/*` 行为。
- **约束**：三个值必须互不相同且互不嵌套，建议使用平级独立段（`/portal`、`/gatex`、`/aistack`）。
- `backend/data/public/portal.config.json` 本地覆盖仍最高优先。
- 生产禁止设置 `AISTACK_DEV_ACCOUNT / AISTACK_DEV_PASSWORD`。

### 5.6 网关路由示例（Caddy）

```caddyfile
example.com {
    reverse_proxy /          backend_gatex:8080
    reverse_proxy /app       backend_gatex:8080
    reverse_proxy /app/*     backend_gatex:8080
    reverse_proxy /gatex/*   backend_gatex:8080
    reverse_proxy /portal/*  backend_gatex:8080    # 派生前缀模式：Portal 页面与资源
    reverse_proxy /api/*     backend_gatex:8080
    reverse_proxy /v1/*      backend_gatex:8080

    # 派生前缀模式：集成 API 回写各自后端
    handle /portal/gatex/api/* {
        uri strip_prefix /portal/gatex     # /api/v1/* → GateX 根 API
        reverse_proxy backend_gatex:8080
    }
    handle /portal/aistack/api/* {
        uri strip_prefix /portal/aistack
        uri prepend /token                 # /token/api/v1/* → AIStack
        reverse_proxy backend_aistack:8080
    }

    reverse_proxy /token/api/*  backend_aistack:8080
    handle /remotes/aistack/* {
        root * /srv/remotes/aistack
        file_server
    }
}
```

### 5.7 单点登录（GateX 签票，AIStack 验票）

Portal 打开 AIStack 页面时，向 GateX 换一张当前团队的票（RS256 JWT，默认 5 分钟），AIStack 每个请求以 `Authorization: Bearer` 带上；AIStack 用 GateX 公开的 JWKS 验签，按票自动建或关联用户，并同步平台管理员身份。两边不共用数据库。切换团队会整页重载，之后换到的是新团队的票。目前只给 GateX 平台管理员签票。

**GateX**（环境变量，或 config.yaml 的 `gatex.sso.*`）：

```bash
GATEX_SSO_ENABLED=true
GATEX_SSO_ISSUER=https://example.com/gatex/api/v1/gatex/sso   # 必须以 /api/v1/gatex/sso 结尾；AIStack 后端要能访问
GATEX_SSO_SIGNING_KEY="$(cat gatex-sso.pem)"                  # RSA ≥2048 位，PKCS#1 或 PKCS#8；所有副本同一把
# GATEX_SSO_AUDIENCE=aistack   GATEX_SSO_TICKET_TTL=5m         # 默认值
```

生成私钥：`openssl genrsa -out gatex-sso.pem 2048`，放进 k8s Secret 或部署机的 env 文件，不进仓库。开关打开但配置不对时 GateX 启动失败。

自检：

```bash
curl -s https://example.com/gatex/api/v1/gatex/sso/.well-known/openid-configuration   # issuer 与上面一致
curl -s https://example.com/gatex/api/v1/gatex/sso/jwks                               # 一把 RS256 公钥
```

**AIStack**：配置 `sso.federation.enabled: true`，然后由 AIStack 平台管理员登记身份源（`POST /token/api/v1/admin/identity-providers`）：

```json
{
  "slug": "gatex", "name": "GateX",
  "issuer": "https://example.com/gatex/api/v1/gatex/sso",
  "client_id": "aistack",
  "client_secret": "unused-bearer-only",
  "scopes": ["openid"],
  "claim_mappings": { "email": "/email", "email_verified": "/email_verified", "name": "/name", "system_role": "/role" },
  "enabled": true, "show_login_button": false,
  "user_provisioning": "auto_create", "account_linking": "verified_email",
  "team_mode": "root"
}
```

- `client_id` 必须等于 GateX 的 `GATEX_SSO_AUDIENCE`。`client_secret` 只在网页跳转登录时用到，这里只验 Bearer 票，填占位值即可。
- `system_role: /role`：票里 `role` 为 `platform_admin` 的用户是 AIStack 平台管理员，其他值都是普通用户；每次验票都同步，GateX 撤销管理员后，下一张票即降级。
- `account_linking: verified_email`：已有同邮箱的 AIStack 账号会直接关联，没有就自动建。
- 要按 GateX 团队建 AIStack 团队时，把 `team_mode` 改为 `claim`，`team_claim_mappings` 填 `{"id": "/team/id", "code": "/team/code", "name": "/team/name"}`，并按 AIStack 的要求设 `auto_create_team` 与 `team_owner_user_id`。
- 生产环境 AIStack 只接受 https 的 issuer。

GateX 未开 `gatex.sso` 时取票接口返回 404，Portal 给 AIStack 空票，AIStack 沿用自己的登录（开发环境的自动登录就是这样工作的）。

### 5.8 用配置让 GateX 替换 AIStack 的内置网关

AIStack master 已有两个开关，不改代码即可关掉网关侧；GateX 新增一个开关读 GPUStack 部署。

| 哪边 | 配置 | 作用 |
|---|---|---|
| AIStack | `himeter.enabled: false`（运行时以「系统设置 → 网关」为准） | 不再连内置网关（Sub2API），不建网关账号、不同步用量 |
| AIStack | 「系统设置 → 通用 → 产品模式」选 **GPU**（`system.system_mode=gpu`） | 只显示 GPUStack 页面，Token、Key、用量等网关页面隐藏 |
| AIStack | `sso.federation.enabled: true` + 登记 GateX 身份源（见 5.7） | 用户与平台管理员以 GateX 为准 |
| GateX | `GATEX_SSO_*`（见 5.7） | 签票；下面读 AIStack 也用它 |
| GateX | `GATEX_AISTACK_BASE_URL=http://aistack:8080/token` | GateX 后端访问 AIStack 的地址（内网直连）：带上 AIStack `external_url` 的路径前缀（一般是 `/token`），不带 `/api/v1`；空即关闭 |
| GateX | `GATEX_AISTACK_TIMEOUT=15s` | 可选，1s–2m |

开了以后，GateX「模型供应商 → 私有化部署」新建时表单顶部出现「GPUStack 接入 / GPUStack 部署」，只列就绪部署。选中后模型名与调用名自动填好，Base URL 与 API Key 由 GateX 后端向 AIStack 读取（`POST /api/v1/gpustack/models/{id}/call-target`），不经过浏览器。GateX 每次调用 AIStack 都带当前管理员的票，AIStack 按本人鉴权并记审计。

注意：

- 供应商建好后，地址与密钥存在 GateX；GPUStack 网关密钥轮换后要在 GateX 里编辑该供应商（自动同步未做）。
- AIStack 原来「模型发布到内置网关」的流程在关掉 `himeter` 后不再可用，改在 GateX 新建供应商并发布到模型目录。

自检（在 GateX 容器里）：`curl -s http://aistack:8080/token/api/v1/config/public` 返回 200（即 `GATEX_AISTACK_BASE_URL` + `/api/v1/config/public`）。

### 5.9 上线验证

```bash
curl -sS -o /dev/null -w '%{http_code}\n' https://example.com/              # 200
curl -sS -o /dev/null -w '%{http_code}\n' https://example.com/gatex/        # 200
curl -sS -o /dev/null -w '%{http_code}\n' https://example.com/remotes/aistack/micro.html
curl -sS -o /dev/null -w '%{http_code}\n' https://example.com/token/api/v1/config/public
curl -sS -o /dev/null -w '%{http_code}\n' https://example.com/portal.config.json
```

浏览器验收：

- 登录后进入 GateX 与 AIStack 菜单
- AIStack 匿名访问不再跳根 `/login`
- 子应用故障时 Portal 显示局部错误，不白屏

## 6. 回滚

| 场景 | 操作 |
|---|---|
| 配置改错 | 恢复 `backend/data/public/portal.config.json` |
| AIStack 升级异常 | 回退 `/remotes/aistack/*` 到上一版本 |
| GateX/Portal 异常 | 回退 Go 镜像（旧版本已内嵌旧前端） |

## 7. 生产待办

- AIStack micro bundle 体积大，上线前需分包优化。
- Portal 内部路由前缀 `/app/*` 为代码契约，动态变更需后续支持。
