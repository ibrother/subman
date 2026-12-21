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
  enabled_nodes: PublicNodeInfo[]
  dev_auth_enabled: boolean
  app_version: string
  app_commit: string
  app_go_version?: string
  github_url: string
  _fetchedAtMs?: number
}

export interface ServerInfo {
  id: number
  name: string
  grpc_addr: string
  enabled: boolean
  auto_bind_new_users: boolean
  last_seen_at: string | null
  last_error: string
  created_at: string
  updated_at: string
}

export interface AdminNode {
  id: number
  name: string
  protocol: string
  mihomo_yaml_template: string
  sort_order: number
  enabled: boolean
  inbound_ids: number[]
  created_at: string
  updated_at: string
}

export interface ServerInbound {
  id: number
  server_id: number
  server_name: string
  server_enabled: boolean
  inbound_tag: string
  protocol: string
  flow: string
  enabled: boolean
  auto_bind_new_users: boolean
  present_in_xray: boolean
  bound_user_count: number
  dependent_node_count: number
  last_seen_at: string | null
  created_at: string
  updated_at: string
}

export interface UserAdminView {
  id: number
  email: string
  role: 'user' | 'admin'
  enabled: boolean
  xray_uuid: string
  uuid_reset_at: string | null
  created_at: string
  last_login_at: string | null
  public_key_count: number
  inbound_ids: number[]
  accessible_node_count: number
  total_uplink_bytes: number
  total_downlink_bytes: number
  month_uplink_bytes: number
  month_downlink_bytes: number
  is_seed_admin: boolean
}

export interface InboundTrafficSummary {
  server_id: number
  server_name: string
  inbound_tag: string
  today_uplink_bytes: number
  today_downlink_bytes: number
  month_uplink_bytes: number
  month_downlink_bytes: number
  total_uplink_bytes: number
  total_downlink_bytes: number
}

export interface AuditLog {
  id: number
  actor_user_id: number | null
  actor_email: string
  action: string
  target: string
  detail: string
  created_at: string
}

export interface NodePreset {
  id: string
  label: string
  summary: string
  template: string
}

export interface ServerRuntimeInfo {
  server_id: number
  xray_version: string
  version_note?: string
  uptime_sec: number
  alloc_bytes: number
  num_goroutine: number
}

export interface LatestReleaseInfo {
  version: string
  url: string
  published_at?: string
  checked_at?: string
  error?: string
}

export interface AdminOverviewResponse {
  servers: ServerInfo[]
  server_inbounds: ServerInbound[]
  discovery_errors?: string[]
  server_runtime: Record<string, ServerRuntimeInfo>
  xray_latest_release: LatestReleaseInfo
  nodes: AdminNode[]
  users: UserAdminView[]
  global_traffic_totals: TrafficTotals
  global_traffic_daily: DailyTrafficPoint[]
  inbound_traffic: InboundTrafficSummary[]
  audit_logs: AuditLog[]
  node_presets: NodePreset[]
}

export interface OnlineIP {
  ip: string
  server_id: number
  server_name: string
  last_seen_unix: number
}

export interface OnlineUser {
  user_id: number
  email: string
  online_count: number
  ips: OnlineIP[]
}

