import { useCallback, useEffect, useEffectEvent, useMemo, useRef, useState } from 'react'
import { Activity, Radio, RefreshCw, Server, Users } from 'lucide-react'
import {
  AdminNode,
  AdminOverviewResponse,
  api,
  formatBytes,
  OnlineSnapshot,
  OnlineUser,
  ServerInbound,
  ServerInfo,
} from '../api/client'
import { AdminNodesTab } from '../components/AdminNodesTab'
import { AdminServersTab } from '../components/AdminServersTab'
import { AdminUsersTab } from '../components/AdminUsersTab'
import { ConfirmFn } from '../components/ConfirmDialog'
import { LiveStatus } from '../utils/favicon'

export type AdminSubTab = 'users' | 'nodes' | 'servers'

interface Props {
  currentUserId: number
  subTab?: AdminSubTab
  onSubTabChange?: (next: AdminSubTab) => void
  onNotice: (msg: string, tone?: 'ok' | 'warn' | 'err') => void
  onConfirm: ConfirmFn
  onStreamStateChange?: (state: LiveStatus | null) => void
  onStreamOwnedChange?: (owned: boolean) => void
  onUserRefresh?: () => void
}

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

export function AdminPage({
  currentUserId,
  subTab: controlledSubTab,
  onSubTabChange,
  onNotice,
  onConfirm,
  onStreamStateChange,
  onStreamOwnedChange,
  onUserRefresh,
}: Props) {
  const [data, setData] = useState<AdminOverviewResponse | null>(null)
  const [online, setOnline] = useState<OnlineSnapshot | null>(null)
  const [loadingOnline, setLoadingOnline] = useState(false)
  const [autoRefreshOnline, setAutoRefreshOnline] = useState(true)
  const [streamState, setStreamState] = useState<LiveStatus>('connecting')
  const [loading, setLoading] = useState(true)
  const [internalSubTab, setInternalSubTab] = useState<AdminSubTab>('users')
  const [syncing, setSyncing] = useState(false)

  const overviewInFlightRef = useRef<Promise<void> | null>(null)
  const overviewRefreshTimerRef = useRef<number | null>(null)
  const overviewEchoSuppressUntilRef = useRef<number>(0)

  const subTab = controlledSubTab ?? internalSubTab
  const setSubTab = useCallback(
    (next: AdminSubTab) => {
      if (onSubTabChange) {
        onSubTabChange(next)
      } else {
        setInternalSubTab(next)
      }
    },
    [onSubTabChange],
  )

  const loadOverview = useCallback(
    async (opts?: { refreshXray?: boolean; fromSSE?: boolean }) => {
      // Cancel any queued SSE debounce timer since we are fetching fresh state right now.
      if (overviewRefreshTimerRef.current !== null) {
        window.clearTimeout(overviewRefreshTimerRef.current)
        overviewRefreshTimerRef.current = null
      }
      if (!opts?.refreshXray && overviewInFlightRef.current) {
        return overviewInFlightRef.current
      }
      let task: Promise<void> | null = null
      task = (async () => {
        try {
          const res = await api.getAdminOverview(opts)
          if (!opts?.fromSSE) {
            // One-shot token: suppresses at most 1 trailing SSE echo of a local mutation
            // within 800ms; any subsequent external event is never dropped.
            overviewEchoSuppressUntilRef.current = Date.now() + 800
          }
          setData(res)
        } catch (e) {
          onNotice(e instanceof Error ? e.message : '加载管理员总览失败', 'err')
        } finally {
          setLoading(false)
          if (overviewInFlightRef.current === task) {
            overviewInFlightRef.current = null
          }
        }
      })()
      if (!opts?.refreshXray) {
        overviewInFlightRef.current = task
      }
      return task
    },
    [onNotice],
  )

  const reloadOverviewCached = useCallback(() => loadOverview({ refreshXray: false }), [loadOverview])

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
    // Use cached Xray runtime state on initial open so AdminPage renders in <10ms.
    void loadOverview({ refreshXray: false })
  }, [loadOverview])

  // Multiplexed real-time Admin SSE stream (online status + sync/traffic/audit refresh events)
  // with Page Visibility pause/resume (zero polling when tab is hidden or toggled off).
  const onAdminSSENotice = useEffectEvent((msg: string) => {
    onNotice(msg, 'ok')
  })
  const onAdminSSERefreshUser = useEffectEvent(() => {
    onUserRefresh?.()
  })
  const onAdminSSELoadOverview = useEffectEvent(() => {
    void loadOverview({ refreshXray: false, fromSSE: true })
  })
  const onAdminSSEPollOnline = useEffectEvent(() => {
    void loadOnline()
  })
  useEffect(() => {
    if (!autoRefreshOnline) {
      setStreamState('paused')
      return
    }
    if (typeof EventSource === 'undefined') {
      const timer = setInterval(() => onAdminSSEPollOnline(), 5000)
      return () => clearInterval(timer)
    }

    let es: EventSource | null = null
    let disposed = false
    let errorCount = 0

    const scheduleOverviewRefresh = () => {
      if (disposed || overviewRefreshTimerRef.current !== null) return
      if (overviewEchoSuppressUntilRef.current > Date.now()) {
        overviewEchoSuppressUntilRef.current = 0
        return
      }
      overviewRefreshTimerRef.current = window.setTimeout(() => {
        overviewRefreshTimerRef.current = null
        if (!disposed) {
          onAdminSSELoadOverview()
        }
      }, 250)
    }

    const closeStream = () => {
      if (es) {
        es.close()
        es = null
      }
    }

    const connectStream = () => {
      if (disposed || es || document.hidden) return
      if (typeof navigator !== 'undefined' && !navigator.onLine) {
        setStreamState('disconnected')
        return
      }
      setStreamState('connecting')
      const source = new EventSource('/api/admin/online/stream', { withCredentials: true })
      es = source

      source.onopen = () => {
        errorCount = 0
        if (!disposed) setStreamState('live')
      }
      source.addEventListener('online', (evt) => {
        if (disposed) return
        errorCount = 0
        try {
          const snap = JSON.parse((evt as MessageEvent).data) as OnlineSnapshot
          setOnline(snap)
          setStreamState('live')
        } catch {
          // Ignore malformed event payload
        }
      })
      source.addEventListener('refresh', (evt) => {
        if (disposed) return
        try {
          const ev = JSON.parse((evt as MessageEvent).data) as { reason?: string; target?: string }
          if (ev.reason === 'jit_register' && ev.target) {
            onAdminSSENotice(`新用户 ${ev.target} 已完成首次登录开通`)
          }
        } catch {
          // Ignore malformed metadata; still refresh overview
        }
        scheduleOverviewRefresh()
        onAdminSSERefreshUser()
      })
      source.onerror = () => {
        if (disposed) return
        errorCount += 1
        if ((typeof navigator !== 'undefined' && !navigator.onLine) || errorCount >= 3) {
          setStreamState('disconnected')
          if (errorCount === 3 && (typeof navigator === 'undefined' || navigator.onLine)) {
            void api.getAdminOnline().catch(() => {})
          }
        } else {
          setStreamState('reconnecting')
        }
      }
    }

    const handleVisibility = () => {
      if (document.hidden) {
        closeStream()
        setStreamState('paused')
      } else {
        scheduleOverviewRefresh()
        connectStream()
      }
    }

    const handleOffline = () => {
      if (!disposed) setStreamState('disconnected')
    }

    const handleOnline = () => {
      if (disposed || document.hidden) return
      errorCount = 0
      closeStream()
      connectStream()
    }

    if (document.hidden) {
      setStreamState('paused')
    } else {
      connectStream()
    }

    document.addEventListener('visibilitychange', handleVisibility)
    window.addEventListener('offline', handleOffline)
    window.addEventListener('online', handleOnline)
    return () => {
      disposed = true
      document.removeEventListener('visibilitychange', handleVisibility)
      window.removeEventListener('offline', handleOffline)
      window.removeEventListener('online', handleOnline)
      if (overviewRefreshTimerRef.current !== null) {
        window.clearTimeout(overviewRefreshTimerRef.current)
        overviewRefreshTimerRef.current = null
      }
      closeStream()
    }
  }, [autoRefreshOnline])

  useEffect(() => {
    onStreamStateChange?.(streamState)
  }, [streamState, onStreamStateChange])

  useEffect(() => {
    onStreamOwnedChange?.(autoRefreshOnline)
  }, [autoRefreshOnline, onStreamOwnedChange])

  useEffect(() => {
    return () => {
      onStreamStateChange?.(null)
      onStreamOwnedChange?.(false)
    }
  }, [onStreamStateChange, onStreamOwnedChange])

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
      // triggerXraySync 已在后端完成全量 Inbound 发现与用户对账，无需 refreshXray=true 二次探测
      await loadOverview({ refreshXray: false })
      await loadOnline()
    } catch (e) {
      onNotice(e instanceof Error ? e.message : '同步失败', 'err')
    } finally {
      setSyncing(false)
    }
  }

  const handleRefreshOnline = useCallback(() => {
    void loadOnline()
  }, [loadOnline])

  const patchNodes = useCallback((updater: (prev: AdminNode[]) => AdminNode[]) => {
    setData((prev) => (prev ? { ...prev, nodes: updater(prev.nodes) } : prev))
  }, [])

  const patchServers = useCallback((updater: (prev: ServerInfo[]) => ServerInfo[]) => {
    setData((prev) => (prev ? { ...prev, servers: updater(prev.servers) } : prev))
  }, [])

  const patchInbounds = useCallback((updater: (prev: ServerInbound[]) => ServerInbound[]) => {
    setData((prev) => (prev ? { ...prev, server_inbounds: updater(prev.server_inbounds) } : prev))
  }, [])

  const navigateToServers = useCallback(() => setSubTab('servers'), [setSubTab])

  const onlineByUserId = useMemo(
    () => new Map<number, OnlineUser>((online?.users ?? []).map((u) => [u.user_id, u])),
    [online],
  )
  const inboundById = useMemo(
    () => new Map<number, ServerInbound>((data?.server_inbounds ?? []).map((ib) => [ib.id, ib])),
    [data?.server_inbounds],
  )
  const inboundsByServer = useMemo(() => {
    const m = new Map<number, ServerInbound[]>()
    for (const ib of data?.server_inbounds ?? []) {
      const list = m.get(ib.server_id)
      if (list) {
        list.push(ib)
      } else {
        m.set(ib.server_id, [ib])
      }
    }
    return m
  }, [data?.server_inbounds])
  const enabledInboundsCount = useMemo(
    () => (data?.server_inbounds ?? []).filter((ib) => ib.server_enabled && ib.enabled).length,
    [data?.server_inbounds],
  )
  const readyNodesCount = useMemo(
    () => (data?.nodes ?? []).filter((n) => n.enabled && (n.inbound_ids?.length ?? 0) > 0).length,
    [data?.nodes],
  )
  const enabledUsersCount = useMemo(
    () => (data?.users ?? []).filter((u) => u.enabled).length,
    [data?.users],
  )

  if (loading || !data) {
    return (
      <div className="space-y-4 sm:space-y-6">
        <div className="flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
          <div className="grid grid-cols-3 gap-1.5 sm:flex sm:gap-2">
            {[0, 1, 2].map((i) => (
              <div key={i} className="skeleton h-9 w-full sm:h-8 sm:w-24" />
            ))}
          </div>
          <div className="skeleton h-9 w-full sm:w-44" />
        </div>
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 sm:gap-4 lg:grid-cols-5">
          {[0, 1, 2, 3, 4].map((i) => (
            <div key={i} className={`panel-card space-y-2 p-3.5 sm:p-4 ${i === 0 ? 'col-span-2 sm:col-span-1' : ''}`}>
              <div className="skeleton h-3 w-20" />
              <div className="skeleton h-6 w-24" />
              <div className="skeleton h-3 w-28" />
            </div>
          ))}
        </div>
        <div className="panel-card space-y-3 p-5">
          <div className="flex items-center justify-between">
            <div className="skeleton h-4 w-40" />
            <div className="skeleton h-7 w-28" />
          </div>
          <div className="skeleton h-20 w-full" />
        </div>
        <div className="panel-card space-y-3 p-5">
          <div className="skeleton h-4 w-32" />
          <div className="space-y-2.5">
            {[0, 1, 2].map((i) => (
              <div key={i} className="skeleton h-12 w-full" />
            ))}
          </div>
        </div>
      </div>
    )
  }

  const gt = data.global_traffic_totals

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
            <span className="truncate">
              入站({enabledInboundsCount}/{data.server_inbounds.length})
            </span>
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
            启用用户 {enabledUsersCount} / {data.users.length}
          </p>
        </div>

        <div className="panel-card p-3.5 sm:p-4">
          <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
            已启用 Xray 入站
          </p>
          <p className="mt-1 text-lg font-bold sm:mt-1.5 sm:text-xl" style={{ color: 'var(--ok)' }}>
            {enabledInboundsCount} / {data.server_inbounds.length} 个
          </p>
          <p className="mt-1 text-[11px]" style={{ color: 'var(--text-muted)' }}>
            就绪模板 {readyNodesCount} / {data.nodes.length} 条
          </p>
        </div>
      </div>

      {subTab === 'users' && (
        <AdminUsersTab
          currentUserId={currentUserId}
          data={data}
          online={online}
          loadingOnline={loadingOnline}
          autoRefreshOnline={autoRefreshOnline}
          streamState={streamState}
          onToggleAutoRefresh={setAutoRefreshOnline}
          onRefreshOnline={handleRefreshOnline}
          onlineByUserId={onlineByUserId}
          inboundById={inboundById}
          inboundsByServer={inboundsByServer}
          onReloadOverview={reloadOverviewCached}
          onNotice={onNotice}
          onConfirm={onConfirm}
        />
      )}

      {subTab === 'nodes' && (
        <AdminNodesTab
          data={data}
          inboundById={inboundById}
          inboundsByServer={inboundsByServer}
          onPatchNodes={patchNodes}
          onReloadOverview={reloadOverviewCached}
          onNavigateToServers={navigateToServers}
          onNotice={onNotice}
          onConfirm={onConfirm}
        />
      )}

      {subTab === 'servers' && (
        <AdminServersTab
          data={data}
          inboundsByServer={inboundsByServer}
          onPatchServers={patchServers}
          onPatchInbounds={patchInbounds}
          onReloadOverview={reloadOverviewCached}
          onNotice={onNotice}
          onConfirm={onConfirm}
        />
      )}
    </div>
  )
}
