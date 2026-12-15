// Mirrors frontend/src/api/url.ts (getAPIBaseURL only); needed by the verbatim tokenRefresh.ts.
// Under the app's context path (BASE_URL, e.g. /gatex/): the server answers <context path>/api/... as /api/...,
// so a reverse proxy only has to forward the context path (and /v1 for the LLM API).
const DEFAULT_API_BASE_URL = `${import.meta.env.BASE_URL}api/v1`

function normalizeAPIBaseURL(value: unknown): string {
  const raw = String(value || DEFAULT_API_BASE_URL).trim() || DEFAULT_API_BASE_URL
  const withoutTrailingSlash = raw.replace(/\/+$/, '')
  if (/^[a-z][a-z\d+.-]*:\/\//i.test(withoutTrailingSlash) || withoutTrailingSlash.startsWith('//')) {
    return withoutTrailingSlash
  }
  return withoutTrailingSlash.startsWith('/') ? withoutTrailingSlash : `/${withoutTrailingSlash}`
}

const initialAPIBaseURL = { value: normalizeAPIBaseURL(import.meta.env.VITE_API_BASE_URL) }
let currentAPIBaseURL = initialAPIBaseURL

export function getAPIBaseURL(): string {
  return currentAPIBaseURL.value
}

/** Set the module-local base and return a cleanup that cannot undo a newer setting. */
export function setAPIBaseURL(value: string): () => void {
  const previous = currentAPIBaseURL
  const next = { value: normalizeAPIBaseURL(value) }
  currentAPIBaseURL = next
  return () => {
    if (currentAPIBaseURL === next) currentAPIBaseURL = previous
  }
}
