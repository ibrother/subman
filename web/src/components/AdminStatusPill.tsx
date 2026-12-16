export interface SwitchPillProps {
  checked: boolean
  label: string
  suffix?: string
  tone?: 'ok' | 'accent'
  dashedInactive?: boolean
  disabled?: boolean
  tip?: string
  tipAlign?: 'left' | 'right'
  onClick: () => void
}

export function StatusSwitchPill({
  checked,
  label,
  suffix,
  tone = 'ok',
  dashedInactive = false,
  disabled = false,
  tip,
  tipAlign,
  onClick,
}: SwitchPillProps) {
  const activeSoft = tone === 'ok' ? 'var(--ok-soft)' : 'var(--accent-soft)'
  const activeBorder = tone === 'ok' ? 'var(--ok-border)' : 'var(--accent-border)'
  const activeText = tone === 'ok' ? 'var(--ok)' : 'var(--accent-text)'
  const activeTrack = tone === 'ok' ? 'var(--ok)' : 'var(--accent)'

  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      disabled={disabled}
      onClick={onClick}
      data-tip={tip}
      data-tip-align={tipAlign}
      className="inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-[11px] font-medium transition disabled:cursor-not-allowed disabled:opacity-45"
      style={
        checked && !dashedInactive
          ? { backgroundColor: activeSoft, border: `1px solid ${activeBorder}`, color: activeText }
          : checked && dashedInactive
            ? {
                backgroundColor: 'var(--surface-subtle)',
                border: '1px dashed var(--border)',
                color: 'var(--text-secondary)',
              }
            : {
                backgroundColor: 'var(--surface-subtle)',
                border: '1px solid var(--border)',
                color: 'var(--text-muted)',
              }
      }
    >
      <span
        className="relative inline-block h-3.5 w-6 shrink-0 rounded-full transition-colors"
        style={{
          backgroundColor:
            checked && !dashedInactive
              ? activeTrack
              : checked && dashedInactive
                ? 'var(--text-muted)'
                : 'var(--border)',
        }}
      >
        <span
          className="absolute top-[2px] left-[2px] h-2.5 w-2.5 rounded-full transition-transform"
          style={{
            backgroundColor: checked ? 'var(--accent-fg)' : 'var(--surface)',
            transform: checked ? 'translateX(10px)' : 'translateX(0)',
          }}
        />
      </span>
      <span>
        {label}
        {suffix ? <span className="opacity-75">{suffix}</span> : null}
      </span>
    </button>
  )
}
