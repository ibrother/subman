import { FormEvent, useCallback, useEffect, useRef, useState } from 'react'
import {
  Activity,
  AlertTriangle,
  BookOpen,
  Edit3,
  ExternalLink,
  Link2,
  Plus,
  Radio,
  RefreshCw,
  Server,
  Shield,
  Trash2,
  UserPlus,
  Users,
  X,
} from 'lucide-react'
import {
  AdminNode,
  AdminOverviewResponse,
  api,
  formatBytes,
  formatDateTime,
  formatUptime,
  getBrowserTimezone,
  NodePreset,
  OnlineSnapshot,
  OnlineUser,
  ServerInbound,
  ServerInfo,
  UserAdminView,
} from '../api/client'
import { CodeBlock } from '../components/CodeBlock'
import { ConfirmFn } from '../components/ConfirmDialog'
import { CopyButton } from '../components/CopyButton'
import { TrafficChart } from '../components/TrafficChart'

interface Props {
  currentUserId: number
  onNotice: (msg: string, tone?: 'ok' | 'warn' | 'err') => void
  onConfirm: ConfirmFn
}

type AdminSubTab = 'users' | 'nodes' | 'servers'

interface SwitchPillProps {
  checked: boolean
  label: string
  suffix?: string
  tone?: 'ok' | 'accent'
  dashedInactive?: boolean
  disabled?: boolean
  tip?: string
  tipAlign?: 'left' | 'right'
  onClick: () => void
}

function StatusSwitchPill({
  checked,
  label,
  suffix,
  tone = 'ok',
  dashedInactive = false,
  disabled = false,
  tip,
  tipAlign,
  onClick,
}: SwitchPillProps) {
  const activeSoft = tone === 'ok' ? 'var(--ok-soft)' : 'var(--accent-soft)'
  const activeBorder = tone === 'ok' ? 'var(--ok-border)' : 'var(--accent-border)'
  const activeText = tone === 'ok' ? 'var(--ok)' : 'var(--accent-text)'
  const activeTrack = tone === 'ok' ? 'var(--ok)' : 'var(--accent)'

  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      disabled={disabled}
      onClick={onClick}
      data-tip={tip}
      data-tip-align={tipAlign}
      className="inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-[11px] font-medium transition disabled:cursor-not-allowed disabled:opacity-45"
      style={
        checked && !dashedInactive
          ? { backgroundColor: activeSoft, border: `1px solid ${activeBorder}`, color: activeText }
          : checked && dashedInactive
            ? {
                backgroundColor: 'var(--surface-subtle)',
                border: '1px dashed var(--border)',
                color: 'var(--text-secondary)',
              }
            : {
                backgroundColor: 'var(--surface-subtle)',
                border: '1px solid var(--border)',
                color: 'var(--text-muted)',
              }
      }
    >
      <span
        className="relative inline-block h-3.5 w-6 shrink-0 rounded-full transition-colors"
        style={{
          backgroundColor:
            checked && !dashedInactive
              ? activeTrack
              : checked && dashedInactive
                ? 'var(--text-muted)'
                : 'var(--border)',
        }}
      >
        <span
          className="absolute top-[2px] left-[2px] h-2.5 w-2.5 rounded-full transition-transform"
          style={{
            backgroundColor: checked ? 'var(--accent-fg)' : 'var(--surface)',
            transform: checked ? 'translateX(10px)' : 'translateX(0)',
          }}
        />
      </span>
      <span>
        {label}
        {suffix ? <span className="opacity-75">{suffix}</span> : null}
      </span>
    </button>
  )
}

