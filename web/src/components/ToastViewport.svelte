<script lang="ts">
  import { untrack } from 'svelte'
  import type { Attachment } from 'svelte/attachments'
  import AlertTriangle from '@lucide/svelte/icons/alert-triangle'
  import CheckCircle2 from '@lucide/svelte/icons/check-circle-2'
  import X from '@lucide/svelte/icons/x'
  import XCircle from '@lucide/svelte/icons/x-circle'
  import { toastStore, type ToastItem } from '../stores/toast.svelte'

  let viewportEl = $state.raw<HTMLDivElement | null>(null)
  let lastPromotedId = 0
  const maxToastId = $derived(
    toastStore.items.reduce((max, item) => (item.id > max ? item.id : max), 0),
  )

  const toastPopover: Attachment<HTMLDivElement> = (el) => {
    viewportEl = el
    if (typeof el.showPopover === 'function') {
      try {
        el.showPopover()
        lastPromotedId = untrack(() => maxToastId)
      } catch {
        // Fallback gracefully to fixed z-50 stacking if Popover API is unavailable
      }
    }
    return () => {
      viewportEl = null
      lastPromotedId = 0
      if (typeof el.hidePopover === 'function') {
        try {
          if (el.matches(':popover-open')) {
            el.hidePopover()
          }
        } catch {
          // Ignore teardown errors
        }
      }
    }
  }

  // Re-promote to the top of the browser Top Layer only when a strictly newer toast arrives
  // (never when a shorter toast expires while an older toast remains visible).
  $effect(() => {
    const el = viewportEl
    const nextMax = maxToastId
    if (!el || nextMax <= lastPromotedId || typeof el.showPopover !== 'function') return
    lastPromotedId = nextMax
    try {
      if (el.matches(':popover-open')) {
        el.hidePopover()
      }
      el.showPopover()
    } catch {
      // Fallback gracefully to fixed z-50 stacking
    }
  })

  function toastTimer(item: ToastItem) {
    const leaving = Boolean(item.leaving)
    const durationMs = item.durationMs
    const id = item.id
    return (node: HTMLElement) => {
      if (leaving) return
      let remaining = durationMs
      let startedAt = Date.now()
      let timer: number | null = null

      const clear = () => {
        if (timer !== null) {
          window.clearTimeout(timer)
          timer = null
        }
      }
      const start = () => {
        clear()
        startedAt = Date.now()
        timer = window.setTimeout(() => {
          toastStore.dismiss(id)
        }, remaining)
      }
      const pause = () => {
        if (timer === null) return
        remaining = Math.max(800, remaining - (Date.now() - startedAt))
        clear()
      }

      node.addEventListener('mouseenter', pause)
      node.addEventListener('mouseleave', start)
      node.addEventListener('focusin', pause)
      node.addEventListener('focusout', start)
      start()

      return () => {
        clear()
        node.removeEventListener('mouseenter', pause)
        node.removeEventListener('mouseleave', start)
        node.removeEventListener('focusin', pause)
        node.removeEventListener('focusout', start)
      }
    }
  }
</script>

{#if toastStore.items.length > 0}
  <div
    {@attach toastPopover}
    popover="manual"
    class="subman-toast-popover pointer-events-none fixed inset-x-3 top-[calc(env(safe-area-inset-top)+0.75rem)] bottom-auto z-50 flex flex-col items-center gap-2 sm:inset-x-auto sm:top-auto sm:right-5 sm:bottom-5 sm:items-end"
    aria-label="通知提示"
  >
    {#each toastStore.items as item (item.id)}
      {const toneColor = $derived(
        item.tone === 'err' ? 'var(--danger)' : item.tone === 'warn' ? 'var(--warn)' : 'var(--ok)',
      )}
      {const toneBorder = $derived(
        item.tone === 'err'
          ? 'var(--danger-border)'
          : item.tone === 'warn'
            ? 'var(--warn-border)'
            : 'var(--ok-border)',
      )}
      {const toneBg = $derived(
        item.tone === 'err'
          ? 'var(--danger-soft)'
          : item.tone === 'warn'
            ? 'var(--warn-soft)'
            : 'var(--ok-soft)',
      )}
      <div
        {@attach toastTimer(item)}
        role={item.tone === 'err' ? 'alert' : 'status'}
        aria-live={item.tone === 'err' ? 'assertive' : 'polite'}
        class="{item.leaving ? 'toast-exit' : 'toast-enter'} pointer-events-auto flex w-full max-w-sm items-start gap-2.5 rounded-xl border px-3.5 py-3 text-xs leading-relaxed backdrop-blur-md"
        style:background-color="color-mix(in srgb, var(--surface) 94%, transparent)"
        style:border-color={toneBorder}
        style:box-shadow="var(--shadow-toast)"
        style:color="var(--text)"
      >
        <span class="inline-flex h-[1lh] shrink-0 items-center" aria-hidden="true">
          <span
            class="flex h-5 w-5 items-center justify-center rounded-full"
            style:background-color={toneBg}
            style:color={toneColor}
          >
            {#if item.tone === 'err'}
              <XCircle class="h-3.5 w-3.5" />
            {:else if item.tone === 'warn'}
              <AlertTriangle class="h-3.5 w-3.5" />
            {:else}
              <CheckCircle2 class="h-3.5 w-3.5" />
            {/if}
          </span>
        </span>
        <p class="min-w-0 flex-1 wrap-anywhere font-medium">{item.msg}</p>
        <button
          type="button"
          onclick={() => toastStore.dismiss(item.id)}
          aria-label="关闭提示"
          class="inline-flex h-[1lh] shrink-0 items-center rounded-md px-0.5 transition-opacity hover:opacity-100"
          style="color: var(--text-muted); opacity: 0.7"
        >
          <X class="h-3.5 w-3.5" />
        </button>
      </div>
    {/each}
  </div>
{/if}
