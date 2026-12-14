import { useEffect, useRef } from 'react'
import { AlertTriangle, CheckCircle2, X, XCircle } from 'lucide-react'

export type ToastTone = 'ok' | 'warn' | 'err'

export interface ToastItem {
  id: number
  msg: string
  tone: ToastTone
  durationMs: number
  leaving?: boolean
}

interface ToastRowProps {
  item: ToastItem
  onDismiss: (id: number) => void
}

function ToastRow({ item, onDismiss }: ToastRowProps) {
  const remainingRef = useRef(item.durationMs)
  const startedAtRef = useRef(Date.now())
  const timerRef = useRef<number | null>(null)

  const clearTimer = () => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current)
      timerRef.current = null
    }
  }

  const startTimer = () => {
    if (item.leaving) return
    clearTimer()
    startedAtRef.current = Date.now()
    timerRef.current = window.setTimeout(() => {
      onDismiss(item.id)
    }, remainingRef.current)
  }

  const pauseTimer = () => {
    if (timerRef.current === null) return
    const elapsed = Date.now() - startedAtRef.current
    remainingRef.current = Math.max(800, remainingRef.current - elapsed)
    clearTimer()
  }

  useEffect(() => {
    remainingRef.current = item.durationMs
    startTimer()
    return clearTimer
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [item.id, item.durationMs])

  useEffect(() => {
    if (item.leaving) clearTimer()
  }, [item.leaving])

  const toneStyle =
    item.tone === 'err'
      ? { color: 'var(--danger)', borderColor: 'var(--danger-border)', iconBg: 'var(--danger-soft)' }
      : item.tone === 'warn'
        ? { color: 'var(--warn)', borderColor: 'var(--warn-border)', iconBg: 'var(--warn-soft)' }
        : { color: 'var(--ok)', borderColor: 'var(--ok-border)', iconBg: 'var(--ok-soft)' }

  const Icon = item.tone === 'err' ? XCircle : item.tone === 'warn' ? AlertTriangle : CheckCircle2

  return (
    <div
      role={item.tone === 'err' ? 'alert' : 'status'}
      aria-live={item.tone === 'err' ? 'assertive' : 'polite'}
      onMouseEnter={pauseTimer}
      onMouseLeave={startTimer}
      onFocus={pauseTimer}
      onBlur={startTimer}
      className={`${item.leaving ? 'toast-exit' : 'toast-enter'} pointer-events-auto flex w-full max-w-sm items-start gap-2.5 rounded-xl border px-3.5 py-3 text-xs backdrop-blur-md`}
      style={{
        backgroundColor: 'color-mix(in srgb, var(--surface) 94%, transparent)',
        borderColor: toneStyle.borderColor,
        boxShadow: 'var(--shadow-toast)',
        color: 'var(--text)',
      }}
    >
      <span
        className="mt-0.5 flex h-5 w-5 shrink-0 items-center justify-center rounded-full"
        style={{ backgroundColor: toneStyle.iconBg, color: toneStyle.color }}
      >
        <Icon className="h-3.5 w-3.5" />
      </span>
      <p className="min-w-0 flex-1 leading-relaxed font-medium">{item.msg}</p>
      <button
        type="button"
        onClick={() => onDismiss(item.id)}
        aria-label="关闭提示"
        className="shrink-0 rounded-md p-0.5 transition-opacity hover:opacity-100"
        style={{ color: 'var(--text-muted)', opacity: 0.7 }}
      >
        <X className="h-3.5 w-3.5" />
      </button>
    </div>
  )
}

interface ViewportProps {
  toasts: ToastItem[]
  onDismiss: (id: number) => void
}

export function ToastViewport({ toasts, onDismiss }: ViewportProps) {
  if (toasts.length === 0) return null

  return (
    <div
      className="pointer-events-none fixed inset-x-3 top-[calc(env(safe-area-inset-top)+0.75rem)] z-50 flex flex-col items-center gap-2 sm:inset-x-auto sm:top-auto sm:right-5 sm:bottom-5 sm:items-end"
      aria-label="通知提示"
    >
      {toasts.map((t) => (
        <ToastRow key={t.id} item={t} onDismiss={onDismiss} />
      ))}
    </div>
  )
}
