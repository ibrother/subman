<script lang="ts">
  import AlertTriangle from '@lucide/svelte/icons/alert-triangle'

  interface Props {
    serverId: number
    message: string
  }

  let { serverId, message }: Props = $props()

  let expanded = $derived.by<boolean>(() => {
    void message
    return false
  })
  let overflows = $state(false)
  let codeEl = $state<HTMLElement | null>(null)

  const codeId = $derived(`sv-error-${serverId}`)

  $effect(() => {
    void message
    const el = codeEl
    if (!el || expanded) return
    const checkOverflow = () => {
      overflows = el.scrollHeight > el.clientHeight + 1
    }
    checkOverflow()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(checkOverflow)
    ro.observe(el)
    return () => ro.disconnect()
  })
</script>

<div
  class="mt-2.5 flex items-start gap-1.5 rounded-md px-2.5 py-1.5 text-xs leading-[1.5]"
  style="background-color: var(--danger-soft); border: 1px solid var(--danger-border); color: var(--danger)"
>
  <span class="inline-flex h-[1lh] shrink-0 items-center" aria-hidden="true">
    <AlertTriangle class="h-3.5 w-3.5" />
  </span>
  <code
    bind:this={codeEl}
    id={codeId}
    class="min-w-0 flex-1 wrap-anywhere font-mono text-xs leading-[1.5] {expanded ? 'block' : 'line-clamp-2'}"
  >{message}</code>
  {#if overflows || expanded}
    <button
      type="button"
      aria-expanded={expanded}
      aria-controls={codeId}
      onclick={() => (expanded = !expanded)}
      class="inline-flex h-[1lh] shrink-0 items-center rounded px-1.5 font-medium underline-offset-2 hover:underline"
      style="color: var(--danger)"
    >
      <span class="text-[11px] leading-none">{expanded ? '收起' : '展开'}</span>
    </button>
  {/if}
</div>
