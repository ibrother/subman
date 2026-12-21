<script lang="ts">
  import AlertTriangle from '@lucide/svelte/icons/alert-triangle'
  import CheckCircle2 from '@lucide/svelte/icons/check-circle-2'
  import X from '@lucide/svelte/icons/x'
  import XCircle from '@lucide/svelte/icons/x-circle'
  import { toastStore, type ToastItem } from '../stores/toast.svelte'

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
    class="pointer-events-none fixed inset-x-3 top-[calc(env(safe-area-inset-top)+0.75rem)] z-50 flex flex-col items-center gap-2 sm:inset-x-auto sm:top-auto sm:right-5 sm:bottom-5 sm:items-end"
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
        class="{item.leaving ? 'toast-exit' : 'toast-enter'} pointer-events-auto flex w-full max-w-sm items-start gap-2.5 rounded-xl border px-3.5 py-3 text-xs backdrop-blur-md"
        style:background-color="color-mix(in srgb, var(--surface) 94%, transparent)"
        style:border-color={toneBorder}
        style:box-shadow="var(--shadow-toast)"
        style:color="var(--text)"
      >
        <span
          class="mt-0.5 flex h-5 w-5 shrink-0 items-center justify-center rounded-full"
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
        <p class="min-w-0 flex-1 leading-relaxed font-medium">{item.msg}</p>
        <button
          type="button"
          onclick={() => toastStore.dismiss(item.id)}
          aria-label="关闭提示"
          class="shrink-0 rounded-md p-0.5 transition-opacity hover:opacity-100"
          style="color: var(--text-muted); opacity: 0.7"
        >
          <X class="h-3.5 w-3.5" />
        </button>
      </div>
    {/each}
  </div>
{/if}
