import {
  adminApi,
  type AdminNode,
  type AdminOverviewResponse,
  type OnlineSnapshot,
  type OnlineUser,
  type ServerInbound,
  type ServerInfo,
  type UserAdminView,
} from '../api/admin'
import { isAuthExpiredError, isForbiddenError } from '../api/client'
import type { LiveStatus } from '../utils/favicon'
import { isNodeUsable } from '../utils/revoke'
import { sessionStore, type ChartWindowDays } from './session.svelte'
import { toastStore } from './toast.svelte'

function initialChartWindow(): ChartWindowDays {
  if (typeof window !== 'undefined' && window.innerWidth < 640) {
    return 7
  }
  return 30
}

const ADMIN_ONLY_REFRESH_REASONS = new Set([
  'jit_register',
  'user_delete',
  'user_grace_clear',
  'server_create',
  'xray_sync',
  'xray_resync',
  'agent_enroll',
  'agent_online',
  'agent_offline',
  'agent_reset_pairing',
  'agent_revoke',
])

const USER_SCOPED_REFRESH_REASONS = new Set([
  'user_toggle',
  'user_role',
  'user_nodes',
  'uuid_reset',
  'sub_token_reset',
  'pubkey_add',
  'pubkey_delete',
])

function shouldRefreshOwnMe(reason?: string, target?: string): boolean {
  if (!reason) return true
  if (ADMIN_ONLY_REFRESH_REASONS.has(reason)) return false
  if (USER_SCOPED_REFRESH_REASONS.has(reason)) {
    const myEmail = sessionStore.me?.user.email?.toLowerCase()
    if (!myEmail || !target) return true
    return target.toLowerCase() === myEmail
  }
  return true
}

class AdminStore {
  activated = $state(false)
  data = $state<AdminOverviewResponse | null>(null)
  online = $state.raw<OnlineSnapshot | null>(null)
  loading = $state(false)
  loadError = $state<string | null>(null)
  loadingOnline = $state(false)
  autoRefreshOnline = $state(true)
  streamState = $state<LiveStatus>('connecting')
  syncing = $state(false)
  chartDays = $state<ChartWindowDays>(initialChartWindow())

  onlineByUserId = $derived(
    new Map<number, OnlineUser>((this.online?.users ?? []).map((u) => [u.user_id, u])),
  )
  inboundById = $derived(
    new Map<number, ServerInbound>((this.data?.server_inbounds ?? []).map((ib) => [ib.id, ib])),
  )
  nodeById = $derived(
    new Map<number, AdminNode>((this.data?.nodes ?? []).map((n) => [n.id, n])),
  )
  inboundsByServer = $derived.by(() => {
    const m = new Map<number, ServerInbound[]>()
    for (const ib of this.data?.server_inbounds ?? []) {
      const list = m.get(ib.server_id)
      if (list) list.push(ib)
      else m.set(ib.server_id, [ib])
    }
    return m
  })
  enabledInboundsCount = $derived(
    (this.data?.server_inbounds ?? []).filter((ib) => ib.server_enabled && ib.enabled).length,
  )
  readyNodesCount = $derived(
    (this.data?.nodes ?? []).filter((n) => isNodeUsable(n, this.inboundById)).length,
  )
  enabledUsersCount = $derived((this.data?.users ?? []).filter((u) => u.enabled).length)

  private inFlight: Promise<void> | null = null
  private needsRefetch = false
  private needsNonSSE = false
  private refreshTimer: number | null = null
  private refreshRelease: (() => void) | null = null
  private echoSuppressUntil = 0
  private lastAuthRecoverAt = 0
  private backoffTimer: number | null = null
  private backoffAttempt = 0
  private es: EventSource | null = null
  private pollFallbackTimer: number | null = null
  private errorCount = 0
  private listenersBound = false
  private resetGen = 0
  private mutationSeq = 0

