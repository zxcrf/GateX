# 新建密钥时手工填写密钥值（存量 Key 迁移）

> 日期：2026-12-07。状态：已实现。

## 1. 需求

把存量 API Key 迁到 GateX 时，「新建密钥」只能填名称，密钥值由系统生成，调用方只能换 Key。要求新建时可以手工填写密钥值，迁过来后调用方什么都不用改。

## 2. 评审结论

### 2.1 现状

| 项 | 情况 |
|---|---|
| 上游接口 | `POST /api/v1/keys` 本来就收 `custom_key`（`APIKeyService.Create`），GateX 新前端没有暴露这个字段 |
| 上游规则 | 至少 16 位；只能是英文字母、数字、`_`、`-`；全局唯一，重复时返回 409 `API_KEY_EXISTS`；每个用户每小时最多 20 次「值已被占用」，超出返回 429 `API_KEY_RATE_LIMITED` |
| 审计 | 上游审计日志已把 `custom_key` 当敏感字段脱敏 |
| 批量导入 | 平台管理员另有 `POST /api/v1/gatex/admin/members/:id/keys` 和 `gatex-import-aistack`（见 `aistack-import.md`），本次不动 |

### 2.2 决定

1. **可选，不强制。** 新建密钥增加「密钥：自动生成 / 手动填写」，默认自动生成。需求原话是「key 也是手工填写的」，这里理解为「可以手工填写」：强制手填会让普通新建变麻烦，还会诱导用户填弱 Key。
2. **只在新建时提供。** 密钥值创建后不能改（上游的更新接口也不支持），编辑抽屉里不出现这个选项。
3. **不加后端接口。** 前端直接用上游的 `custom_key`，规则以后端为准，前端按同样的规则预先检查，错误显示在输入框下方，不弹提示。
4. **首尾空白自动去掉**（粘贴来的值常带换行）；中间有空格、点号、中文等非法字符时直接报错，不偷偷删掉，保证存下来的就是调用方正在用的那个值。

### 2.3 发现并已修复的问题

上游的 `ValidateCustomKey` 只检查最短长度，不检查最长长度。但：

- `api_keys.key` 列最长 128 位（ent schema `MaxLen(128)`）；
- 网关鉴权直接拒绝超过 128 字节的凭证（`service.MaxAPIKeyCredentialBytes`）。

所以原来提交 129 位以上的自定义 Key 时，写库报 `ent: validator failed for field "APIKey.key"`，接口返回 **500**。即使能存进去，网关也不会接受。现在 `ValidateCustomKey` 在查重和计数之前就返回 400 `API_KEY_TOO_LONG`；GateX 导入接口的 `MaxImportKeyLen` 改为引用同一个常量，两边上限一致。

### 2.4 接受的风险（不改，需要知道）

- **能探测某个值是否已存在。** `API_KEY_EXISTS` 等于告诉提交者「这个值是某人的有效 Key」。上游就是这样设计的，靠每用户每小时 20 次的失败限流兜底（一个人有几个团队身份，就有几份计数）。系统随机生成的 Key 不可能被猜中；但迁进来的如果是短的或有规律的弱 Key，被猜中的风险会变大。**迁移前确认原 Key 是随机生成的；弱 Key 应借这次迁移换成新的。**
- **新旧两边同时有效的那段时间，泄露面翻倍。** 调用方切到 GateX 后，应尽快在旧系统停用原 Key。
- **前缀不受限。** 手填的值可以不带 `sk-`，也可以以 `admin-`、`adm_sc_` 开头。用户 Key 只在 `api_keys` 表里查，不会被当作管理员密钥认证，不会因此提权。
- **列表脱敏不受影响。** 「我的密钥」只显示末四位；「团队密钥」对 16 位的短 Key 只显示前缀（`teamsvc` 既有规则）。

## 3. 改动

| 位置 | 内容 |
|---|---|
| `backend/internal/service/api_key_service.go` | `ValidateCustomKey` 增加 128 位上限，新增错误 `API_KEY_TOO_LONG` |
| `backend/internal/gatex/teamsvc/key_import.go` | `MaxImportKeyLen = service.MaxAPIKeyCredentialBytes` |
| `gatex-web/src/views/keys/KeyFormDrawer.vue` | 新建时的「密钥：自动生成 / 手动填写」单选和输入框；切到手动时自动聚焦；前端预检；服务端拒绝时把错误显示在输入框下方 |
| `gatex-web/src/views/keys/keyPayload.ts` | `key_mode` / `custom_key` 表单字段、`customKeyProblem` 校验、`createPayload` 只在手动模式下带去掉首尾空白的 `custom_key` |
| `gatex-web/src/i18n/zh-CN.ts` | 表单文案；`API_KEY_EXISTS` / `TOO_SHORT` / `TOO_LONG` / `INVALID_CHARS` / `RATE_LIMITED` 的中文错误 |
| `gatex-web/src/api/mock/userData.ts` | mock 后端支持 `custom_key`，规则和错误码与上游一致 |

## 4. 测试

| 层 | 用例 |
|---|---|
| 后端单测 | `TestValidateCustomKeyBounds`：16 位和 128 位通过，15 位、129 位、空格、点号、换行、非 ASCII、`=` 被拒；`TestAPIKeyServiceCreate_RejectsOverlongCustomKey`：超长不落库 |
| 后端集成（真实 PostgreSQL） | `TestMemberCreatesKeyWithOwnValue`：成员经上游 `POST /api/v1/keys` 用自定义值建 Key，原样落库，网关鉴权用的 `GetByKey` 能查到；同团队另一个成员用同一个值返回 409；128 位落库，129 位返回 400 `API_KEY_TOO_LONG` 且不落库；过短和非法字符分别返回对应错误码。**去掉本次的上限修复后，这个用例得到 500**，能拦住回归 |
| 前端单测 | `keyPayload.spec.ts`：只在手动模式下发送 `custom_key` 并去掉首尾空白；校验规则与上游一致；编辑表单和更新请求不带密钥值 |
| 前端组件 | `KeysView.spec.ts`「create with a typed-in key」：成功创建且一次性弹窗显示的就是填写的值；空、空白、非法字符、过短、过长都在前端拦下，不发请求，128 位通过；重复值的错误显示在输入框下（没有 toast），表单保留，改值后错误消失；切回自动生成不带 `custom_key`；编辑抽屉没有密钥选项；填了值再关闭会先确认 |

## 5. 使用

成员登录并选择团队 → 「密钥」→「新建密钥」→ 密钥选「手动填写」→ 粘贴原来的 Key → 选分组 → 保存。弹窗里显示的就是这个值，调用方不用做任何修改。

批量迁移仍建议平台管理员用 `gatex-import-aistack`。
