<script lang="ts">
  import AlertTriangle from '@lucide/svelte/icons/alert-triangle'
  import Check from '@lucide/svelte/icons/check'
  import Copy from '@lucide/svelte/icons/copy'

  interface Props {
    text: string
    label?: string
    class?: string
    onCopied?: () => void
  }

  let { text, label = '复制', class: className = '', onCopied }: Props = $props()

  let status = $state<'idle' | 'copied' | 'failed'>('idle')
  let copySeq = $state(0)

  $effect(() => {
    if (status === 'idle') return
    void copySeq
    const delayMs = status === 'copied' ? 1800 : 2200
    const timer = window.setTimeout(() => {
      status = 'idle'
    }, delayMs)
    return () => window.clearTimeout(timer)
  })

  async function handleCopy() {
    try {
      await navigator.clipboard.writeText(text)
      status = 'copied'
      copySeq += 1
      onCopied?.()
    } catch {
      status = 'failed'
      copySeq += 1
    }
  }
</script>

<button
  type="button"
  onclick={handleCopy}
  class="btn-secondary inline-flex items-center gap-1.5 px-3 py-1.5 text-xs {className}"
  style:color={status === 'failed' ? 'var(--danger)' : undefined}
  style:border-color={status === 'failed' ? 'var(--danger-border)' : undefined}
>
  {#if status === 'copied'}
    <Check class="h-3.5 w-3.5" style="color: var(--ok)" />
    已复制
  {:else if status === 'failed'}
    <AlertTriangle class="h-3.5 w-3.5" style="color: var(--danger)" />
    复制失败
  {:else}
    <Copy class="h-3.5 w-3.5" />
    {label}
  {/if}
</button>
