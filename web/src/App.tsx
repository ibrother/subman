import { useCallback, useEffect, useState } from 'react'
import { KeyRound, LayoutDashboard, Shield, ShieldCheck, RefreshCw } from 'lucide-react'
import { api, MeResponse } from './api/client'
import { Dashboard } from './pages/Dashboard'
import { KeysPage } from './pages/KeysPage'
import { AdminPage } from './pages/AdminPage'

type Tab = 'dashboard' | 'keys' | 'admin'

export function App() {
  const [me, setMe] = useState<MeResponse | null>(null)
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [tab, setTab] = useState<Tab>('dashboard')
  const [notice, setNotice] = useState<{ msg: string; tone: 'ok' | 'warn' | 'err' } | null>(null)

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
      <div className="flex min-h-screen items-center justify-center bg-slate-950 text-sm text-slate-400">
        <RefreshCw className="mr-2 h-4 w-4 animate-spin text-cyan-400" />
        正在验证身份并加载面板...
      </div>
    )
  }

  if (loadError || !me) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-slate-950 p-6">
        <div className="max-w-md rounded-xl border border-rose-500/30 bg-slate-900 p-6 text-center">
          <Shield className="mx-auto h-8 w-8 text-rose-400" />
          <h1 className="mt-3 text-base font-semibold text-slate-100">无法访问管理面板</h1>
          <p className="mt-2 text-xs text-slate-400">{loadError || '未通过 Cloudflare Access 认证'}</p>
          <button
            type="button"
            onClick={() => void loadMe()}
            className="mt-4 rounded-lg bg-slate-800 px-4 py-2 text-xs font-medium text-slate-200 hover:bg-slate-700"
          >
            重试
          </button>
        </div>
      </div>
    )
  }

  return (
    <div className="min-h-screen bg-slate-950 text-slate-100">
      <header className="sticky top-0 z-20 border-b border-slate-800/80 bg-slate-950/90 backdrop-blur">
        <div className="mx-auto flex max-w-6xl flex-wrap items-center justify-between gap-3 px-4 py-3">
          <div className="flex items-center gap-3">
            <div className="flex h-9 w-9 items-center justify-center rounded-lg border border-cyan-500/30 bg-cyan-500/10 text-cyan-400">
              <ShieldCheck className="h-5 w-5" />
            </div>
            <div>
              <div className="flex items-center gap-2">
                <h1 className="text-sm font-bold tracking-tight text-slate-100">subman</h1>
                <span className="rounded bg-cyan-500/15 px-1.5 py-0.5 text-[10px] font-semibold text-cyan-300">
                  PQ age1pq1
                </span>
                {me.dev_auth_enabled && (
                  <span className="rounded bg-amber-500/20 px-1.5 py-0.5 text-[10px] font-semibold text-amber-300">
                    DEV AUTH
                  </span>
                )}
              </div>
              <p className="text-xs text-slate-400">{me.user.email}</p>
            </div>
          </div>

          <nav className="flex items-center gap-1.5">
            <button
              type="button"
              onClick={() => setTab('dashboard')}
              className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition ${
                tab === 'dashboard'
                  ? 'bg-cyan-500/15 text-cyan-300 ring-1 ring-cyan-500/40'
                  : 'text-slate-400 hover:bg-slate-900 hover:text-slate-200'
              }`}
            >
              <LayoutDashboard className="h-3.5 w-3.5" />
              我的面板
            </button>
            <button
              type="button"
              onClick={() => setTab('keys')}
              className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition ${
                tab === 'keys'
                  ? 'bg-cyan-500/15 text-cyan-300 ring-1 ring-cyan-500/40'
                  : 'text-slate-400 hover:bg-slate-900 hover:text-slate-200'
              }`}
            >
              <KeyRound className="h-3.5 w-3.5" />
              密钥与引导
            </button>
            {me.user.role === 'admin' && (
              <button
                type="button"
                onClick={() => setTab('admin')}
                className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition ${
                  tab === 'admin'
                    ? 'bg-indigo-500/20 text-indigo-300 ring-1 ring-indigo-500/40'
                    : 'text-slate-400 hover:bg-slate-900 hover:text-slate-200'
                }`}
              >
                <Shield className="h-3.5 w-3.5" />
                管理后台
              </button>
            )}
          </nav>
        </div>
      </header>

      <main className="mx-auto max-w-6xl px-4 py-6">
        {notice && (
          <div
            className={`mb-5 rounded-xl border px-4 py-3 text-xs font-medium ${
              notice.tone === 'err'
                ? 'border-rose-500/40 bg-rose-500/15 text-rose-200'
                : notice.tone === 'warn'
                  ? 'border-amber-500/40 bg-amber-500/15 text-amber-200'
                  : 'border-emerald-500/40 bg-emerald-500/15 text-emerald-200'
            }`}
          >
            {notice.msg}
          </div>
        )}

        {tab === 'dashboard' && (
          <Dashboard
            me={me}
            onRefresh={loadMe}
            onGoKeys={() => setTab('keys')}
            onNotice={showNotice}
          />
        )}
        {tab === 'keys' && <KeysPage me={me} onRefresh={loadMe} onNotice={showNotice} />}
        {tab === 'admin' && me.user.role === 'admin' && (
          <AdminPage currentUserId={me.user.id} onNotice={showNotice} />
        )}
      </main>
    </div>
  )
}
