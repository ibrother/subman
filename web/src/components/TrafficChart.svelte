<script lang="ts">
  import { formatBytes, type DailyTrafficPoint } from '../api/client'
  import type { ChartWindowDays } from '../stores/session.svelte'

  interface Props {
    points: DailyTrafficPoint[]
    title: string
    tzLabel?: string
    windowDays?: ChartWindowDays
  }

  let {
    points,
    title,
    tzLabel,
    windowDays = $bindable<ChartWindowDays>(
      typeof window !== 'undefined' && window.innerWidth < 640 ? 7 : 30,
    ),
  }: Props = $props()

  const WINDOW_OPTIONS: { days: ChartWindowDays; label: string }[] = [
    { days: 7, label: '7天' },
    { days: 14, label: '14天' },
    { days: 30, label: '30天' },
  ]

  function formatLocalDate(d: Date): string {
    const y = d.getFullYear()
    const m = String(d.getMonth() + 1).padStart(2, '0')
    const day = String(d.getDate()).padStart(2, '0')
    return `${y}-${m}-${day}`
  }

  function parseYMD(ymd: string): Date {
    const [y, m, d] = ymd.split('-').map(Number)
    return new Date(y, (m || 1) - 1, d || 1)
  }

  function addDays(ymd: string, delta: number): string {
    const d = parseYMD(ymd)
    d.setDate(d.getDate() + delta)
    return formatLocalDate(d)
  }

  function buildWindowSeries(pts: DailyTrafficPoint[], days: ChartWindowDays): DailyTrafficPoint[] {
    if (pts.length === 0) return []
    const byDate = new Map<string, DailyTrafficPoint>()
    for (const p of pts) {
      byDate.set(p.date, p)
    }
    const sortedDates = [...byDate.keys()].sort()
    const today = formatLocalDate(new Date())
    const latest = sortedDates[sortedDates.length - 1] > today ? sortedDates[sortedDates.length - 1] : today
    const start = addDays(latest, -(days - 1))

    const out: DailyTrafficPoint[] = []
    let cur = start
    for (let i = 0; i < days && cur <= latest; i++) {
      out.push(byDate.get(cur) ?? { date: cur, uplink_bytes: 0, downlink_bytes: 0 })
      cur = addDays(cur, 1)
    }
    return out
  }

  function niceByteCeil(val: number): number {
    if (val <= 0) return 1024
    const units = [1, 1024, 1024 ** 2, 1024 ** 3, 1024 ** 4]
    let unit = 1
    for (const u of units) {
      if (val >= u) unit = u
    }
    const scaled = val / unit
    const steps = [
      1, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10, 15, 20, 25, 30, 40, 50, 60, 80, 100, 150, 200, 250, 300, 400, 500, 600, 800,
      1024,
    ]
    const nice = steps.find((s) => s >= scaled) ?? Math.ceil(scaled)
    return nice * unit
  }

  const rawUid = $props.id()
  const uid = rawUid.replace(/:/g, '')
  let containerEl = $state<HTMLDivElement | null>(null)
  let svgEl = $state<SVGSVGElement | null>(null)
  let touchStart: { x: number; y: number; active: boolean } | null = null

  let chartWidth = $state(
    typeof window !== 'undefined' && window.innerWidth < 640 ? Math.max(280, window.innerWidth - 56) : 680,
  )
  let activeIdx = $state<number | null>(null)

  $effect(() => {
    const el = containerEl
    if (!el) return
    const update = () => {
      const next = Math.round(el.clientWidth)
      if (next > 0) {
        chartWidth = next
      }
    }
    update()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(update)
    ro.observe(el)
    return () => ro.disconnect()
  })

  const series = $derived(buildWindowSeries(points, windowDays))

  $effect(() => {
    void windowDays
    void points.length
    activeIdx = null
  })

  const stats = $derived.by(() => {
    let maxU = 0
    let maxD = 0
    let sumU = 0
    let sumD = 0
    for (const p of series) {
      if (p.uplink_bytes > maxU) maxU = p.uplink_bytes
      if (p.downlink_bytes > maxD) maxD = p.downlink_bytes
      sumU += p.uplink_bytes
      sumD += p.downlink_bytes
    }
    return {
      upMax: niceByteCeil(maxU),
      downMax: niceByteCeil(maxD),
      periodUp: sumU,
      periodDown: sumD,
    }
  })

  const activePoint = $derived(activeIdx !== null && series[activeIdx] ? series[activeIdx] : null)

  const W = $derived(Math.max(260, chartWidth))
  const isCompact = $derived(W < 480)
  const H = $derived(isCompact ? 228 : 260)
  const padL = $derived(isCompact ? 8 : 64)
  const padR = $derived(isCompact ? 8 : 14)
  const padT = $derived(isCompact ? 22 : 18)
  const padB = $derived(isCompact ? 26 : 28)
  const plotW = $derived(Math.max(120, W - padL - padR))
  const plotH = $derived(H - padT - padB)
  const midY = $derived(padT + plotH / 2)
  const halfH = $derived(plotH / 2 - 6)
  const count = $derived(series.length)

  const xAt = (i: number) => (count <= 1 ? padL + plotW / 2 : padL + (i / (count - 1)) * plotW)
  const yUpAt = (v: number) => midY - (Math.max(0, v) / stats.upMax) * halfH
  const yDownAt = (v: number) => midY + (Math.max(0, v) / stats.downMax) * halfH

  const upLine = $derived(series.map((p, i) => `${xAt(i).toFixed(1)},${yUpAt(p.uplink_bytes).toFixed(1)}`).join(' '))
  const downLine = $derived(
    series.map((p, i) => `${xAt(i).toFixed(1)},${yDownAt(p.downlink_bytes).toFixed(1)}`).join(' '),
  )
  const upArea = $derived(
    count > 0 ? `${xAt(0).toFixed(1)},${midY} ${upLine} ${xAt(count - 1).toFixed(1)},${midY}` : '',
  )
  const downArea = $derived(
    count > 0 ? `${xAt(0).toFixed(1)},${midY} ${downLine} ${xAt(count - 1).toFixed(1)},${midY}` : '',
  )

  const labelIndices = $derived.by(() => {
    if (count === 0) return new Set<number>()
    const maxLabels = Math.max(2, Math.floor(plotW / 54))
    if (count <= maxLabels) return new Set(series.map((_, i) => i))
    const step = Math.ceil((count - 1) / (maxLabels - 1))
    const s = new Set<number>([0, count - 1])
    for (let i = step; i < count - 1; i += step) {
      if (count - 1 - i >= Math.ceil(step * 0.55)) {
        s.add(i)
      }
    }
    return s
  })

  function indexFromClientX(clientX: number): number | null {
    if (!svgEl || count === 0) return null
    const rect = svgEl.getBoundingClientRect()
    if (rect.width <= 0) return null
    const relX = ((clientX - rect.left) / rect.width) * W
    if (count === 1) return 0
    const ratio = (relX - padL) / plotW
    const clamped = Math.max(0, Math.min(1, ratio))
    return Math.round(clamped * (count - 1))
  }

  function handlePointerDown(e: PointerEvent) {
    const idx = indexFromClientX(e.clientX)
    if (e.pointerType !== 'mouse') {
      touchStart = { x: e.clientX, y: e.clientY, active: true }
      if (idx !== null) activeIdx = idx
    } else if (idx !== null) {
      activeIdx = activeIdx === idx ? null : idx
    }
  }

  function handlePointerMove(e: PointerEvent) {
    if (e.pointerType === 'mouse') {
      const idx = indexFromClientX(e.clientX)
      if (idx !== null) activeIdx = idx
      return
    }
    if (!touchStart?.active) return
    const dx = Math.abs(e.clientX - touchStart.x)
    const dy = Math.abs(e.clientY - touchStart.y)
    if (dx >= dy && dx > 4) {
      const idx = indexFromClientX(e.clientX)
      if (idx !== null) activeIdx = idx
    }
  }

  function handlePointerUpOrCancel(e: PointerEvent) {
    if (e.pointerType !== 'mouse') {
      touchStart = null
    }
  }

  function handlePointerLeave(e: PointerEvent) {
    if (e.pointerType === 'mouse') {
      activeIdx = null
    }
  }

  const gridLines = $derived(
    isCompact
      ? [
          { y: yUpAt(stats.upMax), label: formatBytes(stats.upMax), showLabel: true, dashed: true, color: 'var(--chart-up)', pos: 'above' as const },
          { y: yUpAt(stats.upMax / 2), label: '', showLabel: false, dashed: true, color: 'var(--text-muted)', pos: 'above' as const },
          { y: midY, label: '0', showLabel: true, dashed: false, color: 'var(--text-secondary)', pos: 'above' as const },
          { y: yDownAt(stats.downMax / 2), label: '', showLabel: false, dashed: true, color: 'var(--text-muted)', pos: 'below' as const },
          { y: yDownAt(stats.downMax), label: formatBytes(stats.downMax), showLabel: true, dashed: true, color: 'var(--chart-down)', pos: 'above' as const },
        ]
      : [
          { y: yUpAt(stats.upMax), label: formatBytes(stats.upMax), showLabel: true, dashed: true, color: 'var(--chart-up)', pos: 'left' as const },
          { y: yUpAt(stats.upMax / 2), label: formatBytes(stats.upMax / 2), showLabel: true, dashed: true, color: 'var(--text-muted)', pos: 'left' as const },
          { y: midY, label: '0', showLabel: true, dashed: false, color: 'var(--text-secondary)', pos: 'left' as const },
          { y: yDownAt(stats.downMax / 2), label: formatBytes(stats.downMax / 2), showLabel: true, dashed: true, color: 'var(--text-muted)', pos: 'left' as const },
          { y: yDownAt(stats.downMax), label: formatBytes(stats.downMax), showLabel: true, dashed: true, color: 'var(--chart-down)', pos: 'left' as const },
        ],
  )

  const baseTitle = $derived(title.replace(/^近\s*\d+\s*天/, `近 ${windowDays} 天`))