export function AdminPage({ currentUserId, onNotice, onConfirm }: Props) {
  const [data, setData] = useState<AdminOverviewResponse | null>(null)
  const [online, setOnline] = useState<OnlineSnapshot | null>(null)
  const [loadingOnline, setLoadingOnline] = useState(false)
  const [autoRefreshOnline, setAutoRefreshOnline] = useState(true)
  const [showAllOnlineUsers, setShowAllOnlineUsers] = useState(false)
  const [streamState, setStreamState] = useState<'live' | 'connecting' | 'reconnecting' | 'paused'>('connecting')
  const [loading, setLoading] = useState(true)
  const [subTab, setSubTab] = useState<AdminSubTab>('users')
  const [syncing, setSyncing] = useState(false)
  const [selectedRefPreset, setSelectedRefPreset] = useState<string>('vless-reality-vision')

  // Mihomo node template editor state
  const [editingNode, setEditingNode] = useState<AdminNode | null>(null)
  const [showNodeForm, setShowNodeForm] = useState(false)
  const [nodeForm, setNodeForm] = useState({
    name: '',
    mihomo_yaml_template: '',
    sort_order: 0,
    enabled: true,
    inbound_ids: [] as number[],
  })

  // Server editor state (new servers default to disabled + auto_bind off)
  const [editingServer, setEditingServer] = useState<ServerInfo | null>(null)
  const [showServerForm, setShowServerForm] = useState(false)
  const [serverForm, setServerForm] = useState({
    name: '',
    grpc_addr: '127.0.0.1:10085',
    enabled: false,
    auto_bind_new_users: false,
  })

  // Explicit flow editing & inline busy indicators for persisted inbounds / servers
  const [editingFlowInboundId, setEditingFlowInboundId] = useState<number | null>(null)
  const [editingFlowVal, setEditingFlowVal] = useState('')
  const [busyServerId, setBusyServerId] = useState<number | null>(null)
  const [busyInboundId, setBusyInboundId] = useState<number | null>(null)
  const [busyNodeId, setBusyNodeId] = useState<number | null>(null)

  // User Inbound binding modal state (with smooth 155ms exit transition)
  const [managingUser, setManagingUser] = useState<UserAdminView | null>(null)
  const [managingUserLeaving, setManagingUserLeaving] = useState(false)
  const [managingUserInbounds, setManagingUserInbounds] = useState<number[]>([])
  const [savingUserInbounds, setSavingUserInbounds] = useState(false)
  const modalExitTimerRef = useRef<number | null>(null)

  const closeUserInboundsModal = useCallback(() => {
    setManagingUserLeaving(true)
    if (modalExitTimerRef.current !== null) {
      window.clearTimeout(modalExitTimerRef.current)
    }
    modalExitTimerRef.current = window.setTimeout(() => {
      modalExitTimerRef.current = null
      setManagingUser(null)
      setManagingUserLeaving(false)
    }, 155)
  }, [])

  useEffect(() => {
    return () => {
      if (modalExitTimerRef.current !== null) {
        window.clearTimeout(modalExitTimerRef.current)
      }
    }
  }, [])

  const loadOverview = useCallback(
    async (opts?: { refreshXray?: boolean }) => {
      try {
        const res = await api.getAdminOverview(opts)
        setData(res)
      } catch (e) {
        onNotice(e instanceof Error ? e.message : '加载管理员总览失败', 'err')
      } finally {
        setLoading(false)
      }
    },
    [onNotice],
  )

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
    void loadOverview({ refreshXray: true })
  }, [loadOverview])

  // Multiplexed real-time Admin SSE stream (online status + sync/traffic/audit refresh events)
  // with Page Visibility pause/resume (zero polling when tab is hidden or toggled off).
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
    let refreshTimer: number | null = null

    const scheduleOverviewRefresh = () => {
      if (disposed || refreshTimer !== null) return
      refreshTimer = window.setTimeout(() => {
        refreshTimer = null
        if (!disposed) void loadOverview({ refreshXray: false })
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
      source.addEventListener('refresh', (evt) => {
        if (disposed) return
        try {
          const ev = JSON.parse((evt as MessageEvent).data) as { reason?: string; target?: string }
          if (ev.reason === 'jit_register' && ev.target) {
            onNotice(`新用户 ${ev.target} 已完成首次登录开通`, 'ok')
          }
        } catch {
          // Ignore malformed metadata; still refresh overview
        }
        scheduleOverviewRefresh()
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
        scheduleOverviewRefresh()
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
      if (refreshTimer !== null) {
        window.clearTimeout(refreshTimer)
      }
      closeStream()
    }
  }, [autoRefreshOnline, loadOnline, loadOverview, onNotice])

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
      await loadOverview({ refreshXray: false })
      await loadOnline()
    } catch (e) {
      onNotice(e instanceof Error ? e.message : '同步失败', 'err')
    } finally {
      setSyncing(false)
    }
  }

  useEffect(() => {
    if (!managingUser) return
    const prevOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !savingUserInbounds) {
        closeUserInboundsModal()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => {
      document.body.style.overflow = prevOverflow
      window.removeEventListener('keydown', onKeyDown)
    }
  }, [managingUser, savingUserInbounds, closeUserInboundsModal])

  const openCreateNode = (preset?: NodePreset) => {
    const chosen = preset ?? data?.node_presets[0]
    const activeInbounds = (data?.server_inbounds ?? []).filter((ib) => ib.server_enabled && ib.enabled)
    setEditingNode(null)
    setNodeForm({
      name: '',
      mihomo_yaml_template: chosen?.template ?? '',
      sort_order: (data?.nodes.length ?? 0) + 1,
      enabled: true,
      inbound_ids: activeInbounds.length === 1 ? [activeInbounds[0].id] : [],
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
      inbound_ids: [...(n.inbound_ids ?? [])],
    })
    setShowNodeForm(true)
  }

  const applyPreset = (p: NodePreset) => {
    setNodeForm((prev) => ({
      ...prev,
      mihomo_yaml_template: p.template,
    }))
  }

  const toggleNodeInbound = (inboundId: number) => {
    setNodeForm((prev) => {
      const exists = prev.inbound_ids.includes(inboundId)
      return {
        ...prev,
        inbound_ids: exists
          ? prev.inbound_ids.filter((id) => id !== inboundId)
          : [...prev.inbound_ids, inboundId],
      }
    })
  }

  const handleSaveNode = async (e: FormEvent) => {
    e.preventDefault()
    if (nodeForm.inbound_ids.length === 0) {
      onNotice('请至少勾选 1 个依赖的 Xray Inbound', 'warn')
      return
    }
    try {
      if (editingNode) {
        await api.updateNode(editingNode.id, nodeForm)
        onNotice('节点模板已更新', 'ok')
      } else {
        await api.createNode(nodeForm)
        onNotice('节点模板已创建', 'ok')
      }
      setShowNodeForm(false)
      await loadOverview({ refreshXray: false })
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '保存节点模板失败', 'err')
    }
  }

  const handleDeleteNode = async (n: AdminNode) => {
    const ok = await onConfirm({
      title: `确认删除节点模板「${n.name}」？`,
      description: '删除后该模板将立即从所有用户的 Mihomo 订阅中移除，且不可恢复。',
      confirmLabel: '确认删除',
      tone: 'danger',
    })
    if (!ok) return
    try {
      await api.deleteNode(n.id)
      onNotice('节点模板已删除', 'ok')
      await loadOverview({ refreshXray: false })
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '删除节点模板失败', 'err')
    }
  }

  const handleToggleNodeEnabled = async (n: AdminNode) => {
    const depIds = n.inbound_ids ?? []
    if (depIds.length === 0) {
      onNotice(`模板「${n.name}」尚未绑定依赖 Inbound，请先勾选至少 1 个 Inbound 后保存`, 'warn')
      openEditNode(n)
      return
    }
    const nextEnabled = !n.enabled
    setBusyNodeId(n.id)
    try {
      await api.updateNode(n.id, {
        name: n.name,
        mihomo_yaml_template: n.mihomo_yaml_template,
        sort_order: n.sort_order,
        enabled: nextEnabled,
        inbound_ids: depIds,
      })
      onNotice(`节点模板「${n.name}」已${nextEnabled ? '启用' : '停用'}`, 'ok')
      await loadOverview({ refreshXray: false })
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '切换模板状态失败', 'err')
    } finally {
      setBusyNodeId(null)
    }
  }

  const handleUpdateInbound = async (
    ib: ServerInbound,
    patch: { flow?: string; enabled?: boolean; auto_bind_new_users?: boolean },
    successMsg: string,
  ) => {
    setBusyInboundId(ib.id)
    try {
      const res = await api.updateInbound(ib.id, {
        flow: patch.flow !== undefined ? patch.flow : ib.flow,
        enabled: patch.enabled !== undefined ? patch.enabled : ib.enabled,
        auto_bind_new_users:
          patch.auto_bind_new_users !== undefined ? patch.auto_bind_new_users : ib.auto_bind_new_users,
      })
      if (res.sync_result?.error) {
        onNotice(`${successMsg}，但 Xray 同步存在告警：${res.sync_result.error}`, 'warn')
      } else {
        onNotice(successMsg, 'ok')
      }
      if (patch.flow !== undefined) {
        setEditingFlowInboundId(null)
      }
      await loadOverview({ refreshXray: false })
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '更新 Inbound 失败', 'err')
    } finally {
      setBusyInboundId(null)
    }
  }

  const handleBindAllUsersToInbound = async (ib: ServerInbound) => {
    const ok = await onConfirm({
      title: `一键绑定全员至「${ib.inbound_tag}」？`,
      description: `将当前所有已启用用户批量绑定到 ${ib.server_name} / ${ib.inbound_tag}（已绑定用户自动跳过）。`,
      details:
        ib.enabled && ib.server_enabled
          ? ['保存后将立即通过 gRPC 同步至该 Xray 入站', '依赖此 Inbound 的节点模板将对符合条件的用户立即生效']
          : ['当前该 Inbound 或所属节点未启用，绑定记录将先保存在数据库中', '启用节点与该 Inbound 后将自动同步至 Xray'],
      confirmLabel: '确认绑定全员',
      tone: 'accent',
    })
    if (!ok) return
    setBusyInboundId(ib.id)
    try {
      const res = await api.bindAllUsersToInbound(ib.id)
      if (res.sync_result?.error) {
        onNotice(`已新增绑定 ${res.added_bindings} 人，但 Xray 同步存在告警：${res.sync_result.error}`, 'warn')
      } else {
        onNotice(`已为 ${ib.inbound_tag} 批量新增绑定 ${res.added_bindings} 名用户`, 'ok')
      }
      await loadOverview({ refreshXray: false })
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '批量绑定失败', 'err')
    } finally {
      setBusyInboundId(null)
    }
  }

  const handleDeleteInbound = async (ib: ServerInbound) => {
    const ok = await onConfirm({
      title: `确认删除残留 Inbound「${ib.inbound_tag}」？`,
      description: `将从数据库移除 ${ib.server_name} / ${ib.inbound_tag} 的历史记录。`,
      details: [
        `级联清理该 Inbound 的用户绑定（当前 ${ib.bound_user_count} 人）`,
        `级联清理节点模板对该 Inbound 的依赖（当前 ${ib.dependent_node_count} 条模板）`,
        '不会修改 Xray 服务端配置或运行状态',
      ],
      confirmLabel: '确认删除残留',
      tone: 'danger',
    })
    if (!ok) return
    setBusyInboundId(ib.id)
    try {
      await api.deleteInbound(ib.id)
      onNotice(`已删除 Inbound 记录 ${ib.inbound_tag}`, 'ok')
      await loadOverview({ refreshXray: false })
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '删除 Inbound 记录失败', 'err')
    } finally {
      setBusyInboundId(null)
    }
  }

  const openCreateServer = () => {
    setEditingServer(null)
    setServerForm({
      name: '',
      grpc_addr: '127.0.0.1:10085',
      enabled: false,
      auto_bind_new_users: false,
    })
    setShowServerForm(true)
  }

  const openEditServer = (sv: ServerInfo) => {
    setEditingServer(sv)
    setServerForm({
      name: sv.name,
      grpc_addr: sv.grpc_addr,
      enabled: sv.enabled,
      auto_bind_new_users: sv.auto_bind_new_users,
    })
    setShowServerForm(true)
  }

  const handleSaveServer = async (e: FormEvent) => {
    e.preventDefault()
    try {
      if (editingServer) {
        await api.updateServer(editingServer.id, serverForm)
        onNotice(serverForm.enabled ? 'Xray 节点已更新并触发探测同步' : 'Xray 节点已更新', 'ok')
      } else {
        await api.createServer(serverForm)
        onNotice(serverForm.enabled ? 'Xray 节点已新增并自动探测 Inbound' : 'Xray 节点已新增（默认禁用，启用后将自动发现 Inbound）', 'ok')
      }
      setShowServerForm(false)
      await loadOverview({ refreshXray: false })
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '保存 Xray 节点失败', 'err')
    }
  }

  const handleQuickToggleServer = async (sv: ServerInfo, field: 'enabled' | 'auto_bind_new_users') => {
    const nextEnabled = field === 'enabled' ? !sv.enabled : sv.enabled
    const nextAutoBind = field === 'auto_bind_new_users' ? !sv.auto_bind_new_users : sv.auto_bind_new_users
    if (field === 'enabled' && !nextEnabled) {
      const ok = await onConfirm({
        title: `确认停用 Xray 节点「${sv.name}」？`,
        description: `停用后，面板将彻底停止与 ${sv.grpc_addr} 的一切 gRPC 通信。`,
        details: [
          '停止该节点的 Inbound 自动发现、用户同步、流量采集与在线查询',
          '所有依赖此节点下任意 Inbound 的 Mihomo 模板将从订阅中隐藏',
          '远程 Xray 进程当前内存中的状态保持不动，重新启用后立即恢复对账',
        ],
        confirmLabel: '确认停用节点',
        tone: 'warn',
      })
      if (!ok) return
    }
    setBusyServerId(sv.id)
    try {
      await api.updateServer(sv.id, {
        name: sv.name,
        grpc_addr: sv.grpc_addr,
        enabled: nextEnabled,
        auto_bind_new_users: nextAutoBind,
      })
      if (field === 'enabled') {
        onNotice(
          nextEnabled
            ? `已启用 Xray 节点「${sv.name}」并完成 Inbound 自动发现`
            : `已停用 Xray 节点「${sv.name}」`,
          'ok',
        )
      } else {
        onNotice(
          `已${nextAutoBind ? '开启' : '关闭'}「${sv.name}」的新用户自动绑定`,
          'ok',
        )
      }
      await loadOverview({ refreshXray: false })
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '更新节点开关失败', 'err')
    } finally {
      setBusyServerId(null)
    }
  }

  const handleDeleteServer = async (sv: ServerInfo) => {
    const ok = await onConfirm({
      title: `确认删除 Xray 节点「${sv.name}」？`,
      description: `将删除节点记录 ${sv.grpc_addr} 及其全部关联数据，此操作不可恢复。`,
      details: [
        '级联删除该节点名下所有持久化 Inbound 记录',
        '级联清理对应的用户 Inbound 绑定与节点模板依赖关系',
        '不会修改远程 Xray 进程本身',
      ],
      confirmLabel: '确认删除节点',
      tone: 'danger',
    })
    if (!ok) return
    setBusyServerId(sv.id)
    try {
      await api.deleteServer(sv.id)
      onNotice(`已删除 Xray 节点「${sv.name}」`, 'ok')
      await loadOverview({ refreshXray: false })
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '删除 Xray 节点失败', 'err')
    } finally {
      setBusyServerId(null)
    }
  }

  const handleAdminResetUserUUID = async (u: UserAdminView) => {
    const ok = await onConfirm({
      title: `强制重置 ${u.email} 的 UUID？`,
      description: '旧 UUID 将立即失效，新 UUID 会实时推送至该用户已绑定的启用 Xray 入站。',
      confirmLabel: '确认重置 UUID',
      tone: 'warn',
    })
    if (!ok) return
    try {
      const res = await api.adminResetUserUUID(u.id)
      onNotice(res.sync_warning || `已重置 ${u.email} 的 UUID`, res.sync_warning ? 'warn' : 'ok')
      await loadOverview({ refreshXray: false })
    } catch (e) {
      onNotice(e instanceof Error ? e.message : '重置失败', 'err')
    }
  }

  const handleAdminResetUserSubToken = async (u: UserAdminView) => {
    const ok = await onConfirm({
      title: `强制重置 ${u.email} 的订阅链接 Token？`,
      description: '旧订阅链接将立即失效并返回 404，该用户需更新客户端订阅 URL。',
      confirmLabel: '确认重置 Token',
      tone: 'warn',
    })
    if (!ok) return
    try {
      await api.adminResetUserSubToken(u.id)
      onNotice(`已重置 ${u.email} 的订阅 Token`, 'ok')
      await loadOverview({ refreshXray: false })
    } catch (e) {
      onNotice(e instanceof Error ? e.message : '重置失败', 'err')
    }
  }

  const openUserInboundsModal = (u: UserAdminView) => {
    if (modalExitTimerRef.current !== null) {
      window.clearTimeout(modalExitTimerRef.current)
      modalExitTimerRef.current = null
    }
    setManagingUserLeaving(false)
    setManagingUser(u)
    setManagingUserInbounds([...(u.inbound_ids ?? [])])
  }

  const toggleManagingUserInbound = (inboundId: number) => {
    setManagingUserInbounds((prev) =>
      prev.includes(inboundId) ? prev.filter((id) => id !== inboundId) : [...prev, inboundId],
    )
  }

  const handleSaveUserInbounds = async () => {
    if (!managingUser) return
    setSavingUserInbounds(true)
    try {
      const res = await api.setUserInbounds(managingUser.id, managingUserInbounds)
      if (res.sync_warning) {
        onNotice(res.sync_warning, 'warn')
      } else {
        onNotice(
          `已更新 ${managingUser.email} 的 Inbound 绑定（${res.inbound_ids.length} 个入站，可用 ${res.accessible_node_count} 个节点）`,
          'ok',
        )
      }
      closeUserInboundsModal()
      await loadOverview({ refreshXray: false })
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '保存用户 Inbound 绑定失败', 'err')
    } finally {
      setSavingUserInbounds(false)
    }
  }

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
  const onlineByUserId = new Map<number, OnlineUser>(
    (online?.users ?? []).map((u) => [u.user_id, u]),
  )
  const activeRefPreset =
    data.node_presets.find((p) => p.id === selectedRefPreset) ?? data.node_presets[0]

  const inboundById = new Map<number, ServerInbound>(
    data.server_inbounds.map((ib) => [ib.id, ib]),
  )
  const inboundsByServer = new Map<number, ServerInbound[]>()
  for (const ib of data.server_inbounds) {
    const list = inboundsByServer.get(ib.server_id)
    if (list) {
      list.push(ib)
    } else {
      inboundsByServer.set(ib.server_id, [ib])
    }
  }
  const enabledInboundsCount = data.server_inbounds.filter(
    (ib) => ib.server_enabled && ib.enabled,
  ).length
  const readyNodesCount = data.nodes.filter(
    (n) => n.enabled && (n.inbound_ids?.length ?? 0) > 0,
  ).length

  const previewAccessibleNodesCount = (selectedIds: number[]) => {
    const selectedSet = new Set(selectedIds)
    return data.nodes.filter((n) => {
      if (!n.enabled || !n.inbound_ids || n.inbound_ids.length === 0) return false
      return n.inbound_ids.every((id) => {
        if (!selectedSet.has(id)) return false
        const ib = inboundById.get(id)
        return Boolean(ib && ib.server_enabled && ib.enabled)
      })
    }).length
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
            启用用户 {data.users.filter((u) => u.enabled).length} / {data.users.length}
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

      {/* SubTab: Users & Online */}
      {subTab === 'users' && (
        <div className="space-y-6">
          {/* Live Online Users Card */}
          <div className="panel-card min-w-0 p-4 sm:p-5">
            <div className="mb-3 flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="relative flex h-2.5 w-2.5 shrink-0 items-center justify-center">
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
                    className="rounded-full px-2 py-0.5 text-[10px] font-medium whitespace-nowrap"
                    data-tip="通过单条 SSE 实时推送在线状态、节点对账、流量采集与审计动态，切至后台自动暂停"
                    data-tip-align="left"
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
                <p className="mt-0.5 break-words text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  来自 Xray <code>GetUsersStats</code>（自动兼容旧版，需开启 <code>statsUserOnline: true</code>）
                  {online?.timestamp ? ` · 最近更新：${formatDateTime(online.timestamp)}` : ''}
                </p>
              </div>
              <div className="flex shrink-0 flex-wrap items-center justify-between gap-3 sm:justify-end">
                <label
                  className="inline-flex cursor-pointer items-center gap-2 text-xs select-none"
                  style={{ color: 'var(--text-muted)' }}
                  data-tip="开启后通过 SSE 实时推送在线与后台变更，切后台自动断开省资源"
                  data-tip-align="right"
                >
                  <input
                    type="checkbox"
                    className="panel-switch"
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
                className="mb-3 break-words rounded-lg px-3 py-2 text-xs"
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
              <>
                <div className="grid grid-cols-1 gap-2.5 sm:gap-3 md:grid-cols-2">
                  {(showAllOnlineUsers ? online.users : online.users.slice(0, 6)).map((ou) => (
                    <div
                      key={ou.user_id}
                      className="panel-subtle min-w-0 overflow-hidden p-3 sm:p-3.5"
                      style={{ borderColor: 'var(--ok-border)' }}
                    >
                      <div className="flex min-w-0 items-center justify-between gap-2">
                        <span className="min-w-0 flex-1 truncate text-xs font-semibold" title={ou.email}>
                          {ou.email}
                        </span>
                        <span
                          className="shrink-0 whitespace-nowrap rounded-full px-2 py-0.5 text-[11px] font-medium"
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
                                  ? `${item.ip} (${item.server_name}) · 最近活跃：${new Date(item.last_seen_unix * 1000).toLocaleString('zh-CN', { hour12: false })}`
                                  : `${item.ip} (${item.server_name})`
                              }
                              className="inline-flex max-w-full min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 rounded px-2 py-1 font-mono text-[11px] leading-snug"
                              style={{ backgroundColor: 'var(--surface)', border: '1px solid var(--border)', color: 'var(--accent-text)' }}
                            >
                              <span className="min-w-0 break-all">{item.ip}</span>
                              <span className="max-w-full shrink-0 truncate font-sans text-[10px]" style={{ color: 'var(--text-muted)' }}>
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
                {online.users.length > 6 && (
                  <button
                    type="button"
                    onClick={() => setShowAllOnlineUsers((prev) => !prev)}
                    className="btn-secondary mt-3 w-full py-1.5 text-center text-xs"
                  >
                    {showAllOnlineUsers
                      ? '收起在线列表（仅展示前 6 位）'
                      : `展开全部 ${online.users.length} 位在线用户（还有 ${online.users.length - 6} 位）`}
                  </button>
                )}
              </>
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

                    <div className="panel-subtle grid grid-cols-2 gap-2 p-2.5 text-[11px] sm:grid-cols-4">
                      <div>
                        <span className="block" style={{ color: 'var(--text-muted)' }}>
                          Inbound / 节点
                        </span>
                        <span className="font-semibold">
                          {u.inbound_ids?.length ?? 0} 入站 · {u.accessible_node_count} 节点
                        </span>
                      </div>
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
                        onClick={() => openUserInboundsModal(u)}
                        className="btn-primary col-span-2 inline-flex items-center justify-center gap-1 py-1.5 text-xs sm:col-span-1 sm:px-3"
                      >
                        <Link2 className="h-3 w-3" />
                        管理 Inbound
                      </button>
                      <button
                        type="button"
                        disabled={protectedAdmin && u.enabled}
                        onClick={async () => {
                          try {
                            const res = await api.toggleUser(u.id, !u.enabled)
                            onNotice(res.sync_warning || `已${u.enabled ? '禁用并踢出' : '启用'} ${u.email}`, res.sync_warning ? 'warn' : 'ok')
                            await loadOverview({ refreshXray: false })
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
                            await loadOverview({ refreshXray: false })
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
                        onClick={() => void handleAdminResetUserUUID(u)}
                        className="btn-secondary py-1.5 text-center text-xs sm:px-3"
                        style={{ color: 'var(--warn)', borderColor: 'var(--warn-border)', backgroundColor: 'var(--warn-soft)' }}
                      >
                        重置 UUID
                      </button>
                      <button
                        type="button"
                        onClick={() => void handleAdminResetUserSubToken(u)}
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
                    <th className="px-4 py-3 font-medium">Inbound / 节点</th>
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
                              data-tip={ou.ips.map((i) => `${i.ip} (${i.server_name})`).join('\n')}
                              className="inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-[11px] font-medium"
                              style={{ backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }}
                            >
                              <span className="h-1.5 w-1.5 rounded-full" style={{ backgroundColor: 'var(--ok)' }} />
                              在线 · {ou.online_count} IP
                            </span>
                          )}
                        </td>
                        <td className="px-4 py-3">
                          <button
                            type="button"
                            onClick={() => openUserInboundsModal(u)}
                            className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-[11px] font-medium transition hover:opacity-85"
                            style={{
                              backgroundColor:
                                (u.inbound_ids?.length ?? 0) > 0 ? 'var(--accent-soft)' : 'var(--surface-subtle)',
                              color:
                                (u.inbound_ids?.length ?? 0) > 0 ? 'var(--accent-text)' : 'var(--text-muted)',
                              border: '1px solid var(--border)',
                            }}
                            data-tip="点击管理该用户绑定的 Inbound"
                          >
                            <Link2 className="h-3 w-3" />
                            <span>
                              {u.inbound_ids?.length ?? 0} 入站 · {u.accessible_node_count} 节点
                            </span>
                          </button>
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
                              onClick={() => openUserInboundsModal(u)}
                              className="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-[11px]"
                              style={{ color: 'var(--accent-text)', borderColor: 'var(--accent-border)', backgroundColor: 'var(--accent-soft)' }}
                            >
                              <Link2 className="h-3 w-3" />
                              Inbound
                            </button>
                            <button
                              type="button"
                              disabled={protectedAdmin && u.enabled}
                              data-tip={protectedAdmin ? '种子超管或当前登录账号受保护' : undefined}
                              data-tip-align="right"
                              onClick={async () => {
                                try {
                                  const res = await api.toggleUser(u.id, !u.enabled)
                                  onNotice(res.sync_warning || `已${u.enabled ? '禁用并踢出' : '启用'} ${u.email}`, res.sync_warning ? 'warn' : 'ok')
                                  await loadOverview({ refreshXray: false })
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
                              data-tip={protectedAdmin ? '种子超管或当前登录账号不可降级' : undefined}
                              data-tip-align="right"
                              onClick={async () => {
                                const nextRole = u.role === 'admin' ? 'user' : 'admin'
                                try {
                                  await api.setUserRole(u.id, nextRole)
                                  onNotice(`已将 ${u.email} 设为 ${nextRole}`, 'ok')
                                  await loadOverview({ refreshXray: false })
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
                              onClick={() => void handleAdminResetUserUUID(u)}
                              className="btn-secondary px-2 py-1 text-[11px]"
                              style={{ color: 'var(--warn)', borderColor: 'var(--warn-border)', backgroundColor: 'var(--warn-soft)' }}
                            >
                              重置 UUID
                            </button>
                            <button
                              type="button"
                              onClick={() => void handleAdminResetUserSubToken(u)}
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
                    每个模板需绑定至少 1 个依赖的 Xray Inbound（上下行分离模板可勾选多个 Inbound）；用户仅在绑定全部依赖且节点与 Inbound 均启用时才会下发。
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
                      <label className="mb-2 inline-flex cursor-pointer items-center gap-2 text-xs select-none">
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
                    <div className="mb-1.5 flex flex-wrap items-center justify-between gap-2">
                      <label className="text-[11px] font-medium" style={{ color: 'var(--text-muted)' }}>
                        依赖的 Xray Inbound（必选 ≥ 1 项；上下行分离可多选）
                      </label>
                      <span className="text-[11px]" style={{ color: 'var(--accent-text)' }}>
                        已选 {nodeForm.inbound_ids.length} 项
                      </span>
                    </div>
                    {data.server_inbounds.length === 0 ? (
                      <div
                        className="flex flex-wrap items-center justify-between gap-2 rounded-lg p-3 text-xs"
                        style={{ backgroundColor: 'var(--warn-soft)', border: '1px solid var(--warn-border)', color: 'var(--warn)' }}
                      >
                        <span>暂无可用 Inbound。请先在「入站」页启用 Xray 节点以自动发现 Inbound。</span>
                        <button
                          type="button"
                          onClick={() => {
                            setShowNodeForm(false)
                            setSubTab('servers')
                          }}
                          className="btn-secondary px-2.5 py-1 text-[11px]"
                        >
                          前往配置 Xray 节点
                        </button>
                      </div>
                    ) : (
                      <div
                        className="max-h-52 space-y-2.5 overflow-y-auto rounded-lg p-3"
                        style={{ backgroundColor: 'var(--surface)', border: '1px solid var(--border)' }}
                      >
                        {data.servers.map((sv) => {
                          const list = inboundsByServer.get(sv.id) ?? []
                          if (list.length === 0) return null
                          return (
                            <div key={sv.id} className="space-y-1.5">
                              <div className="flex items-center gap-2 text-[11px] font-semibold">
                                <span>{sv.name}</span>
                                <code className="font-normal" style={{ color: 'var(--text-muted)' }}>
                                  {sv.grpc_addr}
                                </code>
                                {!sv.enabled && (
                                  <span
                                    className="rounded px-1.5 py-0.5 text-[10px]"
                                    style={{ backgroundColor: 'var(--surface-subtle)', color: 'var(--text-muted)' }}
                                  >
                                    节点已禁用
                                  </span>
                                )}
                              </div>
                              <div className="flex flex-wrap gap-2">
                                {list.map((ib) => {
                                  const checked = nodeForm.inbound_ids.includes(ib.id)
                                  return (
                                    <label
                                      key={ib.id}
                                      className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg px-2.5 py-1.5 text-xs transition"
                                      style={
                                        checked
                                          ? {
                                              backgroundColor: 'var(--accent-soft)',
                                              border: '1px solid var(--accent-border)',
                                              color: 'var(--accent-text)',
                                            }
                                          : {
                                              backgroundColor: 'var(--surface-subtle)',
                                              border: '1px solid var(--border)',
                                            }
                                      }
                                    >
                                      <input
                                        type="checkbox"
                                        checked={checked}
                                        onChange={() => toggleNodeInbound(ib.id)}
                                      />
                                      <span className="font-mono font-medium">{ib.inbound_tag}</span>
                                      <span className="text-[10px] uppercase opacity-75">{ib.protocol}</span>
                                      {!ib.enabled && (
                                        <span
                                          className="rounded px-1 text-[10px]"
                                          style={{ backgroundColor: 'var(--surface)', color: 'var(--text-muted)' }}
                                        >
                                          停用
                                        </span>
                                      )}
                                      {!ib.present_in_xray && (
                                        <span
                                          className="rounded px-1 text-[10px]"
                                          style={{ backgroundColor: 'var(--warn-soft)', color: 'var(--warn)' }}
                                        >
                                          未发现
                                        </span>
                                      )}
                                    </label>
                                  )
                                })}
                              </div>
                            </div>
                          )
                        })}
                      </div>
                    )}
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
                    {data.nodes.map((n) => {
                      const depIds = n.inbound_ids ?? []
                      return (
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
                              <span className="shrink-0 text-[10px]" style={{ color: 'var(--text-muted)' }}>
                                #{n.sort_order}
                              </span>
                            </div>
                            <StatusSwitchPill
                              checked={n.enabled}
                              label={n.enabled ? '已启用' : '已停用'}
                              tone="ok"
                              dashedInactive={depIds.length === 0}
                              disabled={busyNodeId === n.id}
                              onClick={() => void handleToggleNodeEnabled(n)}
                            />
                          </div>
                          <div className="flex flex-wrap gap-1">
                            {depIds.length === 0 ? (
                              <span
                                className="inline-flex items-center gap-1 rounded px-2 py-0.5 text-[10px] font-medium"
                                style={{ backgroundColor: 'var(--warn-soft)', color: 'var(--warn)', border: '1px solid var(--warn-border)' }}
                              >
                                <AlertTriangle className="h-3 w-3" />
                                待绑定 Inbound 依赖（暂不下发）
                              </span>
                            ) : (
                              depIds.map((id) => {
                                const ib = inboundById.get(id)
                                const active = Boolean(ib && ib.server_enabled && ib.enabled)
                                return (
                                  <span
                                    key={id}
                                    className="rounded px-1.5 py-0.5 font-mono text-[10px]"
                                    style={
                                      active
                                        ? { backgroundColor: 'var(--surface)', border: '1px solid var(--border)', color: 'var(--accent-text)' }
                                        : { backgroundColor: 'var(--surface)', border: '1px dashed var(--border)', color: 'var(--text-muted)' }
                                    }
                                  >
                                    {ib ? `${ib.server_name}/${ib.inbound_tag}` : `#${id}`}
                                    {ib && (!ib.server_enabled || !ib.enabled) ? ' (停用)' : ''}
                                  </span>
                                )
                              })
                            )}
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
                      )
                    })}
                  </div>

                  {/* Tablet/Desktop table (>= sm) */}
                  <div className="hidden overflow-x-auto sm:block">
                    <table className="w-full text-left text-xs">
                      <thead>
                        <tr className="border-b" style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}>
                          <th className="py-2.5 pr-4 font-medium">节点名称</th>
                          <th className="py-2.5 pr-4 font-medium">类型</th>
                          <th className="py-2.5 pr-4 font-medium">依赖 Inbound</th>
                          <th className="py-2.5 pr-4 font-medium">排序</th>
                          <th className="py-2.5 pr-4 font-medium">状态</th>
                          <th className="py-2.5 text-right font-medium">操作</th>
                        </tr>
                      </thead>
                      <tbody>
                        {data.nodes.map((n) => {
                          const depIds = n.inbound_ids ?? []
                          return (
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
                              <td className="py-3 pr-4">
                                {depIds.length === 0 ? (
                                  <span
                                    className="inline-flex items-center gap-1 rounded px-2 py-0.5 text-[10px] font-medium"
                                    style={{ backgroundColor: 'var(--warn-soft)', color: 'var(--warn)', border: '1px solid var(--warn-border)' }}
                                  >
                                    <AlertTriangle className="h-3 w-3" />
                                    待绑定依赖
                                  </span>
                                ) : (
                                  <div className="flex flex-wrap gap-1">
                                    {depIds.map((id) => {
                                      const ib = inboundById.get(id)
                                      const active = Boolean(ib && ib.server_enabled && ib.enabled)
                                      return (
                                        <span
                                          key={id}
                                          className="rounded px-1.5 py-0.5 font-mono text-[10px]"
                                          style={
                                            active
                                              ? { backgroundColor: 'var(--surface-subtle)', border: '1px solid var(--border)', color: 'var(--accent-text)' }
                                              : { backgroundColor: 'var(--surface-subtle)', border: '1px dashed var(--border)', color: 'var(--text-muted)' }
                                          }
                                        >
                                          {ib ? `${ib.server_name}/${ib.inbound_tag}` : `#${id}`}
                                          {ib && (!ib.server_enabled || !ib.enabled) ? ' (停用)' : ''}
                                        </span>
                                      )
                                    })}
                                  </div>
                                )}
                              </td>
                              <td className="py-3 pr-4" style={{ color: 'var(--text-muted)' }}>
                                {n.sort_order}
                              </td>
                              <td className="py-3 pr-4">
                                <StatusSwitchPill
                                  checked={n.enabled}
                                  label={n.enabled ? '已启用' : '已停用'}
                                  tone="ok"
                                  dashedInactive={depIds.length === 0}
                                  disabled={busyNodeId === n.id}
                                  onClick={() => void handleToggleNodeEnabled(n)}
                                />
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
                          )
                        })}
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

      {/* SubTab: Xray Servers (with nested persisted Inbounds), Inbound Traffic & Audit Logs */}
      {subTab === 'servers' && (
        <div className="space-y-6">
          {/* Xray Servers + Nested Persisted Inbounds */}
          <div className="panel-card p-4 sm:p-5">
            <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
              <div>
                <div className="flex flex-wrap items-center gap-2">
                  <h3 className="text-sm font-semibold">Xray Core 节点与 Inbound 管理</h3>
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
                  仅对已启用节点执行 <code>ListInbounds</code> 自动发现（新发现 Inbound 默认停用，便于先配 Flow 再启用）。新用户自动绑定采用节点与 Inbound 双重开关「同时开启」门禁。
                </p>
              </div>
              <button
                type="button"
                onClick={openCreateServer}
                className="btn-primary inline-flex items-center gap-1.5 px-3 py-1.5 text-xs"
              >
                <Plus className="h-3.5 w-3.5" />
                新增 Xray 节点
              </button>
            </div>

            {data.discovery_errors && data.discovery_errors.length > 0 && (
              <div
                className="mb-4 rounded-lg px-3 py-2 text-xs"
                style={{ backgroundColor: 'var(--warn-soft)', border: '1px solid var(--warn-border)', color: 'var(--warn)' }}
              >
                探测部分节点 Inbound 时存在异常：{data.discovery_errors.join('；')}
              </div>
            )}

            {showServerForm && (
              <form
                onSubmit={handleSaveServer}
                className="panel-subtle mb-5 space-y-3 p-4"
                style={{ borderColor: 'var(--accent-border)' }}
              >
                <h4 className="text-xs font-semibold" style={{ color: 'var(--accent-text)' }}>
                  {editingServer ? `编辑 Xray 节点：${editingServer.name}` : '新增 Xray Core 节点（默认停用，避免误连）'}
                </h4>
                <div className="grid gap-3 sm:grid-cols-2">
                  <div>
                    <label className="mb-1 block text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      节点名称
                    </label>
                    <input
                      required
                      value={serverForm.name}
                      onChange={(e) => setServerForm({ ...serverForm, name: e.target.value })}
                      placeholder="例如：local / jp-01"
                      className="panel-input w-full px-3 py-2 text-base sm:text-xs"
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      Xray gRPC 地址
                    </label>
                    <input
                      required
                      value={serverForm.grpc_addr}
                      onChange={(e) => setServerForm({ ...serverForm, grpc_addr: e.target.value })}
                      placeholder="127.0.0.1:10085"
                      className="panel-input w-full px-3 py-2 font-mono text-base sm:text-xs"
                    />
                  </div>
                </div>
                <div className="flex flex-wrap items-center gap-5 pt-1 text-xs">
                  <label className="inline-flex cursor-pointer items-center gap-2">
                    <input
                      type="checkbox"
                      checked={serverForm.enabled}
                      onChange={(e) => setServerForm({ ...serverForm, enabled: e.target.checked })}
                    />
                    <span>启用节点（自动发现 Inbound 并同步用户）</span>
                  </label>
                  <label className="inline-flex cursor-pointer items-center gap-2">
                    <input
                      type="checkbox"
                      checked={serverForm.auto_bind_new_users}
                      onChange={(e) => setServerForm({ ...serverForm, auto_bind_new_users: e.target.checked })}
                    />
                    <span>新用户自动绑定（与 Inbound 开关取交集）</span>
                  </label>
                </div>
                <div className="flex justify-end gap-2 pt-1">
                  <button
                    type="button"
                    onClick={() => setShowServerForm(false)}
                    className="btn-secondary px-3 py-1.5 text-xs"
                  >
                    取消
                  </button>
                  <button type="submit" className="btn-primary px-4 py-1.5 text-xs">
                    保存
                  </button>
                </div>
              </form>
            )}

            <div className="space-y-4">
              {data.servers.map((sv) => {
                const rt = data.server_runtime?.[String(sv.id)]
                const curVer = rt?.xray_version || ''
                const latestVer = data.xray_latest_release?.version || ''
                const isUpToDate =
                  curVer !== '' && latestVer !== '' && curVer.toLowerCase() === latestVer.toLowerCase()
                const hasUpdate =
                  curVer !== '' && latestVer !== '' && curVer.toLowerCase() !== latestVer.toLowerCase()
                const svInbounds = inboundsByServer.get(sv.id) ?? []
                const serverBusy = busyServerId === sv.id

                return (
                  <div key={sv.id} className="panel-subtle">
                    {/* Server Header */}
                    <div
                      className="flex flex-col gap-3 rounded-t-lg border-b p-3.5 text-xs sm:flex-row sm:items-start sm:justify-between"
                      style={{ borderColor: 'var(--border)', backgroundColor: 'var(--surface)' }}
                    >
                      <div className="min-w-0">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="text-sm font-semibold">{sv.name}</span>
                          <code style={{ color: 'var(--accent-text)' }}>{sv.grpc_addr}</code>
                          <span
                            className="rounded-full px-2 py-0.5 text-[10px] font-medium"
                            style={
                              !sv.enabled
                                ? { backgroundColor: 'var(--surface-subtle)', color: 'var(--text-muted)' }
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
                              style={{ backgroundColor: 'var(--surface-subtle)', border: '1px solid var(--border)' }}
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

                      <div className="flex flex-wrap items-center gap-2">
                        <StatusSwitchPill
                          checked={sv.enabled}
                          label={sv.enabled ? '节点启用' : '节点停用'}
                          tone="ok"
                          disabled={serverBusy}
                          tip={sv.enabled ? '点击停用此节点（停止全部 gRPC 通信并隐藏关联模板）' : '点击启用此节点并立即自动发现 Inbound'}
                          tipAlign="right"
                          onClick={() => void handleQuickToggleServer(sv, 'enabled')}
                        />
                        <StatusSwitchPill
                          checked={sv.auto_bind_new_users}
                          label="新用户自动绑定"
                          tone="accent"
                          dashedInactive={!sv.enabled}
                          disabled={serverBusy}
                          tip="开启后，新注册用户会自动绑定此节点下同样开启自动绑定的启用 Inbound"
                          tipAlign="right"
                          onClick={() => void handleQuickToggleServer(sv, 'auto_bind_new_users')}
                        />
                        <div className="inline-flex items-center gap-1.5">
                          <button
                            type="button"
                            disabled={serverBusy}
                            onClick={() => openEditServer(sv)}
                            className="btn-secondary inline-flex items-center gap-1 px-2.5 py-1 text-[11px]"
                          >
                            <Edit3 className="h-3 w-3" />
                            编辑
                          </button>
                          <button
                            type="button"
                            disabled={serverBusy}
                            onClick={() => void handleDeleteServer(sv)}
                            className="btn-danger inline-flex items-center gap-1 px-2.5 py-1 text-[11px]"
                          >
                            <Trash2 className="h-3 w-3" />
                            删除
                          </button>
                        </div>
                      </div>
                    </div>

                    {/* Nested Server Inbounds */}
                    <div className="p-3.5">
                      {svInbounds.length === 0 ? (
                        <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
                          {sv.enabled
                            ? '暂未从此节点发现受支持的 vless / vmess 入站（请确认 Xray 已开启 HandlerService）'
                            : '节点当前已停用；启用后将自动发现受支持的 vless / vmess 入站。'}
                        </p>
                      ) : (
                        <div className="space-y-2.5">
                          {svInbounds.map((ib) => {
                            const isEditingFlow = editingFlowInboundId === ib.id
                            const inboundBusy = busyInboundId === ib.id
                            const autoBindEffective =
                              sv.enabled && sv.auto_bind_new_users && ib.enabled && ib.auto_bind_new_users

                            return (
                              <div
                                key={ib.id}
                                className="rounded-lg p-3 text-xs"
                                style={{
                                  backgroundColor: 'var(--surface)',
                                  border: '1px solid var(--border)',
                                  opacity: sv.enabled ? 1 : 0.72,
                                }}
                              >
                                <div className="flex flex-col gap-2.5 lg:flex-row lg:items-center lg:justify-between">
                                  <div className="min-w-0 space-y-1">
                                    <div className="flex flex-wrap items-center gap-2">
                                      <span className="font-mono font-semibold" style={{ color: 'var(--accent-text)' }}>
                                        {ib.inbound_tag}
                                      </span>
                                      <span
                                        className="rounded px-1.5 py-0.5 text-[10px] font-semibold uppercase"
                                        style={{ backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }}
                                      >
                                        {ib.protocol}
                                      </span>
                                      {!ib.present_in_xray && (
                                        <span
                                          className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[10px] font-medium"
                                          style={{ backgroundColor: 'var(--warn-soft)', border: '1px solid var(--warn-border)', color: 'var(--warn)' }}
                                          data-tip="最近一次探测未在 Xray 中发现该 tag；已保留绑定关系，如需彻底清理可点击删除残留"
                                          data-tip-align="left"
                                        >
                                          <AlertTriangle className="h-3 w-3" />
                                          未在 Xray 中发现
                                        </span>
                                      )}
                                      <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                                        已绑 {ib.bound_user_count} 人 · 关联 {ib.dependent_node_count} 模板
                                      </span>
                                    </div>

                                    {ib.protocol === 'vless' && !isEditingFlow && (
                                      <div className="flex flex-wrap items-center gap-2 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                                        <span>
                                          Flow：
                                          <code style={{ color: ib.flow ? 'var(--text)' : 'var(--text-muted)' }}>
                                            {ib.flow || '（空）'}
                                          </code>
                                        </span>
                                        <button
                                          type="button"
                                          disabled={inboundBusy}
                                          onClick={() => {
                                            setEditingFlowInboundId(ib.id)
                                            setEditingFlowVal(ib.flow || '')
                                          }}
                                          className="underline decoration-dotted underline-offset-2 hover:opacity-80"
                                          style={{ color: 'var(--accent-text)' }}
                                        >
                                          设置 Flow
                                        </button>
                                      </div>
                                    )}
                                  </div>

                                  <div className="flex flex-wrap items-center gap-2">
                                    <StatusSwitchPill
                                      checked={ib.enabled}
                                      label={ib.enabled ? '已启用' : '已停用'}
                                      tone="ok"
                                      disabled={inboundBusy}
                                      tip={ib.enabled ? '点击停用此 Inbound（主动清理 Xray 中的面板用户 u_*）' : '点击启用此 Inbound 并同步已绑定用户'}
                                      tipAlign="right"
                                      onClick={async () => {
                                        if (ib.enabled) {
                                          const ok = await onConfirm({
                                            title: `确认停用 Inbound「${ib.inbound_tag}」？`,
                                            description: `将停用 ${ib.server_name} 上的 ${ib.inbound_tag}（${ib.protocol.toUpperCase()}）入站。`,
                                            details: [
                                              '主动从 Xray 该入站移除全部面板托管用户（u_*），静态配置用户不受影响',
                                              `依赖此 Inbound 的 Mihomo 节点模板（当前 ${ib.dependent_node_count} 条）将从订阅中隐藏`,
                                              `已绑定的用户记录（当前 ${ib.bound_user_count} 人）会保留，重新启用后自动回放`,
                                            ],
                                            confirmLabel: '确认停用 Inbound',
                                            tone: 'warn',
                                          })
                                          if (!ok) return
                                        }
                                        await handleUpdateInbound(
                                          ib,
                                          { enabled: !ib.enabled },
                                          ib.enabled
                                            ? `已停用 ${ib.inbound_tag} 并同步清理 Xray 面板用户`
                                            : `已启用 ${ib.inbound_tag} 并同步已绑定用户`,
                                        )
                                      }}
                                    />

                                    <StatusSwitchPill
                                      checked={ib.auto_bind_new_users}
                                      label="自动绑定"
                                      suffix={ib.auto_bind_new_users && !autoBindEffective ? ' (未生效)' : undefined}
                                      tone="accent"
                                      dashedInactive={!autoBindEffective}
                                      disabled={inboundBusy}
                                      tip={
                                        autoBindEffective
                                          ? '当前对新注册用户生效（节点与 Inbound 均已启用且开启自动绑定）'
                                          : '需节点启用 + 节点自动绑定 + Inbound 启用 + Inbound 自动绑定四项同时开启才会对新用户生效'
                                      }
                                      tipAlign="right"
                                      onClick={() =>
                                        void handleUpdateInbound(
                                          ib,
                                          { auto_bind_new_users: !ib.auto_bind_new_users },
                                          `已${ib.auto_bind_new_users ? '关闭' : '开启'} ${ib.inbound_tag} 的新用户自动绑定`,
                                        )
                                      }
                                    />

                                    <div className="inline-flex items-center gap-1.5">
                                      <button
                                        type="button"
                                        disabled={inboundBusy}
                                        onClick={() => void handleBindAllUsersToInbound(ib)}
                                        className="btn-secondary inline-flex items-center gap-1 px-2.5 py-1 text-[11px]"
                                        data-tip="将当前所有已启用用户一键绑定到此 Inbound"
                                        data-tip-align="right"
                                      >
                                        <UserPlus className="h-3 w-3" />
                                        绑定全员
                                      </button>

                                      {(!ib.present_in_xray || !sv.enabled) && (
                                        <button
                                          type="button"
                                          disabled={inboundBusy}
                                          onClick={() => void handleDeleteInbound(ib)}
                                          className="btn-danger inline-flex items-center gap-1 px-2.5 py-1 text-[11px]"
                                        >
                                          <Trash2 className="h-3 w-3" />
                                          删除残留
                                        </button>
                                      )}
                                    </div>
                                  </div>
                                </div>

                                {isEditingFlow && (
                                  <div
                                    className="mt-2.5 flex flex-wrap items-center gap-1.5 border-t pt-2.5"
                                    style={{ borderColor: 'var(--border)' }}
                                  >
                                    <input
                                      value={editingFlowVal}
                                      onChange={(e) => setEditingFlowVal(e.target.value)}
                                      placeholder="留空或 xtls-rprx-vision"
                                      className="panel-input min-w-[180px] flex-1 px-2.5 py-1.5 font-mono text-base sm:max-w-xs sm:text-xs"
                                    />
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
                                      disabled={inboundBusy}
                                      onClick={() =>
                                        void handleUpdateInbound(
                                          ib,
                                          { flow: editingFlowVal.trim() },
                                          `已更新 ${ib.inbound_tag} 的 Flow 并同步 Xray`,
                                        )
                                      }
                                      className="btn-primary px-3 py-1 text-[11px]"
                                    >
                                      保存 Flow
                                    </button>
                                    <button
                                      type="button"
                                      onClick={() => setEditingFlowInboundId(null)}
                                      className="btn-secondary px-2.5 py-1 text-[11px]"
                                    >
                                      取消
                                    </button>
                                  </div>
                                )}
                              </div>
                            )
                          })}
                        </div>
                      )}
                    </div>
                  </div>
                )
              })}
            </div>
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

      {/* User Inbound Binding Modal */}
      {managingUser && (
        <div
          className={`${managingUserLeaving ? 'confirm-backdrop-exit' : 'confirm-backdrop-enter'} fixed inset-0 z-50 flex items-end justify-center p-3 backdrop-blur-[2px] sm:items-center sm:p-4`}
          style={{ backgroundColor: 'var(--backdrop)' }}
          onClick={() => {
            if (!savingUserInbounds) closeUserInboundsModal()
          }}
        >
          <div
            className={`${managingUserLeaving ? 'confirm-panel-exit' : 'confirm-panel-enter'} panel-card flex max-h-[85vh] w-full max-w-xl flex-col overflow-hidden`}
            style={{ boxShadow: 'var(--shadow-toast)' }}
            onClick={(e) => e.stopPropagation()}
          >
            <div
              className="flex items-start justify-between gap-3 border-b px-4 py-3.5 sm:px-5"
              style={{ borderColor: 'var(--border)' }}
            >
              <div className="min-w-0">
                <h3 className="truncate text-sm font-semibold">
                  管理用户 Inbound 绑定 — {managingUser.email}
                </h3>
                <p className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  保存后将立即通过 gRPC 同步至对应 Xray 节点，并实时决定该用户的 Mihomo 订阅清单。
                </p>
              </div>
              <button
                type="button"
                disabled={savingUserInbounds}
                onClick={closeUserInboundsModal}
                className="btn-secondary shrink-0 p-1.5"
                aria-label="关闭"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div
              className="flex flex-wrap items-center justify-between gap-2 border-b px-4 py-2.5 text-xs sm:px-5"
              style={{ borderColor: 'var(--border)', backgroundColor: 'var(--surface-subtle)' }}
            >
              <span style={{ color: 'var(--text-secondary)' }}>
                已勾选 <strong style={{ color: 'var(--accent-text)' }}>{managingUserInbounds.length}</strong> 个 Inbound · 预计可用节点模板{' '}
                <strong style={{ color: 'var(--ok)' }}>
                  {previewAccessibleNodesCount(managingUserInbounds)}
                </strong>{' '}
                / {data.nodes.length} 条
              </span>
              <div className="flex items-center gap-1.5">
                <button
                  type="button"
                  onClick={() =>
                    setManagingUserInbounds(
                      data.server_inbounds
                        .filter((ib) => ib.server_enabled && ib.enabled)
                        .map((ib) => ib.id),
                    )
                  }
                  className="btn-secondary px-2 py-1 text-[11px]"
                >
                  全选已启用
                </button>
                <button
                  type="button"
                  onClick={() => setManagingUserInbounds([])}
                  className="btn-secondary px-2 py-1 text-[11px]"
                >
                  全部清空
                </button>
              </div>
            </div>

            <div className="flex-1 space-y-4 overflow-y-auto p-4 sm:p-5">
              {data.server_inbounds.length === 0 ? (
                <p className="py-6 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                  暂无已发现的 Xray Inbound。请先在「入站」页启用 Xray 节点。
                </p>
              ) : (
                data.servers.map((sv) => {
                  const list = inboundsByServer.get(sv.id) ?? []
                  if (list.length === 0) return null
                  return (
                    <div key={sv.id} className="space-y-2">
                      <div className="flex flex-wrap items-center gap-2 text-xs font-semibold">
                        <span>{sv.name}</span>
                        <code className="text-[11px] font-normal" style={{ color: 'var(--text-muted)' }}>
                          {sv.grpc_addr}
                        </code>
                        {!sv.enabled && (
                          <span
                            className="rounded px-1.5 py-0.5 text-[10px]"
                            style={{ backgroundColor: 'var(--surface-subtle)', color: 'var(--text-muted)' }}
                          >
                            节点已停用
                          </span>
                        )}
                      </div>
                      <div className="grid gap-2 sm:grid-cols-2">
                        {list.map((ib) => {
                          const checked = managingUserInbounds.includes(ib.id)
                          return (
                            <label
                              key={ib.id}
                              className="flex cursor-pointer items-start gap-2.5 rounded-lg p-2.5 text-xs transition"
                              style={
                                checked
                                  ? {
                                      backgroundColor: 'var(--accent-soft)',
                                      border: '1px solid var(--accent-border)',
                                    }
                                  : {
                                      backgroundColor: 'var(--surface-subtle)',
                                      border: '1px solid var(--border)',
                                    }
                              }
                            >
                              <input
                                type="checkbox"
                                className="mt-0.5"
                                checked={checked}
                                onChange={() => toggleManagingUserInbound(ib.id)}
                              />
                              <div className="min-w-0 flex-1">
                                <div className="flex flex-wrap items-center gap-1.5">
                                  <span className="truncate font-mono font-semibold" style={{ color: 'var(--accent-text)' }}>
                                    {ib.inbound_tag}
                                  </span>
                                  <span className="text-[10px] uppercase" style={{ color: 'var(--text-muted)' }}>
                                    {ib.protocol}
                                  </span>
                                </div>
                                <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[10px]" style={{ color: 'var(--text-muted)' }}>
                                  {ib.flow && <code>{ib.flow}</code>}
                                  {!ib.enabled && (
                                    <span
                                      className="rounded px-1"
                                      style={{ backgroundColor: 'var(--surface)', color: 'var(--text-muted)' }}
                                    >
                                      已停用
                                    </span>
                                  )}
                                  {!ib.present_in_xray && (
                                    <span
                                      className="rounded px-1"
                                      style={{ backgroundColor: 'var(--warn-soft)', color: 'var(--warn)' }}
                                    >
                                      未发现
                                    </span>
                                  )}
                                  <span>关联 {ib.dependent_node_count} 模板</span>
                                </div>
                              </div>
                            </label>
                          )
                        })}
                      </div>
                    </div>
                  )
                })
              )}
            </div>

            <div
              className="flex justify-end gap-2 border-t px-4 py-3 sm:px-5"
              style={{ borderColor: 'var(--border)' }}
            >
              <button
                type="button"
                disabled={savingUserInbounds}
                onClick={closeUserInboundsModal}
                className="btn-secondary px-3.5 py-1.5 text-xs"
              >
                取消
              </button>
              <button
                type="button"
                disabled={savingUserInbounds}
                onClick={() => void handleSaveUserInbounds()}
                className="btn-primary px-4 py-1.5 text-xs"
              >
                {savingUserInbounds ? '保存并同步中...' : '保存并同步 Xray'}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}
