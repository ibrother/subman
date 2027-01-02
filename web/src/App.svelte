<script lang="ts">
  import { onMount, type Component } from 'svelte'
  import AlertTriangle from '@lucide/svelte/icons/alert-triangle'
  import ArrowLeft from '@lucide/svelte/icons/arrow-left'
  import Compass from '@lucide/svelte/icons/compass'
  import KeyRound from '@lucide/svelte/icons/key-round'
  import LayoutDashboard from '@lucide/svelte/icons/layout-dashboard'
  import LogOut from '@lucide/svelte/icons/log-out'
  import Monitor from '@lucide/svelte/icons/monitor'
  import Moon from '@lucide/svelte/icons/moon'
  import RefreshCw from '@lucide/svelte/icons/refresh-cw'
  import Shield from '@lucide/svelte/icons/shield'
  import ShieldCheck from '@lucide/svelte/icons/shield-check'
  import Sun from '@lucide/svelte/icons/sun'
  import type { MeResponse } from './api/client'
  import ConfirmDialog from './components/ConfirmDialog.svelte'
  import LiveStatusDot from './components/LiveStatusDot.svelte'
  import ToastViewport from './components/ToastViewport.svelte'
  import { preloadAgePQ } from './crypto/agePq'
  import Dashboard from './pages/Dashboard.svelte'
  import { confirmStore } from './stores/confirm.svelte'
  import {
    loadAdminPageModule,
    loadKeysPageModule,
    routerStore,
  } from './stores/router.svelte'
  import { sessionStore } from './stores/session.svelte'
  import { themeStore } from './stores/theme.svelte'
  import { toastStore } from './stores/toast.svelte'
  import { LIVE_STATUS_META, syncLiveFavicon } from './utils/favicon'

  function shouldSkipBackgroundPreload(): boolean {
    const conn = (
      navigator as Navigator & { connection?: { saveData?: boolean; effectiveType?: string } }
    ).connection
    return Boolean(
      conn?.saveData || conn?.effectiveType === 'slow-2g' || conn?.effectiveType === '2g',
    )
  }

  function isChunkLoadError(err: unknown): boolean {
    if (!(err instanceof Error)) return false
    const msg = `${err.name} ${err.message}`
    return /ChunkLoadError|Loading chunk|Failed to fetch dynamically imported module|Importing a module script failed/i.test(
      msg,
    )
  }

  function navBtnStyle(active: boolean): string {
    return active
      ? 'background-color: var(--accent-soft); color: var(--accent-text); border: 1px solid var(--accent-border)'
      : 'color: var(--text-muted); border: 1px solid transparent'
  }

  // Cached lazy-loaded page components so repeat visits mount synchronously with zero skeleton flash.
  let KeysPageComp = $state.raw<Component<{ me: MeResponse }> | null>(null)
  let AdminPageComp = $state.raw<Component<{ currentUserId: number }> | null>(null)
  let keysLoadError = $state.raw<unknown>(null)
  let adminLoadError = $state.raw<unknown>(null)
  let keysLoadingPromise: Promise<void> | null = null
  let adminLoadingPromise: Promise<void> | null = null
  let keysLoadSilent = true
  let adminLoadSilent = true

  function ensureKeysPage(silent = false) {
    if (KeysPageComp) return
    if (!silent) {
      keysLoadSilent = false
      keysLoadError = null
    }
    if (keysLoadingPromise) return
    keysLoadingPromise = loadKeysPageModule()
      .then((mod) => {
        KeysPageComp = mod.default
        keysLoadError = null
      })
      .catch((err) => {
        if (!keysLoadSilent || routerStore.tab === 'keys') {
          keysLoadError = err
        }
      })
      .finally(() => {
        keysLoadingPromise = null
        keysLoadSilent = true
      })
  }

  function ensureAdminPage(silent = false) {
    if (AdminPageComp) return
    if (!silent) {
      adminLoadSilent = false
      adminLoadError = null
    }
    if (adminLoadingPromise) return
    adminLoadingPromise = loadAdminPageModule()
      .then((mod) => {
        AdminPageComp = mod.default
        adminLoadError = null
      })
      .catch((err) => {
        if (!adminLoadSilent || routerStore.tab === 'admin') {
          adminLoadError = err
        }
      })
      .finally(() => {
        adminLoadingPromise = null
        adminLoadSilent = true
      })
  }

  // Root lifecycle runs once on mount so themeStore toggles never tear down SSE or admin state.
  onMount(() => {
    const stopTheme = themeStore.init()
    const stopRouter = routerStore.init()
    const stopSession = sessionStore.startLifecycle()
    return () => {
      stopTheme()
      stopRouter()
      stopSession()
      toastStore.cleanup()
      confirmStore.cleanup()
    }
  })

  // Sync favicon + tab title with effective SSE connection state.
  $effect(() => {
    return syncLiveFavicon(sessionStore.effectiveLiveStatus)
  })

  // Guard /admin route for non-admin users & kick off lazy chunk loads on demand.
  $effect(() => {
    const me = sessionStore.me
    if (!me) return
    if (routerStore.tab === 'keys') {
      ensureKeysPage(false)
    } else if (routerStore.tab === 'admin') {
      if (me.user.role === 'admin') {
        ensureAdminPage(false)
      } else {
        sessionStore.resetAdminIfLoaded()
        routerStore.tab = 'not-found'
      }
    }
  })

  // Hot-connection tiered idle preloading right after first paint while the initial
  // CDN HTTP/2/3 connection & cwnd are warm (skipped automatically on Save-Data / 2G).
  const hasMe = $derived(sessionStore.me !== null)
  const isAdmin = $derived(sessionStore.isAdmin)
  const hasPublicKeys = $derived((sessionStore.me?.public_keys.length ?? 0) > 0)

  $effect(() => {
    if (!hasMe || shouldSkipBackgroundPreload()) return
    const runPreload = () => {
      ensureKeysPage(true)
      if (!hasPublicKeys) {
        preloadAgePQ()
      }
      if (isAdmin) {
        ensureAdminPage(true)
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
  })

  const liveMeta = $derived(LIVE_STATUS_META[sessionStore.effectiveLiveStatus])
  const tab = $derived(routerStore.tab)
  const themeTip = $derived(
    themeStore.preference === 'system'
      ? `主题：跟随系统（当前${themeStore.resolved === 'dark' ? '暗色' : '浅色'}）· 点击切至浅色`
      : themeStore.preference === 'light'
        ? '主题：浅色（Quartz）· 点击切至暗色'
        : '主题：暗色（Obsidian）· 点击恢复跟随系统',
  )
</script>

{#snippet errorCard(err: unknown, onRetry?: () => void)}
  {const chunkErr = $derived(isChunkLoadError(err))}
  {const errMsg = $derived(err instanceof Error ? err.message : '')}
  <div class="py-10 sm:py-16">
    <div class="panel-card mx-auto w-full max-w-md p-6 text-center">
      <div
        class="mx-auto flex h-11 w-11 items-center justify-center rounded-xl"
        style="background-color: {chunkErr
          ? 'var(--warn-soft)'
          : 'var(--danger-soft)'}; border: 1px solid {chunkErr
          ? 'var(--warn-border)'
          : 'var(--danger-border)'}; color: {chunkErr ? 'var(--warn)' : 'var(--danger)'}"
      >
        <AlertTriangle class="h-5 w-5" />
      </div>
      <h2 class="mt-3 text-base font-semibold text-balance">
        {chunkErr ? '页面资源已更新或网络中断' : '页面渲染遇到异常'}
      </h2>
      <p class="mt-2 text-xs leading-relaxed" style="color: var(--text-muted)">
        {chunkErr
          ? '可能是服务端刚发布新版本或 CDN 连接短暂中断导致模块加载失败，刷新页面即可恢复。'
          : import.meta.env.DEV && errMsg
            ? errMsg
            : '发生了未预期的界面错误，请尝试重试或刷新页面。'}
      </p>
      <div class="mt-5 flex flex-col gap-2 sm:flex-row sm:justify-center">
        <button
          type="button"
          onclick={() => window.location.reload()}
          class="btn-primary inline-flex w-full items-center justify-center gap-1.5 px-4 py-2 text-xs sm:w-auto"
        >
          <RefreshCw class="h-3.5 w-3.5" />
          刷新页面
        </button>
        {#if !chunkErr && onRetry}
          <button
            type="button"
            onclick={onRetry}
            class="btn-secondary inline-flex w-full items-center justify-center gap-1.5 px-4 py-2 text-xs sm:w-auto"
          >
            重试渲染
          </button>
        {/if}
      </div>
    </div>
  </div>
{/snippet}

{#if sessionStore.loading}
  <div class="min-h-screen overflow-x-clip pt-2.5 md:pt-0">
    <header
      class="app-header sticky top-2.5 z-20 mx-3 rounded-2xl border backdrop-blur-md sm:mx-4 md:top-0 md:mx-0 md:rounded-none md:border-x-0 md:border-t-0 md:border-b"
    >
      <div class="mx-auto flex max-w-6xl items-center justify-between px-3 py-3 sm:px-4">
        <div class="flex items-center gap-3">
          <div class="skeleton h-9 w-9 rounded-lg"></div>
          <div class="space-y-1.5">
            <div class="skeleton h-3.5 w-28"></div>
            <div class="skeleton h-3 w-40"></div>
          </div>
        </div>
        <div class="flex items-center gap-2">
          <div class="skeleton hidden h-8 w-20 md:block"></div>
          <div class="skeleton hidden h-8 w-20 md:block"></div>
          <div class="skeleton h-8 w-8 rounded-lg"></div>
          <div class="skeleton h-8 w-8 rounded-lg"></div>
        </div>
      </div>
    </header>
    <main class="mx-auto max-w-6xl space-y-5 px-3 py-5 sm:px-4 sm:py-6">
      <div class="grid grid-cols-2 gap-3 sm:grid-cols-3 sm:gap-4">
        {#each [0, 1, 2] as i (i)}
          <div
            class="panel-card space-y-2.5 p-4 {i === 2 ? 'col-span-2 sm:col-span-1' : ''}"
          >
            <div class="skeleton h-3 w-20"></div>
            <div class="skeleton h-7 w-28"></div>
            <div class="skeleton h-3 w-36"></div>
          </div>
        {/each}
      </div>
      <div class="grid gap-4 md:grid-cols-2">
        {#each [0, 1] as i (i)}
          <div class="panel-card space-y-3 p-5">
            <div class="skeleton h-4 w-32"></div>
            <div class="skeleton h-3 w-56"></div>
            <div class="skeleton h-9 w-full"></div>
            <div class="flex justify-between pt-1">
              <div class="skeleton h-3 w-36"></div>
              <div class="skeleton h-7 w-24"></div>
            </div>
          </div>
        {/each}
      </div>
    </main>
  </div>
{:else if sessionStore.loadError || !sessionStore.me}
  <div class="flex min-h-screen items-center justify-center p-6">
    <div class="panel-card max-w-md p-6 text-center">
      <Shield
        class="mx-auto h-8 w-8"
        style="color: {sessionStore.sessionExpired ? 'var(--warn)' : 'var(--danger)'}"
      />
      <h1 class="mt-3 text-base font-semibold text-balance">
        {sessionStore.sessionExpired ? '登录会话已过期' : '无法访问管理面板'}
      </h1>
      <p class="mt-2 text-xs leading-relaxed" style="color: var(--text-muted)">
        {sessionStore.sessionExpired
          ? 'Cloudflare Access 登录态已过期，点击下方按钮将自动触发 Passkey 或邮箱验证码重新认证。'
          : sessionStore.loadError || '未通过 Cloudflare Access 认证'}
      </p>
      {#if sessionStore.sessionExpired}
        <button
          type="button"
          onclick={() => window.location.reload()}
          class="btn-primary mt-4 inline-flex items-center justify-center gap-1.5 px-4 py-2 text-xs"
        >
          <RefreshCw class="h-3.5 w-3.5" />
          重新验证身份
        </button>
      {:else}
        <button
          type="button"
          onclick={() => void sessionStore.loadMe()}
          class="btn-secondary mt-4 px-4 py-2 text-xs"
        >
          重试
        </button>
      {/if}
    </div>
  </div>
{:else}
  {const me = $derived(sessionStore.me)}
  <div class="min-h-screen overflow-x-clip pt-2.5 pb-[env(safe-area-inset-bottom)] md:pt-0">
    <header
      class="app-header sticky top-2.5 z-20 mx-3 rounded-2xl border backdrop-blur-md sm:mx-4 md:top-0 md:mx-0 md:rounded-none md:border-x-0 md:border-t-0 md:border-b"
    >
      <div class="mx-auto max-w-6xl px-3 py-2.5 sm:px-4 sm:py-3">
        <div class="flex items-center justify-between gap-2">
          <!-- Brand -->
          <div class="flex min-w-0 items-center gap-2.5 sm:gap-3">
            <div
              data-tip={liveMeta.tip}
              data-tip-pos="bottom"
              data-tip-align="left"
              class="relative flex h-8 w-8 shrink-0 items-center justify-center rounded-lg sm:h-9 sm:w-9"
              style="background-color: var(--accent-soft); border: 1px solid var(--accent-border); color: var(--accent-text)"
            >
              <ShieldCheck class="h-4 w-4 sm:h-5 sm:w-5" />
              <LiveStatusDot status={sessionStore.effectiveLiveStatus} />
            </div>
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-1.5 sm:gap-2">
                <h1 class="text-sm font-bold tracking-tight">subman</h1>
                <span
                  data-tip={[
                    me.app_commit && me.app_commit !== 'none' ? `commit ${me.app_commit}` : '',
                    me.app_go_version || '',
                  ]
                    .filter(Boolean)
                    .join(' · ') || undefined}
                  data-tip-pos="bottom"
                  class="inline-flex items-center rounded px-1.5 py-1 text-[10px] font-medium leading-[1.15] tabular-nums"
                  style="background-color: var(--surface-subtle); border: 1px solid var(--border); color: var(--text-muted)"
                >
                  {me.app_version && me.app_version !== 'dev' && !me.app_version.startsWith('v')
                    ? `v${me.app_version}`
                    : me.app_version || 'dev'}
                </span>
                <span
                  class="hidden items-center rounded px-1.5 py-1 text-[10px] font-semibold leading-[1.15] tracking-wide sm:inline-flex"
                  style="background-color: var(--accent-soft); border: 1px solid var(--accent-border); color: var(--accent-text)"
                >
                  PQ age1pq1
                </span>
                {#if me.dev_auth_enabled}
                  <span
                    class="inline-flex items-center rounded px-1.5 py-1 text-[10px] font-semibold leading-[1.15] tracking-wide"
                    style="background-color: var(--warn-soft); border: 1px solid var(--warn-border); color: var(--warn)"
                  >
                    DEV
                  </span>
                {/if}
              </div>
              <p class="truncate text-[11px] sm:text-xs" style="color: var(--text-muted)">
                {me.user.email}
              </p>
            </div>
          </div>

          <!-- Desktop/Pad inline nav + right icon actions -->
          <div class="flex shrink-0 items-center gap-1.5 sm:gap-2">
            <nav class="hidden items-center gap-1.5 md:flex">
              <button
                type="button"
                aria-current={tab === 'dashboard' ? 'page' : undefined}
                onclick={() => void routerStore.navigate('dashboard')}
                style={navBtnStyle(tab === 'dashboard')}
                class="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition"
              >
                <LayoutDashboard class="h-3.5 w-3.5" />
                我的面板
              </button>
              <button
                type="button"
                aria-current={tab === 'keys' ? 'page' : undefined}
                onmouseenter={() => ensureKeysPage(true)}
                onfocus={() => ensureKeysPage(true)}
                onclick={() => void routerStore.navigate('keys')}
                style={navBtnStyle(tab === 'keys')}
                class="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition"
              >
                <KeyRound class="h-3.5 w-3.5" />
                密钥与引导
              </button>
              {#if me.user.role === 'admin'}
                <button
                  type="button"
                  aria-current={tab === 'admin' ? 'page' : undefined}
                  onmouseenter={() => ensureAdminPage(true)}
                  onfocus={() => ensureAdminPage(true)}
                  onclick={() => void routerStore.navigate('admin')}
                  style={navBtnStyle(tab === 'admin')}
                  class="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition"
                >
                  <Shield class="h-3.5 w-3.5" />
                  管理后台
                </button>
              {/if}
            </nav>

            <a
              href={me.github_url || 'https://github.com/ibrother/subman'}
              target="_blank"
              rel="noreferrer"
              data-tip="GitHub 仓库（ibrother/subman）"
              data-tip-pos="bottom"
              data-tip-align="right"
              aria-label="GitHub 仓库"
              class="btn-secondary inline-flex h-8 w-8 items-center justify-center sm:h-9 sm:w-9"
            >
              <svg viewBox="0 0 24 24" class="h-4 w-4 fill-current" aria-hidden="true">
                <path
                  d="M12 2C6.477 2 2 6.484 2 12.017c0 4.425 2.865 8.18 6.839 9.504.5.092.682-.217.682-.483 0-.237-.008-.868-.013-1.703-2.782.605-3.369-1.343-3.369-1.343-.454-1.158-1.11-1.466-1.11-1.466-.908-.62.069-.608.069-.608 1.003.07 1.53 1.032 1.53 1.032.892 1.53 2.341 1.088 2.91.832.092-.647.35-1.088.636-1.338-2.22-.253-4.555-1.113-4.555-4.951 0-1.093.39-1.988 1.029-2.688-.103-.253-.446-1.272.098-2.65 0 0 .84-.27 2.75 1.026A9.564 9.564 0 0 1 12 6.844a9.59 9.59 0 0 1 2.504.337c1.909-1.296 2.747-1.027 2.747-1.027.546 1.379.202 2.398.1 2.651.64.7 1.028 1.595 1.028 2.688 0 3.848-2.339 4.695-4.566 4.943.359.309.678.92.678 1.855 0 1.338-.012 2.419-.012 2.747 0 .268.18.58.688.482A10.02 10.02 0 0 0 22 12.017C22 6.484 17.522 2 12 2Z"
                />
              </svg>
            </a>

            <button
              type="button"
              onclick={themeStore.toggle}
              data-tip={themeTip}
              data-tip-pos="bottom"
              data-tip-align="right"
              class="btn-secondary inline-flex h-8 w-8 items-center justify-center sm:h-9 sm:w-9"
              aria-label={themeTip}
            >
              {#if themeStore.preference === 'system'}
                <Monitor class="h-4 w-4" />
              {:else if themeStore.preference === 'light'}
                <Sun class="h-4 w-4" />
              {:else}
                <Moon class="h-4 w-4" />
              {/if}
            </button>

            <button
              type="button"
              onclick={() => void sessionStore.logout(false)}
              data-tip="退出登录（Cloudflare Access）"
              data-tip-pos="bottom"
              data-tip-align="right"
              class="btn-secondary inline-flex h-8 w-8 items-center justify-center sm:h-9 sm:w-9"
              aria-label="退出登录"
            >
              <LogOut class="h-4 w-4" />
            </button>
          </div>
        </div>

        <!-- Mobile & narrow tablet segmented navigation bar -->
        <nav
          class="mt-2.5 grid gap-1.5 md:hidden {me.user.role === 'admin'
            ? 'grid-cols-3'
            : 'grid-cols-2'}"
        >
          <button
            type="button"
            aria-current={tab === 'dashboard' ? 'page' : undefined}
            onclick={() => void routerStore.navigate('dashboard')}
            style={navBtnStyle(tab === 'dashboard')}
            class="inline-flex min-h-[38px] items-center justify-center gap-1.5 rounded-lg px-2 py-2 text-xs font-medium transition"
          >
            <LayoutDashboard class="h-3.5 w-3.5 shrink-0" />
            <span>我的面板</span>
          </button>
          <button
            type="button"
            aria-current={tab === 'keys' ? 'page' : undefined}
            ontouchstart={() => ensureKeysPage(true)}
            onclick={() => void routerStore.navigate('keys')}
            style={navBtnStyle(tab === 'keys')}
            class="inline-flex min-h-[38px] items-center justify-center gap-1.5 rounded-lg px-2 py-2 text-xs font-medium transition"
          >
            <KeyRound class="h-3.5 w-3.5 shrink-0" />
            <span>密钥引导</span>
          </button>
          {#if me.user.role === 'admin'}
            <button
              type="button"
              aria-current={tab === 'admin' ? 'page' : undefined}
              ontouchstart={() => ensureAdminPage(true)}
              onclick={() => void routerStore.navigate('admin')}
              style={navBtnStyle(tab === 'admin')}
              class="inline-flex min-h-[38px] items-center justify-center gap-1.5 rounded-lg px-2 py-2 text-xs font-medium transition"
            >
              <Shield class="h-3.5 w-3.5 shrink-0" />
              <span>管理后台</span>
            </button>
          {/if}
        </nav>
      </div>
    </header>

    {#if sessionStore.sessionExpired}
      <div class="mx-auto max-w-6xl px-3 pt-4 sm:px-4">
        <div
          class="flex flex-col gap-3 rounded-xl p-3.5 sm:flex-row sm:items-center sm:justify-between"
          style="background-color: var(--warn-soft); border: 1px solid var(--warn-border)"
        >
          <div class="flex items-start gap-2.5 text-xs">
            <span class="inline-flex h-[1lh] shrink-0 items-center" aria-hidden="true">
              <AlertTriangle class="h-4 w-4" style="color: var(--warn)" />
            </span>
            <div class="min-w-0">
              <p class="font-semibold" style="color: var(--warn)">
                Cloudflare Access 登录会话已过期
              </p>
              <p class="mt-0.5" style="color: var(--text-secondary)">
                点击右侧按钮刷新页面，即可自动触发 Passkey 或邮箱验证码无缝恢复会话。
              </p>
            </div>
          </div>
          <button
            type="button"
            onclick={() => void sessionStore.reloadForReauth()}
            class="btn-primary inline-flex w-full shrink-0 items-center justify-center gap-1.5 px-3.5 py-2 text-xs sm:w-auto"
          >
            <RefreshCw class="h-3.5 w-3.5 shrink-0" />
            立即重新验证
          </button>
        </div>
      </div>
    {/if}

    <main class="mx-auto max-w-6xl px-3 py-4 sm:px-4 sm:py-6">
      {#if tab === 'dashboard'}
        <svelte:boundary
          onerror={(err) => {
            if (import.meta.env.DEV) console.error('[DashboardBoundary]', err)
          }}
        >
          <Dashboard
            {me}
            onPreloadKeys={() => {
              ensureKeysPage(true)
              preloadAgePQ()
            }}
          />
          {#snippet failed(err, reset)}
            {@render errorCard(err, reset)}
          {/snippet}
        </svelte:boundary>
      {:else if tab === 'keys'}
        {#if keysLoadError}
          {@render errorCard(keysLoadError, () => ensureKeysPage(false))}
        {:else if KeysPageComp}
          <svelte:boundary
            onerror={(err) => {
              if (import.meta.env.DEV) console.error('[KeysBoundary]', err)
            }}
          >
            <KeysPageComp {me} />
            {#snippet failed(err, reset)}
              {@render errorCard(err, reset)}
            {/snippet}
          </svelte:boundary>
        {:else}
          <div class="grid gap-6 lg:grid-cols-5">
            <div class="space-y-4 lg:col-span-3">
              <div class="skeleton h-48 w-full"></div>
              <div class="skeleton h-40 w-full"></div>
            </div>
            <div class="space-y-4 lg:col-span-2">
              <div class="skeleton h-64 w-full"></div>
            </div>
          </div>
        {/if}
      {:else if tab === 'admin' && isAdmin}
        {#if adminLoadError}
          {@render errorCard(adminLoadError, () => ensureAdminPage(false))}
        {:else if AdminPageComp}
          <svelte:boundary
            onerror={(err) => {
              if (import.meta.env.DEV) console.error('[AdminBoundary]', err)
            }}
          >
            <AdminPageComp currentUserId={me.user.id} />
            {#snippet failed(err, reset)}
              {@render errorCard(err, reset)}
            {/snippet}
          </svelte:boundary>
        {:else}
          <div class="space-y-4">
            <div class="skeleton h-10 w-64"></div>
            <div class="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5">
              <div class="skeleton col-span-2 h-24 sm:col-span-1"></div>
              <div class="skeleton h-24"></div>
              <div class="skeleton h-24"></div>
              <div class="skeleton h-24"></div>
              <div class="skeleton h-24"></div>
            </div>
            <div class="skeleton h-56 w-full"></div>
          </div>
        {/if}
      {:else if tab === 'not-found'}
        <div class="mx-auto max-w-lg py-10 sm:py-16">
          <div class="panel-card p-6 text-center sm:p-8">
            <div
              class="mx-auto flex h-12 w-12 items-center justify-center rounded-xl"
              style="background-color: var(--accent-soft); border: 1px solid var(--accent-border); color: var(--accent-text)"
            >
              <Compass class="h-6 w-6" />
            </div>
            <p
              class="mt-4 inline-flex items-center rounded-full px-2.5 py-1 text-[11px] font-semibold leading-[1.15] tabular-nums"
              style="background-color: var(--surface-subtle); border: 1px solid var(--border); color: var(--text-muted)"
            >
              404 · Not Found
            </p>
            <h2 class="mt-3 text-lg font-bold tracking-tight text-balance">页面不存在</h2>
            <p class="mt-2 text-xs leading-relaxed" style="color: var(--text-muted)">
              未找到路径
              <code class="panel-subtle wrap-anywhere px-1.5 py-0.5 text-[11px]">
                {routerStore.pathname}
              </code>
              ，请检查地址是否正确或返回面板首页。
            </p>
            <div class="mt-6 flex flex-col gap-2 sm:flex-row sm:justify-center">
              <button
                type="button"
                onclick={() => void routerStore.navigate('dashboard')}
                class="btn-primary inline-flex w-full items-center justify-center gap-1.5 px-4 py-2 text-xs sm:w-auto"
              >
                <LayoutDashboard class="h-3.5 w-3.5 shrink-0" />
                返回我的面板
              </button>
              <button
                type="button"
                onclick={() => window.history.back()}
                class="btn-secondary inline-flex w-full items-center justify-center gap-1.5 px-4 py-2 text-xs sm:w-auto"
              >
                <ArrowLeft class="h-3.5 w-3.5 shrink-0" />
                返回上一页
              </button>
            </div>
          </div>
        </div>
      {/if}
    </main>

    <ToastViewport />
    <ConfirmDialog />
  </div>
{/if}
