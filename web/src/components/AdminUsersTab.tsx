import { useCallback, useDeferredValue, useEffect, useMemo, useRef, useState } from 'react'
import { Link2, Search, Shield, Trash2, X } from 'lucide-react'
import {
  AdminOverviewResponse,
  api,
  formatBytes,
  formatDateTime,
  getBrowserTimezone,
  OnlineSnapshot,
  OnlineUser,
  ServerInbound,
  UserAdminView,
} from '../api/client'
import { AdminOnlineCard } from './AdminOnlineCard'
import { ConfirmFn } from './ConfirmDialog'
import { TrafficChart } from './TrafficChart'
import { LiveStatus } from '../utils/favicon'

type UserStatusFilter = 'all' | 'online' | 'offline' | 'disabled'

interface Props {
  currentUserId: number
  data: AdminOverviewResponse
  online: OnlineSnapshot | null
  loadingOnline: boolean
  autoRefreshOnline: boolean
  streamState: LiveStatus
  onToggleAutoRefresh: (next: boolean) => void
  onRefreshOnline: () => void
  onlineByUserId: Map<number, OnlineUser>
  inboundById: Map<number, ServerInbound>
  inboundsByServer: Map<number, ServerInbound[]>
  onReloadOverview: () => Promise<void>
  onNotice: (msg: string, tone?: 'ok' | 'warn' | 'err') => void
  onConfirm: ConfirmFn
}

