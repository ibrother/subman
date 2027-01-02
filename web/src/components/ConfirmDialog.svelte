<script lang="ts">
  import AlertTriangle from '@lucide/svelte/icons/alert-triangle'
  import CheckCircle2 from '@lucide/svelte/icons/check-circle-2'
  import ShieldAlert from '@lucide/svelte/icons/shield-alert'
  import X from '@lucide/svelte/icons/x'
  import { confirmStore } from '../stores/confirm.svelte'
  import { modalDialog } from '../utils/attachments'

  let cancelBtnEl = $state.raw<HTMLButtonElement | null>(null)
  let confirmBtnEl = $state.raw<HTMLButtonElement | null>(null)

  const options = $derived(confirmStore.options)
  const leaving = $derived(confirmStore.leaving)
  const tone = $derived(options?.tone ?? 'warn')

  function handleCancel() {
    if (!leaving) confirmStore.resolve(false)
  }

  const dialogAttachment = modalDialog({
    onCancel: handleCancel,
    onForceClose: () => confirmStore.forceClose(),
    initialFocus: () => (tone === 'accent' ? confirmBtnEl : cancelBtnEl),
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
  const confirmFg = $derived(
    tone === 'danger' ? 'var(--danger-fg)' : tone === 'warn' ? 'var(--warn-fg)' : 'var(--accent-fg)',
  )
</script>

{#if options}
  {#key options}
    <dialog
      {@attach dialogAttachment}
      role="alertdialog"
      aria-labelledby="subman-confirm-title"
      aria-describedby={options.description ? 'subman-confirm-desc' : undefined}
      class="subman-dialog {leaving ? 'confirm-backdrop-exit' : 'confirm-backdrop-enter'} items-end justify-center p-3 backdrop-blur-[2px] sm:items-center sm:p-4"
      style="background-color: var(--backdrop)"
    >
    <div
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
              <h3 id="subman-confirm-title" class="min-w-0 wrap-anywhere text-sm font-semibold leading-snug">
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
                class="mt-1.5 min-w-0 wrap-anywhere text-xs leading-relaxed"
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
                    <span class="inline-flex h-[1lh] shrink-0 items-center" aria-hidden="true">
                      <span class="h-1.5 w-1.5 rounded-full" style:background-color={iconColor}></span>
                    </span>
                    <span class="min-w-0 wrap-anywhere">{line}</span>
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
    </dialog>
  {/key}
{/if}
