import { useEffect, useRef } from 'react'

export type LiveStatus = 'live' | 'connecting' | 'reconnecting' | 'disconnected' | 'paused'

export const LIVE_STATUS_META: Record<
  LiveStatus,
  { label: string; tip: string; dotHex: string; dotCssVar: string }
> = {
  live: {
    label: 'SSE 实时',
    tip: '实时连接正常（SSE 已连接）',
    dotHex: '#10b981',
    dotCssVar: 'var(--ok)',
  },
  connecting: {
    label: '连接中…',
    tip: '正在建立 SSE 实时连接…',
    dotHex: '#f59e0b',
    dotCssVar: 'var(--warn)',
  },
  reconnecting: {
    label: '重连中…',
    tip: 'SSE 连接波动，正在自动重连…',
    dotHex: '#f59e0b',
    dotCssVar: 'var(--warn)',
  },
  disconnected: {
    label: '已断开',
    tip: 'SSE 实时连接已断开或网络离线，恢复后将自动重连',
    dotHex: '#f43f5e',
    dotCssVar: 'var(--danger)',
  },
  paused: {
    label: '已暂停',
    tip: '页面在后台或已关闭实时推送，SSE 已主动暂停省资源',
    dotHex: '#71717a',
    dotCssVar: 'var(--text-muted)',
  },
}

const BASE_TITLE = 'subman · 后量子加密节点管理'
const CONNECTING_DEBOUNCE_MS = 300

function buildStatusFaviconSVG(dotHex: string): string {
  return [
    '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="64" height="64">',
    '<rect x="2" y="2" width="60" height="60" rx="15" fill="#0d2922" stroke="#10b981" stroke-opacity="0.45" stroke-width="2.5"/>',
    '<path d="M32 13L17 19.5V31.5C17 41.2 23.4 49.4 32 52C40.6 49.4 47 41.2 47 31.5V19.5L32 13Z" fill="none" stroke="#34d399" stroke-width="3.6" stroke-linecap="round" stroke-linejoin="round"/>',
    '<path d="M25.5 32.5L30 37L39 27.5" fill="none" stroke="#34d399" stroke-width="3.6" stroke-linecap="round" stroke-linejoin="round"/>',
    `<circle cx="50" cy="50" r="13" fill="${dotHex}" stroke="#09090b" stroke-width="4.5"/>`,
    '</svg>',
  ].join('')
}

function setDocumentFavicon(href: string, type: string) {
  let link = document.querySelector<HTMLLinkElement>('link[rel="icon"]')
  if (!link) {
    link = document.createElement('link')
    link.rel = 'icon'
    document.head.appendChild(link)
  }
  link.type = type
  link.href = href
}

const pngDataURLCache = new Map<string, string>()
let faviconRequestSeq = 0

function applyFaviconStatus(status: LiveStatus) {
  if (typeof document === 'undefined') return
  const seq = ++faviconRequestSeq
  const dotHex = LIVE_STATUS_META[status].dotHex
  document.title = status === 'disconnected' ? `[已断开] ${BASE_TITLE}` : BASE_TITLE

  const cachedPng = pngDataURLCache.get(dotHex)
  if (cachedPng) {
    setDocumentFavicon(cachedPng, 'image/png')
    return
  }

  const svg = buildStatusFaviconSVG(dotHex)
  const svgUri = `data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`

  // Render to 64x64 PNG data URL so Safari and all Chromium/Gecko browsers repaint immediately.
  if (typeof Image === 'undefined' || typeof document.createElement !== 'function') {
    setDocumentFavicon(svgUri, 'image/svg+xml')
    return
  }

  const img = new Image()
  img.onload = () => {
    try {
      const canvas = document.createElement('canvas')
      canvas.width = 64
      canvas.height = 64
      const ctx = canvas.getContext('2d')
      if (!ctx) {
        if (seq === faviconRequestSeq) {
          setDocumentFavicon(svgUri, 'image/svg+xml')
        }
        return
      }
      ctx.clearRect(0, 0, 64, 64)
      ctx.drawImage(img, 0, 0, 64, 64)
      const pngUri = canvas.toDataURL('image/png')
      pngDataURLCache.set(dotHex, pngUri)
      if (seq === faviconRequestSeq) {
        setDocumentFavicon(pngUri, 'image/png')
      }
    } catch {
      if (seq === faviconRequestSeq) {
        setDocumentFavicon(svgUri, 'image/svg+xml')
      }
    }
  }
  img.onerror = () => {
    if (seq === faviconRequestSeq) {
      setDocumentFavicon(svgUri, 'image/svg+xml')
    }
  }
  img.src = svgUri
}

/**
 * Syncs browser tab favicon (brand shield + bottom-right status dot) and title with live SSE state.
 * Debounces initial 'connecting' by 300ms so fast <100ms handshakes go straight to green without flashing yellow.
 */
export function useLiveFavicon(status: LiveStatus) {
  const timerRef = useRef<number | null>(null)
  const appliedRef = useRef<LiveStatus | null>(null)

  useEffect(() => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current)
      timerRef.current = null
    }

    if (status === 'connecting') {
      timerRef.current = window.setTimeout(() => {
        timerRef.current = null
        appliedRef.current = 'connecting'
        applyFaviconStatus('connecting')
      }, CONNECTING_DEBOUNCE_MS)
      return () => {
        if (timerRef.current !== null) {
          window.clearTimeout(timerRef.current)
          timerRef.current = null
        }
      }
    }

    if (appliedRef.current !== status) {
      appliedRef.current = status
      applyFaviconStatus(status)
    }
  }, [status])

  useEffect(() => {
    return () => {
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current)
      }
    }
  }, [])
}