export function AdminUsersTab({
  currentUserId,
  data,
  online,
  loadingOnline,
  autoRefreshOnline,
  streamState,
  onToggleAutoRefresh,
  onRefreshOnline,
  onlineByUserId,
  inboundById,
  inboundsByServer,
  onReloadOverview,
  onNotice,
  onConfirm,
}: Props) {
  const [userSearch, setUserSearch] = useState('')
  const [userStatusFilter, setUserStatusFilter] = useState<UserStatusFilter>('all')

  // User Inbound binding modal state (with smooth 155ms exit transition)
  const [managingUser, setManagingUser] = useState<UserAdminView | null>(null)
  const [managingUserLeaving, setManagingUserLeaving] = useState(false)
  const [managingUserInbounds, setManagingUserInbounds] = useState<number[]>([])
  const [savingUserInbounds, setSavingUserInbounds] = useState(false)
  const [busyUserIds, setBusyUserIds] = useState<Set<number>>(() => new Set())
  const [isDesktop, setIsDesktop] = useState(() =>
    typeof window !== 'undefined' ? window.matchMedia('(min-width: 1024px)').matches : true,
  )
  const modalExitTimerRef = useRef<number | null>(null)
  const modalPanelRef = useRef<HTMLDivElement | null>(null)
  const modalTriggerRef = useRef<HTMLElement | null>(null)

  const markUserBusy = (id: number, busy: boolean) => {
    setBusyUserIds((prev) => {
      const next = new Set(prev)
      if (busy) next.add(id)
      else next.delete(id)
      return next
    })
  }

  useEffect(() => {
    if (typeof window === 'undefined') return
    const mql = window.matchMedia('(min-width: 1024px)')
    const onChange = (e: MediaQueryListEvent) => setIsDesktop(e.matches)
    mql.addEventListener('change', onChange)
    return () => mql.removeEventListener('change', onChange)
  }, [])

  const closeUserInboundsModal = useCallback(() => {
    setManagingUserLeaving(true)
    if (modalExitTimerRef.current !== null) {
      window.clearTimeout(modalExitTimerRef.current)
    }
    modalExitTimerRef.current = window.setTimeout(() => {
      modalExitTimerRef.current = null
      setManagingUser(null)
      setManagingUserLeaving(false)
      modalTriggerRef.current?.focus?.()
      modalTriggerRef.current = null
    }, 155)
  }, [])

  useEffect(() => {
    return () => {
      if (modalExitTimerRef.current !== null) {
        window.clearTimeout(modalExitTimerRef.current)
      }
    }
  }, [])

  useEffect(() => {
    if (!managingUser) return
    const prevOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    const focusSelector =
      'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'
    const firstFocusable = modalPanelRef.current?.querySelector<HTMLElement>(focusSelector)
    firstFocusable?.focus()
    return () => {
      document.body.style.overflow = prevOverflow
    }
  }, [managingUser])

  useEffect(() => {
    if (!managingUser) return
    const focusSelector =
      'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !savingUserInbounds && !managingUserLeaving) {
        closeUserInboundsModal()
        return
      }
      if (e.key === 'Tab' && modalPanelRef.current) {
        const focusables = Array.from(modalPanelRef.current.querySelectorAll<HTMLElement>(focusSelector))
        if (focusables.length === 0) return
        const first = focusables[0]
        const last = focusables[focusables.length - 1]
        const active = document.activeElement
        if (e.shiftKey) {
          if (active === first || !modalPanelRef.current.contains(active)) {
            e.preventDefault()
            last.focus()
          }
        } else if (active === last || !modalPanelRef.current.contains(active)) {
          e.preventDefault()
          first.focus()
        }
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [managingUser, savingUserInbounds, managingUserLeaving, closeUserInboundsModal])

  const handleAdminToggleUser = async (u: UserAdminView) => {
    if (busyUserIds.has(u.id)) return
    markUserBusy(u.id, true)
    try {
      const res = await api.toggleUser(u.id, !u.enabled)
      onNotice(res.sync_warning || `已${u.enabled ? '禁用并踢出' : '启用'} ${u.email}`, res.sync_warning ? 'warn' : 'ok')
      await onReloadOverview()
    } catch (e) {
      onNotice(e instanceof Error ? e.message : '操作失败', 'err')
    } finally {
      markUserBusy(u.id, false)
    }
  }

  const handleAdminSetUserRole = async (u: UserAdminView) => {
    if (busyUserIds.has(u.id)) return
    const nextRole = u.role === 'admin' ? 'user' : 'admin'
    markUserBusy(u.id, true)
    try {
      await api.setUserRole(u.id, nextRole)
      onNotice(`已将 ${u.email} 设为 ${nextRole}`, 'ok')
      await onReloadOverview()
    } catch (e) {
      onNotice(e instanceof Error ? e.message : '操作失败', 'err')
    } finally {
      markUserBusy(u.id, false)
    }
  }

  const handleAdminDeleteUser = async (u: UserAdminView) => {
    if (busyUserIds.has(u.id)) return
    const ok = await onConfirm({
      title: `确认永久删除用户 ${u.email}？`,
      description: '将彻底删除该账号及其全部关联数据，此操作不可恢复。',
      details: [
        '级联删除该用户所有后量子公钥、Inbound 绑定与历史流量记录',
        '立即通过 gRPC 从所有已启用的 Xray 节点移除该用户 UUID',
        '若该邮箱仍在 Cloudflare Access 白名单中，下次登录会以全新 UUID 与订阅 Token 重新建号',
      ],
      confirmLabel: '确认删除用户',
      tone: 'danger',
    })
    if (!ok) return
    markUserBusy(u.id, true)
    try {
      const res = await api.deleteUser(u.id)
      onNotice(res.sync_warning || `已删除用户 ${u.email}`, res.sync_warning ? 'warn' : 'ok')
      await onReloadOverview()
    } catch (e) {
      onNotice(e instanceof Error ? e.message : '删除用户失败', 'err')
    } finally {
      markUserBusy(u.id, false)
    }
  }

  const handleAdminResetUserUUID = async (u: UserAdminView) => {
    if (busyUserIds.has(u.id)) return
    const ok = await onConfirm({
      title: `强制重置 ${u.email} 的 UUID？`,
      description: '旧 UUID 将立即失效，新 UUID 会实时推送至该用户已绑定的启用 Xray 入站。',
      confirmLabel: '确认重置 UUID',
      tone: 'warn',
    })
    if (!ok) return
    markUserBusy(u.id, true)
    try {
      const res = await api.adminResetUserUUID(u.id)
      onNotice(res.sync_warning || `已重置 ${u.email} 的 UUID`, res.sync_warning ? 'warn' : 'ok')
      await onReloadOverview()
    } catch (e) {
      onNotice(e instanceof Error ? e.message : '重置失败', 'err')
    } finally {
      markUserBusy(u.id, false)
    }
  }

  const handleAdminResetUserSubToken = async (u: UserAdminView) => {
    if (busyUserIds.has(u.id)) return
    const ok = await onConfirm({
      title: `强制重置 ${u.email} 的订阅链接 Token？`,
      description: '旧订阅链接将立即失效并返回 404，该用户需更新客户端订阅 URL。',
      confirmLabel: '确认重置 Token',
      tone: 'warn',
    })
    if (!ok) return
    markUserBusy(u.id, true)
    try {
      await api.adminResetUserSubToken(u.id)
      onNotice(`已重置 ${u.email} 的订阅 Token`, 'ok')
      await onReloadOverview()
    } catch (e) {
      onNotice(e instanceof Error ? e.message : '重置失败', 'err')
    } finally {
      markUserBusy(u.id, false)
    }
  }

  const openUserInboundsModal = (u: UserAdminView) => {
    if (modalExitTimerRef.current !== null) {
      window.clearTimeout(modalExitTimerRef.current)
      modalExitTimerRef.current = null
    }
    modalTriggerRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
    setManagingUserLeaving(false)
    setManagingUser(u)
    setManagingUserInbounds([...(u.inbound_ids ?? [])])
  }

  const toggleManagingUserInbound = (inboundId: number) => {
    if (savingUserInbounds || managingUserLeaving) return
    setManagingUserInbounds((prev) =>
      prev.includes(inboundId) ? prev.filter((id) => id !== inboundId) : [...prev, inboundId],
    )
  }

  const handleSaveUserInbounds = async () => {
    if (!managingUser || savingUserInbounds || managingUserLeaving) return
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
      await onReloadOverview()
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '保存用户 Inbound 绑定失败', 'err')
    } finally {
      setSavingUserInbounds(false)
    }
  }

  const renderUserOnlineStatus = (
    u: UserAdminView,
    ou?: OnlineUser,
    withTip = false,
    tipPos?: 'bottom',
  ) => {
    if (!u.enabled) {
      return (
        <span
          className="inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-2 py-0.5 text-[11px] font-medium"
          style={{
            backgroundColor: 'var(--danger-soft)',
            color: 'var(--danger)',
            border: '1px solid var(--danger-border)',
          }}
        >
          <span className="h-1.5 w-1.5 rounded-full" style={{ backgroundColor: 'var(--danger)' }} />
          已禁用
        </span>
      )
    }
    if (ou && ou.online_count > 0) {
      return (
        <span
          data-tip={withTip ? ou.ips.map((i) => `${i.ip} (${i.server_name})`).join('\n') : undefined}
          data-tip-pos={withTip ? tipPos : undefined}
          className="inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-2 py-0.5 text-[11px] font-medium"
          style={{
            backgroundColor: 'var(--ok-soft)',
            color: 'var(--ok)',
            border: '1px solid var(--ok-border)',
          }}
        >
          <span className="h-1.5 w-1.5 rounded-full" style={{ backgroundColor: 'var(--ok)' }} />
          {ou.online_count} IP 在线
        </span>
      )
    }
    return (
      <span
        className="inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-2 py-0.5 text-[11px] font-medium"
        style={{
          backgroundColor: 'var(--warn-soft)',
          color: 'var(--warn)',
          border: '1px solid var(--warn-border)',
        }}
      >
        <span className="h-1.5 w-1.5 rounded-full" style={{ backgroundColor: 'var(--warn)' }} />
        离线
      </span>
    )
  }

  const userFilterCounts = useMemo(() => {
    const allUsers = data.users ?? []
    let onlineCount = 0
    let offlineCount = 0
    let disabledCount = 0
    for (const u of allUsers) {
      if (!u.enabled) {
        disabledCount += 1
      } else if ((onlineByUserId.get(u.id)?.online_count ?? 0) > 0) {
        onlineCount += 1
      } else {
        offlineCount += 1
      }
    }
    return { all: allUsers.length, online: onlineCount, offline: offlineCount, disabled: disabledCount }
  }, [data.users, onlineByUserId])

  const deferredUserSearch = useDeferredValue(userSearch)

  const filteredUsers = useMemo(() => {
    const allUsers = data.users ?? []
    const q = deferredUserSearch.trim().toLowerCase()
    return allUsers.filter((u) => {
      if (userStatusFilter === 'disabled' && u.enabled) return false
      if (userStatusFilter === 'online' && (!u.enabled || (onlineByUserId.get(u.id)?.online_count ?? 0) === 0)) {
        return false
      }
      if (userStatusFilter === 'offline' && (!u.enabled || (onlineByUserId.get(u.id)?.online_count ?? 0) > 0)) {
        return false
      }
      if (q && !u.email.toLowerCase().includes(q) && !u.xray_uuid.toLowerCase().includes(q)) {
        return false
      }
      return true
    })
  }, [data.users, deferredUserSearch, userStatusFilter, onlineByUserId])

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

  return (
    <>
      <div className="space-y-6">
        {/* Live Online Users Card */}
        <AdminOnlineCard
          online={online}
          loadingOnline={loadingOnline}
          autoRefreshOnline={autoRefreshOnline}
          streamState={streamState}
          onToggleAutoRefresh={onToggleAutoRefresh}
          onRefresh={onRefreshOnline}
        />

        <TrafficChart
          points={data.global_traffic_daily}
          title="近 30 天全站流量趋势"
          tzLabel={getBrowserTimezone().displayLabel}
        />

        <div className="panel-card overflow-hidden">
          <div
            className="flex flex-col gap-3 border-b px-4 py-3.5 sm:px-5 lg:flex-row lg:items-center lg:justify-between"
            style={{ borderColor: 'var(--border)' }}
          >
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="text-sm font-semibold">全部用户管理</h3>
              {(userSearch.trim() !== '' || userStatusFilter !== 'all') && (
                <span
                  className="rounded-full px-2 py-0.5 text-[11px] font-medium"
                  style={{
                    backgroundColor: 'var(--accent-soft)',
                    color: 'var(--accent-text)',
                  }}
                >
                  已筛选 {filteredUsers.length} / {data.users.length}
                </span>
              )}
            </div>

            <div className="flex flex-col gap-2 sm:flex-row sm:flex-wrap sm:items-center">
              <div className="relative w-full sm:w-56">
                <Search
                  className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2"
                  style={{ color: 'var(--text-muted)' }}
                />
                <input
                  type="text"
                  value={userSearch}
                  onChange={(e) => setUserSearch(e.target.value)}
                  placeholder="搜索邮箱或 UUID..."
                  className="panel-input w-full py-1.5 pr-7 pl-8 text-base sm:text-xs"
                />
                {userSearch && (
                  <button
                    type="button"
                    onClick={() => setUserSearch('')}
                    aria-label="清空搜索"
                    className="absolute top-1/2 right-2 -translate-y-1/2 rounded p-0.5 transition hover:opacity-80"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                )}
              </div>

              <div className="flex flex-wrap items-center gap-1.5">
                {(
                  [
                    { id: 'all', label: `全部 ${userFilterCounts.all}` },
                    { id: 'online', label: `在线 ${userFilterCounts.online}` },
                    { id: 'offline', label: `离线 ${userFilterCounts.offline}` },
                    { id: 'disabled', label: `已禁用 ${userFilterCounts.disabled}` },
                  ] as const
                ).map((item) => {
                  const active = userStatusFilter === item.id
                  return (
                    <button
                      key={item.id}
                      type="button"
                      onClick={() => setUserStatusFilter(item.id)}
                      className="rounded-full px-2.5 py-1 text-[11px] font-medium transition"
                      style={
                        active
                          ? {
                              backgroundColor: 'var(--accent-soft)',
                              border: '1px solid var(--accent-border)',
                              color: 'var(--accent-text)',
                            }
                          : {
                              backgroundColor: 'var(--surface-subtle)',
                              border: '1px solid var(--border)',
                              color: 'var(--text-muted)',
                            }
                      }
                    >
                      {item.label}
                    </button>
                  )
                })}
              </div>
            </div>
          </div>

          {/* Render only the active viewport layout so online SSE pushes avoid 2x DOM & formatDateTime work */}
          {!isDesktop ? (
          <div className="divide-y" style={{ borderColor: 'var(--border)' }}>
            {filteredUsers.length === 0 ? (
              <div className="px-4 py-8 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                <p>没有符合筛选条件的用户</p>
                <button
                  type="button"
                  onClick={() => {
                    setUserSearch('')
                    setUserStatusFilter('all')
                  }}
                  className="btn-secondary mt-3 px-3 py-1.5 text-xs"
                >
                  重置筛选
                </button>
              </div>
            ) : (
              filteredUsers.map((u) => {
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
                      <div className="flex shrink-0 items-center">
                        {renderUserOnlineStatus(u, ou, false)}
                      </div>
                    </div>

                    <div className="panel-subtle grid grid-cols-2 gap-2 p-2.5 text-[11px] sm:grid-cols-4">
                      <button
                        type="button"
                        onClick={() => openUserInboundsModal(u)}
                        className="text-left transition hover:opacity-80"
                      >
                        <span className="block" style={{ color: 'var(--text-muted)' }}>
                          Inbound / 节点
                        </span>
                        <span
                          className="inline-flex items-center gap-1 font-semibold"
                          style={{ color: (u.inbound_ids?.length ?? 0) > 0 ? 'var(--accent-text)' : 'var(--text-secondary)' }}
                        >
                          <Link2 className="h-3 w-3 shrink-0" />
                          {u.inbound_ids?.length ?? 0} 入站 · {u.accessible_node_count} 节点
                        </span>
                      </button>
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
                        disabled={busyUserIds.has(u.id) || (protectedAdmin && u.enabled)}
                        onClick={() => void handleAdminToggleUser(u)}
                        className="btn-secondary py-1.5 text-center text-xs sm:px-3"
                      >
                        {u.enabled ? '禁用账号' : '启用账号'}
                      </button>
                      <button
                        type="button"
                        disabled={busyUserIds.has(u.id) || protectedAdmin}
                        onClick={() => void handleAdminDeleteUser(u)}
                        className="btn-danger inline-flex items-center justify-center gap-1 py-1.5 text-xs sm:px-3"
                      >
                        <Trash2 className="h-3 w-3" />
                        删除账号
                      </button>
                      <button
                        type="button"
                        disabled={busyUserIds.has(u.id) || (protectedAdmin && u.role === 'admin')}
                        onClick={() => void handleAdminSetUserRole(u)}
                        className="btn-secondary inline-flex items-center justify-center gap-1 py-1.5 text-xs sm:px-3"
                      >
                        <Shield className="h-3 w-3" />
                        {u.role === 'admin' ? '降级用户' : '设为管理'}
                      </button>
                      <button
                        type="button"
                        disabled={busyUserIds.has(u.id)}
                        onClick={() => void handleAdminResetUserUUID(u)}
                        className="btn-secondary py-1.5 text-center text-xs sm:px-3"
                        style={{ color: 'var(--warn)', borderColor: 'var(--warn-border)', backgroundColor: 'var(--warn-soft)' }}
                      >
                        重置 UUID
                      </button>
                      <button
                        type="button"
                        disabled={busyUserIds.has(u.id)}
                        onClick={() => void handleAdminResetUserSubToken(u)}
                        className="btn-secondary col-span-2 py-1.5 text-center text-xs sm:col-span-1 sm:px-3"
                      >
                        重置 Token
                      </button>
                    </div>
                  </div>
                )
              })
            )}
          </div>
          ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead style={{ backgroundColor: 'var(--surface-subtle)', color: 'var(--text-muted)' }}>
                <tr className="border-b" style={{ borderColor: 'var(--border)' }}>
                  <th className="px-4 py-3 font-medium">邮箱 / 角色</th>
                  <th className="px-4 py-3 font-medium">在线状态</th>
                  <th className="px-4 py-3 font-medium">Inbound / 节点</th>
                  <th className="px-4 py-3 font-medium">公钥数</th>
                  <th className="px-4 py-3 font-medium">本月流量</th>
                  <th className="px-4 py-3 font-medium">累计流量</th>
                  <th className="px-4 py-3 font-medium">最近登录</th>
                  <th className="px-4 py-3 text-right font-medium">操作</th>
                </tr>
              </thead>
              <tbody>
                {filteredUsers.length === 0 ? (
                  <tr>
                    <td colSpan={8} className="px-4 py-8 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                      <span>没有符合筛选条件的用户</span>
                      <button
                        type="button"
                        onClick={() => {
                          setUserSearch('')
                          setUserStatusFilter('all')
                        }}
                        className="btn-secondary ml-3 px-2.5 py-1 text-xs"
                      >
                        重置筛选
                      </button>
                    </td>
                  </tr>
                ) : (
                  filteredUsers.map((u, idx) => {
                    const protectedAdmin = u.is_seed_admin || u.id === currentUserId
                    const ou = onlineByUserId.get(u.id)
                    const rowTipPos = idx === 0 ? 'bottom' : undefined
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
                          {renderUserOnlineStatus(u, ou, true, rowTipPos)}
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
                              disabled={busyUserIds.has(u.id) || (protectedAdmin && u.enabled)}
                              data-tip={protectedAdmin ? '种子超管或当前登录账号受保护' : undefined}
                              data-tip-align="right"
                              onClick={() => void handleAdminToggleUser(u)}
                              className="btn-secondary px-2 py-1 text-[11px]"
                            >
                              {u.enabled ? '禁用' : '启用'}
                            </button>
                            <button
                              type="button"
                              disabled={busyUserIds.has(u.id) || protectedAdmin}
                              data-tip={protectedAdmin ? '种子超管或当前登录账号不可删除' : undefined}
                              data-tip-align="right"
                              onClick={() => void handleAdminDeleteUser(u)}
                              className="btn-danger inline-flex items-center gap-1 px-2 py-1 text-[11px]"
                            >
                              <Trash2 className="h-3 w-3" />
                              删除
                            </button>
                            <button
                              type="button"
                              disabled={busyUserIds.has(u.id) || (protectedAdmin && u.role === 'admin')}
                              data-tip={protectedAdmin ? '种子超管或当前登录账号不可降级' : undefined}
                              data-tip-align="right"
                              onClick={() => void handleAdminSetUserRole(u)}
                              className="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-[11px]"
                            >
                              <Shield className="h-3 w-3" />
                              {u.role === 'admin' ? '降级' : '提权'}
                            </button>
                            <button
                              type="button"
                              disabled={busyUserIds.has(u.id)}
                              onClick={() => void handleAdminResetUserUUID(u)}
                              className="btn-secondary px-2 py-1 text-[11px]"
                              style={{ color: 'var(--warn)', borderColor: 'var(--warn-border)', backgroundColor: 'var(--warn-soft)' }}
                            >
                              重置 UUID
                            </button>
                            <button
                              type="button"
                              disabled={busyUserIds.has(u.id)}
                              onClick={() => void handleAdminResetUserSubToken(u)}
                              className="btn-secondary px-2 py-1 text-[11px]"
                            >
                              重置 Token
                            </button>
                          </div>
                        </td>
                      </tr>
                    )
                  })
                )}
              </tbody>
            </table>
          </div>
          )}
        </div>
      </div>

      {/* User Inbound Binding Modal */}
      {managingUser && (
        <div
          className={`${managingUserLeaving ? 'confirm-backdrop-exit' : 'confirm-backdrop-enter'} fixed inset-0 z-50 flex items-end justify-center p-3 backdrop-blur-[2px] sm:items-center sm:p-4`}
          style={{ backgroundColor: 'var(--backdrop)' }}
          onClick={() => {
            if (!savingUserInbounds && !managingUserLeaving) closeUserInboundsModal()
          }}
        >
          <div
            ref={modalPanelRef}
            role="dialog"
            aria-modal="true"
            aria-labelledby="user-inbounds-modal-title"
            className={`${managingUserLeaving ? 'confirm-panel-exit' : 'confirm-panel-enter'} panel-card flex max-h-[85vh] w-full max-w-xl flex-col overflow-hidden`}
            style={{ boxShadow: 'var(--shadow-toast)' }}
            onClick={(e) => e.stopPropagation()}
          >
            <div
              className="flex items-start justify-between gap-3 border-b px-4 py-3.5 sm:px-5"
              style={{ borderColor: 'var(--border)' }}
            >
              <div className="min-w-0">
                <h3 id="user-inbounds-modal-title" className="truncate text-sm font-semibold">
                  管理用户 Inbound 绑定 — {managingUser.email}
                </h3>
                <p className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  保存后将立即通过 gRPC 同步至对应 Xray 节点，并实时决定该用户的 Mihomo 订阅清单。
                </p>
              </div>
              <button
                type="button"
                disabled={savingUserInbounds || managingUserLeaving}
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
                  disabled={savingUserInbounds || managingUserLeaving}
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
                  disabled={savingUserInbounds || managingUserLeaving}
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
                                disabled={savingUserInbounds || managingUserLeaving}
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
                disabled={savingUserInbounds || managingUserLeaving}
                onClick={closeUserInboundsModal}
                className="btn-secondary px-3.5 py-1.5 text-xs"
              >
                取消
              </button>
              <button
                type="button"
                disabled={savingUserInbounds || managingUserLeaving}
                onClick={() => void handleSaveUserInbounds()}
                className="btn-primary px-4 py-1.5 text-xs"
              >
                {savingUserInbounds ? '保存并同步中...' : '保存并同步 Xray'}
              </button>
            </div>
          </div>
        </div>
      )}
    </>
  )
}