export interface OnlineSnapshot {
  timestamp: string
  online_users_count: number
  online_ips_count: number
  users: OnlineUser[]
  errors?: string[]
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

async function request<T>(path: string, init?: RequestInit): Promise<T> {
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
    request<{ xray_uuid: string; uuid_reset_at: string; sync_warning?: string }>('/api/me/uuid/reset', {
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

  getAdminOverview: () =>
    request<AdminOverviewResponse>(
      `/api/admin/overview?tz_offset=${getBrowserTimezone().offsetMinutes}&refresh_xray=0`,
    ),
  getAdminOnline: () => request<OnlineSnapshot>('/api/admin/online'),
  toggleUser: (id: number, enabled: boolean) =>
    request<{ sync_warning?: string }>(`/api/admin/users/${id}/toggle`, {
      method: 'POST',
      body: JSON.stringify({ enabled }),
    }),
  deleteUser: (id: number) =>
    request<{ deleted: boolean; sync_warning?: string }>(`/api/admin/users/${id}`, {
      method: 'DELETE',
    }),
  setUserRole: (id: number, role: 'user' | 'admin') =>
    request(`/api/admin/users/${id}/role`, {
      method: 'POST',
      body: JSON.stringify({ role }),
    }),
  adminResetUserUUID: (id: number) =>
    request<{ xray_uuid: string; sync_warning?: string }>(`/api/admin/users/${id}/reset-uuid`, {
      method: 'POST',
    }),
  adminResetUserSubToken: (id: number) =>
    request(`/api/admin/users/${id}/reset-sub-token`, {
      method: 'POST',
    }),
  setUserInbounds: (id: number, inbound_ids: number[]) =>
    request<{ inbound_ids: number[]; accessible_node_count: number; sync_warning?: string }>(
      `/api/admin/users/${id}/inbounds`,
      {
        method: 'PUT',
        body: JSON.stringify({ inbound_ids }),
      },
    ),
  createNode: (payload: {
    name: string
    mihomo_yaml_template: string
    sort_order: number
    enabled: boolean
    inbound_ids: number[]
  }) =>
    request<AdminNode>('/api/admin/nodes', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  updateNode: (
    id: number,
    payload: {
      name: string
      mihomo_yaml_template: string
      sort_order: number
      enabled: boolean
      inbound_ids: number[]
    },
  ) =>
    request<AdminNode>(`/api/admin/nodes/${id}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  deleteNode: (id: number) =>
    request<{ deleted: boolean }>(`/api/admin/nodes/${id}`, {
      method: 'DELETE',
    }),
  updateInbound: (
    id: number,
    payload: { flow: string; enabled: boolean; auto_bind_new_users: boolean },
  ) =>
    request<{
      inbound: ServerInbound
      sync_result?: { server_name: string; added: number; updated: number; removed: number; error?: string }
    }>(`/api/admin/inbounds/${id}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  deleteInbound: (id: number) =>
    request<{ deleted: boolean }>(`/api/admin/inbounds/${id}`, {
      method: 'DELETE',
    }),
  bindAllUsersToInbound: (id: number) =>
    request<{
      inbound: ServerInbound
      added_bindings: number
      sync_result?: { server_name: string; added: number; updated: number; removed: number; error?: string }
    }>(`/api/admin/inbounds/${id}/bind-all-users`, {
      method: 'POST',
    }),
  createServer: (payload: {
    name: string
    grpc_addr: string
    enabled: boolean
    auto_bind_new_users: boolean
  }) =>
    request<ServerInfo>('/api/admin/servers', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  updateServer: (
    id: number,
    payload: {
      name: string
      grpc_addr: string
      enabled: boolean
      auto_bind_new_users: boolean
    },
  ) =>
    request<ServerInfo>(`/api/admin/servers/${id}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  deleteServer: (id: number) =>
    request<{ deleted: boolean }>(`/api/admin/servers/${id}`, {
      method: 'DELETE',
    }),
  triggerXraySync: () =>
    request<{
      sync_report: {
        results: Array<{ server_name: string; added: number; updated: number; removed: number; error?: string }>
      }
      stats_error?: string
    }>('/api/admin/xray/sync', { method: 'POST' }),
}

export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B'
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB']
  const idx = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1)
  const val = bytes / Math.pow(1024, idx)
  return `${val >= 100 || idx === 0 ? val.toFixed(0) : val.toFixed(2)} ${units[idx]}`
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

export function formatUptime(seconds: number): string {
  if (!seconds || seconds <= 0) return '—'
  const d = Math.floor(seconds / 86400)
  const h = Math.floor((seconds % 86400) / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  if (d > 0) return `${d}d ${h}h ${m}m`
  if (h > 0) return `${h}h ${m}m`
  if (m > 0) return `${m}m`
  return `${seconds}s`
}
