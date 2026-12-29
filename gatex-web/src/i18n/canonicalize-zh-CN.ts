export default {
  title: '对话重排',
  subtitle:
    '对 /v1/chat/completions 请求中的 tools 与历史 tool_calls 参数统一 JSON 键序，使多轮对话的前缀保持一致，提高上游 Prompt Cache 命中率。只改转发给上游的内容，调用日志仍记录原始请求。',
  loadFailed: '读取对话重排配置失败：{message}',
  saved: '对话重排配置已保存',
  saveFailed: '保存对话重排配置失败：{message}',
  modes: {
    off: { label: '关闭', desc: '请求原样转发（默认）。' },
    allowlist: { label: '指定 API Key', desc: '仅对下方列出的 API Key 生效。' },
    all: { label: '全部开启', desc: '对所有 API Key 生效。' }
  },
  allowlistLabel: 'API Key',
  allowlistHint: '输入 Key 名称搜索后点选添加；也可直接输入数字 ID（逗号或空格分隔多个）。仅在「指定 API Key」模式下生效。',
  allowlistPlaceholder: 'Key 名称，或 ID 如 178, 204',
  addIds: '添加 / 搜索',
  searchEmpty: '没有匹配的 API Key',
  searchFailed: '搜索 API Key 失败：{message}',
  searchUser: '用户 {id}',
  removeId: '移除 API Key #{id}',
  emptyAllowlist: '尚未添加 API Key',
  scopedEmptyWarn: '「指定 API Key」模式至少需要一个 API Key ID。',
  invalidIdError: '请输入有效的正整数 API Key ID',
  save: '保存',
  propagationHint: '保存后本实例立即生效，其他实例约 15 秒内生效。'
}
