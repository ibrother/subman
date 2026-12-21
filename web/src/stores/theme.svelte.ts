export type Theme = 'light' | 'dark'

function detectInitialTheme(): Theme {
  if (typeof document !== 'undefined' && document.documentElement.classList.contains('dark')) {
    return 'dark'
  }
  return 'light'
}

class ThemeStore {
  current = $state<Theme>(detectInitialTheme())

  syncDOM() {
    if (typeof document === 'undefined') return
    document.documentElement.classList.toggle('dark', this.current === 'dark')
    const meta = document.querySelector('meta[name="theme-color"]')
    if (meta) {
      meta.setAttribute('content', this.current === 'dark' ? '#09090b' : '#f6f8f7')
    }
  }

  toggle = () => {
    const next: Theme = this.current === 'dark' ? 'light' : 'dark'
    this.current = next
    this.syncDOM()
    try {
      localStorage.setItem('subman-theme', next)
    } catch {
      // Ignore storage failures
    }
  }
}

export const themeStore = new ThemeStore()
