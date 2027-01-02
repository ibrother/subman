import {
  api,
  AUTH_EXPIRED_EVENT,
  isAuthExpiredError,
  isForbiddenError,
  type MeResponse,
} from '../api/client'
import type { LiveStatus } from '../utils/favicon'
import { confirmStore } from './confirm.svelte'
import { routerStore } from './router.svelte'
import { toastStore } from './toast.svelte'

export interface AdminLifecycleHooks {
  reset: () => void
  onSessionExpired: () => void
}

export type ChartWindowDays = 7 | 14 | 30

function initialChartWindow(): ChartWindowDays {
  if (typeof window !== 'undefined' && window.innerWidth < 640) {
    return 7
  }
  return 30
}

export function prefersReducedMotion(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  )
}

class SessionStore {
  me = $state<MeResponse | null>(null)
  loading = $state(true)
  loadError = $state<string | null>(null)
  sessionExpired = $state(false)
  userStreamState = $state<LiveStatus>('connecting')
  adminStreamState = $state<LiveStatus | null>(null)
  adminOwnsStream = $state(false)

  // Isolated fine-grained signals observed only by LiveStatusDot.svelte
  pulseCount = $state(0)
  activeSyncs = $state(0)

  // Preserved across tab switches so unmounting Dashboard DOM never loses chart window
  dashboardChartDays = $state<ChartWindowDays>(initialChartWindow())

  private inFlight: Promise<boolean> | null = null
  private needsRefetch = false
  private needsNonSSE = false
  private needsAutoConnect = false
  private refreshTimer: number | null = null
  private refreshRelease: (() => void) | null = null
  private echoSuppressUntil = 0
  private mutationSeq = 0
  private lastAuthRecoverAt = 0
  private backoffTimer: number | null = null
  private backoffAttempt = 0
  private es: EventSource | null = null
  private streamRunning = false
  private streamErrorCount = 0
  private adminHooks: AdminLifecycleHooks | null = null

  get isAdmin(): boolean {
    return this.me?.user.role === 'admin'
  }

  get effectiveLiveStatus(): LiveStatus {
    if (this.sessionExpired || this.loadError) return 'disconnected'
    if (this.adminOwnsStream && this.adminStreamState !== null) {
      return this.adminStreamState
    }
    return this.userStreamState
  }

  registerAdminHooks(hooks: AdminLifecycleHooks) {
    this.adminHooks = hooks
  }

  resetAdminIfLoaded() {
    this.adminHooks?.reset()
  }

  triggerPulse = () => {
    if (prefersReducedMotion()) return
    this.pulseCount += 1
  }

  beginSync = (): (() => void) => {
    this.activeSyncs += 1
    if (!prefersReducedMotion()) {
      this.pulseCount += 1
    }
    let released = false
    return () => {
      if (released) return
      released = true
      this.activeSyncs = Math.max(0, this.activeSyncs - 1)
    }
  }

  setAdminStreamOwnership(owned: boolean) {
    if (this.adminOwnsStream === owned) return
    this.adminOwnsStream = owned
    if (owned) {
      this.clearBackoffTimer()
      this.closeUserEventSource()
    } else if (this.streamRunning && this.me && !this.sessionExpired) {
      if (document.hidden) {
        this.userStreamState = 'paused'
      } else {
        this.connectUserEventSource()
      }
    }
  }

  setAdminStreamState(state: LiveStatus | null) {
    this.adminStreamState = state
  }

  loadMe = async (fromSSE = false, skipAutoConnect = false): Promise<boolean> => {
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
      if (!fromSSE) {
        this.needsNonSSE = true
      }
      if (!skipAutoConnect) {
        this.needsAutoConnect = true
      }
      return this.inFlight.then((res) => {
        if (this.inFlight) return this.inFlight
        return res
      })
    }

