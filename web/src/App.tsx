import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import { KeyRound, LayoutDashboard, LogOut, Moon, Shield, ShieldCheck, Sun } from 'lucide-react'
import { api, MeResponse } from './api/client'
import { ConfirmDialog, ConfirmFn, ConfirmOptions } from './components/ConfirmDialog'
import { ToastItem, ToastTone, ToastViewport } from './components/ToastViewport'
import { Dashboard } from './pages/Dashboard'
import { KeysPage } from './pages/KeysPage'
import { LIVE_STATUS_META, LiveStatus, useLiveFavicon } from './utils/favicon'

const AdminPage = lazy(() => import('./pages/AdminPage').then((m) => ({ default: m.AdminPage })))

type Tab = 'dashboard' | 'keys' | 'admin'
type Theme = 'light' | 'dark'

function getInitialTheme(): Theme {
  if (typeof document !== 'undefined' && document.documentElement.classList.contains('dark')) {
    return 'dark'
  }
  return 'light'
}

export function App() {
  const [me, setMe] = useState<MeResponse | null>(null)
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [tab, setTab] = useState<Tab>('dashboard')
  const [theme, setTheme] = useState<Theme>(getInitialTheme)
  const [toasts, setToasts] = useState<ToastItem[]>([])
  const [userStreamState, setUserStreamState] = useState<LiveStatus>('connecting')
  const [adminStreamState, setAdminStreamState] = useState<LiveStatus | null>(null)
  const nextToastId = useRef(1)
  const removeTimers = useRef<Map<number, number>>(new Map())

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
    setTheme((prev) => {
      const next: Theme = prev === 'dark' ? 'light' : 'dark'
      document.documentElement.classList.toggle('dark', next === 'dark')
      try {
        localStorage.setItem('subman-theme', next)
      } catch {
        // ignore storage restrictions
      }
      return next
    })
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

  const showNotice = useCallback(
    (msg: string, tone: ToastTone = 'ok') => {
      const durationMs = tone === 'err' ? 6500 : tone === 'warn' ? 5200 : 3600
      const id = nextToastId.current++
      setToasts((prev) => {
        const next = [...prev, { id, msg, tone, durationMs }]
        const active = next.filter((t) => !t.leaving)
        if (active.length > 3) {
          const oldestId = active[0].id
          window.setTimeout(() => dismissToast(oldestId), 0)
        }
        return next
      })
    },
    [dismissToast],
  )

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
    }
  }, [])

  const loadMe = useCallback(async () => {
    try {
      const data = await api.getMe()
      setMe(data)
      setLoadError(null)
    } catch (e) {
      setLoadError(e instanceof Error ? e.message : '加载失败')
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void loadMe()
  }, [loadMe])

  // Real-time user SSE stream (/api/me/stream) with visibility pause/resume and debounced refresh.
  const userId = me?.user.id ?? 0
  useEffect(() => {
    if (!userId || typeof EventSource === 'undefined') {
      setUserStreamState(loadError ? 'disconnected' : 'connecting')
      return
    }

    let es: EventSource | null = null
    let disposed = false
    let refreshTimer: number | null = null
    let errorCount = 0

    const scheduleRefresh = () => {
      if (disposed || refreshTimer !== null) return
      refreshTimer = window.setTimeout(() => {
        refreshTimer = null
        if (!disposed) void loadMe()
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
        setUserStreamState('disconnected')
        return
      }
      setUserStreamState('connecting')
      const source = new EventSource('/api/me/stream', { withCredentials: true })
      es = source
      source.onopen = () => {
        errorCount = 0
        if (!disposed) setUserStreamState('live')
      }
      source.addEventListener('ready', () => {
        errorCount = 0
        if (!disposed) setUserStreamState('live')
      })
      source.addEventListener('refresh', () => {
        scheduleRefresh()
      })
      source.onerror = () => {
        if (disposed) return
        errorCount += 1
        if ((typeof navigator !== 'undefined' && !navigator.onLine) || errorCount >= 3) {
          setUserStreamState('disconnected')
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
        scheduleRefresh()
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
      if (refreshTimer !== null) {
        window.clearTimeout(refreshTimer)
      }
      closeStream()
    }
  }, [userId, loadMe, loadError])

  const effectiveLiveStatus: LiveStatus = loadError
    ? 'disconnected'
    : tab === 'admin' && adminStreamState !== null
      ? userStreamState === 'disconnected' && adminStreamState !== 'paused'
        ? 'disconnected'
        : adminStreamState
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
          <Shield className="mx-auto h-8 w-8" style={{ color: 'var(--danger)' }} />
          <h1 className="mt-3 text-base font-semibold">无法访问管理面板</h1>
          <p className="mt-2 text-xs" style={{ color: 'var(--text-muted)' }}>
            {loadError || '未通过 Cloudflare Access 认证'}
          </p>
          <button type="button" onClick={() => void loadMe()} className="btn-secondary mt-4 px-4 py-2 text-xs">
            重试
          </button>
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
                <span
                  aria-label={liveMeta.label}
                  className="absolute -right-0.5 -bottom-0.5 flex h-2.5 w-2.5 items-center justify-center"
                >
                  {(effectiveLiveStatus === 'connecting' || effectiveLiveStatus === 'reconnecting') && (
                    <span
                      className="absolute inline-flex h-full w-full animate-ping rounded-full opacity-65"
                      style={{ backgroundColor: liveMeta.dotCssVar }}
                    />
                  )}
                  <span
                    className="relative inline-flex h-2.5 w-2.5 rounded-full"
                    style={{
                      backgroundColor: liveMeta.dotCssVar,
                      boxShadow: '0 0 0 2px var(--surface)',
                    }}
                  />
                </span>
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
                  onClick={() => setTab('dashboard')}
                  style={navBtnStyle(tab === 'dashboard')}
                  className="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition"
                >
                  <LayoutDashboard className="h-3.5 w-3.5" />
                  我的面板
                </button>
                <button
                  type="button"
                  onClick={() => setTab('keys')}
                  style={navBtnStyle(tab === 'keys')}
                  className="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition"
                >
                  <KeyRound className="h-3.5 w-3.5" />
                  密钥与引导
                </button>
                {me.user.role === 'admin' && (
                  <button
                    type="button"
                    onClick={() => setTab('admin')}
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
              onClick={() => setTab('dashboard')}
              style={navBtnStyle(tab === 'dashboard')}
              className="inline-flex min-h-[38px] items-center justify-center gap-1.5 rounded-lg px-2 py-2 text-xs font-medium transition"
            >
              <LayoutDashboard className="h-3.5 w-3.5 shrink-0" />
              <span>我的面板</span>
            </button>
            <button
              type="button"
              onClick={() => setTab('keys')}
              style={navBtnStyle(tab === 'keys')}
              className="inline-flex min-h-[38px] items-center justify-center gap-1.5 rounded-lg px-2 py-2 text-xs font-medium transition"
            >
              <KeyRound className="h-3.5 w-3.5 shrink-0" />
              <span>密钥引导</span>
            </button>
            {me.user.role === 'admin' && (
              <button
                type="button"
                onClick={() => setTab('admin')}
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

      <main className="mx-auto max-w-6xl px-3 py-4 sm:px-4 sm:py-6">
        {tab === 'dashboard' && (
          <Dashboard
            me={me}
            onRefresh={loadMe}
            onGoKeys={() => setTab('keys')}
            onNotice={showNotice}
            onConfirm={confirm}
          />
        )}
        {tab === 'keys' && (
          <KeysPage
            me={me}
            onRefresh={loadMe}
            onNotice={showNotice}
            onConfirm={confirm}
            onLogoutForPasskey={() => void handleLogout(true)}
          />
        )}
        {tab === 'admin' && me.user.role === 'admin' && (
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
              onNotice={showNotice}
              onConfirm={confirm}
              onStreamStateChange={setAdminStreamState}
            />
          </Suspense>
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
