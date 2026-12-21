import { Activity, lazy, startTransition, Suspense, useCallback, useEffect, useEffectEvent, useRef, useState } from 'react'
import { AlertTriangle, ArrowLeft, Compass, KeyRound, LayoutDashboard, LogOut, Moon, RefreshCw, Shield, ShieldCheck, Sun } from 'lucide-react'
import { api, AUTH_EXPIRED_EVENT, isAuthExpiredError, isForbiddenError, MeResponse } from './api/client'
import { ConfirmDialog, ConfirmFn, ConfirmOptions } from './components/ConfirmDialog'
import { ErrorBoundary } from './components/ErrorBoundary'
import { ToastItem, ToastTone, ToastViewport } from './components/ToastViewport'
import { preloadAgePQ } from './crypto/agePq'
import type { AdminSubTab } from './pages/AdminPage'
import { Dashboard } from './pages/Dashboard'
import { LIVE_STATUS_META, LiveStatus, useLiveFavicon } from './utils/favicon'

interface NetworkInfoLike {
  saveData?: boolean
  effectiveType?: string
}

function shouldSkipBackgroundPreload(): boolean {
  if (typeof navigator === 'undefined') return true
  const conn = (navigator as Navigator & { connection?: NetworkInfoLike }).connection
  if (!conn) return false
  return Boolean(conn.saveData || conn.effectiveType === 'slow-2g' || conn.effectiveType === '2g')
}

function prefersReducedMotion(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  )
}

let keysPagePromise: Promise<typeof import('./pages/KeysPage')> | null = null
const preloadKeysPage = () => {
  if (!keysPagePromise) {
    keysPagePromise = import('./pages/KeysPage').catch((err) => {
      keysPagePromise = null
      throw err
    })
  }
  return keysPagePromise
}

let adminPagePromise: Promise<typeof import('./pages/AdminPage')> | null = null
const preloadAdminPage = () => {
  if (!adminPagePromise) {
    adminPagePromise = import('./pages/AdminPage').catch((err) => {
      adminPagePromise = null
      throw err
    })
  }
  return adminPagePromise
}

const KeysPage = lazy(() => preloadKeysPage().then((m) => ({ default: m.KeysPage })))
const AdminPage = lazy(() => preloadAdminPage().then((m) => ({ default: m.AdminPage })))

type Tab = 'dashboard' | 'keys' | 'admin' | 'not-found'
type Theme = 'light' | 'dark'

function parseRoute(): { tab: Tab; adminSubTab: AdminSubTab } {
  if (typeof window === 'undefined') {
    return { tab: 'dashboard', adminSubTab: 'users' }
  }
  const clean = window.location.pathname.replace(/^\/+|\/+$/g, '').toLowerCase()
  if (clean === '') {
    return { tab: 'dashboard', adminSubTab: 'users' }
  }
  if (clean === 'keys') {
    return { tab: 'keys', adminSubTab: 'users' }
  }
  if (clean === 'admin' || clean === 'admin/users') {
    return { tab: 'admin', adminSubTab: 'users' }
  }
  if (clean === 'admin/nodes') {
    return { tab: 'admin', adminSubTab: 'nodes' }
  }
  if (clean === 'admin/servers') {
    return { tab: 'admin', adminSubTab: 'servers' }
  }
  return { tab: 'not-found', adminSubTab: 'users' }
}

function buildRoute(tab: Exclude<Tab, 'not-found'>, adminSubTab: AdminSubTab): string {
  if (tab === 'keys') return '/keys'
  if (tab === 'admin') return adminSubTab === 'users' ? '/admin' : `/admin/${adminSubTab}`
  return '/'
}

function getInitialTheme(): Theme {
  if (typeof document !== 'undefined' && document.documentElement.classList.contains('dark')) {
    return 'dark'
  }
  return 'light'
}

interface SSEPulseBus {
  activeSyncs: number
  pulseQueued: boolean
  listeners: Set<() => void>
}

function LiveStatusDot({
  status,
  label,
  dotCssVar,
  pulseBus,
}: {
  status: LiveStatus
  label: string
  dotCssVar: string
  pulseBus: SSEPulseBus
}) {
  const [pulsing, setPulsing] = useState(false)
  const pulsingRef = useRef(false)

  useEffect(() => {
    const onPulse = () => {
      if (prefersReducedMotion()) return
      if (pulsingRef.current) {
        pulseBus.pulseQueued = true
        return
      }
      pulsingRef.current = true
      setPulsing(true)
    }
    pulseBus.listeners.add(onPulse)
    return () => {
      pulseBus.listeners.delete(onPulse)
    }
  }, [pulseBus])

  useEffect(() => {
    if (status !== 'live') {
      pulseBus.pulseQueued = false
      pulsingRef.current = false
      setPulsing(false)
    }
  }, [status, pulseBus])

  const handleWaveIteration = useCallback(() => {
    if (pulseBus.activeSyncs > 0) {
      pulseBus.pulseQueued = false
      return
    }
    if (pulseBus.pulseQueued) {
      pulseBus.pulseQueued = false
      return
    }
    pulsingRef.current = false
    setPulsing(false)
  }, [pulseBus])

  return (
    <span
      aria-label={label}
      className="absolute -right-0.5 -bottom-0.5 flex h-2.5 w-2.5 items-center justify-center"
    >
      {(status === 'connecting' || status === 'reconnecting') && (
        <span
          className="absolute inline-flex h-full w-full motion-safe:animate-ping rounded-full opacity-65"
          style={{ backgroundColor: dotCssVar }}
        />
      )}
      {status === 'live' && pulsing && (
        <span
          onAnimationIteration={handleWaveIteration}
          className="sse-ping-wave absolute inline-flex h-full w-full rounded-full opacity-65"
          style={{ backgroundColor: dotCssVar }}
        />
      )}
      <span
        className="relative inline-flex h-2.5 w-2.5 rounded-full"
        style={{
          backgroundColor: dotCssVar,
          boxShadow: '0 0 0 2px var(--surface)',
        }}
      />
    </span>
  )
}

