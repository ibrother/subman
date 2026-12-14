import { FormEvent, useCallback, useEffect, useState } from 'react'
import {
  Activity,
  BookOpen,
  Edit3,
  ExternalLink,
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
  DiscoveredInbound,
  formatBytes,
  formatDateTime,
  formatUptime,
  getBrowserTimezone,
  NodePreset,
  OnlineSnapshot,
  OnlineUser,
  ServerInfo,
} from '../api/client'
import { CodeBlock } from '../components/CodeBlock'
import { CopyButton } from '../components/CopyButton'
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
  const [streamState, setStreamState] = useState<'live' | 'connecting' | 'reconnecting' | 'paused'>('connecting')
  const [loading, setLoading] = useState(true)
  const [subTab, setSubTab] = useState<AdminSubTab>('users')
  const [syncing, setSyncing] = useState(false)
  const [selectedRefPreset, setSelectedRefPreset] = useState<string>('vless-reality-vision')

  // Pure Mihomo node template editor state
  const [editingNode, setEditingNode] = useState<AdminNode | null>(null)
  const [showNodeForm, setShowNodeForm] = useState(false)
  const [nodeForm, setNodeForm] = useState({
    name: '',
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

  // Explicit flow editing for discovered inbound (optional, never auto-guessed)
  const [editingFlowKey, setEditingFlowKey] = useState<string | null>(null)
  const [editingFlowVal, setEditingFlowVal] = useState('')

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

  // Real-time SSE stream with Page Visibility pause/resume (zero polling when tab is hidden or toggled off)
  useEffect(() => {
    if (!autoRefreshOnline) {
      setStreamState('paused')
      return
    }
    if (typeof EventSource === 'undefined') {
      // Fallback for ancient browsers without EventSource
      const timer = setInterval(() => void loadOnline(), 5000)
      return () => clearInterval(timer)
    }

    let es: EventSource | null = null
    let disposed = false

    const closeStream = () => {
      if (es) {
        es.close()
        es = null
      }
    }

    const connectStream = () => {
      if (disposed || es || document.hidden) return
      setStreamState('connecting')
      const source = new EventSource('/api/admin/online/stream', { withCredentials: true })
      es = source

      source.onopen = () => {
        if (!disposed) setStreamState('live')
      }
      source.addEventListener('online', (evt) => {
        if (disposed) return
        try {
          const snap = JSON.parse((evt as MessageEvent).data) as OnlineSnapshot
          setOnline(snap)
          setStreamState('live')
        } catch {
          // Ignore malformed event payload
        }
      })
      source.onerror = () => {
        if (!disposed) setStreamState('reconnecting')
      }
    }

    const handleVisibility = () => {
      if (document.hidden) {
        closeStream()
        setStreamState('paused')
      } else {
        connectStream()
      }
    }

    if (document.hidden) {
      setStreamState('paused')
    } else {
      connectStream()
    }

    document.addEventListener('visibilitychange', handleVisibility)
    return () => {
      disposed = true
      document.removeEventListener('visibilitychange', handleVisibility)
      closeStream()
    }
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

  const openCreateNode = (preset?: NodePreset) => {
    const chosen = preset ?? data?.node_presets[0]
    setEditingNode(null)
    setNodeForm({
      name: '',
      mihomo_yaml_template: chosen?.template ?? '',
      sort_order: (data?.nodes.length ?? 0) + 1,
      enabled: true,
    })
    setShowNodeForm(true)
  }

  const openEditNode = (n: AdminNode) => {
    setEditingNode(n)
    setNodeForm({
      name: n.name,
      mihomo_yaml_template: n.mihomo_yaml_template,
      sort_order: n.sort_order,
      enabled: n.enabled,
    })
    setShowNodeForm(true)
  }

  const applyPreset = (p: NodePreset) => {
    setNodeForm((prev) => ({
      ...prev,
      mihomo_yaml_template: p.template,
    }))
  }

  const handleSaveNode = async (e: FormEvent) => {
    e.preventDefault()
    try {
      if (editingNode) {
        await api.updateNode(editingNode.id, nodeForm)
        onNotice('节点模板已更新', 'ok')
      } else {
        await api.createNode(nodeForm)
        onNotice('节点模板已创建', 'ok')
      }
      setShowNodeForm(false)
      await loadOverview()
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '保存节点模板失败', 'err')
    }
  }

  const handleDeleteNode = async (n: AdminNode) => {
    if (!window.confirm(`确认删除节点模板「${n.name}」？`)) return
    try {
      await api.deleteNode(n.id)
      onNotice('节点模板已删除', 'ok')
      await loadOverview()
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '删除节点模板失败', 'err')
    }
  }

  const handleSaveInboundFlow = async (ib: DiscoveredInbound) => {
    try {
      await api.setInboundFlow({
        server_id: ib.server_id,
        inbound_tag: ib.tag,
        flow: editingFlowVal.trim(),
      })
      onNotice(`已更新 ${ib.tag} 的 flow 配置并同步至 Xray`, 'ok')
      setEditingFlowKey(null)
      await loadOverview()
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '更新 flow 失败', 'err')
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
    return (
      <div className="py-16 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
        正在加载管理后台数据...
      </div>
    )
  }

  const gt = data.global_traffic_totals
  const onlineByUserId = new Map<number, OnlineUser>(
    (online?.users ?? []).map((u) => [u.user_id, u]),
  )
  const activeRefPreset =
    data.node_presets.find((p) => p.id === selectedRefPreset) ?? data.node_presets[0]

  const subTabStyle = (active: boolean) =>
    active
      ? {
          backgroundColor: 'var(--accent-soft)',
          color: 'var(--accent-text)',
          border: '1px solid var(--accent-border)',
        }
      : {
          backgroundColor: 'var(--surface)',
          color: 'var(--text-muted)',
          border: '1px solid var(--border)',
        }

  return (
    <div className="space-y-4 sm:space-y-6">
      {/* Top sub-navigation + Sync button */}
      <div className="flex flex-col gap-2.5 sm:flex-row sm:flex-wrap sm:items-center sm:justify-between sm:gap-3">
        <div className="grid grid-cols-3 gap-1.5 sm:flex sm:flex-wrap sm:items-center sm:gap-2">
          <button
            type="button"
            onClick={() => setSubTab('users')}
            style={subTabStyle(subTab === 'users')}
            className="inline-flex min-h-[38px] items-center justify-center gap-1 rounded-lg px-2 py-1.5 text-[11px] font-medium transition sm:min-h-0 sm:gap-1.5 sm:px-3 sm:text-xs"
          >
            <Users className="h-3.5 w-3.5 shrink-0" />
            <span className="truncate">用户({data.users.length})</span>
          </button>
          <button
            type="button"
            onClick={() => setSubTab('nodes')}
            style={subTabStyle(subTab === 'nodes')}
            className="inline-flex min-h-[38px] items-center justify-center gap-1 rounded-lg px-2 py-1.5 text-[11px] font-medium transition sm:min-h-0 sm:gap-1.5 sm:px-3 sm:text-xs"
          >
            <Server className="h-3.5 w-3.5 shrink-0" />
            <span className="truncate">模板({data.nodes.length})</span>
          </button>
          <button
            type="button"
            onClick={() => setSubTab('servers')}
            style={subTabStyle(subTab === 'servers')}
            className="inline-flex min-h-[38px] items-center justify-center gap-1 rounded-lg px-2 py-1.5 text-[11px] font-medium transition sm:min-h-0 sm:gap-1.5 sm:px-3 sm:text-xs"
          >
            <Activity className="h-3.5 w-3.5 shrink-0" />
            <span className="truncate">入站({data.discovered_inbounds.length})</span>
          </button>
        </div>

        <button
          type="button"
          disabled={syncing}
          onClick={handleSyncNow}
          className="btn-primary inline-flex w-full items-center justify-center gap-1.5 px-3.5 py-2.5 text-xs sm:w-auto sm:py-2"
        >
          <RefreshCw className={`h-3.5 w-3.5 ${syncing ? 'animate-spin' : ''}`} />
          立即同步 Xray & 采集流量
        </button>
      </div>

      {/* Global Metrics Bar */}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 sm:gap-4 lg:grid-cols-5">
        <div
          className="panel-card col-span-2 p-3.5 sm:col-span-1 sm:p-4"
          style={{ borderColor: 'var(--ok-border)', backgroundColor: 'var(--ok-soft)' }}
        >
          <div className="flex items-center justify-between">
            <p className="text-xs font-medium" style={{ color: 'var(--ok)' }}>
              当前实时在线
            </p>
            <Radio className="h-3.5 w-3.5" style={{ color: 'var(--ok)' }} />
          </div>
          <p className="mt-1 text-lg font-bold sm:mt-1.5 sm:text-xl" style={{ color: 'var(--ok)' }}>
            {online ? `${online.online_users_count} 人` : '—'}
          </p>
          <p className="mt-1 text-[11px]" style={{ color: 'var(--text-muted)' }}>
            {online ? `活跃 IP ${online.online_ips_count} 个` : '查询 Xray 中...'}
          </p>
        </div>

        <div className="panel-card p-3.5 sm:p-4">
          <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
            全站今日流量
          </p>
          <p className="mt-1 text-lg font-bold sm:mt-1.5 sm:text-xl">
            {formatBytes(gt.today_uplink_bytes + gt.today_downlink_bytes)}
          </p>
          <p className="mt-1 text-[11px]" style={{ color: 'var(--text-muted)' }}>
            ↑ {formatBytes(gt.today_uplink_bytes)} · ↓ {formatBytes(gt.today_downlink_bytes)}
          </p>
        </div>

        <div className="panel-card p-3.5 sm:p-4">
          <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
            全站本月流量
          </p>
          <p className="mt-1 text-lg font-bold sm:mt-1.5 sm:text-xl" style={{ color: 'var(--accent-text)' }}>
            {formatBytes(gt.month_uplink_bytes + gt.month_downlink_bytes)}
          </p>
          <p className="mt-1 text-[11px]" style={{ color: 'var(--text-muted)' }}>
            ↑ {formatBytes(gt.month_uplink_bytes)} · ↓ {formatBytes(gt.month_downlink_bytes)}
          </p>
        </div>

        <div className="panel-card p-3.5 sm:p-4">
          <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
            全站历史总流量
          </p>
          <p className="mt-1 text-lg font-bold sm:mt-1.5 sm:text-xl">
            {formatBytes(gt.total_uplink_bytes + gt.total_downlink_bytes)}
          </p>
          <p className="mt-1 text-[11px]" style={{ color: 'var(--text-muted)' }}>
            启用用户 {data.users.filter((u) => u.enabled).length} / {data.users.length}
          </p>
        </div>

        <div className="panel-card p-3.5 sm:p-4">
          <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
            已发现 Xray 入站
          </p>
          <p className="mt-1 text-lg font-bold sm:mt-1.5 sm:text-xl" style={{ color: 'var(--ok)' }}>
            {data.discovered_inbounds.length} 个
          </p>
          <p className="mt-1 text-[11px]" style={{ color: 'var(--text-muted)' }}>
            启用模板 {data.nodes.filter((n) => n.enabled).length} 条
          </p>
        </div>
      </div>

      {/* SubTab: Users & Online */}
      {subTab === 'users' && (
        <div className="space-y-6">
          {/* Live Online Users Card */}
          <div className="panel-card p-5">
            <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
              <div>
                <div className="flex flex-wrap items-center gap-2">
                  <span className="relative flex h-2.5 w-2.5 items-center justify-center">
                    {streamState === 'live' && (
                      <span
                        className="absolute inline-flex h-full w-full animate-ping rounded-full opacity-60"
                        style={{ backgroundColor: 'var(--ok)' }}
                      />
                    )}
                    <span
                      className="relative inline-flex h-2 w-2 rounded-full"
                      style={{
                        backgroundColor:
                          streamState === 'live'
                            ? 'var(--ok)'
                            : streamState === 'paused'
                              ? 'var(--text-muted)'
                              : 'var(--warn)',
                      }}
                    />
                  </span>
                  <h3 className="text-sm font-semibold">实时在线用户与活跃 IP</h3>
                  <span
                    className="rounded-full px-2 py-0.5 text-[10px] font-medium"
                    title="通过 SSE 每 3 秒共享采样，数据变化即时推送，切至后台自动暂停"
                    style={
                      streamState === 'live'
                        ? { backgroundColor: 'var(--ok-soft)', color: 'var(--ok)', border: '1px solid var(--ok-border)' }
                        : streamState === 'paused'
                          ? { backgroundColor: 'var(--surface-subtle)', color: 'var(--text-muted)', border: '1px solid var(--border)' }
                          : { backgroundColor: 'var(--warn-soft)', color: 'var(--warn)', border: '1px solid var(--warn-border)' }
                    }
                  >
                    {streamState === 'live'
                      ? 'SSE 实时'
                      : streamState === 'connecting'
                        ? '连接中…'
                        : streamState === 'reconnecting'
                          ? '重连中…'
                          : '已暂停'}
                  </span>
                </div>
                <p className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  来自 Xray <code>GetStatsOnlineIpList</code>（需开启 <code>statsUserOnline: true</code>）
                  {online?.timestamp ? ` · 最近更新：${formatDateTime(online.timestamp)}` : ''}
                </p>
              </div>
              <div className="flex items-center gap-3">
                <label
                  className="inline-flex cursor-pointer items-center gap-1.5 text-xs"
                  style={{ color: 'var(--text-muted)' }}
                  title="开启后通过 SSE 实时推送在线变更，切后台自动断开省资源"
                >
                  <input
                    type="checkbox"
                    checked={autoRefreshOnline}
                    onChange={(e) => setAutoRefreshOnline(e.target.checked)}
                  />
                  实时推送
                </label>
                <button
                  type="button"
                  disabled={loadingOnline}
                  onClick={() => void loadOnline()}
                  className="btn-secondary inline-flex items-center gap-1 px-2.5 py-1.5 text-xs"
                >
                  <RefreshCw className={`h-3 w-3 ${loadingOnline ? 'animate-spin' : ''}`} />
                  刷新在线
                </button>
              </div>
            </div>

            {online?.errors && online.errors.length > 0 && (
              <div
                className="mb-3 rounded-lg px-3 py-2 text-xs"
                style={{ backgroundColor: 'var(--warn-soft)', border: '1px solid var(--warn-border)', color: 'var(--warn)' }}
              >
                部分 Xray 服务端在线状态查询异常：{online.errors.join('；')}
              </div>
            )}

            {!online || online.users.length === 0 ? (
              <p
                className="rounded-lg border border-dashed py-5 text-center text-xs"
                style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}
              >
                当前暂无在线用户（或 Xray 尚未开启 statsUserOnline）
              </p>
            ) : (
              <div className="grid gap-3 md:grid-cols-2">
                {online.users.map((ou) => (
                  <div key={ou.user_id} className="panel-subtle p-3.5" style={{ borderColor: 'var(--ok-border)' }}>
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-xs font-semibold">{ou.email}</span>
                      <span
                        className="rounded-full px-2 py-0.5 text-[11px] font-medium"
                        style={{ backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }}
                      >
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
                            className="inline-flex items-center gap-1.5 rounded px-2 py-1 font-mono text-[11px]"
                            style={{ backgroundColor: 'var(--surface)', border: '1px solid var(--border)', color: 'var(--accent-text)' }}
                          >
                            <span>{item.ip}</span>
                            <span className="text-[10px]" style={{ color: 'var(--text-muted)' }}>
                              {item.server_name}
                            </span>
                          </span>
                        ))}
                      </div>
                    ) : (
                      <p className="mt-2 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        当前 Xray 版本仅返回在线计数，未返回 IP 列表
                      </p>
                    )}
                  </div>
                ))}
              </div>
            )}
          </div>

          <TrafficChart
            points={data.global_traffic_daily}
            title="近 30 天全站流量趋势"
            tzLabel={getBrowserTimezone().displayLabel}
          />

          <div className="panel-card overflow-hidden">
            <div className="border-b px-4 py-3.5 sm:px-5" style={{ borderColor: 'var(--border)' }}>
              <h3 className="text-sm font-semibold">全部用户管理</h3>
            </div>

            {/* Mobile & Tablet Cards (< lg) */}
            <div className="divide-y lg:hidden" style={{ borderColor: 'var(--border)' }}>
              {data.users.map((u) => {
                const protectedAdmin = u.is_seed_admin || u.id === currentUserId
                const ou = onlineByUserId.get(u.id)
                return (
                  <div key={u.id} className="space-y-3 p-4 text-xs">
                    <div className="flex flex-wrap items-start justify-between gap-2">
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="truncate font-semibold">{u.email}</span>
                          {u.is_seed_admin ? (
                            <span
                              className="rounded px-1.5 py-0.5 text-[10px] font-semibold"
                              style={{ backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }}
                            >
                              种子超管
                            </span>
                          ) : u.role === 'admin' ? (
                            <span
                              className="rounded px-1.5 py-0.5 text-[10px] font-semibold"
                              style={{ backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }}
                            >
                              管理员
                            </span>
                          ) : null}
                        </div>
                        <code className="mt-1 block truncate text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          {u.xray_uuid}
                        </code>
                      </div>
                      <div className="flex shrink-0 items-center gap-1.5">
                        <span
                          className="rounded-full px-2 py-0.5 text-[11px] font-medium"
                          style={
                            u.enabled
                              ? { backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }
                              : { backgroundColor: 'var(--danger-soft)', color: 'var(--danger)' }
                          }
                        >
                          {u.enabled ? '启用' : '禁用'}
                        </span>
                        {ou && ou.online_count > 0 ? (
                          <span
                            className="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium"
                            style={{ backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }}
                          >
                            <span className="h-1.5 w-1.5 rounded-full" style={{ backgroundColor: 'var(--ok)' }} />
                            {ou.online_count} IP
                          </span>
                        ) : (
                          <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                            离线
                          </span>
                        )}
                      </div>
                    </div>

                    <div className="panel-subtle grid grid-cols-3 gap-2 p-2.5 text-[11px]">
                      <div>
                        <span className="block" style={{ color: 'var(--text-muted)' }}>
                          公钥数
                        </span>
                        <span className="font-semibold">{u.public_key_count}</span>
                      </div>
                      <div>
                        <span className="block" style={{ color: 'var(--text-muted)' }}>
                          本月流量
                        </span>
                        <span className="font-semibold" style={{ color: 'var(--accent-text)' }}>
                          {formatBytes(u.month_uplink_bytes + u.month_downlink_bytes)}
                        </span>
                      </div>
                      <div>
                        <span className="block" style={{ color: 'var(--text-muted)' }}>
                          累计流量
                        </span>
                        <span className="font-semibold">
                          {formatBytes(u.total_uplink_bytes + u.total_downlink_bytes)}
                        </span>
                      </div>
                    </div>

                    <p className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      最近登录：{formatDateTime(u.last_login_at)}
                    </p>

                    <div className="grid grid-cols-2 gap-1.5 sm:flex sm:flex-wrap">
                      <button
                        type="button"
                        disabled={protectedAdmin && u.enabled}
                        onClick={async () => {
                          try {
                            const res = await api.toggleUser(u.id, !u.enabled)
                            onNotice(res.sync_warning || `已${u.enabled ? '禁用并踢出' : '启用'} ${u.email}`, res.sync_warning ? 'warn' : 'ok')
                            await loadOverview()
                          } catch (e) {
                            onNotice(e instanceof Error ? e.message : '操作失败', 'err')
                          }
                        }}
                        className="btn-secondary py-1.5 text-center text-xs sm:px-3"
                      >
                        {u.enabled ? '禁用账号' : '启用账号'}
                      </button>
                      <button
                        type="button"
                        disabled={protectedAdmin && u.role === 'admin'}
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
                        className="btn-secondary inline-flex items-center justify-center gap-1 py-1.5 text-xs sm:px-3"
                      >
                        <Shield className="h-3 w-3" />
                        {u.role === 'admin' ? '降级用户' : '设为管理'}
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
                        className="btn-secondary py-1.5 text-center text-xs sm:px-3"
                        style={{ color: 'var(--warn)', borderColor: 'var(--warn-border)', backgroundColor: 'var(--warn-soft)' }}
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
                        className="btn-secondary py-1.5 text-center text-xs sm:px-3"
                      >
                        重置 Token
                      </button>
                    </div>
                  </div>
                )
              })}
            </div>

            {/* Desktop Table (>= lg) */}
            <div className="hidden overflow-x-auto lg:block">
              <table className="w-full text-left text-xs">
                <thead style={{ backgroundColor: 'var(--surface-subtle)', color: 'var(--text-muted)' }}>
                  <tr className="border-b" style={{ borderColor: 'var(--border)' }}>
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
                <tbody>
                  {data.users.map((u) => {
                    const protectedAdmin = u.is_seed_admin || u.id === currentUserId
                    const ou = onlineByUserId.get(u.id)
                    return (
                      <tr key={u.id} className="border-b last:border-b-0" style={{ borderColor: 'var(--border)' }}>
                        <td className="px-4 py-3">
                          <div className="flex items-center gap-2">
                            <span className="font-medium">{u.email}</span>
                            {u.is_seed_admin ? (
                              <span
                                className="rounded px-1.5 py-0.5 text-[10px] font-semibold"
                                style={{ backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }}
                              >
                                种子超管
                              </span>
                            ) : u.role === 'admin' ? (
                              <span
                                className="rounded px-1.5 py-0.5 text-[10px] font-semibold"
                                style={{ backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }}
                              >
                                管理员
                              </span>
                            ) : null}
                          </div>
                          <code className="mt-0.5 block text-[11px]" style={{ color: 'var(--text-muted)' }}>
                            {u.xray_uuid}
                          </code>
                        </td>
                        <td className="px-4 py-3">
                          <span
                            className="rounded-full px-2 py-0.5 text-[11px] font-medium"
                            style={
                              u.enabled
                                ? { backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }
                                : { backgroundColor: 'var(--danger-soft)', color: 'var(--danger)' }
                            }
                          >
                            {u.enabled ? '启用' : '禁用'}
                          </span>
                        </td>
                        <td className="px-4 py-3">
                          {!ou || ou.online_count === 0 ? (
                            <span style={{ color: 'var(--text-muted)' }}>离线</span>
                          ) : (
                            <span
                              title={ou.ips.map((i) => `${i.ip} (${i.server_name})`).join('\n')}
                              className="inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-[11px] font-medium"
                              style={{ backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }}
                            >
                              <span className="h-1.5 w-1.5 rounded-full" style={{ backgroundColor: 'var(--ok)' }} />
                              在线 · {ou.online_count} IP
                            </span>
                          )}
                        </td>
                        <td className="px-4 py-3">{u.public_key_count}</td>
                        <td className="px-4 py-3 font-medium" style={{ color: 'var(--accent-text)' }}>
                          {formatBytes(u.month_uplink_bytes + u.month_downlink_bytes)}
                        </td>
                        <td className="px-4 py-3">
                          {formatBytes(u.total_uplink_bytes + u.total_downlink_bytes)}
                        </td>
                        <td className="px-4 py-3" style={{ color: 'var(--text-muted)' }}>
                          {formatDateTime(u.last_login_at)}
                        </td>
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
                              className="btn-secondary px-2 py-1 text-[11px]"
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
                              className="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-[11px]"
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
                              className="btn-secondary px-2 py-1 text-[11px]"
                              style={{ color: 'var(--warn)', borderColor: 'var(--warn-border)', backgroundColor: 'var(--warn-soft)' }}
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
                              className="btn-secondary px-2 py-1 text-[11px]"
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

      {/* SubTab: Pure Mihomo Node Templates */}
      {subTab === 'nodes' && (
        <div className="grid gap-4 sm:gap-6 lg:grid-cols-5">
          {/* Left: Node templates CRUD */}
          <div className="min-w-0 space-y-4 sm:space-y-6 lg:col-span-3">
            <div className="panel-card p-4 sm:p-5">
              <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
                <div>
                  <h3 className="text-sm font-semibold">Mihomo 节点配置模板</h3>
                  <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                    仅需维护 Mihomo 单节点 YAML 模板（含 <code style={{ color: 'var(--accent-text)' }}>{'{{UUID}}'}</code>），无需绑定 Inbound；Xray 用户会自动同步至全部受支持的 Inbound。
                  </p>
                </div>
                <button
                  type="button"
                  onClick={() => openCreateNode()}
                  className="btn-primary inline-flex items-center gap-1.5 px-3 py-1.5 text-xs"
                >
                  <Plus className="h-3.5 w-3.5" />
                  新增节点模板
                </button>
              </div>

              {showNodeForm && (
                <form
                  onSubmit={handleSaveNode}
                  className="panel-subtle mb-6 space-y-4 p-4"
                  style={{ borderColor: 'var(--accent-border)' }}
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <h4 className="text-xs font-semibold" style={{ color: 'var(--accent-text)' }}>
                      {editingNode ? `编辑节点模板：${editingNode.name}` : '新增 Mihomo 节点模板'}
                    </h4>
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        一键填入参考：
                      </span>
                      {data.node_presets.map((p) => (
                        <button
                          key={p.id}
                          type="button"
                          onClick={() => applyPreset(p)}
                          className="btn-secondary px-2 py-1 text-[11px]"
                        >
                          {p.label}
                        </button>
                      ))}
                    </div>
                  </div>

                  <div className="grid gap-3 sm:grid-cols-3">
                    <div className="sm:col-span-2">
                      <label className="mb-1 block text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        展示名称（选填，留空自动使用 YAML 中的 name）
                      </label>
                      <input
                        value={nodeForm.name}
                        onChange={(e) => setNodeForm({ ...nodeForm, name: e.target.value })}
                        placeholder="例如：JP-Tokyo-Reality（留空自动读取 YAML name）"
                        className="panel-input w-full px-3 py-2 text-base sm:text-xs"
                      />
                    </div>
                    <div className="flex items-end gap-3">
                      <div className="w-20">
                        <label className="mb-1 block text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          排序
                        </label>
                        <input
                          type="number"
                          value={nodeForm.sort_order}
                          onChange={(e) => setNodeForm({ ...nodeForm, sort_order: Number(e.target.value) })}
                          className="panel-input w-full px-2.5 py-2 text-base sm:text-xs"
                        />
                      </div>
                      <label className="mb-2 inline-flex items-center gap-1.5 text-xs">
                        <input
                          type="checkbox"
                          checked={nodeForm.enabled}
                          onChange={(e) => setNodeForm({ ...nodeForm, enabled: e.target.checked })}
                        />
                        启用
                      </label>
                    </div>
                  </div>

                  <div>
                    <label className="mb-1 block text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      Mihomo 单节点 YAML 模板（必填 <code>name</code> / <code>type</code> / <code>server</code> / <code>port</code>，且包含 <code>{'{{UUID}}'}</code>）
                    </label>
                    <textarea
                      required
                      rows={13}
                      value={nodeForm.mihomo_yaml_template}
                      onChange={(e) => setNodeForm({ ...nodeForm, mihomo_yaml_template: e.target.value })}
                      className="panel-input w-full p-3 font-mono text-base leading-relaxed sm:text-xs"
                    />
                  </div>

                  <div className="flex justify-end gap-2">
                    <button
                      type="button"
                      onClick={() => setShowNodeForm(false)}
                      className="btn-secondary flex-1 py-2 text-xs sm:flex-none sm:px-3 sm:py-1.5"
                    >
                      取消
                    </button>
                    <button type="submit" className="btn-primary flex-1 py-2 text-xs sm:flex-none sm:px-4 sm:py-1.5">
                      保存模板
                    </button>
                  </div>
                </form>
              )}

              {data.nodes.length === 0 ? (
                <p
                  className="rounded-lg border border-dashed py-8 text-center text-xs"
                  style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}
                >
                  还没有配置节点模板。点击「新增节点模板」或从参考中一键导入。
                </p>
              ) : (
                <>
                  {/* Mobile cards (< sm) */}
                  <div className="space-y-2.5 sm:hidden">
                    {data.nodes.map((n) => (
                      <div key={n.id} className="panel-subtle space-y-2.5 p-3 text-xs">
                        <div className="flex items-center justify-between gap-2">
                          <div className="flex min-w-0 items-center gap-2">
                            <span className="truncate font-semibold">{n.name}</span>
                            <span
                              className="shrink-0 rounded px-1.5 py-0.5 text-[10px] font-semibold uppercase"
                              style={{ backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }}
                            >
                              {n.protocol || 'proxy'}
                            </span>
                          </div>
                          <span
                            className="shrink-0 rounded-full px-2 py-0.5 text-[10px] font-medium"
                            style={
                              n.enabled
                                ? { backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }
                                : { backgroundColor: 'var(--surface)', color: 'var(--text-muted)' }
                            }
                          >
                            {n.enabled ? '启用' : '停用'} · #{n.sort_order}
                          </span>
                        </div>
                        <div className="flex gap-2">
                          <button
                            type="button"
                            onClick={() => openEditNode(n)}
                            className="btn-secondary inline-flex flex-1 items-center justify-center gap-1 py-1.5 text-xs"
                          >
                            <Edit3 className="h-3.5 w-3.5" />
                            编辑
                          </button>
                          <button
                            type="button"
                            onClick={() => handleDeleteNode(n)}
                            className="btn-danger inline-flex flex-1 items-center justify-center gap-1 py-1.5 text-xs"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                            删除
                          </button>
                        </div>
                      </div>
                    ))}
                  </div>

                  {/* Tablet/Desktop table (>= sm) */}
                  <div className="hidden overflow-x-auto sm:block">
                    <table className="w-full text-left text-xs">
                    <thead>
                      <tr className="border-b" style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}>
                        <th className="py-2.5 pr-4 font-medium">节点名称</th>
                        <th className="py-2.5 pr-4 font-medium">类型</th>
                        <th className="py-2.5 pr-4 font-medium">排序</th>
                        <th className="py-2.5 pr-4 font-medium">状态</th>
                        <th className="py-2.5 text-right font-medium">操作</th>
                      </tr>
                    </thead>
                    <tbody>
                      {data.nodes.map((n) => (
                        <tr key={n.id} className="border-b last:border-b-0" style={{ borderColor: 'var(--border)' }}>
                          <td className="py-3 pr-4 font-medium">{n.name}</td>
                          <td className="py-3 pr-4">
                            <span
                              className="rounded px-1.5 py-0.5 text-[10px] font-semibold uppercase"
                              style={{ backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }}
                            >
                              {n.protocol || 'proxy'}
                            </span>
                          </td>
                          <td className="py-3 pr-4" style={{ color: 'var(--text-muted)' }}>
                            {n.sort_order}
                          </td>
                          <td className="py-3 pr-4">
                            <span
                              className="rounded-full px-2 py-0.5 text-[11px] font-medium"
                              style={
                                n.enabled
                                  ? { backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }
                                  : { backgroundColor: 'var(--surface-subtle)', color: 'var(--text-muted)' }
                              }
                            >
                              {n.enabled ? '启用' : '停用'}
                            </span>
                          </td>
                          <td className="py-3 text-right">
                            <div className="inline-flex gap-1.5">
                              <button
                                type="button"
                                onClick={() => openEditNode(n)}
                                className="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-[11px]"
                              >
                                <Edit3 className="h-3 w-3" />
                                编辑
                              </button>
                              <button
                                type="button"
                                onClick={() => handleDeleteNode(n)}
                                className="btn-danger inline-flex items-center gap-1 px-2 py-1 text-[11px]"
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
                </>
              )}
            </div>
          </div>

          {/* Right: Mihomo Template Reference Panel */}
          <div className="min-w-0 space-y-4 lg:col-span-2">
            <div className="panel-card p-4 sm:p-5">
              <div className="mb-3 flex items-center gap-2">
                <BookOpen className="h-4 w-4" style={{ color: 'var(--accent-text)' }} />
                <h3 className="text-sm font-semibold">Mihomo 节点模板配置参考</h3>
              </div>
              <p className="mb-3 text-xs" style={{ color: 'var(--text-muted)' }}>
                所有模板只需将用户 UUID 留作 <code>{'{{UUID}}'}</code> 占位符，其余字段与标准 Mihomo <code>proxies</code> 单节点配置完全一致。
              </p>

              <div className="mb-3 flex flex-wrap gap-1.5">
                {data.node_presets.map((p) => {
                  const active = activeRefPreset?.id === p.id
                  return (
                    <button
                      key={p.id}
                      type="button"
                      onClick={() => setSelectedRefPreset(p.id)}
                      style={subTabStyle(active)}
                      className="rounded-lg px-2.5 py-1 text-[11px] font-medium transition"
                    >
                      {p.label}
                    </button>
                  )
                })}
              </div>

              {activeRefPreset && (
                <div className="space-y-2.5">
                  <p className="text-xs" style={{ color: 'var(--text-secondary)' }}>
                    {activeRefPreset.summary}
                  </p>
                  <CodeBlock
                    code={activeRefPreset.template}
                    language="yaml"
                    className="text-[11px]"
                  />
                  <div className="flex items-center justify-end gap-2">
                    <CopyButton text={activeRefPreset.template} label="复制参考" />
                    <button
                      type="button"
                      onClick={() => openCreateNode(activeRefPreset)}
                      className="btn-primary px-3 py-1.5 text-xs"
                    >
                      以此模板新建
                    </button>
                  </div>
                </div>
              )}
            </div>
          </div>
        </div>
      )}

      {/* SubTab: Auto-discovered Xray Inbounds, Servers, Inbound Traffic & Audit Logs */}
      {subTab === 'servers' && (
        <div className="space-y-6">
          {/* Auto-discovered supported Xray Inbounds */}
          <div className="panel-card p-5">
            <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
              <div>
                <h3 className="text-sm font-semibold">自动发现的受支持 Xray Inbound（ListInbounds）</h3>
                <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                  面板自动列出 Xray 中所有受支持的 <code>vless</code> / <code>vmess</code> 入站并同步全部启用用户（不做任何协议 flow 自动推导；若某入站使用 Vision 等流控，可在此显式指定 flow）。
                </p>
              </div>
            </div>

            {data.discovered_inbounds_errors && data.discovered_inbounds_errors.length > 0 && (
              <div
                className="mb-3 rounded-lg px-3 py-2 text-xs"
                style={{ backgroundColor: 'var(--warn-soft)', border: '1px solid var(--warn-border)', color: 'var(--warn)' }}
              >
                发现入站时存在异常：{data.discovered_inbounds_errors.join('；')}
              </div>
            )}

            {data.discovered_inbounds.length === 0 ? (
              <p
                className="rounded-lg border border-dashed py-6 text-center text-xs"
                style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}
              >
                暂未从 Xray gRPC 发现受支持的 vless / vmess 入站（请确认 Xray 已开启 HandlerService）
              </p>
            ) : (
              <>
                {/* Mobile inbound cards (< md) */}
                <div className="space-y-2.5 md:hidden">
                  {data.discovered_inbounds.map((ib) => {
                    const rowKey = `${ib.server_id}:${ib.tag}`
                    const isEditing = editingFlowKey === rowKey
                    return (
                      <div key={rowKey} className="panel-subtle space-y-2.5 p-3 text-xs">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex items-center gap-2">
                            <span className="font-mono font-semibold" style={{ color: 'var(--accent-text)' }}>
                              {ib.tag}
                            </span>
                            <span
                              className="rounded px-1.5 py-0.5 text-[10px] font-semibold uppercase"
                              style={{ backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }}
                            >
                              {ib.protocol}
                            </span>
                          </div>
                          <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                            {ib.server_name}
                          </span>
                        </div>
                        {isEditing ? (
                          <div className="space-y-2">
                            <input
                              value={editingFlowVal}
                              onChange={(e) => setEditingFlowVal(e.target.value)}
                              placeholder="留空或 xtls-rprx-vision"
                              className="panel-input w-full px-2.5 py-1.5 font-mono text-base sm:text-xs"
                            />
                            <div className="flex flex-wrap gap-1.5">
                              <button
                                type="button"
                                onClick={() => setEditingFlowVal('xtls-rprx-vision')}
                                className="btn-secondary px-2.5 py-1 text-[11px]"
                              >
                                Vision
                              </button>
                              <button
                                type="button"
                                onClick={() => setEditingFlowVal('')}
                                className="btn-secondary px-2.5 py-1 text-[11px]"
                              >
                                清空
                              </button>
                              <button
                                type="button"
                                onClick={() => void handleSaveInboundFlow(ib)}
                                className="btn-primary ml-auto px-3 py-1 text-[11px]"
                              >
                                保存
                              </button>
                              <button
                                type="button"
                                onClick={() => setEditingFlowKey(null)}
                                className="btn-secondary px-2.5 py-1 text-[11px]"
                              >
                                取消
                              </button>
                            </div>
                          </div>
                        ) : (
                          <div className="flex items-center justify-between gap-2">
                            <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                              Flow：<code style={{ color: ib.flow ? 'var(--text)' : 'var(--text-muted)' }}>{ib.flow || '（空）'}</code>
                            </span>
                            {ib.protocol === 'vless' && (
                              <button
                                type="button"
                                onClick={() => {
                                  setEditingFlowKey(rowKey)
                                  setEditingFlowVal(ib.flow || '')
                                }}
                                className="btn-secondary px-2.5 py-1 text-[11px]"
                              >
                                设置 Flow
                              </button>
                            )}
                          </div>
                        )}
                      </div>
                    )
                  })}
                </div>

                {/* Desktop inbound table (>= md) */}
                <div className="hidden overflow-x-auto md:block">
                  <table className="w-full text-left text-xs">
                  <thead>
                    <tr className="border-b" style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}>
                      <th className="py-2 pr-4 font-medium">服务器</th>
                      <th className="py-2 pr-4 font-medium">Inbound Tag</th>
                      <th className="py-2 pr-4 font-medium">协议</th>
                      <th className="py-2 pr-4 font-medium">显式 Flow</th>
                      <th className="py-2 text-right font-medium">配置</th>
                    </tr>
                  </thead>
                  <tbody>
                    {data.discovered_inbounds.map((ib) => {
                      const rowKey = `${ib.server_id}:${ib.tag}`
                      const isEditing = editingFlowKey === rowKey
                      return (
                        <tr key={rowKey} className="border-b last:border-b-0" style={{ borderColor: 'var(--border)' }}>
                          <td className="py-2.5 pr-4">{ib.server_name}</td>
                          <td className="py-2.5 pr-4 font-mono font-medium" style={{ color: 'var(--accent-text)' }}>
                            {ib.tag}
                          </td>
                          <td className="py-2.5 pr-4">
                            <span
                              className="rounded px-1.5 py-0.5 text-[10px] font-semibold uppercase"
                              style={{ backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }}
                            >
                              {ib.protocol}
                            </span>
                          </td>
                          <td className="py-2.5 pr-4">
                            {isEditing ? (
                              <div className="flex items-center gap-1.5">
                                <input
                                  value={editingFlowVal}
                                  onChange={(e) => setEditingFlowVal(e.target.value)}
                                  placeholder="留空或 xtls-rprx-vision"
                                  className="panel-input w-44 px-2 py-1 font-mono text-[11px]"
                                />
                                <button
                                  type="button"
                                  onClick={() => setEditingFlowVal('xtls-rprx-vision')}
                                  className="btn-secondary px-2 py-1 text-[10px]"
                                >
                                  Vision
                                </button>
                                <button
                                  type="button"
                                  onClick={() => setEditingFlowVal('')}
                                  className="btn-secondary px-2 py-1 text-[10px]"
                                >
                                  清空
                                </button>
                              </div>
                            ) : (
                              <code style={{ color: ib.flow ? 'var(--text)' : 'var(--text-muted)' }}>
                                {ib.flow || '（空）'}
                              </code>
                            )}
                          </td>
                          <td className="py-2.5 text-right">
                            {ib.protocol !== 'vless' ? (
                              <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                                —
                              </span>
                            ) : isEditing ? (
                              <div className="inline-flex gap-1.5">
                                <button
                                  type="button"
                                  onClick={() => void handleSaveInboundFlow(ib)}
                                  className="btn-primary px-2.5 py-1 text-[11px]"
                                >
                                  保存
                                </button>
                                <button
                                  type="button"
                                  onClick={() => setEditingFlowKey(null)}
                                  className="btn-secondary px-2 py-1 text-[11px]"
                                >
                                  取消
                                </button>
                              </div>
                            ) : (
                              <button
                                type="button"
                                onClick={() => {
                                  setEditingFlowKey(rowKey)
                                  setEditingFlowVal(ib.flow || '')
                                }}
                                className="btn-secondary px-2.5 py-1 text-[11px]"
                              >
                                设置 Flow
                              </button>
                            )}
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                  </table>
                </div>
              </>
            )}
          </div>

          {/* Inbound Traffic */}
          <div className="panel-card p-4 sm:p-5">
            <h3 className="mb-3 text-sm font-semibold">各 Inbound 入站流量统计</h3>
            {data.inbound_traffic.length === 0 ? (
              <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
                暂无入站流量数据
              </p>
            ) : (
              <>
                <div className="space-y-2.5 md:hidden">
                  {data.inbound_traffic.map((item) => (
                    <div key={`${item.server_id}-${item.inbound_tag}`} className="panel-subtle space-y-2 p-3 text-xs">
                      <div className="flex items-center justify-between">
                        <span className="font-mono font-semibold" style={{ color: 'var(--accent-text)' }}>
                          {item.inbound_tag}
                        </span>
                        <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          {item.server_name}
                        </span>
                      </div>
                      <div className="grid grid-cols-3 gap-2 text-[11px]">
                        <div>
                          <span className="block" style={{ color: 'var(--text-muted)' }}>
                            今日
                          </span>
                          <span className="font-semibold">
                            {formatBytes(item.today_uplink_bytes + item.today_downlink_bytes)}
                          </span>
                        </div>
                        <div>
                          <span className="block" style={{ color: 'var(--text-muted)' }}>
                            本月
                          </span>
                          <span className="font-semibold" style={{ color: 'var(--accent-text)' }}>
                            {formatBytes(item.month_uplink_bytes + item.month_downlink_bytes)}
                          </span>
                        </div>
                        <div>
                          <span className="block" style={{ color: 'var(--text-muted)' }}>
                            累计
                          </span>
                          <span className="font-semibold">
                            {formatBytes(item.total_uplink_bytes + item.total_downlink_bytes)}
                          </span>
                        </div>
                      </div>
                    </div>
                  ))}
                </div>
                <div className="hidden overflow-x-auto md:block">
                  <table className="w-full text-left text-xs">
                  <thead>
                    <tr className="border-b" style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}>
                      <th className="py-2 pr-4 font-medium">服务器</th>
                      <th className="py-2 pr-4 font-medium">Inbound Tag</th>
                      <th className="py-2 pr-4 font-medium">今日流量</th>
                      <th className="py-2 pr-4 font-medium">本月流量</th>
                      <th className="py-2 font-medium">历史累计</th>
                    </tr>
                  </thead>
                  <tbody>
                    {data.inbound_traffic.map((item) => (
                      <tr
                        key={`${item.server_id}-${item.inbound_tag}`}
                        className="border-b last:border-b-0"
                        style={{ borderColor: 'var(--border)' }}
                      >
                        <td className="py-2.5 pr-4">{item.server_name}</td>
                        <td className="py-2.5 pr-4 font-mono" style={{ color: 'var(--accent-text)' }}>
                          {item.inbound_tag}
                        </td>
                        <td className="py-2.5 pr-4">{formatBytes(item.today_uplink_bytes + item.today_downlink_bytes)}</td>
                        <td className="py-2.5 pr-4 font-medium" style={{ color: 'var(--accent-text)' }}>
                          {formatBytes(item.month_uplink_bytes + item.month_downlink_bytes)}
                        </td>
                        <td className="py-2.5">{formatBytes(item.total_uplink_bytes + item.total_downlink_bytes)}</td>
                      </tr>
                    ))}
                  </tbody>
                  </table>
                </div>
              </>
            )}
          </div>

          {/* Xray Servers */}
          <div className="panel-card p-5">
            <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
              <div>
                <div className="flex flex-wrap items-center gap-2">
                  <h3 className="text-sm font-semibold">Xray gRPC 服务器列表（预留多 VPS 扩展）</h3>
                  {data.xray_latest_release?.version ? (
                    <a
                      href={data.xray_latest_release.url || 'https://github.com/XTLS/Xray-core/releases/latest'}
                      target="_blank"
                      rel="noreferrer"
                      className="inline-flex items-center gap-1 rounded-full px-2.5 py-0.5 font-mono text-[11px] font-medium transition hover:opacity-85"
                      style={{ backgroundColor: 'var(--accent-soft)', border: '1px solid var(--accent-border)', color: 'var(--accent-text)' }}
                    >
                      Xray-core GitHub 最新：{data.xray_latest_release.version}
                      <ExternalLink className="h-3 w-3" />
                    </a>
                  ) : data.xray_latest_release?.error ? (
                    <span
                      className="rounded-full px-2 py-0.5 text-[10px]"
                      style={{ backgroundColor: 'var(--surface-subtle)', color: 'var(--text-muted)' }}
                    >
                      GitHub 最新版暂不可查：{data.xray_latest_release.error}
                    </span>
                  ) : null}
                </div>
                <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                  单机模式默认连接 127.0.0.1:10085；后续新增海外 VPS 时可直接添加内网 gRPC 地址
                </p>
              </div>
              <button
                type="button"
                onClick={openCreateServer}
                className="btn-secondary inline-flex items-center gap-1.5 px-3 py-1.5 text-xs"
              >
                <Plus className="h-3.5 w-3.5" />
                新增服务器
              </button>
            </div>

            {showServerForm && (
              <form onSubmit={handleSaveServer} className="panel-subtle mb-5 grid gap-3 p-4 sm:grid-cols-4">
                <input
                  required
                  value={serverForm.name}
                  onChange={(e) => setServerForm({ ...serverForm, name: e.target.value })}
                  placeholder="名称（如 local / jp-01）"
                  className="panel-input px-3 py-2 text-xs"
                />
                <input
                  required
                  value={serverForm.grpc_addr}
                  onChange={(e) => setServerForm({ ...serverForm, grpc_addr: e.target.value })}
                  placeholder="127.0.0.1:10085"
                  className="panel-input px-3 py-2 font-mono text-xs"
                />
                <label className="inline-flex items-center gap-2 text-xs">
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
                    className="btn-secondary px-3 py-1.5 text-xs"
                  >
                    取消
                  </button>
                  <button type="submit" className="btn-primary px-3 py-1.5 text-xs">
                    保存
                  </button>
                </div>
              </form>
            )}

            <div className="space-y-3">
              {data.servers.map((sv) => {
                const rt = data.server_runtime?.[String(sv.id)]
                const curVer = rt?.xray_version || ''
                const latestVer = data.xray_latest_release?.version || ''
                const isUpToDate =
                  curVer !== '' && latestVer !== '' && curVer.toLowerCase() === latestVer.toLowerCase()
                const hasUpdate =
                  curVer !== '' && latestVer !== '' && curVer.toLowerCase() !== latestVer.toLowerCase()

                return (
                  <div
                    key={sv.id}
                    className="panel-subtle flex flex-wrap items-center justify-between gap-3 p-3.5 text-xs"
                  >
                    <div>
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="font-semibold">{sv.name}</span>
                        <code style={{ color: 'var(--accent-text)' }}>{sv.grpc_addr}</code>
                        <span
                          className="rounded-full px-2 py-0.5 text-[10px] font-medium"
                          style={
                            !sv.enabled
                              ? { backgroundColor: 'var(--surface)', color: 'var(--text-muted)' }
                              : sv.last_error
                                ? { backgroundColor: 'var(--danger-soft)', color: 'var(--danger)' }
                                : sv.last_seen_at
                                  ? { backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }
                                  : { backgroundColor: 'var(--warn-soft)', color: 'var(--warn)' }
                          }
                        >
                          {!sv.enabled ? '已停用' : sv.last_error ? '异常' : sv.last_seen_at ? '正常' : '待探测'}
                        </span>

                        {curVer ? (
                          <span
                            className="rounded px-2 py-0.5 font-mono text-[10px] font-medium"
                            style={{ backgroundColor: 'var(--surface)', border: '1px solid var(--border)' }}
                          >
                            Xray {curVer}
                          </span>
                        ) : rt?.version_note ? (
                          <span className="text-[10px]" style={{ color: 'var(--text-muted)' }}>
                            {rt.version_note}
                          </span>
                        ) : null}

                        {isUpToDate && (
                          <span
                            className="rounded-full px-2 py-0.5 text-[10px] font-medium"
                            style={{ backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }}
                          >
                            已是最新
                          </span>
                        )}
                        {hasUpdate && (
                          <a
                            href={data.xray_latest_release.url || 'https://github.com/XTLS/Xray-core/releases/latest'}
                            target="_blank"
                            rel="noreferrer"
                            className="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[10px] font-medium hover:opacity-85"
                            style={{ backgroundColor: 'var(--warn-soft)', border: '1px solid var(--warn-border)', color: 'var(--warn)' }}
                          >
                            可更新至 {latestVer}
                            <ExternalLink className="h-2.5 w-2.5" />
                          </a>
                        )}
                      </div>
                      <p className="mt-1 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        最近健康时间：{formatDateTime(sv.last_seen_at)}
                        {rt && rt.uptime_sec > 0 ? ` · 运行时长：${formatUptime(rt.uptime_sec)}` : ''}
                        {rt && rt.alloc_bytes > 0 ? ` · 内存：${formatBytes(rt.alloc_bytes)}` : ''}
                        {sv.last_error ? ` · 错误：${sv.last_error}` : ''}
                      </p>
                    </div>
                    <button
                      type="button"
                      onClick={() => openEditServer(sv)}
                      className="btn-secondary px-2.5 py-1 text-[11px]"
                    >
                      编辑
                    </button>
                  </div>
                )
              })}
            </div>
          </div>

          {/* Audit Logs */}
          <div className="panel-card p-4 sm:p-5">
            <h3 className="mb-3 text-sm font-semibold">最近操作审计日志</h3>

            <div className="space-y-2 md:hidden">
              {data.audit_logs.map((l) => (
                <div key={l.id} className="panel-subtle space-y-1 p-3 text-xs">
                  <div className="flex flex-wrap items-center justify-between gap-1.5">
                    <span className="font-mono font-semibold" style={{ color: 'var(--accent-text)' }}>
                      {l.action}
                    </span>
                    <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      {formatDateTime(l.created_at)}
                    </span>
                  </div>
                  <p className="truncate text-[11px]">
                    {l.actor_email} → {l.target}
                  </p>
                  {l.detail && (
                    <p className="truncate text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      {l.detail}
                    </p>
                  )}
                </div>
              ))}
            </div>

            <div className="hidden overflow-x-auto md:block">
              <table className="w-full text-left text-xs">
                <thead>
                  <tr className="border-b" style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}>
                    <th className="py-2 pr-4 font-medium">时间</th>
                    <th className="py-2 pr-4 font-medium">操作者</th>
                    <th className="py-2 pr-4 font-medium">动作</th>
                    <th className="py-2 pr-4 font-medium">对象</th>
                    <th className="py-2 font-medium">详情</th>
                  </tr>
                </thead>
                <tbody>
                  {data.audit_logs.map((l) => (
                    <tr key={l.id} className="border-b last:border-b-0" style={{ borderColor: 'var(--border)' }}>
                      <td className="py-2 pr-4 whitespace-nowrap" style={{ color: 'var(--text-muted)' }}>
                        {formatDateTime(l.created_at)}
                      </td>
                      <td className="py-2 pr-4">{l.actor_email}</td>
                      <td className="py-2 pr-4 font-mono" style={{ color: 'var(--accent-text)' }}>
                        {l.action}
                      </td>
                      <td className="py-2 pr-4">{l.target}</td>
                      <td className="py-2" style={{ color: 'var(--text-muted)' }}>
                        {l.detail}
                      </td>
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