</script>

<div class="panel-card min-w-0 p-4 sm:p-5">
  <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
    <div class="flex flex-wrap items-center gap-2">
      <h3 class="text-sm font-semibold">{baseTitle}</h3>
      {#if tzLabel}
        <span
          class="rounded px-1.5 py-0.5 text-[10px] font-medium"
          style="background-color: var(--surface-subtle); border: 1px solid var(--border); color: var(--text-muted)"
        >
          {tzLabel}
        </span>
      {/if}
    </div>

    <div class="flex flex-wrap items-center gap-2.5">
      <div
        class="inline-flex rounded-lg p-0.5 text-[11px]"
        style="background-color: var(--surface-subtle); border: 1px solid var(--border)"
        role="group"
        aria-label="切换统计天数"
      >
        {#each WINDOW_OPTIONS as opt (opt.days)}
          {const active = $derived(windowDays === opt.days)}
          <button
            type="button"
            aria-pressed={active}
            onclick={() => (windowDays = opt.days)}
            class="rounded-md px-2 py-0.5 font-medium transition-colors"
            style:background-color={active ? 'var(--surface)' : undefined}
            style:color={active ? 'var(--accent-text)' : 'var(--text-muted)'}
            style:box-shadow={active ? '0 1px 2px rgba(15, 23, 42, 0.08)' : undefined}
          >
            {opt.label}
          </button>
        {/each}
      </div>
    </div>
  </div>

  <div class="mb-2.5 flex flex-wrap items-center justify-between gap-2 text-[11px]" style="color: var(--text-muted)">
    <div class="flex items-center gap-3">
      <span class="flex items-center gap-1.5">
        <span class="h-0.5 w-3 rounded-full" style="background-color: var(--chart-up)"></span>
        上轴 · 上行
      </span>
      <span class="flex items-center gap-1.5">
        <span class="h-0.5 w-3 rounded-full" style="background-color: var(--chart-down)"></span>
        下轴 · 下行
      </span>
    </div>
    <span style="opacity: 0.75">上下独立刻度</span>
  </div>

  {#if series.length === 0}
    <div
      class="flex h-44 items-center justify-center rounded-lg border border-dashed px-4 py-6 text-center text-xs leading-relaxed"
      style="border-color: var(--border); color: var(--text-muted)"
    >
      暂无流量记录（后台每分钟自动从 Xray StatsService 采集累加）
    </div>
  {:else}
    <div class="panel-subtle mb-2.5 px-3 py-2 text-xs tabular-nums">
      <div class="space-y-1 sm:hidden">
        <div class="flex h-6 items-center justify-between gap-2">
          <span
            class="truncate font-mono font-semibold"
            style:color={activePoint ? 'var(--text)' : 'var(--text-secondary)'}
          >
            {activePoint ? activePoint.date : `近 ${series.length} 天累计`}
          </span>
          {#if activePoint}
            <div class="flex shrink-0 items-center gap-2 whitespace-nowrap">
              <span class="text-[11px]" style="color: var(--text-muted)">
                合计 {formatBytes(activePoint.uplink_bytes + activePoint.downlink_bytes)}
              </span>
              <button
                type="button"
                onclick={() => (activeIdx = null)}
                class="rounded px-1.5 py-0.5 text-[10px] font-medium"
                style="background-color: var(--surface); border: 1px solid var(--border); color: var(--text-muted)"
              >
                重置
              </button>
            </div>
          {:else}
            <span class="shrink-0 whitespace-nowrap text-[11px]" style="color: var(--text-muted)">
              左右滑动查看明细
            </span>
          {/if}
        </div>
        <div class="grid grid-cols-2 gap-2 leading-5">
          <span class="truncate whitespace-nowrap" style="color: var(--chart-up)">
            ↑ 上行 <strong>{formatBytes(activePoint ? activePoint.uplink_bytes : stats.periodUp)}</strong>
          </span>
          <span class="truncate whitespace-nowrap text-right" style="color: var(--chart-down)">
            ↓ 下行 <strong>{formatBytes(activePoint ? activePoint.downlink_bytes : stats.periodDown)}</strong>
          </span>
        </div>
      </div>

      <div class="hidden items-center justify-between gap-3 leading-5 sm:flex">
        <span
          class="truncate font-mono font-semibold"
          style:color={activePoint ? 'var(--text)' : 'var(--text-muted)'}
        >
          {activePoint ? activePoint.date : `近 ${series.length} 天累计（悬停查看每日明细）`}
        </span>
        <div class="flex shrink-0 items-center gap-3.5 whitespace-nowrap">
          <span style="color: var(--chart-up)">
            ↑ 上行 <strong>{formatBytes(activePoint ? activePoint.uplink_bytes : stats.periodUp)}</strong>
          </span>
          <span style="color: var(--chart-down)">
            ↓ 下行 <strong>{formatBytes(activePoint ? activePoint.downlink_bytes : stats.periodDown)}</strong>
          </span>
          <span style="color: var(--text-muted)">
            合计 {formatBytes(
              activePoint ? activePoint.uplink_bytes + activePoint.downlink_bytes : stats.periodUp + stats.periodDown,
            )}
          </span>
        </div>
      </div>
    </div>

    <div bind:this={containerEl} class="w-full overflow-hidden">
      <svg
        bind:this={svgEl}
        width={W}
        height={H}
        viewBox="0 0 {W} {H}"
        class="block w-full select-none"
        style="touch-action: pan-y"
        role="img"
        aria-label="{baseTitle} 上下双轴折线图"
        onpointerdown={handlePointerDown}
        onpointermove={handlePointerMove}
        onpointerup={handlePointerUpOrCancel}
        onpointercancel={handlePointerUpOrCancel}
        onpointerleave={handlePointerLeave}
      >
        <defs>
          <linearGradient id="upGrad-{uid}" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stop-color="var(--chart-up)" stop-opacity="0.26" />
            <stop offset="100%" stop-color="var(--chart-up)" stop-opacity="0.02" />
          </linearGradient>
          <linearGradient id="downGrad-{uid}" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stop-color="var(--chart-down)" stop-opacity="0.02" />
            <stop offset="100%" stop-color="var(--chart-down)" stop-opacity="0.26" />
          </linearGradient>
        </defs>

        {#each gridLines as g}
          <line
            x1={padL}
            x2={W - padR}
            y1={g.y}
            y2={g.y}
            stroke="var(--border)"
            stroke-width={g.dashed ? 1 : 1.25}
            stroke-dasharray={g.dashed ? '3 4' : undefined}
            opacity={g.dashed ? 0.72 : 1}
          />
        {/each}

        <polygon points={upArea} fill="url(#upGrad-{uid})" />
        <polyline
          points={upLine}
          fill="none"
          stroke="var(--chart-up)"
          stroke-width="2"
          stroke-linejoin="round"
          stroke-linecap="round"
        />

        <polygon points={downArea} fill="url(#downGrad-{uid})" />
        <polyline
          points={downLine}
          fill="none"
          stroke="var(--chart-down)"
          stroke-width="2"
          stroke-linejoin="round"
          stroke-linecap="round"
        />

        {#each gridLines as g}
          {#if g.showLabel}
            {#if g.pos === 'left'}
              <text
                x={padL - 8}
                y={g.y + 3.5}
                text-anchor="end"
                font-size="11"
                fill={g.color}
                opacity={g.dashed ? 0.88 : 1}
              >
                {g.label}
              </text>
            {:else}
              <text
                x={padL + 2}
                y={g.y - 4}
                text-anchor="start"
                font-size="10.5"
                font-weight="500"
                fill={g.color}
                stroke="var(--surface)"
                stroke-width="3"
                paint-order="stroke"
                opacity={g.dashed ? 0.92 : 0.85}
              >
                {g.label}
              </text>
            {/if}
          {/if}
        {/each}

        <text
          x={W - padR - 2}
          y={padT - 5}
          text-anchor="end"
          font-size="10.5"
          font-weight="600"
          fill="var(--chart-up)"
          opacity="0.88"
        >
          ↑ 上行
        </text>
        <text
          x={W - padR - 2}
          y={H - padB - 4}
          text-anchor="end"
          font-size="10.5"
          font-weight="600"
          fill="var(--chart-down)"
          stroke="var(--surface)"
          stroke-width="3"
          paint-order="stroke"
          opacity="0.88"
        >
          ↓ 下行
        </text>

        {#if activeIdx !== null && series[activeIdx]}
          <line
            x1={xAt(activeIdx)}
            x2={xAt(activeIdx)}
            y1={padT}
            y2={H - padB}
            stroke="var(--accent)"
            stroke-width="1.25"
            stroke-dasharray="3 3"
            opacity="0.85"
          />
        {/if}

        {#each series as p, i (p.date)}
          {const cx = $derived(xAt(i))}
          {const cyU = $derived(yUpAt(p.uplink_bytes))}
          {const cyD = $derived(yDownAt(p.downlink_bytes))}
          {const isActive = $derived(activeIdx === i)}
          {const showDot = $derived(isActive || count <= 14)}
          <g>
            {#if showDot}
              {#if isActive}
                <circle cx={cx} cy={cyU} r="7" fill="var(--chart-up)" opacity="0.22" />
              {/if}
              <circle
                cx={cx}
                cy={cyU}
                r={isActive ? 4 : 2.5}
                fill="var(--chart-up)"
                stroke="var(--surface)"
                stroke-width="1.4"
              />
              {#if isActive}
                <circle cx={cx} cy={cyD} r="7" fill="var(--chart-down)" opacity="0.22" />
              {/if}
              <circle
                cx={cx}
                cy={cyD}
                r={isActive ? 4 : 2.5}
                fill="var(--chart-down)"
                stroke="var(--surface)"
                stroke-width="1.4"
              />
            {/if}
            {#if labelIndices.has(i)}
              <text
                x={cx}
                y={H - 8}
                text-anchor={i === 0 ? 'start' : i === count - 1 ? 'end' : 'middle'}
                font-size="11"
                fill={isActive ? 'var(--text)' : 'var(--text-muted)'}
                font-weight={isActive ? '600' : '400'}
              >
                {p.date.slice(5)}
              </text>
            {/if}
          </g>
        {/each}
      </svg>
    </div>
  {/if}
</div>