export function App() {
  const [initialRoute] = useState(parseRoute)
  const [me, setMe] = useState<MeResponse | null>(null)
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [sessionExpired, setSessionExpired] = useState(false)
  const [tab, setTab] = useState<Tab>(initialRoute.tab)
  const [adminSubTab, setAdminSubTab] = useState<AdminSubTab>(initialRoute.adminSubTab)
  const [adminMounted, setAdminMounted] = useState(false)
  const [theme, setTheme] = useState<Theme>(getInitialTheme)
  const [toasts, setToasts] = useState<ToastItem[]>([])
  const [userStreamState, setUserStreamState] = useState<LiveStatus>('connecting')
  const [adminStreamState, setAdminStreamState] = useState<LiveStatus | null>(null)
  const [adminStreamOwned, setAdminStreamOwned] = useState(false)
  const [sseReconnectNonce, setSseReconnectNonce] = useState(0)
  const [ssePulseBus] = useState<SSEPulseBus>(() => ({
    activeSyncs: 0,
    pulseQueued: false,
    listeners: new Set(),
  }))
  const nextToastId = useRef(1)
  const removeTimers = useRef<Map<number, number>>(new Map())
  const meRefreshTimerRef = useRef<number | null>(null)
  const meRefreshReleaseRef = useRef<(() => void) | null>(null)
  const meInFlightRef = useRef<Promise<boolean> | null>(null)
  const meNeedsRefetchRef = useRef(false)
  const meNeedsNonSSERef = useRef(false)
  const meEchoSuppressUntilRef = useRef<number>(0)
  const hasMeRef = useRef(false)
  const lastAuthRecoverAtRef = useRef<number>(0)
  const sseBackoffTimerRef = useRef<number | null>(null)
  const sseBackoffAttemptRef = useRef(0)
  const unsavedSecretRef = useRef(false)

  const handleUnsavedSecretChange = useCallback((unsaved: boolean) => {
    unsavedSecretRef.current = unsaved
  }, [])

  // Pulse the isolated top-left green SSE dot without re-rendering App or any page.
  const triggerSSEDataPulse = useCallback(() => {
    if (prefersReducedMotion()) return
    ssePulseBus.listeners.forEach((fn) => fn())
  }, [ssePulseBus])

  // Track an async SSE-triggered data refresh lifecycle (debounce + HTTP fetch).
  // Returns an idempotent release function; the dot pulses continuously until all
  // active SSE syncs finish, then completes its current ripple cleanly at opacity 0.
  const beginSSESync = useCallback(() => {
    ssePulseBus.activeSyncs += 1
    if (!prefersReducedMotion()) {
      ssePulseBus.listeners.forEach((fn) => fn())
    }
    let released = false
    return () => {
      if (released) return
      released = true
      ssePulseBus.activeSyncs = Math.max(0, ssePulseBus.activeSyncs - 1)
    }
  }, [ssePulseBus])

  // Global theme-matched confirmation dialog state
  const [confirmState, setConfirmState] = useState<{
    options: ConfirmOptions | null
    leaving: boolean
  }>({ options: null, leaving: false })
  const confirmResolveRef = useRef<((confirmed: boolean) => void) | null>(null)
  const confirmExitTimerRef = useRef<number | null>(null)

  const confirm: ConfirmFn = useCallback((options: ConfirmOptions) => {
    if (confirmExitTimerRef.current !== null) {
      window.clearTimeout(confirmExitTimerRef.current)
      confirmExitTimerRef.current = null
    }
    if (confirmResolveRef.current) {
      confirmResolveRef.current(false)
      confirmResolveRef.current = null
    }
    return new Promise<boolean>((resolve) => {
      confirmResolveRef.current = resolve
      setConfirmState({ options, leaving: false })
    })
  }, [])

  const resolveConfirm = useCallback((confirmed: boolean) => {
    const resolver = confirmResolveRef.current
    confirmResolveRef.current = null
    if (resolver) {
      resolver(confirmed)
    }
    setConfirmState((prev) => (prev.options ? { ...prev, leaving: true } : prev))
    if (confirmExitTimerRef.current !== null) {
      window.clearTimeout(confirmExitTimerRef.current)
    }
    confirmExitTimerRef.current = window.setTimeout(() => {
      confirmExitTimerRef.current = null
      setConfirmState({ options: null, leaving: false })
    }, 155)
  }, [])

  const toggleTheme = () => {
    const next: Theme = theme === 'dark' ? 'light' : 'dark'
    setTheme(next)
    document.documentElement.classList.toggle('dark', next === 'dark')
    const themeMeta = document.querySelector('meta[name="theme-color"]')
    if (themeMeta) {
      themeMeta.setAttribute('content', next === 'dark' ? '#09090b' : '#f6f8f7')
    }
    try {
      localStorage.setItem('subman-theme', next)
    } catch {
      // ignore storage restrictions
    }
  }

  const dismissToast = useCallback((id: number) => {
    setToasts((prev) => prev.map((t) => (t.id === id ? { ...t, leaving: true } : t)))
    if (removeTimers.current.has(id)) return
    const timer = window.setTimeout(() => {
      removeTimers.current.delete(id)
      setToasts((prev) => prev.filter((t) => t.id !== id))
    }, 190)
    removeTimers.current.set(id, timer)
  }, [])

  const showNotice = useCallback((msg: string, tone: ToastTone = 'ok') => {
    const durationMs = tone === 'err' ? 6500 : tone === 'warn' ? 5200 : 3600
    const id = nextToastId.current++
    setToasts((prev) => {
      // Deduplicate identical active toasts so concurrent failures can never cause a toast storm.
      if (prev.some((t) => !t.leaving && t.msg === msg && t.tone === tone)) {
        return prev
      }
      return [...prev, { id, msg, tone, durationMs }]
    })
  }, [])

  // Evict oldest active toast outside the setState updater so StrictMode stays 100% pure.
  useEffect(() => {
    const active = toasts.filter((t) => !t.leaving)
    if (active.length > 3) {
      dismissToast(active[0].id)
    }
  }, [toasts, dismissToast])

  useEffect(() => {
    const timers = removeTimers.current
    return () => {
      timers.forEach((t) => window.clearTimeout(t))
      timers.clear()
      if (confirmExitTimerRef.current !== null) {
        window.clearTimeout(confirmExitTimerRef.current)
      }
      if (confirmResolveRef.current) {
        confirmResolveRef.current(false)
        confirmResolveRef.current = null
      }
      if (meRefreshTimerRef.current !== null) {
        window.clearTimeout(meRefreshTimerRef.current)
        meRefreshTimerRef.current = null
      }
      if (meRefreshReleaseRef.current) {
        meRefreshReleaseRef.current()
        meRefreshReleaseRef.current = null
      }
      if (sseBackoffTimerRef.current !== null) {
        window.clearTimeout(sseBackoffTimerRef.current)
        sseBackoffTimerRef.current = null
      }
    }
  }, [])

  const navigateTab = useCallback(
    async (nextTab: Exclude<Tab, 'not-found'>) => {
      if (tab === 'keys' && nextTab !== 'keys' && unsavedSecretRef.current) {
        const ok = await confirm({
          title: '本地生成的后量子私钥尚未保存，确认离开当前页面？',
          description: '离开「密钥与引导」页后，页面内存中未备份的私钥将被立即清除且无法找回。',
          details: ['建议点击取消，先复制私钥或下载 .key.txt 备份后再切换页面'],
          confirmLabel: '确认离开并丢弃私钥',
          tone: 'danger',
        })
        if (!ok) return
        unsavedSecretRef.current = false
      }
      startTransition(() => {
        setTab(nextTab)
      })
      const nextPath = buildRoute(nextTab, adminSubTab)
      if (typeof window !== 'undefined' && (window.location.pathname !== nextPath || window.location.hash !== '')) {
        window.history.pushState(null, '', nextPath)
      }
    },
    [tab, adminSubTab, confirm],
  )

  const handleAdminSubTabChange = useCallback((nextSub: AdminSubTab) => {
    startTransition(() => {
      setAdminSubTab(nextSub)
    })
    const nextPath = buildRoute('admin', nextSub)
    if (typeof window !== 'undefined' && (window.location.pathname !== nextPath || window.location.hash !== '')) {
      window.history.pushState(null, '', nextPath)
    }
  }, [])

  useEffect(() => {
    const onPopState = () => {
      const parsed = parseRoute()
      startTransition(() => {
        setTab(parsed.tab)
        setAdminSubTab(parsed.adminSubTab)
      })
    }
    window.addEventListener('popstate', onPopState)
    return () => window.removeEventListener('popstate', onPopState)
  }, [])

  useEffect(() => {
    const onAuthExpired = () => {
      setSessionExpired(true)
    }
    window.addEventListener(AUTH_EXPIRED_EVENT, onAuthExpired)
    return () => window.removeEventListener(AUTH_EXPIRED_EVENT, onAuthExpired)
  }, [])

  const loadMe = useCallback(async (fromSSE = false): Promise<boolean> => {
    // Cancel any queued SSE debounce timer since we are fetching fresh state right now.
    if (meRefreshTimerRef.current !== null) {
      window.clearTimeout(meRefreshTimerRef.current)
      meRefreshTimerRef.current = null
    }
    if (meRefreshReleaseRef.current) {
      meRefreshReleaseRef.current()
      meRefreshReleaseRef.current = null
    }
    if (meInFlightRef.current) {
      meNeedsRefetchRef.current = true
      if (!fromSSE) {
        meNeedsNonSSERef.current = true
      }
      return meInFlightRef.current.then((res) => {
        if (meInFlightRef.current) return meInFlightRef.current
        return res
      })
    }
    const task = (async (): Promise<boolean> => {
      let ok = false
      let stopRefetch = false
      let shouldRefetch = false
      let nextFromSSE = true
      try {
        const data = await api.getMe()
        hasMeRef.current = true
        if (!fromSSE) {
          // One-shot token: suppresses at most 1 trailing SSE echo of a local mutation
          // within 800ms; any subsequent external event is never dropped.
          meEchoSuppressUntilRef.current = Date.now() + 800
        }
        setMe(data)
        setLoadError(null)
        setSessionExpired(false)
        ok = true
      } catch (e) {
        if (isAuthExpiredError(e)) {
          stopRefetch = true
          setSessionExpired(true)
          if (!hasMeRef.current) {
            setLoadError(e.message)
          }
        } else if (isForbiddenError(e)) {
          stopRefetch = true
          // Account disabled / revoked: immediately clear stale UI rather than leaving
          // the previous dashboard or admin state visible.
          hasMeRef.current = false
          setMe(null)
          setAdminMounted(false)
          setLoadError(e.message)
        } else {
          const msg = e instanceof Error ? e.message : '加载失败'
          if (!hasMeRef.current) {
            setLoadError(msg)
          } else {
            showNotice(`后台刷新状态失败（${msg}），页面当前数据已保留`, 'warn')
          }
        }
        ok = false
      } finally {
        setLoading(false)
        meInFlightRef.current = null
        if (meNeedsRefetchRef.current) {
          shouldRefetch = !stopRefetch
          nextFromSSE = !meNeedsNonSSERef.current
          meNeedsRefetchRef.current = false
          meNeedsNonSSERef.current = false
        }
      }
      if (shouldRefetch) {
        return loadMe(nextFromSSE)
      }
      return ok
    })()
    meInFlightRef.current = task
    return task
  }, [showNotice])

  const refreshMe = useCallback(async () => {
    await loadMe(false)
  }, [loadMe])

  const scheduleMeRefresh = useCallback(
    (fromSSEFrame = false) => {
      if (meRefreshTimerRef.current !== null) {
        if (fromSSEFrame) triggerSSEDataPulse()
        return
      }
      if (meEchoSuppressUntilRef.current > Date.now()) {
        meEchoSuppressUntilRef.current = 0
        if (fromSSEFrame) triggerSSEDataPulse()
        return
      }
      const release = fromSSEFrame ? beginSSESync() : null
      meRefreshReleaseRef.current = release
      meRefreshTimerRef.current = window.setTimeout(() => {
        meRefreshTimerRef.current = null
        meRefreshReleaseRef.current = null
        void loadMe(true).finally(() => {
          release?.()
        })
      }, 250)
    },
    [loadMe, beginSSESync, triggerSSEDataPulse],
  )

  const handleAdminSSERefreshUser = useCallback(() => {
    scheduleMeRefresh(true)
  }, [scheduleMeRefresh])

  const handleAdminAuthExpired = useCallback(() => loadMe(true), [loadMe])

  useEffect(() => {
    void loadMe()
  }, [loadMe])

  const hasMe = me !== null
  const isAdmin = me?.user.role === 'admin'
  const hasPublicKeys = (me?.public_keys.length ?? 0) > 0

  // Hot-connection tiered idle preloading right after first paint while the initial
  // CDN HTTP/2/3 connection & cwnd are warm (skipped automatically on Save-Data / 2G).
  useEffect(() => {
    if (!hasMe || shouldSkipBackgroundPreload()) return
    const runPreload = () => {
      void preloadKeysPage().catch(() => {})
      if (!hasPublicKeys) {
        preloadAgePQ()
      }
      if (isAdmin) {
        void preloadAdminPage().catch(() => {})
      }
    }
    const win = window as Window & {
      requestIdleCallback?: (cb: () => void, opts?: { timeout: number }) => number
      cancelIdleCallback?: (id: number) => void
    }
    if (typeof win.requestIdleCallback === 'function') {
      const id = win.requestIdleCallback(runPreload, { timeout: 800 })
      return () => win.cancelIdleCallback?.(id)
    }
    const timer = window.setTimeout(runPreload, 250)
    return () => window.clearTimeout(timer)
  }, [hasMe, isAdmin, hasPublicKeys])
  useEffect(() => {
    if (!me) return
    if (isAdmin && tab === 'admin' && !adminMounted) {
      setAdminMounted(true)
    } else if (!isAdmin && tab === 'admin') {
      setAdminMounted(false)
      setTab('not-found')
    }
  }, [me, isAdmin, tab, adminMounted])

  // Converge admin sessions to a single multiplexed SSE stream (/api/admin/online/stream)
  // once AdminPage is mounted and its live stream toggle is enabled.
  const adminOwnsStream = Boolean(isAdmin && adminMounted && adminStreamOwned)

  // Real-time user SSE stream (/api/me/stream) with visibility pause/resume and debounced refresh.
  const userId = me?.user.id ?? 0
  const onUserSSERefresh = useEffectEvent((fromSSEFrame: boolean) => {
    scheduleMeRefresh(fromSSEFrame)
  })
  const onUserSSEDataPulse = useEffectEvent(() => {
    triggerSSEDataPulse()
  })
  const onUserSSEAuthExpired = useEffectEvent(async () => {
    const ok = await loadMe(true)
    if (!ok) return
    const now = Date.now()
    if (now - lastAuthRecoverAtRef.current >= 5000) {
      lastAuthRecoverAtRef.current = now
      sseBackoffAttemptRef.current = 0
      setSseReconnectNonce((n) => n + 1)
      return
    }
    if (sseBackoffTimerRef.current !== null) return
    const delayMs = Math.min(30000, 5000 * Math.pow(2, sseBackoffAttemptRef.current))
    sseBackoffAttemptRef.current = Math.min(sseBackoffAttemptRef.current + 1, 3)
    sseBackoffTimerRef.current = window.setTimeout(() => {
      sseBackoffTimerRef.current = null
      lastAuthRecoverAtRef.current = Date.now()
      setSseReconnectNonce((n) => n + 1)
    }, delayMs)
  })
  const onUserSSEProbe = useEffectEvent(() => {
    void loadMe(true)
  })
  useEffect(() => {
    if (!userId || typeof EventSource === 'undefined') {
      setUserStreamState('connecting')
      return
    }
    if (sessionExpired) {
      setUserStreamState('disconnected')
      return
    }
    if (adminOwnsStream) {
      return
    }

    let es: EventSource | null = null
    let disposed = false
    let errorCount = 0

    const scheduleRefresh = (fromSSEFrame: boolean) => {
      if (disposed) return
      onUserSSERefresh(fromSSEFrame)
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
        setUserStreamState('disconnected')
        return
      }
      setUserStreamState('connecting')
      const source = new EventSource('/api/me/stream', { withCredentials: true })
      es = source
      source.onopen = () => {
        errorCount = 0
        sseBackoffAttemptRef.current = 0
        if (!disposed) setUserStreamState('live')
      }
      source.addEventListener('ready', () => {
        errorCount = 0
        if (!disposed) {
          setUserStreamState('live')
          onUserSSEDataPulse()
        }
      })
      source.addEventListener('refresh', () => {
        scheduleRefresh(true)
      })
      source.addEventListener('auth_expired', () => {
        if (disposed) return
        closeStream()
        setUserStreamState('disconnected')
        void onUserSSEAuthExpired()
      })
      source.onerror = () => {
        if (disposed) return
        // Per WHATWG EventSource spec, HTTP 401/403/429 or 302->HTML immediately enters
        // CLOSED and never retries; close immediately and run one /api/me auth probe.
        if (source.readyState === EventSource.CLOSED) {
          closeStream()
          setUserStreamState('disconnected')
          if (typeof navigator === 'undefined' || navigator.onLine) {
            void onUserSSEAuthExpired()
          }
          return
        }
        errorCount += 1
        if ((typeof navigator !== 'undefined' && !navigator.onLine) || errorCount >= 3) {
          setUserStreamState('disconnected')
          if (errorCount === 3 && (typeof navigator === 'undefined' || navigator.onLine)) {
            onUserSSEProbe()
          }
        } else {
          setUserStreamState('reconnecting')
        }
      }
    }

    const handleVisibility = () => {
      if (document.hidden) {
        closeStream()
        setUserStreamState('paused')
      } else {
        scheduleRefresh(false)
        connectStream()
      }
    }

    const handleOffline = () => {
      if (!disposed) setUserStreamState('disconnected')
    }

    const handleOnline = () => {
      if (disposed || document.hidden) return
      errorCount = 0
      closeStream()
      connectStream()
    }

    if (document.hidden) {
      setUserStreamState('paused')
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
      closeStream()
    }
  }, [userId, sessionExpired, adminOwnsStream, sseReconnectNonce])

  const effectiveLiveStatus: LiveStatus =
    sessionExpired || loadError
      ? 'disconnected'
      : adminOwnsStream || (tab === 'admin' && adminStreamState !== null)
        ? (adminStreamState ?? 'connecting')
        : userStreamState

  useLiveFavicon(effectiveLiveStatus)
  const liveMeta = LIVE_STATUS_META[effectiveLiveStatus]

  const handleLogout = useCallback(
    async (forPasskey = false) => {
      if (me?.dev_auth_enabled) {
        showNotice('当前为本地 DEV_AUTH_EMAIL 调试模式，无需通过 Cloudflare Access 退出', 'warn')
        return
      }
      const ok = await confirm({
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
    },
    [me?.dev_auth_enabled, confirm, showNotice]
  )

  if (loading) {
    return (
      <div className="min-h-screen overflow-x-clip">
        <header
          className="sticky top-0 z-20 border-b"
          style={{ backgroundColor: 'var(--surface)', borderColor: 'var(--border)' }}
        >
          <div className="mx-auto flex max-w-6xl items-center justify-between px-3 py-3 sm:px-4">
            <div className="flex items-center gap-3">
              <div className="skeleton h-9 w-9 rounded-lg" />
              <div className="space-y-1.5">
                <div className="skeleton h-3.5 w-28" />
                <div className="skeleton h-3 w-40" />
              </div>
            </div>
            <div className="flex items-center gap-2">
              <div className="skeleton hidden h-8 w-20 md:block" />
              <div className="skeleton hidden h-8 w-20 md:block" />
              <div className="skeleton h-8 w-8 rounded-lg" />
              <div className="skeleton h-8 w-8 rounded-lg" />
            </div>
          </div>
        </header>
        <main className="mx-auto max-w-6xl space-y-5 px-3 py-5 sm:px-4 sm:py-6">
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 sm:gap-4">
            {[0, 1, 2].map((i) => (
              <div key={i} className={`panel-card space-y-2.5 p-4 ${i === 2 ? 'col-span-2 sm:col-span-1' : ''}`}>
                <div className="skeleton h-3 w-20" />
                <div className="skeleton h-7 w-28" />
                <div className="skeleton h-3 w-36" />
              </div>
            ))}
          </div>
          <div className="grid gap-4 md:grid-cols-2">
            {[0, 1].map((i) => (
              <div key={i} className="panel-card space-y-3 p-5">
                <div className="skeleton h-4 w-32" />
                <div className="skeleton h-3 w-56" />
                <div className="skeleton h-9 w-full" />
                <div className="flex justify-between pt-1">
                  <div className="skeleton h-3 w-36" />
                  <div className="skeleton h-7 w-24" />
                </div>
              </div>
            ))}
          </div>
        </main>
      </div>
    )
  }

  if (loadError || !me) {
    return (
      <div className="flex min-h-screen items-center justify-center p-6">
        <div className="panel-card max-w-md p-6 text-center">
          <Shield className="mx-auto h-8 w-8" style={{ color: sessionExpired ? 'var(--warn)' : 'var(--danger)' }} />
          <h1 className="mt-3 text-base font-semibold">
            {sessionExpired ? '登录会话已过期' : '无法访问管理面板'}
          </h1>
          <p className="mt-2 text-xs leading-relaxed" style={{ color: 'var(--text-muted)' }}>
            {sessionExpired
              ? 'Cloudflare Access 登录态已过期，点击下方按钮将自动触发 Passkey 或邮箱验证码重新认证。'
              : loadError || '未通过 Cloudflare Access 认证'}
          </p>
          {sessionExpired ? (
            <button
              type="button"
              onClick={() => window.location.reload()}
              className="btn-primary mt-4 inline-flex items-center justify-center gap-1.5 px-4 py-2 text-xs"
            >
              <RefreshCw className="h-3.5 w-3.5" />
              重新验证身份
            </button>
          ) : (
            <button type="button" onClick={() => void loadMe()} className="btn-secondary mt-4 px-4 py-2 text-xs">
              重试
            </button>
          )}
        </div>
      </div>
    )
  }

  const navBtnStyle = (active: boolean) =>
    active
      ? {
          backgroundColor: 'var(--accent-soft)',
          color: 'var(--accent-text)',
          border: '1px solid var(--accent-border)',
        }
      : {
          color: 'var(--text-muted)',
          border: '1px solid transparent',
        }

  return (
    <div className="min-h-screen overflow-x-clip pb-[env(safe-area-inset-bottom)]">
      <header
        className="sticky top-0 z-20 border-b backdrop-blur"
        style={{
          backgroundColor: 'color-mix(in srgb, var(--surface) 90%, transparent)',
          borderColor: 'var(--border)',
        }}
      >
        <div className="mx-auto max-w-6xl px-3 py-2.5 sm:px-4 sm:py-3">
          <div className="flex items-center justify-between gap-2">
            {/* Brand */}
            <div className="flex min-w-0 items-center gap-2.5 sm:gap-3">
              <div
                data-tip={liveMeta.tip}
                data-tip-pos="bottom"
                data-tip-align="left"
                className="relative flex h-8 w-8 shrink-0 items-center justify-center rounded-lg sm:h-9 sm:w-9"
                style={{
                  backgroundColor: 'var(--accent-soft)',
                  border: '1px solid var(--accent-border)',
                  color: 'var(--accent-text)',
                }}
              >
                <ShieldCheck className="h-4 w-4 sm:h-5 sm:w-5" />
                <LiveStatusDot
                  status={effectiveLiveStatus}
                  label={liveMeta.label}
                  dotCssVar={liveMeta.dotCssVar}
                  pulseBus={ssePulseBus}
                />
              </div>
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-1.5 sm:gap-2">
                  <h1 className="text-sm font-bold tracking-tight">subman</h1>
                  <span
                    data-tip={
                      [
                        me.app_commit && me.app_commit !== 'none' ? `commit ${me.app_commit}` : '',
                        me.app_go_version || '',
                      ]
                        .filter(Boolean)
                        .join(' · ') || undefined
                    }
                    data-tip-pos="bottom"
                    className="rounded px-1.5 py-0.5 font-mono text-[10px] font-medium"
                    style={{ backgroundColor: 'var(--surface-subtle)', border: '1px solid var(--border)', color: 'var(--text-muted)' }}
                  >
                    {me.app_version && me.app_version !== 'dev' && !me.app_version.startsWith('v')
                      ? `v${me.app_version}`
                      : me.app_version || 'dev'}
                  </span>
                  <span
                    className="hidden rounded px-1.5 py-0.5 text-[10px] font-semibold sm:inline-block"
                    style={{ backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }}
                  >
                    PQ age1pq1
                  </span>
                  {me.dev_auth_enabled && (
                    <span
                      className="rounded px-1.5 py-0.5 text-[10px] font-semibold"
                      style={{ backgroundColor: 'var(--warn-soft)', color: 'var(--warn)' }}
                    >
                      DEV
                    </span>
                  )}
                </div>
                <p className="truncate text-[11px] sm:text-xs" style={{ color: 'var(--text-muted)' }}>
                  {me.user.email}
                </p>
              </div>
            </div>

            {/* Desktop/Pad inline nav + right icon actions */}
            <div className="flex shrink-0 items-center gap-1.5 sm:gap-2">
              <nav className="hidden items-center gap-1.5 md:flex">
                <button
                  type="button"
                  onClick={() => navigateTab('dashboard')}
                  style={navBtnStyle(tab === 'dashboard')}
                  className="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition"
                >
                  <LayoutDashboard className="h-3.5 w-3.5" />
                  我的面板
                </button>
                <button
                  type="button"
                  onMouseEnter={() => void preloadKeysPage()}
                  onFocus={() => void preloadKeysPage()}
                  onClick={() => navigateTab('keys')}
                  style={navBtnStyle(tab === 'keys')}
                  className="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition"
                >
                  <KeyRound className="h-3.5 w-3.5" />
                  密钥与引导
                </button>
                {me.user.role === 'admin' && (
                  <button
                    type="button"
                    onMouseEnter={() => void preloadAdminPage()}
                    onFocus={() => void preloadAdminPage()}
                    onClick={() => navigateTab('admin')}
                    style={navBtnStyle(tab === 'admin')}
                    className="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition"
                  >
                    <Shield className="h-3.5 w-3.5" />
                    管理后台
                  </button>
                )}
              </nav>

              <a
                href={me.github_url || 'https://github.com/ibrother/subman'}
                target="_blank"
                rel="noreferrer"
                data-tip="GitHub 仓库（ibrother/subman）"
                data-tip-pos="bottom"
                data-tip-align="right"
                aria-label="GitHub 仓库"
                className="btn-secondary inline-flex h-8 w-8 items-center justify-center sm:h-9 sm:w-9"
              >
                <svg viewBox="0 0 24 24" className="h-4 w-4 fill-current" aria-hidden="true">
                  <path d="M12 2C6.477 2 2 6.484 2 12.017c0 4.425 2.865 8.18 6.839 9.504.5.092.682-.217.682-.483 0-.237-.008-.868-.013-1.703-2.782.605-3.369-1.343-3.369-1.343-.454-1.158-1.11-1.466-1.11-1.466-.908-.62.069-.608.069-.608 1.003.07 1.53 1.032 1.53 1.032.892 1.53 2.341 1.088 2.91.832.092-.647.35-1.088.636-1.338-2.22-.253-4.555-1.113-4.555-4.951 0-1.093.39-1.988 1.029-2.688-.103-.253-.446-1.272.098-2.65 0 0 .84-.27 2.75 1.026A9.564 9.564 0 0 1 12 6.844a9.59 9.59 0 0 1 2.504.337c1.909-1.296 2.747-1.027 2.747-1.027.546 1.379.202 2.398.1 2.651.64.7 1.028 1.595 1.028 2.688 0 3.848-2.339 4.695-4.566 4.943.359.309.678.92.678 1.855 0 1.338-.012 2.419-.012 2.747 0 .268.18.58.688.482A10.02 10.02 0 0 0 22 12.017C22 6.484 17.522 2 12 2Z" />
                </svg>
              </a>

              <button
                type="button"
                onClick={toggleTheme}
                data-tip={theme === 'dark' ? '切换至浅色主题（Quartz）' : '切换至暗色主题（Obsidian）'}
                data-tip-pos="bottom"
                data-tip-align="right"
                className="btn-secondary inline-flex h-8 w-8 items-center justify-center sm:h-9 sm:w-9"
                aria-label="切换主题"
              >
                {theme === 'dark' ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
              </button>

              <button
                type="button"
                onClick={() => void handleLogout(false)}
                data-tip="退出登录（Cloudflare Access）"
                data-tip-pos="bottom"
                data-tip-align="right"
                className="btn-secondary inline-flex h-8 w-8 items-center justify-center sm:h-9 sm:w-9"
                aria-label="退出登录"
              >
                <LogOut className="h-4 w-4" />
              </button>
            </div>
          </div>

          {/* Mobile & narrow tablet segmented navigation bar */}
          <nav
            className={`mt-2.5 grid gap-1.5 md:hidden ${me.user.role === 'admin' ? 'grid-cols-3' : 'grid-cols-2'}`}
          >
            <button
              type="button"
              onClick={() => navigateTab('dashboard')}
              style={navBtnStyle(tab === 'dashboard')}
              className="inline-flex min-h-[38px] items-center justify-center gap-1.5 rounded-lg px-2 py-2 text-xs font-medium transition"
            >
              <LayoutDashboard className="h-3.5 w-3.5 shrink-0" />
              <span>我的面板</span>
            </button>
            <button
              type="button"
              onTouchStart={() => void preloadKeysPage()}
              onClick={() => navigateTab('keys')}
              style={navBtnStyle(tab === 'keys')}
              className="inline-flex min-h-[38px] items-center justify-center gap-1.5 rounded-lg px-2 py-2 text-xs font-medium transition"
            >
              <KeyRound className="h-3.5 w-3.5 shrink-0" />
              <span>密钥引导</span>
            </button>
            {me.user.role === 'admin' && (
              <button
                type="button"
                onTouchStart={() => void preloadAdminPage()}
                onClick={() => navigateTab('admin')}
                style={navBtnStyle(tab === 'admin')}
                className="inline-flex min-h-[38px] items-center justify-center gap-1.5 rounded-lg px-2 py-2 text-xs font-medium transition"
              >
                <Shield className="h-3.5 w-3.5 shrink-0" />
                <span>管理后台</span>
              </button>
            )}
          </nav>
        </div>
      </header>

      {sessionExpired && (
        <div className="mx-auto max-w-6xl px-3 pt-4 sm:px-4">
          <div
            className="flex flex-col gap-3 rounded-xl p-3.5 sm:flex-row sm:items-center sm:justify-between"
            style={{
              backgroundColor: 'var(--warn-soft)',
              border: '1px solid var(--warn-border)',
            }}
          >
            <div className="flex items-start gap-2.5">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" style={{ color: 'var(--warn)' }} />
              <div className="text-xs">
                <p className="font-semibold" style={{ color: 'var(--warn)' }}>
                  Cloudflare Access 登录会话已过期
                </p>
                <p className="mt-0.5" style={{ color: 'var(--text-secondary)' }}>
                  点击右侧按钮刷新页面，即可自动触发 Passkey 或邮箱验证码无缝恢复会话。
                </p>
              </div>
            </div>
            <button
              type="button"
              onClick={() => window.location.reload()}
              className="btn-primary inline-flex w-full shrink-0 items-center justify-center gap-1.5 px-3.5 py-2 text-xs sm:w-auto"
            >
              <RefreshCw className="h-3.5 w-3.5 shrink-0" />
              立即重新验证
            </button>
          </div>
        </div>
      )}

      <main className="mx-auto max-w-6xl px-3 py-4 sm:px-4 sm:py-6">
        {/* React 19 <Activity>: 切换标签页时保留 Dashboard 状态（如流量图窗口），同时自动暂停后台副作用与重渲染 */}
        <Activity mode={tab === 'dashboard' ? 'visible' : 'hidden'}>
          <Dashboard
            me={me}
            onRefresh={refreshMe}
            onGoKeys={() => navigateTab('keys')}
            onPreloadKeys={() => {
              void preloadKeysPage().catch(() => {})
              preloadAgePQ()
            }}
            onNotice={showNotice}
            onConfirm={confirm}
          />
        </Activity>
        {tab === 'keys' && (
          <ErrorBoundary resetKey={tab} compact>
            <Suspense
              fallback={
                <div className="grid gap-6 lg:grid-cols-5">
                  <div className="space-y-4 lg:col-span-3">
                    <div className="skeleton h-48 w-full" />
                    <div className="skeleton h-40 w-full" />
                  </div>
                  <div className="space-y-4 lg:col-span-2">
                    <div className="skeleton h-64 w-full" />
                  </div>
                </div>
              }
            >
              <KeysPage
                me={me}
                onRefresh={refreshMe}
                onNotice={showNotice}
                onConfirm={confirm}
                onLogoutForPasskey={() => void handleLogout(true)}
                onUnsavedSecretChange={handleUnsavedSecretChange}
              />
            </Suspense>
          </ErrorBoundary>
        )}
        {tab === 'not-found' && (
          <div className="mx-auto max-w-lg py-10 sm:py-16">
            <div className="panel-card p-6 text-center sm:p-8">
              <div
                className="mx-auto flex h-12 w-12 items-center justify-center rounded-xl"
                style={{
                  backgroundColor: 'var(--accent-soft)',
                  border: '1px solid var(--accent-border)',
                  color: 'var(--accent-text)',
                }}
              >
                <Compass className="h-6 w-6" />
              </div>
              <p
                className="mt-4 inline-block rounded-full px-2.5 py-0.5 font-mono text-[11px] font-semibold"
                style={{
                  backgroundColor: 'var(--surface-subtle)',
                  border: '1px solid var(--border)',
                  color: 'var(--text-muted)',
                }}
              >
                404 · Not Found
              </p>
              <h2 className="mt-3 text-lg font-bold tracking-tight">页面不存在</h2>
              <p className="mt-2 text-xs leading-relaxed" style={{ color: 'var(--text-muted)' }}>
                未找到路径{' '}
                <code className="panel-subtle break-all px-1.5 py-0.5 text-[11px]">
                  {typeof window !== 'undefined' ? window.location.pathname : ''}
                </code>
                ，请检查地址是否正确或返回面板首页。
              </p>
              <div className="mt-6 flex flex-col gap-2 sm:flex-row sm:justify-center">
                <button
                  type="button"
                  onClick={() => navigateTab('dashboard')}
                  className="btn-primary inline-flex w-full items-center justify-center gap-1.5 px-4 py-2 text-xs sm:w-auto"
                >
                  <LayoutDashboard className="h-3.5 w-3.5 shrink-0" />
                  返回我的面板
                </button>
                <button
                  type="button"
                  onClick={() => window.history.back()}
                  className="btn-secondary inline-flex w-full items-center justify-center gap-1.5 px-4 py-2 text-xs sm:w-auto"
                >
                  <ArrowLeft className="h-3.5 w-3.5 shrink-0" />
                  返回上一页
                </button>
              </div>
            </div>
          </div>
        )}
        {/* AdminPage 刻意保持 CSS hidden 而非 <Activity>，以确保复用单条 /api/admin/online/stream SSE 在切页时不中断重连 */}
        {isAdmin && adminMounted && (
          <div className={tab === 'admin' ? '' : 'hidden'}>
            <ErrorBoundary resetKey={`${tab}:${adminSubTab}`} compact>
              <Suspense
                fallback={
                  <div className="space-y-4">
                    <div className="skeleton h-10 w-64" />
                    <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5">
                      <div className="skeleton col-span-2 h-24 sm:col-span-1" />
                      <div className="skeleton h-24" />
                      <div className="skeleton h-24" />
                      <div className="skeleton h-24" />
                      <div className="skeleton h-24" />
                    </div>
                    <div className="skeleton h-56 w-full" />
                  </div>
                }
              >
                <AdminPage
                  currentUserId={me.user.id}
                  subTab={adminSubTab}
                  sessionExpired={sessionExpired}
                  onSubTabChange={handleAdminSubTabChange}
                  onNotice={showNotice}
                  onConfirm={confirm}
                  onStreamStateChange={setAdminStreamState}
                  onStreamOwnedChange={setAdminStreamOwned}
                  onUserRefresh={handleAdminSSERefreshUser}
                  onSSEDataPulse={triggerSSEDataPulse}
                  onSSESyncStart={beginSSESync}
                  onAuthExpired={handleAdminAuthExpired}
                />
              </Suspense>
            </ErrorBoundary>
          </div>
        )}
      </main>

      <ToastViewport toasts={toasts} onDismiss={dismissToast} />
      <ConfirmDialog
        options={confirmState.options}
        leaving={confirmState.leaving}
        onResolve={resolveConfirm}
      />
    </div>
  )
}