  activate() {
    if (!sessionStore.isAdmin) return
    if (this.activated) {
      // Already active: state & multiplexed SSE remain warm across tab switches.
      if (!this.data && !this.loading) {
        this.loading = true
        void this.loadOverview()
      }
      return
    }
    this.activated = true
    this.loading = true
    sessionStore.registerAdminHooks({
      reset: () => this.reset(),
      onSessionExpired: () => this.onSessionExpired(),
    })
    this.bindGlobalListeners()
    this.syncStreamMode()
    void this.loadOverview()
  }

  toggleAutoRefresh = (enabled: boolean) => {
    this.autoRefreshOnline = enabled
    this.syncStreamMode()
  }

  private syncStreamMode() {
    if (!this.activated) {
      sessionStore.setAdminStreamOwnership(false)
      sessionStore.setAdminStreamState(null)
      this.closeStream()
      return
    }
    if (sessionStore.sessionExpired) {
      this.streamState = 'disconnected'
      sessionStore.setAdminStreamState('disconnected')
      this.closeStream()
      return
    }
    if (!this.autoRefreshOnline) {
      this.streamState = 'paused'
      sessionStore.setAdminStreamOwnership(false)
      sessionStore.setAdminStreamState(null)
      this.closeStream()
      return
    }
    sessionStore.setAdminStreamOwnership(true)
    if (typeof EventSource === 'undefined') {
      if (this.pollFallbackTimer === null) {
        this.pollFallbackTimer = window.setInterval(() => void this.loadOnline(), 5000)
      }
      return
    }
    if (document.hidden) {
      this.setState('paused')
    } else {
      this.connectStream()
    }
  }

  private setState(next: LiveStatus) {
    this.streamState = next
    if (this.activated && this.autoRefreshOnline) {
      sessionStore.setAdminStreamState(next)
    }
  }

  private closeStream() {
    if (this.es) {
      this.es.close()
      this.es = null
    }
    if (this.pollFallbackTimer !== null) {
      window.clearInterval(this.pollFallbackTimer)
      this.pollFallbackTimer = null
    }
  }

  // Coalesced non-blocking background sync after local in-place mutations to refresh
  // secondary aggregates (audit_logs, bound counts, discovered inbounds) without blocking buttons.
  scheduleBackgroundRefresh = () => {
    if (!this.activated) return
    if (this.inFlight) {
      this.needsRefetch = true
      this.needsNonSSE = true
      return
    }
    if (this.refreshTimer !== null) return
    this.refreshTimer = window.setTimeout(() => {
      this.refreshTimer = null
      if (this.activated) {
        void this.loadOverview({ fromSSE: false })
      }
    }, 250)
  }

  private scheduleOverviewRefresh(fromSSEFrame = false) {
    if (!this.activated) return
    if (this.refreshTimer !== null) {
      if (fromSSEFrame) sessionStore.triggerPulse()
      return
    }
    if (fromSSEFrame && this.echoSuppressUntil > Date.now()) {
      this.echoSuppressUntil = 0
      sessionStore.triggerPulse()
      return
    }
    const release = fromSSEFrame ? sessionStore.beginSync() : null
    this.refreshRelease = release
    this.refreshTimer = window.setTimeout(() => {
      this.refreshTimer = null
      this.refreshRelease = null
      if (this.activated) {
        void this.loadOverview({ fromSSE: fromSSEFrame }).finally(() => {
          release?.()
        })
      } else {
        release?.()
      }
    }, 250)
  }

  private clearBackoffTimer() {
    if (this.backoffTimer !== null) {
      window.clearTimeout(this.backoffTimer)
      this.backoffTimer = null
    }
  }

  private scheduleAdminRecoveryBackoff(retryAuthProbe: boolean) {
    if (this.backoffTimer !== null) return
    const delayMs = Math.min(30000, 5000 * Math.pow(2, this.backoffAttempt))
    this.backoffAttempt = Math.min(this.backoffAttempt + 1, 3)
    this.backoffTimer = window.setTimeout(() => {
      this.backoffTimer = null
      if (!this.activated || !this.autoRefreshOnline || sessionStore.sessionExpired || !sessionStore.me) return
      if (document.hidden) {
        this.setState('paused')
        return
      }
      if (retryAuthProbe) {
        void this.handleAdminAuthRecovery()
      } else {
        this.lastAuthRecoverAt = Date.now()
        this.connectStream()
      }
    }, delayMs)
  }