    const task = (async (): Promise<boolean> => {
      let ok = false
      let stopRefetch = false
      let shouldRefetch = false
      let nextFromSSE = true
      let nextSkipAutoConnect = skipAutoConnect
      const mutSeq = this.mutationSeq
      try {
        const data = await api.getMe()
        if (mutSeq !== this.mutationSeq) {
          this.needsRefetch = true
          this.needsNonSSE = true
          ok = true
        } else {
          if (!fromSSE) {
            this.echoSuppressUntil = Date.now() + 800
          }
          const prevRole = this.me?.user.role
          this.me = data
          this.loadError = null
          this.sessionExpired = false
          if (prevRole === 'admin' && data.user.role !== 'admin') {
            this.adminHooks?.reset()
          }
          if (!skipAutoConnect && this.streamRunning && !this.adminOwnsStream && !this.es) {
            if (document.hidden) {
              this.userStreamState = 'paused'
            } else {
              this.connectUserEventSource()
            }
          }
          ok = true
        }
      } catch (e) {
        if (isAuthExpiredError(e)) {
          stopRefetch = true
          this.sessionExpired = true
          this.closeUserEventSource()
          this.adminHooks?.onSessionExpired()
          if (!this.me) {
            this.loadError = e.message
          }
        } else if (isForbiddenError(e)) {
          stopRefetch = true
          this.closeUserEventSource()
          this.me = null
          this.loadError = e.message
          this.adminHooks?.reset()
        } else {
          const msg = e instanceof Error ? e.message : '加载失败'
          if (!this.me) {
            this.loadError = msg
          } else {
            toastStore.show(`后台刷新状态失败（${msg}），页面当前数据已保留`, 'warn')
          }
        }
        ok = false
      } finally {
        this.loading = false
        this.inFlight = null
        if (this.needsRefetch) {
          shouldRefetch = !stopRefetch
          nextFromSSE = !this.needsNonSSE
          nextSkipAutoConnect = skipAutoConnect && !this.needsAutoConnect
          this.needsRefetch = false
          this.needsNonSSE = false
          this.needsAutoConnect = false
        }
      }
      if (shouldRefetch) {
        return this.loadMe(nextFromSSE, nextSkipAutoConnect)
      }
      return ok
    })()

