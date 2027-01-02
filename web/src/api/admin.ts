import {
  getBrowserTimezone,
  request,
  type DailyTrafficPoint,
  type TrafficTotals,
} from './client'

export type RevokeMode = 'immediate' | 'delayed'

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
  mode: 'direct' | 'agent'
  grpc_addr: string
  enabled: boolean
  agent_id?: string
  agent_state?: 'pending' | 'active' | 'revoked' | ''
  enroll_expires_at?: string | null
  agent_version?: string
  agent_connected_at?: string | null
  agent_online?: boolean
  agent_rtt_ms?: number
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

export interface AgentPairingResponse {
  server: ServerInfo
  pairing_bundle: string
  server_pub_pin: string
  enroll_expires_at?: string | null
  cf_token_included: boolean
}

export interface AdminNode {
  id: number
  name: string
  protocol: string
  mihomo_yaml_template: string
  sort_order: number
  enabled: boolean
  auto_bind_new_users: boolean
  bound_user_count: number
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
  present_in_xray: boolean
  dependent_node_count: number
  last_seen_at: string | null
  created_at: string
  updated_at: string
}

export interface UserInboundGrace {
  user_id: number
  inbound_id: number
  server_id: number
  server_name: string
  inbound_tag: string
  protocol: string
  expires_at: string
  created_at: string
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
  node_ids: number[]
  accessible_node_count: number
  pending_grace_inbounds: UserInboundGrace[]
  total_uplink_bytes: number
  total_downlink_bytes: number
  month_uplink_bytes: number
  month_downlink_bytes: number
  is_seed_admin: boolean
}

export interface UserNodesUpdateResponse {
  node_ids: number[]
  accessible_node_count: number
  pending_grace_inbounds: UserInboundGrace[]
  added_inbound_ids: number[]
  revoked_inbound_ids: number[]
  delayed_inbound_ids: number[]
  kept_shared_inbound_ids: number[]
  sync_warning?: string
}

export interface BatchNodeUnbindResult {
  removed_bindings: number
  affected_user_ids: number[]
  revoked_inbound_count: number
  delayed_inbound_count: number
  kept_shared_count: number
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

export interface ServerRuntimeInfo {
  server_id: number
  xray_version: string
  version_note?: string
  runtime_error?: boolean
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
  agent_cf_auth_enabled?: boolean
  nodes: AdminNode[]
  users: UserAdminView[]
  global_traffic_totals: TrafficTotals
  global_traffic_daily: DailyTrafficPoint[]
  inbound_traffic: InboundTrafficSummary[]
  audit_logs: AuditLog[]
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

export interface SyncReportSummary {
  results: Array<{ server_name: string; added: number; updated: number; removed: number; error?: string }>
}

export const adminApi = {
  getAdminOverview: () =>
    request<AdminOverviewResponse>(
      `/api/admin/overview?tz_offset=${getBrowserTimezone().offsetMinutes}&refresh_xray=0`,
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
  setUserNodes: (
    id: number,
    payload: { node_ids: number[]; revoke_mode?: RevokeMode; delay_minutes?: number },
  ) =>
    request<UserNodesUpdateResponse>(`/api/admin/users/${id}/nodes`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  clearUserGraceInbounds: (id: number, inboundId?: number) =>
    request<{
      cleared: number
      pending_grace_inbounds: UserInboundGrace[]
      sync_warning?: string
    }>(
      `/api/admin/users/${id}/grace-inbounds${inboundId ? `?inbound_id=${inboundId}` : ''}`,
      { method: 'DELETE' },
    ),
  createNode: (payload: {
    name: string
    mihomo_yaml_template: string
    sort_order: number
    enabled: boolean
    auto_bind_new_users: boolean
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
      auto_bind_new_users: boolean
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
  bindAllUsersToNode: (id: number) =>
    request<{
      node: AdminNode
      added_bindings: number
      affected_user_ids: number[]
      sync_report?: SyncReportSummary
    }>(`/api/admin/nodes/${id}/bind-all-users`, {
      method: 'POST',
    }),
  unbindUsersFromNode: (
    id: number,
    payload: {
      user_ids?: number[]
      all?: boolean
      revoke_mode?: RevokeMode
      delay_minutes?: number
    },
  ) =>
    request<{
      node: AdminNode
      result: BatchNodeUnbindResult
      sync_report?: SyncReportSummary
    }>(`/api/admin/nodes/${id}/unbind-users`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  updateInbound: (id: number, payload: { flow: string; enabled: boolean }) =>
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
  createServer: (payload: { name: string; mode?: 'direct'; grpc_addr: string; enabled: boolean }) =>
    request<ServerInfo>('/api/admin/servers', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  createAgentServer: (payload: { name: string; enabled: boolean }) =>
    request<AgentPairingResponse>('/api/admin/servers', {
      method: 'POST',
      body: JSON.stringify({ ...payload, mode: 'agent' }),
    }),
  resetAgentPairing: (id: number) =>
    request<AgentPairingResponse>(`/api/admin/servers/${id}/agent/reset-pairing`, {
      method: 'POST',
    }),
  revokeAgent: (id: number) =>
    request<{ server: ServerInfo }>(`/api/admin/servers/${id}/agent/revoke`, {
      method: 'POST',
    }),
  updateServer: (id: number, payload: { name: string; grpc_addr: string; enabled: boolean }) =>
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
      sync_report: SyncReportSummary
      stats_error?: string
    }>('/api/admin/xray/sync', { method: 'POST' }),
}