  private async handleAdminAuthRecovery() {
    const ok = await sessionStore.loadMe(true, true)
    if (!this.activated || !this.autoRefreshOnline || sessionStore.sessionExpired || !sessionStore.me) return
    if (!sessionStore.isAdmin) {
      this.reset()
      return
    }
    if (!ok) {
      // Transient 5xx / network drop during probe: keep retrying with bounded exponential backoff.
      this.scheduleAdminRecoveryBackoff(true)
      return
    }
    const now = Date.now()
    if (now - this.lastAuthRecoverAt >= 5000) {
      this.lastAuthRecoverAt = now
      this.backoffAttempt = 0
      this.connectStream()
      return
    }
    this.scheduleAdminRecoveryBackoff(false)
  }

  private connectStream() {
    if (!this.activated || !this.autoRefreshOnline || this.es || document.hidden || sessionStore.sessionExpired) {
      return
    }
    if (typeof navigator !== 'undefined' && !navigator.onLine) {
      this.setState('disconnected')
      return
    }
    this.setState('connecting')
    const source = new EventSource('/api/admin/online/stream', { withCredentials: true })
    this.es = source

    source.onopen = () => {
      this.errorCount = 0
      this.backoffAttempt = 0
      if (this.es === source) {
        this.setState('live')
      }
    }
    source.addEventListener('online', (evt) => {
      if (this.es !== source) return
      this.errorCount = 0
      try {
        const snap = JSON.parse((evt as MessageEvent).data) as OnlineSnapshot
        this.online = snap
        this.setState('live')
        sessionStore.triggerPulse()
      } catch {
        // Ignore malformed payload
      }
    })
    source.addEventListener('refresh', (evt) => {
      if (this.es !== source) return
      let reason: string | undefined
      let target: string | undefined
      try {
        const ev = JSON.parse((evt as MessageEvent).data) as { reason?: string; target?: string }
        reason = ev.reason
        target = ev.target
        if (reason === 'jit_register' && target) {
          toastStore.show(`新用户 ${target} 已完成首次登录开通`, 'ok')
        }
      } catch {
        // Ignore malformed metadata
      }
      this.scheduleOverviewRefresh(true)
      if (shouldRefreshOwnMe(reason, target)) {
        sessionStore.scheduleMeRefresh(true)
      }
    })
    source.addEventListener('auth_expired', () => {
      if (this.es !== source) return
      this.closeStream()
      this.setState('disconnected')
      void this.handleAdminAuthRecovery()
    })
    source.onerror = () => {
      if (this.es !== source) return
      if (source.readyState === EventSource.CLOSED) {
        this.closeStream()
        this.setState('disconnected')
        if (typeof navigator === 'undefined' || navigator.onLine) {
          void this.handleAdminAuthRecovery()
        }
        return
      }
      this.errorCount += 1
      if ((typeof navigator !== 'undefined' && !navigator.onLine) || this.errorCount >= 3) {
        this.setState('disconnected')
        if (this.errorCount === 3 && (typeof navigator === 'undefined' || navigator.onLine)) {
          void adminApi.getAdminOnline().catch((err) => {
            if (isForbiddenError(err)) {
              void this.handleAdminAuthRecovery()
            }
          })
        }
      } else {
        this.setState('reconnecting')
      }
    }
  }

  private onVisibility = () => {
    if (!this.activated || !this.autoRefreshOnline || sessionStore.sessionExpired) return
    if (document.hidden) {
      this.clearBackoffTimer()
      this.closeStream()
      this.setState('paused')
    } else {
      this.clearBackoffTimer()
      this.backoffAttempt = 0
      this.scheduleOverviewRefresh(false)
      sessionStore.scheduleMeRefresh(false)
      this.connectStream()
    }
  }

  private onOffline = () => {
    if (this.activated && this.autoRefreshOnline) {
      this.clearBackoffTimer()
      this.setState('disconnected')
    }
  }