    this.inFlight = task
    return task
  }

  suppressNextEcho() {
    this.echoSuppressUntil = Date.now() + 800
  }

  // Mutates deep reactive $state in-place from a 200 write response so UI settles in 0ms
  // without paying an extra full /api/me roundtrip on high-latency CDNs.
  patchMe(updater: (me: MeResponse) => void) {
    if (!this.me) return
    this.mutationSeq += 1
    if (this.refreshTimer !== null) {
      window.clearTimeout(this.refreshTimer)
      this.refreshTimer = null
    }
    if (this.refreshRelease) {
      this.refreshRelease()
      this.refreshRelease = null
    }
    updater(this.me)
    this.suppressNextEcho()
    if (this.inFlight) {
      this.needsRefetch = true
      this.needsNonSSE = true
    }
  }

  scheduleMeRefresh = (fromSSEFrame = false) => {
    if (this.refreshTimer !== null) {
      if (fromSSEFrame) this.triggerPulse()
      return
    }
    if (fromSSEFrame && this.echoSuppressUntil > Date.now()) {
      this.echoSuppressUntil = 0
      this.triggerPulse()
      return
    }
    const release = fromSSEFrame ? this.beginSync() : null
    this.refreshRelease = release
    this.refreshTimer = window.setTimeout(() => {
      this.refreshTimer = null
      this.refreshRelease = null
      void this.loadMe(fromSSEFrame).finally(() => {
        release?.()
      })
    }, 250)
  }

  private closeUserEventSource() {
    if (this.es) {
      this.es.close()
      this.es = null
    }
  }

  private clearBackoffTimer() {
    if (this.backoffTimer !== null) {
      window.clearTimeout(this.backoffTimer)
      this.backoffTimer = null
    }
  }

  private scheduleUserRecoveryBackoff(retryAuthProbe: boolean) {
    if (this.backoffTimer !== null) return
    const delayMs = Math.min(30000, 5000 * Math.pow(2, this.backoffAttempt))
    this.backoffAttempt = Math.min(this.backoffAttempt + 1, 3)
    this.backoffTimer = window.setTimeout(() => {
      this.backoffTimer = null
      if (!this.streamRunning || this.adminOwnsStream || this.sessionExpired || !this.me) return
      if (document.hidden) {
        this.userStreamState = 'paused'
        return
      }
      if (retryAuthProbe) {
        void this.handleUserAuthRecovery()
      } else {
        this.lastAuthRecoverAt = Date.now()
        this.connectUserEventSource()
      }
    }, delayMs)
  }

  private async handleUserAuthRecovery() {
    // Pass skipAutoConnect=true so loadMe() never bypasses rate limiting & exponential backoff.
    const ok = await this.loadMe(true, true)
    if (!this.streamRunning || this.adminOwnsStream || this.sessionExpired || !this.me) return
    if (!ok) {
      // Transient 5xx / network drop during probe: keep retrying with bounded exponential backoff.
      this.scheduleUserRecoveryBackoff(true)
      return
    }
    const now = Date.now()
    if (now - this.lastAuthRecoverAt >= 5000) {
      this.lastAuthRecoverAt = now
      this.backoffAttempt = 0
      this.connectUserEventSource()
      return
    }
    this.scheduleUserRecoveryBackoff(false)
  }

  private connectUserEventSource() {
    if (!this.streamRunning || this.es || this.adminOwnsStream || this.sessionExpired || !this.me) return
    if (typeof EventSource === 'undefined' || document.hidden) return
    if (typeof navigator !== 'undefined' && !navigator.onLine) {
      this.userStreamState = 'disconnected'
      return
    }
    this.userStreamState = 'connecting'
    const source = new EventSource('/api/me/stream', { withCredentials: true })
    this.es = source

    source.onopen = () => {
      this.streamErrorCount = 0
      this.backoffAttempt = 0
      if (this.es === source) {
        this.userStreamState = 'live'
      }
    }
    source.addEventListener('ready', () => {
      this.streamErrorCount = 0
      if (this.es === source) {
        this.userStreamState = 'live'
        this.triggerPulse()
      }
    })
    source.addEventListener('refresh', () => {
      if (this.es === source) {
        this.scheduleMeRefresh(true)
      }
    })
    source.addEventListener('auth_expired', () => {
      if (this.es !== source) return
      this.closeUserEventSource()
      this.userStreamState = 'disconnected'
      void this.handleUserAuthRecovery()
    })
    source.onerror = () => {
      if (this.es !== source) return
      if (source.readyState === EventSource.CLOSED) {
        this.closeUserEventSource()
        this.userStreamState = 'disconnected'
        if (typeof navigator === 'undefined' || navigator.onLine) {
          void this.handleUserAuthRecovery()
        }
        return
      }
      this.streamErrorCount += 1
      if ((typeof navigator !== 'undefined' && !navigator.onLine) || this.streamErrorCount >= 3) {
        this.userStreamState = 'disconnected'
        if (this.streamErrorCount === 3 && (typeof navigator === 'undefined' || navigator.onLine)) {
          void this.loadMe(true)
        }
      } else {
        this.userStreamState = 'reconnecting'
      }
    }
  }

  startLifecycle(): () => void {
    this.streamRunning = true
    const onAuthExpired = () => {
      this.sessionExpired = true
      this.closeUserEventSource()
      this.userStreamState = 'disconnected'
      this.adminHooks?.onSessionExpired()
    }
    const onVisibility = () => {
      if (this.adminOwnsStream || !this.me || this.sessionExpired) return
      if (document.hidden) {
        this.clearBackoffTimer()
        this.closeUserEventSource()
        this.userStreamState = 'paused'
      } else {
        this.clearBackoffTimer()
        this.backoffAttempt = 0
        this.scheduleMeRefresh(false)
        this.connectUserEventSource()
      }
    }
    const onOffline = () => {
      if (!this.adminOwnsStream) {
        this.clearBackoffTimer()
        this.userStreamState = 'disconnected'
      }
    }
    const onOnline = () => {
      if (this.adminOwnsStream || !this.me || this.sessionExpired || document.hidden) return
      this.clearBackoffTimer()
      this.backoffAttempt = 0
      this.streamErrorCount = 0
      this.closeUserEventSource()
      this.scheduleMeRefresh(false)
      this.connectUserEventSource()
    }

    window.addEventListener(AUTH_EXPIRED_EVENT, onAuthExpired)
    document.addEventListener('visibilitychange', onVisibility)
    window.addEventListener('offline', onOffline)
    window.addEventListener('online', onOnline)

    void this.loadMe(false)

    return () => {
      this.streamRunning = false
      this.adminHooks?.reset()
      window.removeEventListener(AUTH_EXPIRED_EVENT, onAuthExpired)
      document.removeEventListener('visibilitychange', onVisibility)
      window.removeEventListener('offline', onOffline)
      window.removeEventListener('online', onOnline)
      this.closeUserEventSource()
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

  handleMutationError = (err: unknown, fallback: string, opts?: { checkForbidden?: boolean }) => {
    if (opts?.checkForbidden && isForbiddenError(err)) {
      void this.loadMe(true)
    }
    if (isAuthExpiredError(err)) return
    toastStore.show(err instanceof Error ? err.message : fallback, 'err')
  }

  reloadForReauth = async () => {
    if (routerStore.unsavedSecret) {
      const ok = await confirmStore.ask({
        title: '本地生成的后量子私钥尚未保存，确认刷新重新验证？',
        description: '刷新页面会立即销毁内存中未备份的后量子私钥且无法找回。',
        details: ['即使当前登录会话已过期，本机的「复制私钥」和「下载 .key.txt」仍完全离线可用，建议先取消并保存后再刷新'],
        confirmLabel: '确认刷新并丢弃私钥',
        tone: 'danger',
      })
      if (!ok) return
      routerStore.unsavedSecret = false
    }
    window.location.reload()
  }

  logout = async (forPasskey = false) => {
    if (this.me?.dev_auth_enabled) {
      toastStore.show('当前为本地 DEV_AUTH_EMAIL 调试模式，无需通过 Cloudflare Access 退出', 'warn')
      return
    }
    if (routerStore.unsavedSecret) {
      const ok = await confirmStore.ask({
        title: '本地生成的后量子私钥尚未保存，确认退出登录？',
        description: '退出后将跳转至 Cloudflare Access 登录页，页面内存中未备份的后量子私钥将被永久销毁且无法找回。',
        details: ['请先取消并在「密钥与引导」页点击「复制私钥」或「下载 .key.txt」完成本机备份'],
        confirmLabel: '确认退出并丢弃私钥',
        tone: 'danger',
      })
      if (!ok) return
      routerStore.unsavedSecret = false
      window.location.assign('/cdn-cgi/access/logout')
      return
    }
    const ok = await confirmStore.ask({
      title: forPasskey ? '退出当前会话并前往绑定 Passkey？' : '退出当前登录会话？',
      description: forPasskey
        ? '将清除当前浏览器的 Cloudflare Access 会话并跳转回登录页，方便你立即绑定设备 Passkey。'
        : '将清除当前浏览器的 Cloudflare Access 登录态，下次访问需重新验证身份。',
      details: forPasskey
        ? [
            '回到登录页后，点击「Sign in with a passkey」→「Don’t have a passkey?」',
            '使用邮箱验证码验证一次后，即可绑定 Face ID / Touch ID / Windows Hello 或硬件安全密钥',
          ]
        : ['退出不会影响你已绑定的加密订阅链接或 Xray 节点连接'],
      confirmLabel: forPasskey ? '退出并前往绑定' : '确认退出',
      tone: forPasskey ? 'accent' : 'warn',
    })
    if (!ok) return
    window.location.assign('/cdn-cgi/access/logout')
  }
}

export const sessionStore = new SessionStore()
