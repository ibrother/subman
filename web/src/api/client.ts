export interface UserProfile {
  id: number
  email: string
  role: 'user' | 'admin'
  enabled: boolean
  xray_uuid: string
  uuid_reset_at: string | null
  created_at: string
  last_login_at: string | null
  is_seed_admin: boolean
}

export interface UserPublicKey {
  id: number
  user_id: number
  label: string
  public_key: string
  created_at: string
}

export interface TrafficTotals {
  today_uplink_bytes: number
  today_downlink_bytes: number
  month_uplink_bytes: number
  month_downlink_bytes: number
  total_uplink_bytes: number
  total_downlink_bytes: number
}

export interface DailyTrafficPoint {
  date: string
  uplink_bytes: number
  downlink_bytes: number
}

export interface PublicNodeInfo {
  id: number
  name: string
  protocol: string
}

export interface UserAvailableTraffic {
  remaining_bytes: number
  total_bytes: number
  next_reset_at: string
}

export interface MeResponse {
  user: UserProfile
  sub_url: string
  sub_cf_service_token_enabled: boolean
  sub_cf_client_id: string
  sub_cf_client_secret: string
  provider_snippet: string
  public_keys: UserPublicKey[]
  max_public_keys: number
  uuid_reset_cooldown_remaining_sec: number
  traffic_totals: TrafficTotals
  traffic_daily: DailyTrafficPoint[]
  available_traffic?: UserAvailableTraffic | null
  enabled_nodes: PublicNodeInfo[]
  dev_auth_enabled: boolean
  app_version: string
  app_commit: string
  app_go_version?: string
  github_url: string
  _fetchedAtMs?: number
}

export const AUTH_EXPIRED_EVENT = 'subman:auth-expired'

class AuthExpiredError extends Error {
  constructor(message = 'Cloudflare Access 登录会话已过期，请重新验证身份') {
    super(message)
    this.name = 'AuthExpiredError'
  }
}

class ForbiddenError extends Error {
  constructor(message = '无权访问该资源') {
    super(message)
    this.name = 'ForbiddenError'
  }
}

export function isAuthExpiredError(err: unknown): err is AuthExpiredError {
  return err instanceof AuthExpiredError || (err instanceof Error && err.name === 'AuthExpiredError')
}

export function isForbiddenError(err: unknown): err is ForbiddenError {
  return err instanceof ForbiddenError || (err instanceof Error && err.name === 'ForbiddenError')
}

function notifyAuthExpired() {
  if (typeof window !== 'undefined') {
    window.dispatchEvent(new CustomEvent(AUTH_EXPIRED_EVENT))
  }
}

interface EarlyPrefetchEntry {
  url: string
  promise: Promise<Response>
  cleanupTimer?: ReturnType<typeof setTimeout>
}

declare global {
  interface Window {
    __SUBMAN_ME_PREFETCH__?: EarlyPrefetchEntry
  }
}

function consumeEarlyMePrefetch(url: string): Promise<Response> | null {
  if (typeof window === 'undefined') return null
  const entry = window.__SUBMAN_ME_PREFETCH__
  if (!entry) return null
  if (entry.cleanupTimer !== undefined) {
    clearTimeout(entry.cleanupTimer)
  }
  delete window.__SUBMAN_ME_PREFETCH__
  return entry.url === url ? entry.promise : null
}

async function parseResponse<T>(res: Response): Promise<T> {
  // Cloudflare Access redirects expired API calls (302 -> *.cloudflareaccess.com),
  // which becomes an opaque redirect with redirect:'manual'.
  if (res.type === 'opaqueredirect' || res.status === 401) {
    notifyAuthExpired()
    throw new AuthExpiredError()
  }
  const contentType = res.headers.get('content-type') || ''
  const text = await res.text()
  if (res.status < 500 && contentType.includes('text/html') && !contentType.includes('application/json')) {
    notifyAuthExpired()
    throw new AuthExpiredError()
  }
  let data: Record<string, unknown> = {}
  if (text) {
    try {
      data = JSON.parse(text) as Record<string, unknown>
    } catch {
      if (!res.ok) {
        throw new Error(`请求失败 (${res.status})`)
      }
      throw new Error('服务端返回了非预期响应格式')
    }
  }
  if (!res.ok) {
    const msg = (typeof data.error === 'string' && data.error) || `请求失败 (${res.status})`
    if (res.status === 403) {
      throw new ForbiddenError(msg)
    }
    throw new Error(msg)
  }
  return data as T
}

export async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const headers: Record<string, string> = {
    Accept: 'application/json',
  }
  if (init?.body !== undefined) {
    headers['Content-Type'] = 'application/json'
  }
  const res = await fetch(path, {
    credentials: 'same-origin',
    redirect: 'manual',
    ...init,
    headers: {
      ...headers,
      ...(init?.headers ?? {}),
    },
  })
  return parseResponse<T>(res)
}

interface BrowserTimezone {
  offsetMinutes: number
  offsetLabel: string
  iana: string
  displayLabel: string
}

let cachedBrowserTz: BrowserTimezone | null = null