  private onOnline = () => {
    if (!this.activated || !this.autoRefreshOnline || document.hidden || sessionStore.sessionExpired) return
    this.clearBackoffTimer()
    this.backoffAttempt = 0
    this.errorCount = 0
    this.closeStream()
    this.scheduleOverviewRefresh(false)
    sessionStore.scheduleMeRefresh(false)
    this.connectStream()
  }

  private bindGlobalListeners() {
    if (this.listenersBound || typeof window === 'undefined') return
    this.listenersBound = true
    document.addEventListener('visibilitychange', this.onVisibility)
    window.addEventListener('offline', this.onOffline)
    window.addEventListener('online', this.onOnline)
  }

  private unbindGlobalListeners() {
    if (!this.listenersBound || typeof window === 'undefined') return
    this.listenersBound = false
    document.removeEventListener('visibilitychange', this.onVisibility)
    window.removeEventListener('offline', this.onOffline)
    window.removeEventListener('online', this.onOnline)
  }

  loadOverview = async (opts?: { fromSSE?: boolean }): Promise<void> => {
    if (this.refreshTimer !== null) {
      window.clearTimeout(this.refreshTimer)
      this.refreshTimer = null
    }
    if (this.refreshRelease) {
      this.refreshRelease()
      this.refreshRelease = null
    }
    if (this.inFlight) {
      this.needsRefetch = true
      if (!opts?.fromSSE) {
        this.needsNonSSE = true
      }
      return this.inFlight.then(() => {
        if (this.inFlight) return this.inFlight
      })
    }

    const gen = this.resetGen
    const mutSeq = this.mutationSeq
    let task: Promise<void> | null = null
    task = (async () => {
      let stopRefetch = false
      let shouldRefetch = false
      let nextFromSSE = true
      try {
        const res = await adminApi.getAdminOverview()
        if (!this.activated || gen !== this.resetGen) return
        if (mutSeq !== this.mutationSeq) {
          this.needsRefetch = true
          this.needsNonSSE = true
          return
        }
        if (!opts?.fromSSE) {
          this.echoSuppressUntil = Date.now() + 800
        }
        this.data = res
        this.loadError = null
      } catch (e) {
        if (!this.activated || gen !== this.resetGen) return
        if (isAuthExpiredError(e) || isForbiddenError(e)) {
          stopRefetch = true
        }
        if (isForbiddenError(e)) {
          void sessionStore.loadMe(true)
        }
        const msg = e instanceof Error ? e.message : '加载管理员总览失败'
        this.loadError = msg
        if (!isAuthExpiredError(e)) {
          toastStore.show(msg, 'err')
        }
      } finally {
        if (gen === this.resetGen) {
          this.loading = false
          if (this.inFlight === task) {
            this.inFlight = null
          }
          if (this.needsRefetch) {
            shouldRefetch = this.activated && !stopRefetch
            nextFromSSE = !this.needsNonSSE
            this.needsRefetch = false
            this.needsNonSSE = false
          }
        }
      }
      if (shouldRefetch && this.activated && gen === this.resetGen) {
        await this.loadOverview({ fromSSE: nextFromSSE })
      }
    })()

    this.inFlight = task
    return task
  }

  loadOnline = async () => {
    const gen = this.resetGen
    this.loadingOnline = true
    try {
      const snap = await adminApi.getAdminOnline()
      if (!this.activated || gen !== this.resetGen) return
      this.online = snap
    } catch (e) {
      if (this.activated && gen === this.resetGen && isForbiddenError(e)) {
        void sessionStore.loadMe(true)
      }
    } finally {
      if (gen === this.resetGen) {
        this.loadingOnline = false
      }
    }
  }

