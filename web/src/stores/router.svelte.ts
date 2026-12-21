import { confirmStore } from './confirm.svelte'

export type Tab = 'dashboard' | 'keys' | 'admin' | 'not-found'
export type AdminSubTab = 'users' | 'nodes' | 'servers'

export function parseRoute(): { tab: Tab; adminSubTab: AdminSubTab } {
  if (typeof window === 'undefined') {
    return { tab: 'dashboard', adminSubTab: 'users' }
  }
  const pathname = window.location.pathname.replace(/\/+$/, '') || '/'
  if (pathname === '/') return { tab: 'dashboard', adminSubTab: 'users' }
  if (pathname === '/keys') return { tab: 'keys', adminSubTab: 'users' }
  if (pathname === '/admin' || pathname === '/admin/users') {
    return { tab: 'admin', adminSubTab: 'users' }
  }
  if (pathname === '/admin/nodes') return { tab: 'admin', adminSubTab: 'nodes' }
  if (pathname === '/admin/servers') return { tab: 'admin', adminSubTab: 'servers' }
  return { tab: 'not-found', adminSubTab: 'users' }
}

export function buildRoute(tab: Exclude<Tab, 'not-found'>, adminSubTab: AdminSubTab): string {
  if (tab === 'keys') return '/keys'
  if (tab === 'admin') return adminSubTab === 'users' ? '/admin' : `/admin/${adminSubTab}`
  return '/'
}

export const loadKeysPageModule = () => import('../pages/KeysPage.svelte')
export const loadAdminPageModule = () => import('../pages/AdminPage.svelte')

class RouterStore {
  tab = $state<Tab>('dashboard')
  adminSubTab = $state<AdminSubTab>('users')
  pathname = $state<string>(typeof window !== 'undefined' ? window.location.pathname : '/')
  unsavedSecret = $state(false)

  constructor() {
    const initial = parseRoute()
    this.tab = initial.tab
    this.adminSubTab = initial.adminSubTab
    this.pathname = typeof window !== 'undefined' ? window.location.pathname : '/'
  }

  navigate = async (nextTab: Exclude<Tab, 'not-found'>) => {
    if (this.tab === 'keys' && nextTab !== 'keys' && this.unsavedSecret) {
      const ok = await confirmStore.ask({
        title: '本地生成的后量子私钥尚未保存，确认离开当前页面？',
        description: '离开「密钥与引导」页后，页面内存中未备份的私钥将被立即清除且无法找回。',
        details: ['建议点击取消，先复制私钥或下载 .key.txt 备份后再切换页面'],
        confirmLabel: '确认离开并丢弃私钥',
        tone: 'danger',
      })
      if (!ok) return
      this.unsavedSecret = false
    }
    this.tab = nextTab
    const nextPath = buildRoute(nextTab, this.adminSubTab)
    this.pathname = nextPath
    if (typeof window !== 'undefined' && (window.location.pathname !== nextPath || window.location.hash !== '')) {
      window.history.pushState(null, '', nextPath)
    }
  }

  setAdminSubTab = (nextSub: AdminSubTab) => {
    this.adminSubTab = nextSub
    const nextPath = buildRoute('admin', nextSub)
    this.pathname = nextPath
    if (typeof window !== 'undefined' && (window.location.pathname !== nextPath || window.location.hash !== '')) {
      window.history.pushState(null, '', nextPath)
    }
  }

  init(): () => void {
    const onPopState = () => {
      const targetPath = window.location.pathname
      const parsed = parseRoute()
      if (this.tab === 'keys' && parsed.tab !== 'keys' && this.unsavedSecret) {
        // Restore /keys URL while confirming so accidental back navigation never loses an unsaved secret key.
        window.history.pushState(null, '', '/keys')
        void confirmStore
          .ask({
            title: '本地生成的后量子私钥尚未保存，确认离开当前页面？',
            description: '离开「密钥与引导」页后，页面内存中未备份的私钥将被立即清除且无法找回。',
            details: ['建议点击取消，先复制私钥或下载 .key.txt 备份后再离开'],
            confirmLabel: '确认离开并丢弃私钥',
            tone: 'danger',
          })
          .then((ok) => {
            if (!ok) return
            this.unsavedSecret = false
            this.tab = parsed.tab
            this.adminSubTab = parsed.adminSubTab
            if (parsed.tab !== 'not-found') {
              const nextPath = buildRoute(parsed.tab, parsed.adminSubTab)
              this.pathname = nextPath
              window.history.replaceState(null, '', nextPath)
            } else {
              this.pathname = targetPath
              window.history.replaceState(null, '', targetPath)
            }
          })
        return
      }
      this.tab = parsed.tab
      this.adminSubTab = parsed.adminSubTab
      this.pathname = targetPath
    }
    window.addEventListener('popstate', onPopState)
    return () => window.removeEventListener('popstate', onPopState)
  }
}

export const routerStore = new RouterStore()
