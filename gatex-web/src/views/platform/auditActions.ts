/**
 * Chinese names of audit actions. An action is either set by a handler (`auth.login`,
 * `gatex.usage_records.body.read`) or derived by upstream's audit middleware from the method and the route
 * template (middleware/audit_log.go deriveAuditAction): the path below /api/v1 without parameters, dots for
 * slashes, `-` as `_`, then create / update / delete / read for POST / PUT|PATCH / DELETE / GET.
 * So POST /api/v1/gatex/team/teams/:id/members is `gatex.team.teams.members.create`.
 *
 * The GateX entries follow the route table in backend/internal/gatex/httpapi/api.go. An action that is not
 * listed is shown as its raw string; nothing is guessed.
 */
const ACTIONS: Record<string, string> = {
  // set by handlers
  'gatex.usage_records.body.read': '查看调用的请求内容',
  'gatex.canonicalize_tool_args.update': '修改对话重排配置',
  'auth.login': '登录',
  'auth.register': '注册',
  'auth.token.refresh': '刷新登录凭证',
  'auth.session_binding.mismatch': '会话绑定不一致',
  'auth.step_up.verify': '二次验证',
  'admin.audit_log.clear': '清空审计日志',

  // GateX sign-in (/gatex/auth)
  'gatex.auth.login.create': 'AIStack 登录',
  'gatex.auth.select_team.create': '进入团队',
  'gatex.auth.logout.create': 'AIStack 退出登录',
  'gatex.auth.change_password.create': '修改密码',
  'gatex.auth.me.update': '修改个人资料',

  // GateX team administration (/gatex/team)
  'gatex.team.teams.create': '新建团队',
  'gatex.team.teams.update': '修改团队（名称或状态）',
  'gatex.team.teams.move.create': '移动团队',
  'gatex.team.teams.delete': '删除团队',
  'gatex.team.teams.members.create': '添加成员',
  'gatex.team.teams.groups.update': '设置团队可用分组',
  'gatex.team.members.update': '修改成员（角色或状态）',
  'gatex.team.members.delete': '移除成员',
  'gatex.team.members.force_logout.create': '强制成员下线',
  'gatex.team.members.balance.create': '调拨或收回余额',
  'gatex.team.members.limits.update': '修改成员限额',
  'gatex.team.keys.update': '启停成员密钥',
  'gatex.team.model_grants.members.create': '授予模型权限',
  'gatex.team.model_grants.members.delete': '撤销模型权限',

  // GateX platform administration (/gatex/admin)
  'gatex.admin.users.create': '新建用户',
  'gatex.admin.users.update': '修改用户状态',
  'gatex.admin.users.delete': '删除用户',
  'gatex.admin.users.reset_password.create': '重置用户密码',
  'gatex.admin.users.force_logout.create': '强制用户下线',
  'gatex.admin.members.mint.create': '发放余额',
  'gatex.admin.members.deduct.create': '扣减余额',
  'gatex.admin.members.contain.create': '隔离成员',
  'gatex.admin.reconcile.create': '执行对账',
  'gatex.admin.pending.drain.create': '重试待同步变更',
  'gatex.admin.rate_policies.create': '新建限流策略',
  'gatex.admin.rate_policies.update': '修改限流策略',
  'gatex.admin.rate_policies.delete': '删除限流策略',
  'gatex.admin.rate_bindings.update': '绑定限流策略',
  'gatex.admin.rate_bindings.delete': '解绑限流策略',
  'gatex.admin.providers.create': '接入模型供应商',
  'gatex.admin.providers.update': '修改模型供应商',
  'gatex.admin.providers.recover.create': '恢复供应商调度',

  // GateX background jobs (/gatex/admin/jobs)
  'gatex.admin.jobs.items.read': '查看后台作业明细',
  'gatex.admin.jobs.items.retry.create': '重试后台作业',
  'gatex.admin.jobs.items.cancel.create': '取消后台作业',
  'gatex.admin.jobs.schedules.read': '查看定时调度',
  'gatex.admin.jobs.schedules.update': '修改定时调度（节奏、补全策略或启停）',
  'gatex.admin.jobs.schedules.trigger.create': '立即触发调度',
  'gatex.admin.jobs.schedules.backfill.create': '区间回填调度',
  'gatex.admin.jobs.schedules.retry_blocked.create': '解除调度卡停并重投死信',
  'gatex.admin.jobs.queues.read': '查看作业队列',
  'gatex.admin.jobs.queues.pause.create': '暂停作业队列',
  'gatex.admin.jobs.queues.resume.create': '恢复作业队列',

  // upstream administration the GateX pages and the console use most
  'admin.announcements.create': '新建公告',
  'admin.announcements.update': '修改公告',
  'admin.announcements.delete': '删除公告',
  'admin.accounts.create': '新建上游账号',
  'admin.accounts.update': '修改上游账号',
  'admin.accounts.delete': '删除上游账号',
  'admin.groups.create': '新建分组',
  'admin.groups.update': '修改分组',
  'admin.groups.delete': '删除分组',
  'admin.settings.update': '修改系统设置',
  'admin.compliance.accept.create': '确认合规声明',
  'admin.users.update': '修改上游用户',
  'admin.users.delete': '删除上游用户',
  'keys.create': '新建密钥',
  'keys.update': '修改密钥',
  'keys.delete': '删除密钥',
  'announcements.read.create': '公告标为已读'
}

/** The Chinese name of an action, or null when it has none (the caller shows the raw string). */
export const actionLabel = (action: string): string | null => (Object.prototype.hasOwnProperty.call(ACTIONS, action) ? ACTIONS[action] : null)

/** Every named action, for the filter's choices. */
export const KNOWN_ACTIONS: ReadonlyArray<{ value: string; label: string }> = Object.entries(ACTIONS).map(([value, label]) => ({ value, label }))