  syncNow = async () => {
    if (this.syncing) return
    const gen = this.resetGen
    this.syncing = true
    try {
      const res = await adminApi.triggerXraySync()
      if (!this.activated || gen !== this.resetGen) return
      const errs = res.sync_report.results.filter((r) => r.error).map((r) => `${r.server_name}: ${r.error}`)
      if (errs.length > 0 || res.stats_error) {
        toastStore.show(`同步完成但存在告警：${[...errs, res.stats_error].filter(Boolean).join('; ')}`, 'warn')
      } else {
        const added = res.sync_report.results.reduce((s, r) => s + r.added, 0)
        const updated = res.sync_report.results.reduce((s, r) => s + r.updated, 0)
        const removed = res.sync_report.results.reduce((s, r) => s + r.removed, 0)
        toastStore.show(`Xray 同步与流量采集完成（+${added} / ~${updated} / -${removed}）`, 'ok')
      }
      await this.loadOverview()
      await this.loadOnline()
    } catch (e) {
      if (gen === this.resetGen) {
        sessionStore.handleMutationError(e, '同步失败', { checkForbidden: true })
      }
    } finally {
      if (gen === this.resetGen) {
        this.syncing = false
      }
    }
  }

  patchUser = (id: number, patch: Partial<UserAdminView>) => {
    this.mutationSeq += 1
    const user = this.data?.users.find((u) => u.id === id)
    if (user) {
      Object.assign(user, patch)
    }
    this.scheduleBackgroundRefresh()
  }

  removeUser = (id: number) => {
    this.mutationSeq += 1
    if (this.data) {
      this.data.users = this.data.users.filter((u) => u.id !== id)
    }
    this.scheduleBackgroundRefresh()
  }

  upsertNode = (node: AdminNode) => {
    this.mutationSeq += 1
    if (this.data) {
      const idx = this.data.nodes.findIndex((n) => n.id === node.id)
      if (idx >= 0) {
        this.data.nodes[idx] = node
      } else {
        this.data.nodes.push(node)
      }
      this.data.nodes.sort((a, b) => a.sort_order - b.sort_order || a.id - b.id)
    }
    this.scheduleBackgroundRefresh()
  }

  applyNodeBindAll = (node: AdminNode, affectedUserIds: number[]) => {
    this.mutationSeq += 1
    if (this.data) {
      const idx = this.data.nodes.findIndex((n) => n.id === node.id)
      if (idx >= 0) {
        this.data.nodes[idx] = node
      } else {
        this.data.nodes.push(node)
      }
      const addedSet = new Set(affectedUserIds)
      if (addedSet.size > 0) {
        const usable = isNodeUsable(node, this.inboundById)
        const coveredIBs = usable ? new Set(node.inbound_ids ?? []) : null
        for (const u of this.data.users) {
          if (!addedSet.has(u.id)) continue
          if (!u.node_ids.includes(node.id)) {
            u.node_ids = [...u.node_ids, node.id].sort((a, b) => a - b)
            if (usable) {
              u.accessible_node_count += 1
            }
          }
          if (coveredIBs && u.pending_grace_inbounds.length > 0) {
            u.pending_grace_inbounds = u.pending_grace_inbounds.filter(
              (g) => !coveredIBs.has(g.inbound_id),
            )
          }
        }
      }
    }
    this.scheduleBackgroundRefresh()
  }

  applyNodeUnbind = (node: AdminNode, affectedUserIds: number[]) => {
    this.mutationSeq += 1
    if (this.data) {
      const idx = this.data.nodes.findIndex((n) => n.id === node.id)
      if (idx >= 0) {
        this.data.nodes[idx] = node
      }
      const removedSet = new Set(affectedUserIds)
      if (removedSet.size > 0) {
        const usable = isNodeUsable(node, this.inboundById)
        for (const u of this.data.users) {
          if (!removedSet.has(u.id)) continue
          if (u.node_ids.includes(node.id)) {
            u.node_ids = u.node_ids.filter((nid) => nid !== node.id)
            if (usable && u.accessible_node_count > 0) {
              u.accessible_node_count -= 1
            }
          }
        }
      }
    }
    this.scheduleBackgroundRefresh()
  }

  removeNode = (id: number) => {
    this.mutationSeq += 1
    if (this.data) {
      const removed = this.data.nodes.find((n) => n.id === id)
      const wasUsable = isNodeUsable(removed, this.inboundById)
      this.data.nodes = this.data.nodes.filter((n) => n.id !== id)
      for (const u of this.data.users) {
        if (u.node_ids?.includes(id)) {
          u.node_ids = u.node_ids.filter((nid) => nid !== id)
          if (wasUsable && u.accessible_node_count > 0) {
            u.accessible_node_count -= 1
          }
        }
      }
    }
    this.scheduleBackgroundRefresh()
  }

