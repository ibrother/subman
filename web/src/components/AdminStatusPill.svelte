<script lang="ts">
  interface Props {
    checked: boolean
    label: string
    suffix?: string
    tone?: 'ok' | 'accent'
    dashedInactive?: boolean
    disabled?: boolean
    tip?: string
    tipAlign?: 'left' | 'right' | 'lg-right'
    tipPos?: 'bottom'
    onclick: () => void
  }

  let {
    checked,
    label,
    suffix,
    tone = 'ok',
    dashedInactive = false,
    disabled = false,
    tip,
    tipAlign,
    tipPos,
    onclick,
  }: Props = $props()

  const activeSoft = $derived(tone === 'ok' ? 'var(--ok-soft)' : 'var(--accent-soft)')
  const activeBorder = $derived(tone === 'ok' ? 'var(--ok-border)' : 'var(--accent-border)')
  const activeText = $derived(tone === 'ok' ? 'var(--ok)' : 'var(--accent-text)')
  const activeTrack = $derived(tone === 'ok' ? 'var(--ok)' : 'var(--accent)')

  const pillBg = $derived(checked && !dashedInactive ? activeSoft : 'var(--surface-subtle)')
  const pillBorder = $derived(
    checked && !dashedInactive
      ? `1px solid ${activeBorder}`
      : checked && dashedInactive
        ? '1px dashed var(--border)'
        : '1px solid var(--border)',
  )
  const pillColor = $derived(
    checked && !dashedInactive ? activeText : checked && dashedInactive ? 'var(--text-secondary)' : 'var(--text-muted)',
  )
  const trackBg = $derived(
    checked && !dashedInactive ? activeTrack : checked && dashedInactive ? 'var(--text-muted)' : 'var(--border)',
  )
</script>

<button
  type="button"
  role="switch"
  aria-checked={checked}
  {disabled}
  {onclick}
  data-tip={tip}
  data-tip-align={tipAlign}
  data-tip-pos={tipPos}
  class="inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-[11px] font-medium transition disabled:cursor-not-allowed disabled:opacity-45"
  style:background-color={pillBg}
  style:border={pillBorder}
  style:color={pillColor}
>
  <span
    class="relative inline-block h-3.5 w-6 shrink-0 rounded-full transition-colors"
    style:background-color={trackBg}
  >
    <span
      class="absolute top-[2px] left-[2px] h-2.5 w-2.5 rounded-full transition-transform"
      style:background-color={checked ? 'var(--accent-fg)' : 'var(--surface)'}
      style:transform={checked ? 'translateX(10px)' : 'translateX(0)'}
    ></span>
  </span>
  <span>
    {label}{#if suffix}<span class="opacity-75">{suffix}</span>{/if}
  </span>
</button>
