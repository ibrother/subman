import { FormEvent, useCallback, useEffect, useState } from 'react'
import {
  Activity,
  Edit3,
  Plus,
  Radio,
  RefreshCw,
  Server,
  Shield,
  Trash2,
  Users,
} from 'lucide-react'
import {
  AdminNode,
  AdminOverviewResponse,
  api,
  formatBytes,
  formatDateTime,
  NodePreset,
  OnlineSnapshot,
  OnlineUser,
  ServerInfo,
} from '../api/client'
import { TrafficChart } from '../components/TrafficChart'

interface Props {
  currentUserId: number
  onNotice: (msg: string, tone?: 'ok' | 'warn' | 'err') => void
}

type AdminSubTab = 'users' | 'nodes' | 'servers'

export function AdminPage({ currentUserId, onNotice }: Props) {
  const [data, setData] = useState<AdminOverviewResponse | null>(null)
  const [online, setOnline] = useState<OnlineSnapshot | null>(null)
  const [loadingOnline, setLoadingOnline] = useState(false)
  const [autoRefreshOnline, setAutoRefreshOnline] = useState(true)
  const [loading, setLoading] = useState(true)
  const [subTab, setSubTab] = useState<AdminSubTab>('users')
  const [syncing, setSyncing] = useState(false)

  // Node editor state
  const [editingNode, setEditingNode] = useState<AdminNode | null>(null)
  const [showNodeForm, setShowNodeForm] = useState(false)
  const [nodeForm, setNodeForm] = useState({
    server_id: 1,
    name: '',
    inbound_tag: '',
    protocol: 'vless' as 'vless' | 'vmess',
    flow: 'xtls-rprx-vision',
    mihomo_yaml_template: '',
    sort_order: 0,
    enabled: true,
  })

  // Server editor state
  const [editingServer, setEditingServer] = useState<ServerInfo | null>(null)
  const [showServerForm, setShowServerForm] = useState(false)
  const [serverForm, setServerForm] = useState({
    name: '',
    grpc_addr: '127.0.0.1:10085',
    enabled: true,
  })

  const loadOverview = useCallback(async () => {
    try {
      const res = await api.getAdminOverview()
      setData(res)
    } catch (e) {
      onNotice(e instanceof Error ? e.message : '加载管理员总览失败', 'err')
    } finally {
      setLoading(false)
    }
  }, [onNotice])

  const loadOnline = useCallback(async () => {
    setLoadingOnline(true)
    try {
      const snap = await api.getAdminOnline()
      setOnline(snap)
    } catch {
      // Keep previous snapshot on transient fetch error
    } finally {
      setLoadingOnline(false)
    }
  }, [])

  useEffect(() => {
    void loadOverview()
    void loadOnline()
  }, [loadOverview, loadOnline])

  useEffect(() => {
    if (!autoRefreshOnline) return
    const timer = setInterval(() => {
      void loadOnline()
    }, 15000)
    return () => clearInterval(timer)
  }, [autoRefreshOnline, loadOnline])

  const handleSyncNow = async () => {
    setSyncing(true)
    try {
      const res = await api.triggerXraySync()
      const errs = res.sync_report.results.filter((r) => r.error).map((r) => `${r.server_name}: ${r.error}`)
      if (errs.length > 0 || res.stats_error) {
        onNotice(`同步完成但存在告警：${[...errs, res.stats_error].filter(Boolean).join('; ')}`, 'warn')
      } else {
        const added = res.sync_report.results.reduce((s, r) => s + r.added, 0)
        const updated = res.sync_report.results.reduce((s, r) => s + r.updated, 0)
        const removed = res.sync_report.results.reduce((s, r) => s + r.removed, 0)
        onNotice(`Xray 同步与流量采集完成（+${added} / ~${updated} / -${removed}）`, 'ok')
      }
      await loadOverview()
      await loadOnline()
    } catch (e) {
      onNotice(e instanceof Error ? e.message : '同步失败', 'err')
    } finally {
      setSyncing(false)
    }
  }

  const openCreateNode = () => {
    const defaultServer = data?.servers[0]?.id ?? 1
    const firstPreset = data?.node_presets[0]
    setEditingNode(null)
    setNodeForm({
      server_id: defaultServer,
      name: '',
      inbound_tag: 'vless-reality',
      protocol: firstPreset?.protocol ?? 'vless',
      flow: firstPreset?.flow ?? 'xtls-rprx-vision',
      mihomo_yaml_template: firstPreset?.template ?? '',
      sort_order: (data?.nodes.length ?? 0) + 1,
      enabled: true,
    })
    setShowNodeForm(true)
  }

  const openEditNode = (n: AdminNode) => {
    setEditingNode(n)
    setNodeForm({
      server_id: n.server_id,
      name: n.name,
      inbound_tag: n.inbound_tag,
      protocol: n.protocol,
      flow: n.flow,
      mihomo_yaml_template: n.mihomo_yaml_template,
      sort_order: n.sort_order,
      enabled: n.enabled,
    })
    setShowNodeForm(true)
  }

  const applyPreset = (p: NodePreset) => {
    setNodeForm((prev) => ({
      ...prev,
      protocol: p.protocol,
      flow: p.flow,
      mihomo_yaml_template: p.template,
    }))
  }

  const handleSaveNode = async (e: FormEvent) => {
    e.preventDefault()
    try {
      if (editingNode) {
        await api.updateNode(editingNode.id, nodeForm)
        onNotice('节点已更新并触发 Xray 同步', 'ok')
      } else {
        await api.createNode(nodeForm)
        onNotice('节点已创建并同步用户到该 Inbound', 'ok')
      }
      setShowNodeForm(false)
      await loadOverview()
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '保存节点失败', 'err')
    }
  }

  const handleDeleteNode = async (n: AdminNode) => {
    if (!window.confirm(`确认删除节点「${n.name}」？`)) return
    try {
      await api.deleteNode(n.id)
      onNotice('节点已删除', 'ok')
      await loadOverview()
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '删除节点失败', 'err')
    }
  }

  const openCreateServer = () => {
    setEditingServer(null)
    setServerForm({ name: '', grpc_addr: '127.0.0.1:10085', enabled: true })
    setShowServerForm(true)
  }

  const openEditServer = (sv: ServerInfo) => {
    setEditingServer(sv)
    setServerForm({ name: sv.name, grpc_addr: sv.grpc_addr, enabled: sv.enabled })
    setShowServerForm(true)
  }

  const handleSaveServer = async (e: FormEvent) => {
    e.preventDefault()
    try {
      if (editingServer) {
        await api.updateServer(editingServer.id, serverForm)
        onNotice('服务器配置已更新', 'ok')
      } else {
        await api.createServer(serverForm)
        onNotice('服务器已新增', 'ok')
      }
      setShowServerForm(false)
      await loadOverview()
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '保存服务器失败', 'err')
    }
  }

  if (loading || !data) {
    return <div className="py-16 text-center text-xs text-slate-400">正在加载管理后台数据...</div>
  }

  const gt = data.global_traffic_totals
  const onlineByUserId = new Map<number, OnlineUser>(
    (online?.users ?? []).map((u) => [u.user_id, u]),
  )

  return (
    <div className="space-y-6">
      {/* Top stats + Sync button */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => setSubTab('users')}
            className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium ${
              subTab === 'users'
                ? 'bg-indigo-500/20 text-indigo-200 ring-1 ring-indigo-500/40'
                : 'bg-slate-900 text-slate-400 hover:text-slate-200'
            }`}
          >
            <Users className="h-3.5 w-3.5" />
            用户与流量（{data.users.length}）
          </button>
          <button
            type="button"
            onClick={() => setSubTab('nodes')}
            className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium ${
              subTab === 'nodes'
                ? 'bg-indigo-500/20 text-indigo-200 ring-1 ring-indigo-500/40'
                : 'bg-slate-900 text-slate-400 hover:text-slate-200'
            }`}
          >
            <Server className="h-3.5 w-3.5" />
            节点与入站（{data.nodes.length}）
          </button>
          <button
            type="button"
            onClick={() => setSubTab('servers')}
            className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium ${
              subTab === 'servers'
                ? 'bg-indigo-500/20 text-indigo-200 ring-1 ring-indigo-500/40'
                : 'bg-slate-900 text-slate-400 hover:text-slate-200'
            }`}
          >
            <Activity className="h-3.5 w-3.5" />
            Xray 状态与审计
          </button>
        </div>

        <button
          type="button"
          disabled={syncing}
          onClick={handleSyncNow}
          className="inline-flex items-center gap-1.5 rounded-lg bg-cyan-500 px-3.5 py-2 text-xs font-semibold text-slate-950 transition hover:bg-cyan-400 disabled:opacity-50"
        >
          <RefreshCw className={`h-3.5 w-3.5 ${syncing ? 'animate-spin' : ''}`} />
          立即全量同步 Xray & 采集流量
        </button>
      </div>

      {/* Global Traffic Cards */}
      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-5">
        <div className="rounded-xl border border-emerald-500/30 bg-emerald-500/5 p-4">
          <div className="flex items-center justify-between">
            <p className="text-xs text-emerald-300/90">当前实时在线</p>
            <Radio className="h-3.5 w-3.5 text-emerald-400" />
          </div>
          <p className="mt-1.5 text-xl font-bold text-emerald-300">
            {online ? `${online.online_users_count} 人` : '—'}
          </p>
          <p className="mt-1 text-[11px] text-slate-400">
            {online ? `活跃 IP ${online.online_ips_count} 个` : '查询 Xray 中...'}
          </p>
        </div>
        <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-4">
          <p className="text-xs text-slate-400">全站今日流量</p>
          <p className="mt-1.5 text-xl font-bold text-slate-100">
            {formatBytes(gt.today_uplink_bytes + gt.today_downlink_bytes)}
          </p>
          <p className="mt-1 text-[11px] text-slate-500">
            ↑ {formatBytes(gt.today_uplink_bytes)} · ↓ {formatBytes(gt.today_downlink_bytes)}
          </p>
        </div>
        <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-4">
          <p className="text-xs text-slate-400">全站本月流量</p>
          <p className="mt-1.5 text-xl font-bold text-cyan-300">
            {formatBytes(gt.month_uplink_bytes + gt.month_downlink_bytes)}
          </p>
          <p className="mt-1 text-[11px] text-slate-500">
            ↑ {formatBytes(gt.month_uplink_bytes)} · ↓ {formatBytes(gt.month_downlink_bytes)}
          </p>
        </div>
        <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-4">
          <p className="text-xs text-slate-400">全站历史总流量</p>
          <p className="mt-1.5 text-xl font-bold text-slate-100">
            {formatBytes(gt.total_uplink_bytes + gt.total_downlink_bytes)}
          </p>
          <p className="mt-1 text-[11px] text-slate-500">
            启用用户 {data.users.filter((u) => u.enabled).length} / {data.users.length}
          </p>
        </div>
        <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-4">
          <p className="text-xs text-slate-400">Xray 服务端</p>
          <p className="mt-1.5 text-xl font-bold text-emerald-300">
            {data.servers.filter((s) => s.enabled && !s.last_error && s.last_seen_at).length} / {data.servers.length}
          </p>
          <p className="mt-1 text-[11px] text-slate-500">启用节点 {data.nodes.filter((n) => n.enabled).length} 个</p>
        </div>
      </div>

      {/* SubTab: Users */}
      {subTab === 'users' && (
        <div className="space-y-6">
          {/* Live Online Users Card */}
          <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-5">
            <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
              <div>
                <div className="flex items-center gap-2">
                  <span className="h-2 w-2 rounded-full bg-emerald-400" />
                  <h3 className="text-sm font-semibold text-slate-100">
                    实时在线用户与活跃 IP（Xray GetStatsOnlineIpList）
                  </h3>
                </div>
                <p className="mt-0.5 text-[11px] text-slate-400">
                  需在 Xray <code>policy.levels.0</code> 中开启 <code>statsUserOnline: true</code>
                  {online?.timestamp ? ` · 最近刷新：${formatDateTime(online.timestamp)}` : ''}
                </p>
              </div>
              <div className="flex items-center gap-3">
                <label className="inline-flex cursor-pointer items-center gap-1.5 text-xs text-slate-400">
                  <input
                    type="checkbox"
                    checked={autoRefreshOnline}
                    onChange={(e) => setAutoRefreshOnline(e.target.checked)}
                  />
                  15s 自动刷新
                </label>
                <button
                  type="button"
                  disabled={loadingOnline}
                  onClick={() => void loadOnline()}
                  className="inline-flex items-center gap-1 rounded-lg border border-slate-700 bg-slate-800 px-2.5 py-1.5 text-xs text-slate-200 hover:bg-slate-700 disabled:opacity-50"
                >
                  <RefreshCw className={`h-3 w-3 ${loadingOnline ? 'animate-spin' : ''}`} />
                  刷新在线
                </button>
              </div>
            </div>

            {online?.errors && online.errors.length > 0 && (
              <div className="mb-3 rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-200">
                部分 Xray 服务端在线状态查询异常：{online.errors.join('；')}
              </div>
            )}

            {!online || online.users.length === 0 ? (
              <p className="rounded-lg border border-dashed border-slate-800 py-5 text-center text-xs text-slate-500">
                当前暂无在线用户（或 Xray 尚未开启 statsUserOnline）
              </p>
            ) : (
              <div className="grid gap-3 md:grid-cols-2">
                {online.users.map((ou) => (
                  <div
                    key={ou.user_id}
                    className="rounded-lg border border-emerald-500/20 bg-slate-950/80 p-3.5"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-xs font-semibold text-slate-100">{ou.email}</span>
                      <span className="rounded-full bg-emerald-500/15 px-2 py-0.5 text-[11px] font-medium text-emerald-300">
                        {ou.online_count} 个活跃 IP
                      </span>
                    </div>
                    {ou.ips.length > 0 ? (
                      <div className="mt-2.5 flex flex-wrap gap-1.5">
                        {ou.ips.map((item) => (
                          <span
                            key={`${item.server_id}-${item.ip}`}
                            title={
                              item.last_seen_unix > 0
                                ? `最近活跃：${new Date(item.last_seen_unix * 1000).toLocaleString('zh-CN', { hour12: false })}`
                                : ''
                            }
                            className="inline-flex items-center gap-1.5 rounded border border-slate-800 bg-slate-900 px-2 py-1 font-mono text-[11px] text-cyan-200"
                          >
                            <span>{item.ip}</span>
                            <span className="text-[10px] text-slate-500">{item.server_name}</span>
                          </span>
                        ))}
                      </div>
                    ) : (
                      <p className="mt-2 text-[11px] text-slate-500">
                        当前 Xray 版本仅返回在线计数，未返回 IP 列表
                      </p>
                    )}
                  </div>
                ))}
              </div>
            )}
          </div>

          <TrafficChart points={data.global_traffic_daily} title="近 30 天全站流量趋势（UTC）" />

          <div className="overflow-hidden rounded-xl border border-slate-800 bg-slate-900/70">
            <div className="border-b border-slate-800 px-5 py-3.5">
              <h3 className="text-sm font-semibold text-slate-100">全部用户管理</h3>
            </div>
            <div className="overflow-x-auto">
              <table className="w-full text-left text-xs">
                <thead className="border-b border-slate-800 bg-slate-950/60 text-slate-400">
                  <tr>
                    <th className="px-4 py-3 font-medium">邮箱 / 角色</th>
                    <th className="px-4 py-3 font-medium">状态</th>
                    <th className="px-4 py-3 font-medium">实时在线</th>
                    <th className="px-4 py-3 font-medium">公钥数</th>
                    <th className="px-4 py-3 font-medium">本月流量</th>
                    <th className="px-4 py-3 font-medium">累计流量</th>
                    <th className="px-4 py-3 font-medium">最近登录</th>
                    <th className="px-4 py-3 text-right font-medium">操作</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-800/80">
                  {data.users.map((u) => {
                    const protectedAdmin = u.is_seed_admin || u.id === currentUserId
                    return (
                      <tr key={u.id} className="hover:bg-slate-800/30">
                        <td className="px-4 py-3">
                          <div className="flex items-center gap-2">
                            <span className="font-medium text-slate-100">{u.email}</span>
                            {u.is_seed_admin ? (
                              <span className="rounded bg-indigo-500/20 px-1.5 py-0.5 text-[10px] font-semibold text-indigo-300">
                                种子超管
                              </span>
                            ) : u.role === 'admin' ? (
                              <span className="rounded bg-cyan-500/15 px-1.5 py-0.5 text-[10px] font-semibold text-cyan-300">
                                管理员
                              </span>
                            ) : null}
                          </div>
                          <code className="mt-0.5 block text-[11px] text-slate-500">{u.xray_uuid}</code>
                        </td>
                        <td className="px-4 py-3">
                          <span
                            className={`rounded-full px-2 py-0.5 text-[11px] ${
                              u.enabled
                                ? 'bg-emerald-500/15 text-emerald-300'
                                : 'bg-rose-500/15 text-rose-300'
                            }`}
                          >
                            {u.enabled ? '启用' : '禁用'}
                          </span>
                        </td>
                        <td className="px-4 py-3">
                          {(() => {
                            const ou = onlineByUserId.get(u.id)
                            if (!ou || ou.online_count === 0) {
                              return <span className="text-slate-500">离线</span>
                            }
                            return (
                              <span
                                title={ou.ips.map((i) => `${i.ip} (${i.server_name})`).join('\n')}
                                className="inline-flex items-center gap-1.5 rounded-full bg-emerald-500/15 px-2 py-0.5 text-[11px] font-medium text-emerald-300"
                              >
                                <span className="h-1.5 w-1.5 rounded-full bg-emerald-400" />
                                在线 · {ou.online_count} IP
                              </span>
                            )
                          })()}
                        </td>
                        <td className="px-4 py-3 text-slate-300">{u.public_key_count}</td>
                        <td className="px-4 py-3 text-cyan-300">
                          {formatBytes(u.month_uplink_bytes + u.month_downlink_bytes)}
                        </td>
                        <td className="px-4 py-3 text-slate-300">
                          {formatBytes(u.total_uplink_bytes + u.total_downlink_bytes)}
                        </td>
                        <td className="px-4 py-3 text-slate-400">{formatDateTime(u.last_login_at)}</td>
                        <td className="px-4 py-3 text-right">
                          <div className="inline-flex flex-wrap justify-end gap-1.5">
                            <button
                              type="button"
                              disabled={protectedAdmin && u.enabled}
                              title={protectedAdmin ? '种子超管或当前登录账号受保护' : ''}
                              onClick={async () => {
                                try {
                                  const res = await api.toggleUser(u.id, !u.enabled)
                                  onNotice(res.sync_warning || `已${u.enabled ? '禁用并踢出' : '启用'} ${u.email}`, res.sync_warning ? 'warn' : 'ok')
                                  await loadOverview()
                                } catch (e) {
                                  onNotice(e instanceof Error ? e.message : '操作失败', 'err')
                                }
                              }}
                              className="rounded border border-slate-700 bg-slate-800 px-2 py-1 text-[11px] text-slate-200 hover:bg-slate-700 disabled:cursor-not-allowed disabled:opacity-40"
                            >
                              {u.enabled ? '禁用' : '启用'}
                            </button>
                            <button
                              type="button"
                              disabled={protectedAdmin && u.role === 'admin'}
                              title={protectedAdmin ? '种子超管或当前登录账号不可降级' : ''}
                              onClick={async () => {
                                const nextRole = u.role === 'admin' ? 'user' : 'admin'
                                try {
                                  await api.setUserRole(u.id, nextRole)
                                  onNotice(`已将 ${u.email} 设为 ${nextRole}`, 'ok')
                                  await loadOverview()
                                } catch (e) {
                                  onNotice(e instanceof Error ? e.message : '操作失败', 'err')
                                }
                              }}
                              className="inline-flex items-center gap-1 rounded border border-slate-700 bg-slate-800 px-2 py-1 text-[11px] text-slate-200 hover:bg-slate-700 disabled:cursor-not-allowed disabled:opacity-40"
                            >
                              <Shield className="h-3 w-3" />
                              {u.role === 'admin' ? '降级' : '提权'}
                            </button>
                            <button
                              type="button"
                              onClick={async () => {
                                if (!window.confirm(`强制重置 ${u.email} 的 UUID？`)) return
                                try {
                                  const res = await api.adminResetUserUUID(u.id)
                                  onNotice(res.sync_warning || `已重置 ${u.email} 的 UUID`, res.sync_warning ? 'warn' : 'ok')
                                  await loadOverview()
                                } catch (e) {
                                  onNotice(e instanceof Error ? e.message : '重置失败', 'err')
                                }
                              }}
                              className="rounded border border-amber-500/30 bg-amber-500/10 px-2 py-1 text-[11px] text-amber-200 hover:bg-amber-500/20"
                            >
                              重置 UUID
                            </button>
                            <button
                              type="button"
                              onClick={async () => {
                                if (!window.confirm(`强制重置 ${u.email} 的订阅链接 Token？`)) return
                                try {
                                  await api.adminResetUserSubToken(u.id)
                                  onNotice(`已重置 ${u.email} 的订阅 Token`, 'ok')
                                  await loadOverview()
                                } catch (e) {
                                  onNotice(e instanceof Error ? e.message : '重置失败', 'err')
                                }
                              }}
                              className="rounded border border-slate-700 bg-slate-800 px-2 py-1 text-[11px] text-slate-300 hover:bg-slate-700"
                            >
                              重置 Token
                            </button>
                          </div>
                        </td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
          </div>
        </div>
      )}

      {/* SubTab: Nodes & Inbound Traffic */}
      {subTab === 'nodes' && (
        <div className="space-y-6">
          <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-5">
            <div className="mb-4 flex items-center justify-between">
              <div>
                <h3 className="text-sm font-semibold text-slate-100">节点模板管理（Mihomo YAML + Xray Inbound）</h3>
                <p className="mt-0.5 text-xs text-slate-400">
                  模板中使用 <code className="text-cyan-300">{'{{UUID}}'}</code> 占位符，拉取订阅时自动注入用户 UUID 并用其后量子公钥加密
                </p>
              </div>
              <button
                type="button"
                onClick={openCreateNode}
                className="inline-flex items-center gap-1.5 rounded-lg bg-cyan-500 px-3 py-1.5 text-xs font-semibold text-slate-950 hover:bg-cyan-400"
              >
                <Plus className="h-3.5 w-3.5" />
                新增节点
              </button>
            </div>

            {showNodeForm && (
              <form onSubmit={handleSaveNode} className="mb-6 space-y-4 rounded-xl border border-cyan-500/30 bg-slate-950/90 p-4">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <h4 className="text-xs font-semibold text-cyan-300">
                    {editingNode ? `编辑节点：${editingNode.name}` : '新增节点'}
                  </h4>
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="text-[11px] text-slate-500">快速预设：</span>
                    {data.node_presets.map((p) => (
                      <button
                        key={p.id}
                        type="button"
                        onClick={() => applyPreset(p)}
                        className="rounded border border-slate-700 bg-slate-900 px-2 py-1 text-[11px] text-slate-300 hover:border-cyan-500/50 hover:text-cyan-200"
                      >
                        {p.label}
                      </button>
                    ))}
                  </div>
                </div>

                <div className="grid gap-3 sm:grid-cols-3">
                  <div>
                    <label className="mb-1 block text-[11px] text-slate-400">所属 Xray 服务器</label>
                    <select
                      value={nodeForm.server_id}
                      onChange={(e) => setNodeForm({ ...nodeForm, server_id: Number(e.target.value) })}
                      className="w-full rounded-lg border border-slate-700 bg-slate-900 px-2.5 py-2 text-xs text-slate-100"
                    >
                      {data.servers.map((sv) => (
                        <option key={sv.id} value={sv.id}>
                          {sv.name} ({sv.grpc_addr})
                        </option>
                      ))}
                    </select>
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px] text-slate-400">节点展示名称</label>
                    <input
                      required
                      value={nodeForm.name}
                      onChange={(e) => setNodeForm({ ...nodeForm, name: e.target.value })}
                      placeholder="例如：JP-Tokyo-Reality"
                      className="w-full rounded-lg border border-slate-700 bg-slate-900 px-2.5 py-2 text-xs text-slate-100"
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px] text-slate-400">Xray Inbound Tag</label>
                    <input
                      required
                      value={nodeForm.inbound_tag}
                      onChange={(e) => setNodeForm({ ...nodeForm, inbound_tag: e.target.value })}
                      placeholder="与 Xray config.json 中 inbound.tag 一致"
                      className="w-full rounded-lg border border-slate-700 bg-slate-900 px-2.5 py-2 text-xs text-slate-100"
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px] text-slate-400">Xray 协议</label>
                    <select
                      value={nodeForm.protocol}
                      onChange={(e) => setNodeForm({ ...nodeForm, protocol: e.target.value as 'vless' | 'vmess' })}
                      className="w-full rounded-lg border border-slate-700 bg-slate-900 px-2.5 py-2 text-xs text-slate-100"
                    >
                      <option value="vless">vless</option>
                      <option value="vmess">vmess</option>
                    </select>
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px] text-slate-400">Xray Flow（非 Vision 留空）</label>
                    <input
                      value={nodeForm.flow}
                      onChange={(e) => setNodeForm({ ...nodeForm, flow: e.target.value })}
                      placeholder="xtls-rprx-vision 或留空"
                      className="w-full rounded-lg border border-slate-700 bg-slate-900 px-2.5 py-2 text-xs text-slate-100"
                    />
                  </div>
                  <div className="flex items-end gap-4">
                    <div className="w-24">
                      <label className="mb-1 block text-[11px] text-slate-400">排序</label>
                      <input
                        type="number"
                        value={nodeForm.sort_order}
                        onChange={(e) => setNodeForm({ ...nodeForm, sort_order: Number(e.target.value) })}
                        className="w-full rounded-lg border border-slate-700 bg-slate-900 px-2.5 py-2 text-xs text-slate-100"
                      />
                    </div>
                    <label className="mb-2 inline-flex items-center gap-2 text-xs text-slate-300">
                      <input
                        type="checkbox"
                        checked={nodeForm.enabled}
                        onChange={(e) => setNodeForm({ ...nodeForm, enabled: e.target.checked })}
                      />
                      启用节点
                    </label>
                  </div>
                </div>

                <div>
                  <label className="mb-1 block text-[11px] text-slate-400">
                    Mihomo 单个节点 YAML 模板（必填 name / type / server / port 且含 {'{{UUID}}'}）
                  </label>
                  <textarea
                    required
                    rows={12}
                    value={nodeForm.mihomo_yaml_template}
                    onChange={(e) => setNodeForm({ ...nodeForm, mihomo_yaml_template: e.target.value })}
                    className="w-full rounded-lg border border-slate-700 bg-slate-900 p-3 font-mono text-xs text-slate-100"
                  />
                </div>

                <div className="flex justify-end gap-2">
                  <button
                    type="button"
                    onClick={() => setShowNodeForm(false)}
                    className="rounded-lg border border-slate-700 px-3 py-1.5 text-xs text-slate-300 hover:bg-slate-800"
                  >
                    取消
                  </button>
                  <button
                    type="submit"
                    className="rounded-lg bg-cyan-500 px-4 py-1.5 text-xs font-semibold text-slate-950 hover:bg-cyan-400"
                  >
                    保存并同步
                  </button>
                </div>
              </form>
            )}

            {data.nodes.length === 0 ? (
              <p className="rounded-lg border border-dashed border-slate-800 py-8 text-center text-xs text-slate-500">
                还没有配置节点。点击右上角「新增节点」，使用内置模板即可快速接入 Xray Inbound。
              </p>
            ) : (
              <div className="overflow-x-auto">
                <table className="w-full text-left text-xs">
                  <thead className="border-b border-slate-800 text-slate-400">
                    <tr>
                      <th className="py-2.5 pr-4 font-medium">节点名称</th>
                      <th className="py-2.5 pr-4 font-medium">服务器 / Inbound Tag</th>
                      <th className="py-2.5 pr-4 font-medium">协议 / Flow</th>
                      <th className="py-2.5 pr-4 font-medium">状态</th>
                      <th className="py-2.5 text-right font-medium">操作</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-slate-800/80">
                    {data.nodes.map((n) => (
                      <tr key={n.id}>
                        <td className="py-3 pr-4 font-medium text-slate-100">{n.name}</td>
                        <td className="py-3 pr-4 text-slate-300">
                          {n.server_name} · <code className="text-cyan-300">{n.inbound_tag}</code>
                        </td>
                        <td className="py-3 pr-4 text-slate-400">
                          <span className="uppercase">{n.protocol}</span>
                          {n.flow ? ` / ${n.flow}` : ''}
                        </td>
                        <td className="py-3 pr-4">
                          <span
                            className={`rounded-full px-2 py-0.5 text-[11px] ${
                              n.enabled ? 'bg-emerald-500/15 text-emerald-300' : 'bg-slate-800 text-slate-400'
                            }`}
                          >
                            {n.enabled ? '启用' : '停用'}
                          </span>
                        </td>
                        <td className="py-3 text-right">
                          <div className="inline-flex gap-1.5">
                            <button
                              type="button"
                              onClick={() => openEditNode(n)}
                              className="inline-flex items-center gap-1 rounded border border-slate-700 bg-slate-800 px-2 py-1 text-[11px] text-slate-200 hover:bg-slate-700"
                            >
                              <Edit3 className="h-3 w-3" />
                              编辑
                            </button>
                            <button
                              type="button"
                              onClick={() => handleDeleteNode(n)}
                              className="inline-flex items-center gap-1 rounded border border-rose-500/30 bg-rose-500/10 px-2 py-1 text-[11px] text-rose-300 hover:bg-rose-500/20"
                            >
                              <Trash2 className="h-3 w-3" />
                              删除
                            </button>
                          </div>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </div>

          {/* Inbound Traffic */}
          <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-5">
            <h3 className="mb-3 text-sm font-semibold text-slate-100">各 Inbound 入站流量统计</h3>
            {data.inbound_traffic.length === 0 ? (
              <p className="text-xs text-slate-500">暂无入站流量数据</p>
            ) : (
              <div className="overflow-x-auto">
                <table className="w-full text-left text-xs">
                  <thead className="border-b border-slate-800 text-slate-400">
                    <tr>
                      <th className="py-2 pr-4 font-medium">服务器</th>
                      <th className="py-2 pr-4 font-medium">Inbound Tag</th>
                      <th className="py-2 pr-4 font-medium">今日流量</th>
                      <th className="py-2 pr-4 font-medium">本月流量</th>
                      <th className="py-2 font-medium">历史累计</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-slate-800/80">
                    {data.inbound_traffic.map((item) => (
                      <tr key={`${item.server_id}-${item.inbound_tag}`}>
                        <td className="py-2.5 pr-4 text-slate-300">{item.server_name}</td>
                        <td className="py-2.5 pr-4 font-mono text-cyan-300">{item.inbound_tag}</td>
                        <td className="py-2.5 pr-4 text-slate-200">
                          {formatBytes(item.today_uplink_bytes + item.today_downlink_bytes)}
                        </td>
                        <td className="py-2.5 pr-4 text-cyan-300">
                          {formatBytes(item.month_uplink_bytes + item.month_downlink_bytes)}
                        </td>
                        <td className="py-2.5 text-slate-200">
                          {formatBytes(item.total_uplink_bytes + item.total_downlink_bytes)}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        </div>
      )}

      {/* SubTab: Servers & Audit Logs */}
      {subTab === 'servers' && (
        <div className="space-y-6">
          <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-5">
            <div className="mb-4 flex items-center justify-between">
              <div>
                <h3 className="text-sm font-semibold text-slate-100">Xray gRPC 服务器列表（预留多 VPS 扩展）</h3>
                <p className="mt-0.5 text-xs text-slate-400">
                  单机模式默认连接 127.0.0.1:10085；后续新增海外 VPS 时可直接添加内网 gRPC 地址
                </p>
              </div>
              <button
                type="button"
                onClick={openCreateServer}
                className="inline-flex items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-800 px-3 py-1.5 text-xs font-medium text-slate-200 hover:bg-slate-700"
              >
                <Plus className="h-3.5 w-3.5" />
                新增服务器
              </button>
            </div>

            {showServerForm && (
              <form onSubmit={handleSaveServer} className="mb-5 grid gap-3 rounded-xl border border-slate-700 bg-slate-950 p-4 sm:grid-cols-4">
                <input
                  required
                  value={serverForm.name}
                  onChange={(e) => setServerForm({ ...serverForm, name: e.target.value })}
                  placeholder="名称（如 local / jp-01）"
                  className="rounded-lg border border-slate-700 bg-slate-900 px-3 py-2 text-xs text-slate-100"
                />
                <input
                  required
                  value={serverForm.grpc_addr}
                  onChange={(e) => setServerForm({ ...serverForm, grpc_addr: e.target.value })}
                  placeholder="127.0.0.1:10085"
                  className="rounded-lg border border-slate-700 bg-slate-900 px-3 py-2 font-mono text-xs text-slate-100"
                />
                <label className="inline-flex items-center gap-2 text-xs text-slate-300">
                  <input
                    type="checkbox"
                    checked={serverForm.enabled}
                    onChange={(e) => setServerForm({ ...serverForm, enabled: e.target.checked })}
                  />
                  启用
                </label>
                <div className="flex justify-end gap-2">
                  <button
                    type="button"
                    onClick={() => setShowServerForm(false)}
                    className="rounded-lg border border-slate-700 px-3 py-1.5 text-xs text-slate-300"
                  >
                    取消
                  </button>
                  <button
                    type="submit"
                    className="rounded-lg bg-cyan-500 px-3 py-1.5 text-xs font-semibold text-slate-950"
                  >
                    保存
                  </button>
                </div>
              </form>
            )}

            <div className="space-y-3">
              {data.servers.map((sv) => (
                <div
                  key={sv.id}
                  className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-slate-800 bg-slate-950/70 p-3.5 text-xs"
                >
                  <div>
                    <div className="flex items-center gap-2">
                      <span className="font-semibold text-slate-100">{sv.name}</span>
                      <code className="text-cyan-300">{sv.grpc_addr}</code>
                      <span
                        className={`rounded-full px-2 py-0.5 text-[10px] ${
                          !sv.enabled
                            ? 'bg-slate-800 text-slate-400'
                            : sv.last_error
                              ? 'bg-rose-500/15 text-rose-300'
                              : sv.last_seen_at
                                ? 'bg-emerald-500/15 text-emerald-300'
                                : 'bg-amber-500/15 text-amber-300'
                        }`}
                      >
                        {!sv.enabled ? '已停用' : sv.last_error ? '异常' : sv.last_seen_at ? '正常' : '待探测'}
                      </span>
                    </div>
                    <p className="mt-1 text-[11px] text-slate-500">
                      最近健康时间：{formatDateTime(sv.last_seen_at)}
                      {sv.last_error ? ` · 错误：${sv.last_error}` : ''}
                    </p>
                  </div>
                  <button
                    type="button"
                    onClick={() => openEditServer(sv)}
                    className="rounded border border-slate-700 bg-slate-800 px-2.5 py-1 text-[11px] text-slate-200 hover:bg-slate-700"
                  >
                    编辑
                  </button>
                </div>
              ))}
            </div>
          </div>

          {/* Audit Logs */}
          <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-5">
            <h3 className="mb-3 text-sm font-semibold text-slate-100">最近操作审计日志</h3>
            <div className="overflow-x-auto">
              <table className="w-full text-left text-xs">
                <thead className="border-b border-slate-800 text-slate-400">
                  <tr>
                    <th className="py-2 pr-4 font-medium">时间</th>
                    <th className="py-2 pr-4 font-medium">操作者</th>
                    <th className="py-2 pr-4 font-medium">动作</th>
                    <th className="py-2 pr-4 font-medium">对象</th>
                    <th className="py-2 font-medium">详情</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-800/80">
                  {data.audit_logs.map((l) => (
                    <tr key={l.id}>
                      <td className="py-2 pr-4 whitespace-nowrap text-slate-500">{formatDateTime(l.created_at)}</td>
                      <td className="py-2 pr-4 text-slate-300">{l.actor_email}</td>
                      <td className="py-2 pr-4 font-mono text-cyan-300">{l.action}</td>
                      <td className="py-2 pr-4 text-slate-200">{l.target}</td>
                      <td className="py-2 text-slate-400">{l.detail}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}
