import { on } from 'svelte/events'
import { MediaQuery } from 'svelte/reactivity'

export type ThemePreference = 'system' | 'light' | 'dark'
export type ResolvedTheme = 'light' | 'dark'

const STORAGE_KEY = 'subman-theme'
const LIGHT_BG = '#f6f8f7'
const DARK_BG = '#09090b'

function parsePreference(raw: string | null): ThemePreference {
  if (raw === 'light' || raw === 'dark') return raw
  return 'system'
}

function readInitialPreference(): ThemePreference {
  if (typeof document !== 'undefined') {
    const attr = document.documentElement.getAttribute('data-theme')
    if (attr === 'light' || attr === 'dark') return attr
  }
  try {
    return parsePreference(localStorage.getItem(STORAGE_KEY))
  } catch {
    return 'system'
  }
}

class ThemeStore {
  private systemDark = new MediaQuery('(prefers-color-scheme: dark)', false)
  preference = $state<ThemePreference>(readInitialPreference())

  resolved = $derived<ResolvedTheme>(
    this.preference === 'system'
      ? this.systemDark.current
        ? 'dark'
        : 'light'
      : this.preference,
  )

  syncDOM() {
    if (typeof document === 'undefined') return
    const pref = this.preference
    const root = document.documentElement

    if (pref === 'system') {
      root.removeAttribute('data-theme')
    } else {
      root.setAttribute('data-theme', pref)
    }

    const csMeta = document.querySelector('meta[name="color-scheme"]')
    if (csMeta) {
      csMeta.setAttribute('content', pref === 'system' ? 'light dark' : `${pref} only`)
    }

    const lightMeta = document.querySelector('meta[name="theme-color"][data-scheme="light"]')
    const darkMeta = document.querySelector('meta[name="theme-color"][data-scheme="dark"]')
    if (pref === 'system') {
      lightMeta?.setAttribute('content', LIGHT_BG)
      darkMeta?.setAttribute('content', DARK_BG)
    } else {
      const forced = pref === 'dark' ? DARK_BG : LIGHT_BG
      lightMeta?.setAttribute('content', forced)
      darkMeta?.setAttribute('content', forced)
    }
  }

  init(): () => void {
    this.syncDOM()
    if (typeof window === 'undefined') return () => {}
    return on(window, 'storage', (e) => {
      if (e.key !== STORAGE_KEY && e.key !== null) return
      this.preference = parsePreference(e.newValue)
      this.syncDOM()
    })
  }

  setPreference(next: ThemePreference) {
    this.preference = next
    this.syncDOM()
    try {
      if (next === 'system') {
        localStorage.removeItem(STORAGE_KEY)
      } else {
        localStorage.setItem(STORAGE_KEY, next)
      }
    } catch {
      // Ignore storage failures
    }
  }

  // Deterministic 3-state cycle: system (auto) -> light -> dark -> system
  toggle = () => {
    const next: ThemePreference =
      this.preference === 'system'
        ? 'light'
        : this.preference === 'light'
          ? 'dark'
          : 'system'
    this.setPreference(next)
  }
}

export const themeStore = new ThemeStore()
