/**
 * 安全审计页自己的两个小工具：格式化 JSON 与下载 .json。
 *
 * 不复用 `views/usage/payload.ts` 的 `formatJson` 与 `views/usage/usageExport.ts` 的 `downloadText`：
 * 那是调用明细域的展示约定（保留字面量、CSV 导出参数、部分文件命名），审计页只需要「缩进 + 存成文件」，
 * 跨视图 import 会把两个功能域的演进绑在一起。
 */

/**
 * 超过这个长度就不再重新缩进。存下来的报文可能有 20 MB，在浏览器里 parse 一遍再 stringify 会卡住页面；
 * 原样展示仍然是完整内容，复制与下载也不受影响。
 */
const FORMAT_LIMIT = 1024 * 1024

/** 缩进两格的 JSON 文本。不是 JSON（或太长）就原样返回：调用方拿到的永远是可展示的字符串。 */
export function formatJson(text: string): string {
  const trimmed = text.trim()
  if (!trimmed || trimmed.length > FORMAT_LIMIT) return trimmed
  try {
    return JSON.stringify(JSON.parse(trimmed), null, 2)
  } catch {
    return trimmed
  }
}

/** 把文本存成 .json 下载：Blob + objectURL，不依赖任何库，也不经过网络。 */
export function downloadJson(filename: string, text: string): void {
  const url = URL.createObjectURL(new Blob([text], { type: 'application/json;charset=utf-8' }))
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}
