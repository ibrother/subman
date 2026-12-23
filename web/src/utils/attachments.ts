import { untrack } from 'svelte'
import type { Attachment } from 'svelte/attachments'
import { on } from 'svelte/events'

/**
 * Attaches native `<dialog>.showModal()` Top-Layer lifecycle to a conditionally mounted dialog:
 * - Saves & restores the previously focused element on unmount
 * - Locks body scroll while open (safe with nested modals via reference count)
 * - Intercepts native Escape (`cancel` event) so callers can animate exit or block close while saving
 */
let bodyLockCount = 0
let savedBodyOverflow = ''

export interface ModalDialogOptions {
  /** Called on Escape or genuine backdrop click (pointerdown + click both on backdrop). */
  onCancel: () => void
  /** Called if browser CloseWatcher force-closes `<dialog>` while still mounted. */
  onForceClose?: () => void
  /** Return false to block dismissal (e.g. while an async save is in flight). */
  canClose?: () => boolean
  /** Optional element to focus right after `dialog.showModal()` completes. */
  initialFocus?: () => HTMLElement | null
}

export function modalDialog(opts: ModalDialogOptions): Attachment<HTMLDialogElement> {
  return (dialog) => {
    const prevFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
    if (bodyLockCount === 0) {
      savedBodyOverflow = document.body.style.overflow
      document.body.style.overflow = 'hidden'
    }
    bodyLockCount += 1

    if (!dialog.open) {
      dialog.showModal()
    }
    untrack(() => opts.initialFocus?.())?.focus()

    let unmounting = false
    let pointerDownOnBackdrop = false

    const offPointerDown = on(dialog, 'pointerdown', (e) => {
      pointerDownOnBackdrop = e.target === dialog
    })

    const offClick = on(dialog, 'click', (e) => {
      const fromBackdrop = pointerDownOnBackdrop
      pointerDownOnBackdrop = false
      if (fromBackdrop && e.target === dialog && (opts.canClose?.() ?? true)) {
        opts.onCancel()
      }
    })

    const offCancel = on(dialog, 'cancel', (e) => {
      e.preventDefault()
      if (opts.canClose?.() ?? true) {
        opts.onCancel()
      }
    })

    const offClose = on(dialog, 'close', () => {
      if (unmounting) return
      if (opts.canClose && !opts.canClose()) {
        // Re-enter Top Layer if CloseWatcher force-closed during an uninterruptible save.
        if (dialog.isConnected && !dialog.open) {
          try {
            dialog.showModal()
          } catch {
            // Ignore if browser refuses re-open
          }
        }
        return
      }
      if (opts.onForceClose) {
        opts.onForceClose()
      } else {
        opts.onCancel()
      }
    })

    return () => {
      unmounting = true
      offPointerDown()
      offClick()
      offCancel()
      offClose()
      if (dialog.open) {
        dialog.close()
      }
      bodyLockCount = Math.max(0, bodyLockCount - 1)
      if (bodyLockCount === 0) {
        document.body.style.overflow = savedBodyOverflow
      }
      if (prevFocus?.isConnected) {
        prevFocus.focus()
      }
    }
  }
}

/**
 * Observes an element's rounded `clientWidth` via `ResizeObserver`, firing immediately on attach.
 */
export function observeWidth(onWidth: (width: number) => void): Attachment<HTMLElement> {
  return (el) => {
    const update = () => {
      const next = Math.round(el.clientWidth)
      if (next > 0) {
        onWidth(next)
      }
    }
    update()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(update)
    ro.observe(el)
    return () => ro.disconnect()
  }
}
