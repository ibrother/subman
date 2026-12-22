import {
  getBrowserTimezone,
  request,
  type DailyTrafficPoint,
  type TrafficTotals,
} from './client'

export interface ServerQuotaStatus {
  cycle_start_at: string
  next_reset_at: string
  raw_quota_bytes: number
  raw_used_bytes: number
  raw_remaining_bytes: number
  usable_total_bytes: number
  usable_used_bytes: number
  usable_remaining_bytes: number
  exhausted: boolean
  calibrated: boolean
  calibrated_at?: string | null
}

export interface ServerInfo {
  id: number
  name: string
  grpc_addr: string
  enabled: boolean
  auto_bind_new_users: boolean
  last_seen_at: string | null
  last_error: string
  monthly_quota_bytes: number
  traffic_multiplier: number
  reset_cycle_type: 'monthly_day' | 'rolling_30d'
  reset_day: number
  reset_anchor_date: string
  reset_timezone: string
  calibrated_at: string | null
  quota_status?: ServerQuotaStatus | null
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

export type AdminOverviewWireResponse = Omit<AdminOverviewResponse, 'node_presets'> & {
  node_presets?: NodePreset[]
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

export const adminApi = {
  getAdminOverview: (includePresets = true) =>
    request<AdminOverviewWireResponse>(
      `/api/admin/overview?tz_offset=${getBrowserTimezone().offsetMinutes}&refresh_xray=0${includePresets ? '' : '&include_presets=0'}`,
    ),
  getAdminOnline: () => request<OnlineSnapshot>('/api/admin/online'),
  toggleUser: (id: number, enabled: boolean) =>
    request<{ user?: { id: number; enabled: boolean }; sync_warning?: string }>(
      `/api/admin/users/${id}/toggle`,
      {
        method: 'POST',
        body: JSON.stringify({ enabled }),
      },
    ),
  deleteUser: (id: number) =>
    request<{ deleted: boolean; sync_warning?: string }>(`/api/admin/users/${id}`, {
      method: 'DELETE',
    }),
  setUserRole: (id: number, role: 'user' | 'admin') =>
    request<{ user?: { id: number; role: 'user' | 'admin' } }>(`/api/admin/users/${id}/role`, {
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
  updateServerQuota: (
    id: number,
    payload: {
      monthly_quota_bytes: number
      traffic_multiplier: number
      reset_cycle_type: 'monthly_day' | 'rolling_30d'
      reset_day: number
      reset_anchor_date: string
      reset_timezone: string
    },
  ) =>
    request<ServerInfo>(`/api/admin/servers/${id}/quota`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  calibrateServerQuota: (
    id: number,
    payload: {
      mode: 'remaining' | 'used'
      value_bytes: number
    },
  ) =>
    request<ServerInfo>(`/api/admin/servers/${id}/quota/calibrate`, {
      method: 'POST',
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