export function getBrowserTimezone(): BrowserTimezone {
  const offsetMinutes = -new Date().getTimezoneOffset()
  if (cachedBrowserTz && cachedBrowserTz.offsetMinutes === offsetMinutes) {
    return cachedBrowserTz
  }
  const sign = offsetMinutes >= 0 ? '+' : '-'
  const abs = Math.abs(offsetMinutes)
  const h = Math.floor(abs / 60)
  const m = abs % 60
  const offsetLabel = m === 0 ? `UTC${sign}${h}` : `UTC${sign}${h}:${String(m).padStart(2, '0')}`
  let iana = ''
  try {
    iana = Intl.DateTimeFormat().resolvedOptions().timeZone || ''
  } catch {
    iana = ''
  }
  const displayLabel = iana && iana !== 'UTC' ? `${iana} · ${offsetLabel}` : offsetLabel
  cachedBrowserTz = { offsetMinutes, offsetLabel, iana, displayLabel }
  return cachedBrowserTz
}

export const api = {
  getMe: async (): Promise<MeResponse> => {
    const url = `/api/me?tz_offset=${getBrowserTimezone().offsetMinutes}`
    const prefetched = consumeEarlyMePrefetch(url)
    const data = prefetched
      ? await parseResponse<MeResponse>(await prefetched)
      : await request<MeResponse>(url)
    return { ...data, _fetchedAtMs: Date.now() }
  },
  resetMyUUID: () =>
    request<{
      xray_uuid: string
      uuid_reset_at: string
      uuid_reset_cooldown_remaining_sec?: number
      sync_warning?: string
    }>('/api/me/uuid/reset', {
      method: 'POST',
    }),
  resetMySubToken: () =>
    request<{ sub_url: string; provider_snippet: string }>('/api/me/sub-token/reset', {
      method: 'POST',
    }),
  addMyKey: (label: string, public_key: string) =>
    request<UserPublicKey>('/api/me/keys', {
      method: 'POST',
      body: JSON.stringify({ label, public_key }),
    }),
  deleteMyKey: (id: number) =>
    request<{ deleted: boolean }>(`/api/me/keys/${id}`, {
      method: 'DELETE',
    }),
}

// Decimal SI network traffic units (1000-based: B, KB, MB, GB, TB) aligned with VPS & telecom billing.
export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0\u00a0B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let idx = Math.max(0, Math.min(Math.floor(Math.log10(bytes) / 3), units.length - 1))
  let val = bytes / Math.pow(1000, idx)
  if (idx > 0 && idx < units.length - 1 && Number(val.toFixed(val >= 100 ? 1 : 2)) >= 1000) {
    idx += 1
    val = bytes / Math.pow(1000, idx)
  }
  if (idx === 0) return `${Math.round(val)}\u00a0B`
  const formatted =
    val >= 100
      ? val.toFixed(1).replace(/\.0$/, '')
      : val.toFixed(2).replace(/\.?0+$/, '')
  return `${formatted}\u00a0${units[idx]}`
}

// Binary IEC memory units (1024-based: B, KiB, MiB, GiB, TiB) for process RAM stats.
export function formatMemoryBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0\u00a0B'
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB']
  const idx = Math.max(0, Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1))
  const val = bytes / Math.pow(1024, idx)
  return `${val >= 100 || idx === 0 ? val.toFixed(0) : val.toFixed(2)}\u00a0${units[idx]}`
}

const zhDateTimeFormatter = new Intl.DateTimeFormat('zh-CN', {
  year: 'numeric',
  month: 'numeric',
  day: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hour12: false,
})

export function formatDateTime(iso: string | null): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return zhDateTimeFormatter.format(d)
}

const ymdFormattersByTZ = new Map<string, Intl.DateTimeFormat>()

function getYMDFormatter(timeZone: string): Intl.DateTimeFormat | null {
  let fmt = ymdFormattersByTZ.get(timeZone)
  if (fmt) return fmt
  try {
    fmt = new Intl.DateTimeFormat('en-US', {
      timeZone,
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
    })
    if (ymdFormattersByTZ.size < 32) {
      ymdFormattersByTZ.set(timeZone, fmt)
    }
    return fmt
  } catch {
    return null
  }
}

export function formatDateYMD(iso: string | null | undefined, timeZone?: string): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  if (timeZone) {
    const fmt = getYMDFormatter(timeZone)
    if (fmt) {
      const parts = fmt.formatToParts(d)
      const y = parts.find((p) => p.type === 'year')?.value
      const m = parts.find((p) => p.type === 'month')?.value
      const day = parts.find((p) => p.type === 'day')?.value
      if (y && m && day) return `${y}-${m}-${day}`
    }
  }
  const y = d.getFullYear()
  const m = String(d.getMonth() + 1).padStart(2, '0')
  const day = String(d.getDate()).padStart(2, '0')
  return `${y}-${m}-${day}`
}

export function formatUptime(seconds: number): string {
  if (!seconds || seconds <= 0) return '—'
  const d = Math.floor(seconds / 86400)
  const h = Math.floor((seconds % 86400) / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  if (d > 0) return `${d}d\u00a0${h}h\u00a0${m}m`
  if (h > 0) return `${h}h\u00a0${m}m`
  if (m > 0) return `${m}m`
  return `${seconds}s`
}
