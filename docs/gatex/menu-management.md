# GateX Portal 菜单管理

Portal 侧栏与 AIStack 页面的菜单由数据库提供，平台管理员可在后台维护。本文档覆盖表结构、初始化迁移、字段规则、接口与管理页面。

## 1. 数据来源

- 菜单保存在 `portal_menu_items`，运行时**不再读取** `backend/internal/gatex/httpapi/portal_menu.json`（该 JSON 仅作为迁移种子来源）。
- `GET /api/v1/gatex/team/menu` 按当前会话角色返回可见菜单；前端侧栏和 AIStack 页面标题均取自它。
- 菜单只决定“显示什么”，**不是权限控制**；每个页面的业务接口各自校验权限。

## 2. 表结构

```sql
portal_menu_items(
  id          BIGSERIAL PRIMARY KEY,
  parent_id   BIGINT NULL REFERENCES portal_menu_items(id) ON DELETE RESTRICT,  -- NULL=一级分组
  key         VARCHAR(64) NOT NULL UNIQUE,                                      -- 稳定标识
  labels      JSONB NOT NULL DEFAULT '{}',        -- {"zh-CN":"仪表盘","en":"Dashboard"}
  icon        VARCHAR(64) NOT NULL,
  description TEXT NOT NULL DEFAULT '',           -- 顶栏 ⓘ / 侧栏分组 tooltip 简介
  app         VARCHAR(16) NOT NULL DEFAULT '',    -- ''|gatex|aistack
  path        TEXT NULL,                          -- 应用内路径，如 /platform/settings
  roles       JSONB NOT NULL DEFAULT '[]',        -- platform_admin / team_admin / team_member
  path_for    JSONB NOT NULL DEFAULT '{}',        -- 按角色覆盖 path
  active_for  JSONB NOT NULL DEFAULT '[]',        -- 高亮前缀
  capability  VARCHAR(64) NOT NULL DEFAULT '',    -- AIStack 能力开关
  sort_order  INTEGER NOT NULL DEFAULT 0,
  enabled     BOOLEAN NOT NULL DEFAULT TRUE,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
)
```

- 只有两层：根节点是分组（`parent_id IS NULL`、`app=''`、`path=NULL`），子节点是页面（必须指定 `app` 和 `path`）。
- 部署前缀（`/app/gatex`、`/portal/gatex` 等）**不写入表**，由后端按运行配置拼接。

## 3. 初始化迁移

菜单表与内置菜单由一个幂等迁移初始化：

| 迁移 | 作用 |
|---|---|
| `gatex_0034_portal_menu_items.sql` | 建表（含 `description`、无 `label_key`）+ 导入原 `portal_menu.json` 全部菜单（zh-CN/en 名称、描述、图标、角色、排序、`p-portal-menus` 入口） |

初始化完成后：57 个内置菜单均含 `zh-CN` + `en` 名称，55 个含简介。迁移只在缺失时回填，**不会覆盖管理员的修改**。

## 4. 字段规则

| 字段 | 规则 |
|---|---|
| `key` | 小写字母/数字/连字符，全局唯一，创建后尽量不改 |
| `labels` | 必须含非空 `zh-CN`；其他语言可选，缺失时前端回退 `zh-CN` |
| `icon` | 必须是 GateX 的 GxIcon（modo duotone）图标名，管理表单以下拉选择 |
| `description` | 可选，一句简介 |
| `app` | 页面必填：`gatex` 或 `aistack`；分组为空 |
| `path` | 页面必填：以单个 `/` 开头的应用内路径，禁止完整 URL、`//` 或 `/app/*`、`/portal/*` |
| `roles` | 显式数组；`roles=[]` 表示所有角色不可见；`enabled=true` 时必须至少一个角色 |
| `path_for` | 值同样为应用内路径，只允许合法角色作为 key |
| `active_for` | 应用内高亮前缀列表 |
| `capability` | 可选；AIStack 能力关闭时隐藏 |
| `sort_order` | 兄弟节点间排序，数值小在前 |
| `enabled` | 总开关；禁用分组时其所有页面都不返回 |
| `parent_id` | 只能指向一级分组，禁止三层/环（Service 校验） |

## 5. 公开接口

`GET /api/v1/gatex/team/menu`

```json
{
  "role": "team_admin",
  "items": [
    {
      "key": "overview",
      "labels": { "zh-CN": "总览", "en": "Overview" },
      "icon": "home",
      "children": [
        {
          "key": "dashboard",
          "labels": { "zh-CN": "仪表盘", "en": "Dashboard" },
          "icon": "dashboard",
          "description": "网关全局请求与 Token 指标",
          "path": "/app/gatex/team/dashboard",
          "active_for": ["/app/gatex/dashboard", "/app/gatex/team/dashboard", "/app/gatex/platform/dashboard"]
        }
      ]
    }
  ]
}
```

- 已按角色过滤，`labels` 返回全部语言；前端按当前 locale 取用。
- `path`、`active_for` 已按部署前缀拼接完成，前端不再处理。

## 6. 管理接口

路径前缀：`/api/v1/gatex/admin/portal-menus`（仅平台管理员，已有审计/合规中间件）。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/gatex/admin/portal-menus` | 返回完整两级树（含停用项） |
| POST | `/api/v1/gatex/admin/portal-menus` | 新增分组/页面 |
| PUT | `/api/v1/gatex/admin/portal-menus/:id` | 全量更新 |
| DELETE | `/api/v1/gatex/admin/portal-menus/:id` | 删除（有子项的分组返回 409） |

创建页面示例：

```json
{
  "parent_id": 1,
  "key": "managed-page",
  "labels": { "zh-CN": "管理页面", "en": "Managed page" },
  "icon": "appstore",
  "description": "示例页面",
  "app": "gatex",
  "path": "/managed",
  "roles": ["platform_admin"],
  "path_for": { "platform_admin": "/managed-admin" },
  "active_for": ["/managed"],
  "capability": "",
  "sort_order": 10,
  "enabled": true
}
```

响应会包含 `id`、时间戳和 `children`；更新请求体不含这些字段。

## 7. 管理页面

- 入口：**系统 → 菜单管理**（`/platform/portal-menus`），仅平台管理员。
- 功能：
  - 两级树表格：名称、菜单编码、所属应用、路径、可见角色、排序、状态、操作
  - 筛选：文本、所属应用、可见角色、状态
  - 操作列：默认只内联“编辑”，分组行可“在该组新增菜单”，更多操作进 ⋮
  - 新增/编辑表单：多语言名称、描述（textarea）、图标下拉、应用与路径、三角色可见性、角色路径覆盖、高亮路径、能力、排序、启停
  - 状态开关即时调用 `PUT` 更新 `enabled`
- 保存/删除后同时刷新管理树与当前 Portal 菜单。

## 8. 多语言

- 名称只读 `labels`；`label_key` 已移除，前端不再依赖 i18n 键做菜单显示。
- 切换语言时前端用已缓存的原始菜单按 locale 重新计算，不重新请求接口。

## 9. 注意事项

- 删除非空分组会返回 409；先删除或移动子项。
- 恢复出厂初始化数据：重新执行 0034–0038 迁移即可，只回填缺失值，不覆盖管理员改动。
- 菜单与权限解耦：后台配置只影响可见性，接口鉴权仍是最终边界。
