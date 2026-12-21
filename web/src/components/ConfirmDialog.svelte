<script lang="ts">
  import { on } from 'svelte/events'
  import AlertTriangle from '@lucide/svelte/icons/alert-triangle'
  import CheckCircle2 from '@lucide/svelte/icons/check-circle-2'
  import ShieldAlert from '@lucide/svelte/icons/shield-alert'
  import X from '@lucide/svelte/icons/x'
  import { confirmStore } from '../stores/confirm.svelte'

  const FOCUSABLE_SELECTOR =
    'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

  let panelEl = $state<HTMLDivElement | null>(null)
  let cancelBtnEl = $state<HTMLButtonElement | null>(null)
  let confirmBtnEl = $state<HTMLButtonElement | null>(null)

  const options = $derived(confirmStore.options)
  const leaving = $derived(confirmStore.leaving)
  const tone = $derived(options?.tone ?? 'warn')

  // Lock body scroll and restore focus cleanly on close.
  $effect(() => {
    if (!options) return
    const prevFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
    const prevOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    return () => {
      document.body.style.overflow = prevOverflow
      prevFocus?.focus?.()
    }
  })

  // Move initial focus on open (cancel for destructive/warn, confirm for accent).
  $effect(() => {
    if (!options || leaving) return
    const target = tone === 'accent' ? confirmBtnEl : cancelBtnEl
    target?.focus()
  })

  // Escape & Focus Trap listener.
  $effect(() => {
    if (!options || leaving) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        confirmStore.resolve(false)
        return
      }
      if (e.key === 'Tab' && panelEl) {
        const focusables = Array.from(panelEl.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR))
        if (focusables.length === 0) return
        const first = focusables[0]
        const last = focusables[focusables.length - 1]
        const active = document.activeElement
        if (e.shiftKey) {
          if (active === first || !panelEl.contains(active)) {
            e.preventDefault()
            last.focus()
          }
        } else if (active === last || !panelEl.contains(active)) {
          e.preventDefault()
          first.focus()
        }
      }
    }
    return on(window, 'keydown', onKeyDown)
  })

  const iconBg = $derived(
    tone === 'danger' ? 'var(--danger-soft)' : tone === 'warn' ? 'var(--warn-soft)' : 'var(--accent-soft)',
  )
  const iconBorder = $derived(
    tone === 'danger' ? 'var(--danger-border)' : tone === 'warn' ? 'var(--warn-border)' : 'var(--accent-border)',
  )
  const iconColor = $derived(
    tone === 'danger' ? 'var(--danger)' : tone === 'warn' ? 'var(--warn)' : 'var(--accent-text)',
  )
  const confirmBg = $derived(
    tone === 'danger' ? 'var(--danger)' : tone === 'warn' ? 'var(--warn)' : 'var(--accent)',
  )
  const confirmFg = $derived(tone === 'accent' ? 'var(--accent-fg)' : '#ffffff')
</script>

{#if options}
  <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
  <div
    class="{leaving ? 'confirm-backdrop-exit' : 'confirm-backdrop-enter'} fixed inset-0 z-50 flex items-end justify-center p-3 backdrop-blur-[2px] sm:items-center sm:p-4"
    style="background-color: var(--backdrop)"
    onclick={(e) => {
      if (e.target === e.currentTarget && !leaving) confirmStore.resolve(false)
    }}
  >
    <div
      bind:this={panelEl}
      role="alertdialog"
      aria-modal="true"
      aria-labelledby="subman-confirm-title"
      aria-describedby={options.description ? 'subman-confirm-desc' : undefined}
      tabindex="-1"
      class="{leaving ? 'confirm-panel-exit' : 'confirm-panel-enter'} panel-card w-full max-w-md overflow-hidden"
      style="box-shadow: var(--shadow-toast)"
    >
      <div class="p-4 sm:p-5">
        <div class="flex items-start gap-3">
          <span
            class="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-xl"
            style:background-color={iconBg}
            style:border="1px solid {iconBorder}"
            style:color={iconColor}
          >
            {#if tone === 'danger'}
              <ShieldAlert class="h-4 w-4" />
            {:else if tone === 'warn'}
              <AlertTriangle class="h-4 w-4" />
            {:else}
              <CheckCircle2 class="h-4 w-4" />
            {/if}
          </span>

          <div class="min-w-0 flex-1">
            <div class="flex items-start justify-between gap-2">
              <h3 id="subman-confirm-title" class="text-sm font-semibold leading-snug">
                {options.title}
              </h3>
              <button
                type="button"
                disabled={leaving}
                onclick={() => confirmStore.resolve(false)}
                aria-label="关闭弹窗"
                class="-mt-1 -mr-1 shrink-0 rounded-lg p-1 transition hover:opacity-100"
                style="color: var(--text-muted); opacity: 0.75"
              >
                <X class="h-4 w-4" />
              </button>
            </div>

            {#if options.description}
              <p
                id="subman-confirm-desc"
                class="mt-1.5 text-xs leading-relaxed"
                style="color: var(--text-secondary)"
              >
                {options.description}
              </p>
            {/if}

            {#if options.details && options.details.length > 0}
              <ul
                class="mt-3 space-y-1.5 rounded-lg px-3 py-2.5 text-[11px] leading-relaxed"
                style:background-color={iconBg}
                style:border="1px solid {iconBorder}"
                style="color: var(--text-secondary)"
              >
                {#each options.details as line}
                  <li class="flex items-start gap-2">
                    <span
                      class="mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full"
                      style:background-color={iconColor}
                    ></span>
                    <span>{line}</span>
                  </li>
                {/each}
              </ul>
            {/if}
          </div>
        </div>
      </div>

      <div
        class="flex flex-col-reverse gap-2 border-t px-4 py-3 sm:flex-row sm:justify-end sm:px-5"
        style="border-color: var(--border); background-color: var(--surface-subtle)"
      >
        <button
          bind:this={cancelBtnEl}
          type="button"
          disabled={leaving}
          onclick={() => confirmStore.resolve(false)}
          class="btn-secondary w-full px-3.5 py-2 text-xs sm:w-auto sm:py-1.5"
        >
          {options.cancelLabel ?? '取消'}
        </button>
        <button
          bind:this={confirmBtnEl}
          type="button"
          disabled={leaving}
          onclick={() => confirmStore.resolve(true)}
          style:background-color={confirmBg}
          style:color={confirmFg}
          style:border="1px solid transparent"
          class="w-full rounded-lg px-4 py-2 text-xs font-semibold transition hover:opacity-90 sm:w-auto sm:py-1.5"
        >
          {options.confirmLabel ?? '确认执行'}
        </button>
      </div>
    </div>
  </div>
{/if}
