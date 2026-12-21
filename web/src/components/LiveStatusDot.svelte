<script lang="ts">
  import { untrack } from 'svelte'
  import { LIVE_STATUS_META, type LiveStatus } from '../utils/favicon'
  import { sessionStore } from '../stores/session.svelte'

  interface Props {
    status: LiveStatus
  }

  let { status }: Props = $props()

  let pulsing = $state(false)
  let pulseQueued = false
  let lastSeenPulse = untrack(() => sessionStore.pulseCount)

  const meta = $derived(LIVE_STATUS_META[status])

  $effect(() => {
    const count = sessionStore.pulseCount
    if (count === lastSeenPulse) return
    lastSeenPulse = count
    if (status !== 'live') return
    if (untrack(() => pulsing)) {
      pulseQueued = true
    } else {
      pulsing = true
    }
  })

  $effect(() => {
    if (status !== 'live') {
      pulseQueued = false
      pulsing = false
    }
  })

  function handleWaveIteration() {
    if (sessionStore.activeSyncs > 0 || pulseQueued) {
      pulseQueued = false
      return
    }
    pulsing = false
  }
</script>

<span
  aria-label={meta.label}
  class="absolute -right-0.5 -bottom-0.5 flex h-2.5 w-2.5 items-center justify-center"
>
  {#if status === 'connecting' || status === 'reconnecting'}
    <span
      class="absolute inline-flex h-full w-full motion-safe:animate-ping rounded-full opacity-65"
      style:background-color={meta.dotCssVar}
    ></span>
  {/if}
  {#if status === 'live' && pulsing}
    <span
      onanimationiteration={handleWaveIteration}
      class="sse-ping-wave absolute inline-flex h-full w-full rounded-full opacity-65"
      style:background-color={meta.dotCssVar}
    ></span>
  {/if}
  <span
    class="relative inline-flex h-2.5 w-2.5 rounded-full"
    style:background-color={meta.dotCssVar}
    style:box-shadow="0 0 0 2px var(--surface)"
  ></span>
</span>
