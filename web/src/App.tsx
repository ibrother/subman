import { useCallback, useEffect, useState } from 'react'
import { KeyRound, LayoutDashboard, Moon, RefreshCw, Shield, ShieldCheck, Sun } from 'lucide-react'
import { api, MeResponse } from './api/client'
import { Dashboard } from './pages/Dashboard'
import { KeysPage } from './pages/KeysPage'
import { AdminPage } from './pages/AdminPage'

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
  const [notice, setNotice] = useState<{ msg: string; tone: 'ok' | 'warn' | 'err' } | null>(null)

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

  const showNotice = useCallback((msg: string, tone: 'ok' | 'warn' | 'err' = 'ok') => {
    setNotice({ msg, tone })
  }, [])

  useEffect(() => {
    if (!notice) return
    const timer = setTimeout(() => setNotice(null), 5000)
    return () => clearTimeout(timer)
  }, [notice])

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

  if (loading) {
    return (
      <div className="flex min-h-screen items-center justify-center text-sm" style={{ color: 'var(--text-muted)' }}>
        <RefreshCw className="mr-2 h-4 w-4 animate-spin" style={{ color: 'var(--accent)' }} />
        正在验证身份并加载面板...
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
    <div className="min-h-screen">
      <header
        className="sticky top-0 z-20 border-b backdrop-blur"
        style={{
          backgroundColor: 'color-mix(in srgb, var(--surface) 88%, transparent)',
          borderColor: 'var(--border)',
        }}
      >
        <div className="mx-auto flex max-w-6xl flex-wrap items-center justify-between gap-3 px-4 py-3">
          <div className="flex items-center gap-3">
            <div
              className="flex h-9 w-9 items-center justify-center rounded-lg"
              style={{
                backgroundColor: 'var(--accent-soft)',
                border: '1px solid var(--accent-border)',
                color: 'var(--accent-text)',
              }}
            >
              <ShieldCheck className="h-5 w-5" />
            </div>
            <div>
              <div className="flex items-center gap-2">
                <h1 className="text-sm font-bold tracking-tight">subman</h1>
                <span
                  className="rounded px-1.5 py-0.5 text-[10px] font-semibold"
                  style={{ backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }}
                >
                  PQ age1pq1
                </span>
                {me.dev_auth_enabled && (
                  <span
                    className="rounded px-1.5 py-0.5 text-[10px] font-semibold"
                    style={{ backgroundColor: 'var(--warn-soft)', color: 'var(--warn)' }}
                  >
                    DEV AUTH
                  </span>
                )}
              </div>
              <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
                {me.user.email}
              </p>
            </div>
          </div>

          <div className="flex items-center gap-2">
            <nav className="flex items-center gap-1.5">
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

            <button
              type="button"
              onClick={toggleTheme}
              title={theme === 'dark' ? '切换至浅色主题（Paper & Indigo）' : '切换至暗色主题（Obsidian & Emerald）'}
              className="btn-secondary inline-flex h-8 w-8 items-center justify-center"
              aria-label="切换主题"
            >
              {theme === 'dark' ? <Sun className="h-3.5 w-3.5" /> : <Moon className="h-3.5 w-3.5" />}
            </button>
          </div>
        </div>
      </header>

      <main className="mx-auto max-w-6xl px-4 py-6">
        {notice && (
          <div
            className="mb-5 rounded-xl px-4 py-3 text-xs font-medium"
            style={
              notice.tone === 'err'
                ? { backgroundColor: 'var(--danger-soft)', border: '1px solid var(--danger-border)', color: 'var(--danger)' }
                : notice.tone === 'warn'
                  ? { backgroundColor: 'var(--warn-soft)', border: '1px solid var(--warn-border)', color: 'var(--warn)' }
                  : { backgroundColor: 'var(--ok-soft)', border: '1px solid var(--ok-border)', color: 'var(--ok)' }
            }
          >
            {notice.msg}
          </div>
        )}

        {tab === 'dashboard' && (
          <Dashboard me={me} onRefresh={loadMe} onGoKeys={() => setTab('keys')} onNotice={showNotice} />
        )}
        {tab === 'keys' && <KeysPage me={me} onRefresh={loadMe} onNotice={showNotice} />}
        {tab === 'admin' && me.user.role === 'admin' && (
          <AdminPage currentUserId={me.user.id} onNotice={showNotice} />
        )}
      </main>
    </div>
  )
}
