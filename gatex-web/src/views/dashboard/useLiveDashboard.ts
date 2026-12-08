import { onBeforeUnmount, reactive, watch } from 'vue'
import axios from 'axios'
import { useI18n } from 'vue-i18n'
import { getLiveDashboard, type LiveDashboard } from '@/api/dashboardAdmin'
import { errorMessage } from '@/api/errors'
import { usePolling } from '@/composables/usePolling'
import { loaded } from '@/views/platform/ops/loaded'
import { LIVE_POLL_MS } from './liveMetrics'

const pad = (n: number): string => String(n).padStart(2, '0')
const clock = (d: Date): string => `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`

/**
 * The live block's read: at once, then every LIVE_POLL_MS while the tab is visible (usePolling: a hidden tab asks
 * nothing, a failing server is asked less often). A failed read keeps what is on screen (shown as stale with its
 * time); another model starts from nothing. While `enabled` is false nothing is asked. `latency: false` asks for the
 * in-flight requests alone (`latency=0`: the server skips the finished requests and answers `latency: null`), for a
 * page that only counts what is in flight (the south table's 在途 column). Call it in a component's setup.
 */
export function useLiveDashboard(model: () => string = () => '', enabled: () => boolean = () => true, opts: { latency?: boolean } = {}) {
  const { t } = useI18n()
  const state = reactive(loaded<LiveDashboard>())
  let controller: AbortController | null = null

  async function read(): Promise<boolean> {
    if (!enabled()) return true
    controller?.abort()
    const mine = (controller = new AbortController())
    state.loading = true
    try {
      const data = await getLiveDashboard({ model: model() || undefined, latency: opts.latency }, mine.signal)
      if (mine.signal.aborted) return true
      state.data = data
      state.error = ''
      state.at = clock(new Date())
      return true
    } catch (e) {
      if (mine.signal.aborted || axios.isCancel(e)) return true
      state.error = errorMessage(e, t('house.list.loadFailed'))
      return false
    } finally {
      if (!mine.signal.aborted) state.loading = false
    }
  }

  usePolling(() => read(), LIVE_POLL_MS)
  watch(model, () => {
    state.data = null
    void read()
  })
  watch(enabled, (on) => {
    if (on) void read()
  })
  void read()
  onBeforeUnmount(() => controller?.abort())
  return { state, read }
}
