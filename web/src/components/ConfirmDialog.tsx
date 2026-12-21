import { useEffect, useRef } from 'react'
import { AlertTriangle, CheckCircle2, ShieldAlert, X } from 'lucide-react'

type ConfirmTone = 'danger' | 'warn' | 'accent'

export interface ConfirmOptions {
  title: string
  description?: string
  details?: string[]
  confirmLabel?: string
  cancelLabel?: string
  tone?: ConfirmTone
}

export type ConfirmFn = (options: ConfirmOptions) => Promise<boolean>

interface Props {
  options: ConfirmOptions | null
  leaving: boolean
  onResolve: (confirmed: boolean) => void
}

const FOCUSABLE_SELECTOR =
  'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

export function ConfirmDialog({ options, leaving, onResolve }: Props) {
  const panelRef = useRef<HTMLDivElement | null>(null)
  const cancelBtnRef = useRef<HTMLButtonElement | null>(null)
  const confirmBtnRef = useRef<HTMLButtonElement | null>(null)
  const prevFocusRef = useRef<HTMLElement | null>(null)

  useEffect(() => {
    if (!options) return
    prevFocusRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
    const prevOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    return () => {
      document.body.style.overflow = prevOverflow
      prevFocusRef.current?.focus?.()
      prevFocusRef.current = null
    }
  }, [options])

  useEffect(() => {
    if (!options || leaving) return
    const tone = options.tone ?? 'warn'
    // Focus cancel by default for destructive actions to prevent accidental Enter confirmation.
    const target = tone === 'accent' ? confirmBtnRef.current : cancelBtnRef.current
    target?.focus()

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        onResolve(false)
        return
      }
      if (e.key === 'Tab' && panelRef.current) {
        const focusables = Array.from(panelRef.current.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR))
        if (focusables.length === 0) return
        const first = focusables[0]
        const last = focusables[focusables.length - 1]
        const active = document.activeElement
        if (e.shiftKey) {
          if (active === first || !panelRef.current.contains(active)) {
            e.preventDefault()
            last.focus()
          }
        } else if (active === last || !panelRef.current.contains(active)) {
          e.preventDefault()
          first.focus()
        }
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [options, leaving, onResolve])

  if (!options) return null

  const tone: ConfirmTone = options.tone ?? 'warn'
  const palette =
    tone === 'danger'
      ? {
          iconBg: 'var(--danger-soft)',
          iconBorder: 'var(--danger-border)',
          iconColor: 'var(--danger)',
          detailBg: 'var(--danger-soft)',
          detailBorder: 'var(--danger-border)',
          confirmStyle: {
            backgroundColor: 'var(--danger)',
            color: '#ffffff',
            border: '1px solid transparent',
          },
          Icon: ShieldAlert,
        }
      : tone === 'warn'
        ? {
            iconBg: 'var(--warn-soft)',
            iconBorder: 'var(--warn-border)',
            iconColor: 'var(--warn)',
            detailBg: 'var(--warn-soft)',
            detailBorder: 'var(--warn-border)',
            confirmStyle: {
              backgroundColor: 'var(--warn)',
              color: '#ffffff',
              border: '1px solid transparent',
            },
            Icon: AlertTriangle,
          }
        : {
            iconBg: 'var(--accent-soft)',
            iconBorder: 'var(--accent-border)',
            iconColor: 'var(--accent-text)',
            detailBg: 'var(--accent-soft)',
            detailBorder: 'var(--accent-border)',
            confirmStyle: {
              backgroundColor: 'var(--accent)',
              color: 'var(--accent-fg)',
              border: '1px solid transparent',
            },
            Icon: CheckCircle2,
          }

  const Icon = palette.Icon

  return (
    <div
      className={`${leaving ? 'confirm-backdrop-exit' : 'confirm-backdrop-enter'} fixed inset-0 z-50 flex items-end justify-center p-3 backdrop-blur-[2px] sm:items-center sm:p-4`}
      style={{ backgroundColor: 'var(--backdrop)' }}
      onClick={() => onResolve(false)}
      role="presentation"
    >
      <div
        ref={panelRef}
        role="alertdialog"
        aria-modal="true"
        aria-labelledby="subman-confirm-title"
        aria-describedby={options.description ? 'subman-confirm-desc' : undefined}
        className={`${leaving ? 'confirm-panel-exit' : 'confirm-panel-enter'} panel-card w-full max-w-md overflow-hidden`}
        style={{ boxShadow: 'var(--shadow-toast)' }}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="p-4 sm:p-5">
          <div className="flex items-start gap-3">
            <span
              className="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-xl"
              style={{
                backgroundColor: palette.iconBg,
                border: `1px solid ${palette.iconBorder}`,
                color: palette.iconColor,
              }}
            >
              <Icon className="h-4 w-4" />
            </span>

            <div className="min-w-0 flex-1">
              <div className="flex items-start justify-between gap-2">
                <h3 id="subman-confirm-title" className="text-sm font-semibold leading-snug">
                  {options.title}
                </h3>
                <button
                  type="button"
                  onClick={() => onResolve(false)}
                  aria-label="关闭弹窗"
                  className="-mt-1 -mr-1 shrink-0 rounded-lg p-1 transition hover:opacity-100"
                  style={{ color: 'var(--text-muted)', opacity: 0.75 }}
                >
                  <X className="h-4 w-4" />
                </button>
              </div>

              {options.description && (
                <p
                  id="subman-confirm-desc"
                  className="mt-1.5 text-xs leading-relaxed"
                  style={{ color: 'var(--text-secondary)' }}
                >
                  {options.description}
                </p>
              )}

              {options.details && options.details.length > 0 && (
                <ul
                  className="mt-3 space-y-1.5 rounded-lg px-3 py-2.5 text-[11px] leading-relaxed"
                  style={{
                    backgroundColor: palette.detailBg,
                    border: `1px solid ${palette.detailBorder}`,
                    color: 'var(--text-secondary)',
                  }}
                >
                  {options.details.map((line, idx) => (
                    <li key={idx} className="flex items-start gap-2">
                      <span
                        className="mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full"
                        style={{ backgroundColor: palette.iconColor }}
                      />
                      <span>{line}</span>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          </div>
        </div>

        <div
          className="flex flex-col-reverse gap-2 border-t px-4 py-3 sm:flex-row sm:justify-end sm:px-5"
          style={{ borderColor: 'var(--border)', backgroundColor: 'var(--surface-subtle)' }}
        >
          <button
            ref={cancelBtnRef}
            type="button"
            disabled={leaving}
            onClick={() => onResolve(false)}
            className="btn-secondary w-full px-3.5 py-2 text-xs sm:w-auto sm:py-1.5"
          >
            {options.cancelLabel ?? '取消'}
          </button>
          <button
            ref={confirmBtnRef}
            type="button"
            disabled={leaving}
            onClick={() => onResolve(true)}
            style={palette.confirmStyle}
            className="w-full rounded-lg px-4 py-2 text-xs font-semibold transition hover:opacity-90 sm:w-auto sm:py-1.5"
          >
            {options.confirmLabel ?? '确认执行'}
          </button>
        </div>
      </div>
    </div>
  )
}