  upsertServer = (sv: ServerInfo) => {
    this.mutationSeq += 1
    if (this.data) {
      const idx = this.data.servers.findIndex((s) => s.id === sv.id)
      if (idx >= 0) {
        this.data.servers[idx] = sv
      } else {
        this.data.servers.push(sv)
      }
      for (const ib of this.data.server_inbounds) {
        if (ib.server_id === sv.id) {
          ib.server_name = sv.name
          ib.server_enabled = sv.enabled
        }
      }
    }
    this.scheduleBackgroundRefresh()
  }

  removeServer = (id: number) => {
    this.mutationSeq += 1
    if (this.data) {
      const removedInboundIds = new Set(
        this.data.server_inbounds.filter((ib) => ib.server_id === id).map((ib) => ib.id),
      )
      this.data.servers = this.data.servers.filter((s) => s.id !== id)
      this.data.server_inbounds = this.data.server_inbounds.filter((ib) => ib.server_id !== id)
      if (removedInboundIds.size > 0) {
        for (const n of this.data.nodes) {
          if (n.inbound_ids?.some((ibId) => removedInboundIds.has(ibId))) {
            n.enabled = false
            n.inbound_ids = n.inbound_ids.filter((ibId) => !removedInboundIds.has(ibId))
          }
        }
      }
    }
    this.scheduleBackgroundRefresh()
  }

  upsertInbound = (ib: ServerInbound) => {
    this.mutationSeq += 1
    if (this.data) {
      const idx = this.data.server_inbounds.findIndex((item) => item.id === ib.id)
      if (idx >= 0) {
        this.data.server_inbounds[idx] = ib
      } else {
        this.data.server_inbounds.push(ib)
      }
    }
    this.scheduleBackgroundRefresh()
  }

  removeInbound = (id: number) => {
    this.mutationSeq += 1
    if (this.data) {
      this.data.server_inbounds = this.data.server_inbounds.filter((ib) => ib.id !== id)
      for (const n of this.data.nodes) {
        if (n.inbound_ids?.includes(id)) {
          n.enabled = false
          n.inbound_ids = n.inbound_ids.filter((ibId) => ibId !== id)
        }
      }
    }
    this.scheduleBackgroundRefresh()
  }

  patchNodes = (updater: (prev: AdminNode[]) => AdminNode[]) => {
    this.mutationSeq += 1
    if (this.data) {
      this.data.nodes = updater(this.data.nodes)
    }
  }

  patchServers = (updater: (prev: ServerInfo[]) => ServerInfo[]) => {
    this.mutationSeq += 1
    if (this.data) {
      this.data.servers = updater(this.data.servers)
    }
  }

  patchInbounds = (updater: (prev: ServerInbound[]) => ServerInbound[]) => {
    this.mutationSeq += 1
    if (this.data) {
      this.data.server_inbounds = updater(this.data.server_inbounds)
    }
  }

  onSessionExpired() {
    if (!this.activated) return
    this.closeStream()
    this.setState('disconnected')
  }

  reset() {
    this.resetGen += 1
    this.mutationSeq += 1
    this.activated = false
    this.data = null
    this.online = null
    this.loading = false
    this.loadError = null
    this.loadingOnline = false
    this.syncing = false
    this.inFlight = null
    this.needsRefetch = false
    this.needsNonSSE = false
    this.closeStream()
    this.unbindGlobalListeners()
    sessionStore.setAdminStreamOwnership(false)
    sessionStore.setAdminStreamState(null)
    if (this.refreshTimer !== null) {
      window.clearTimeout(this.refreshTimer)
      this.refreshTimer = null
    }
    if (this.refreshRelease) {
      this.refreshRelease()
      this.refreshRelease = null
    }
    if (this.backoffTimer !== null) {
      window.clearTimeout(this.backoffTimer)
      this.backoffTimer = null
    }
  }
}

export const adminStore = new AdminStore()
