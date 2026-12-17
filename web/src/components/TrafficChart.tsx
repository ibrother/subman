import { memo, PointerEvent as ReactPointerEvent, useEffect, useId, useMemo, useRef, useState } from 'react'
import { DailyTrafficPoint, formatBytes } from '../api/client'

interface Props {
  points: DailyTrafficPoint[]
  title: string
  tzLabel?: string
}

type WindowDays = 7 | 14 | 30

const WINDOW_OPTIONS: { days: WindowDays; label: string }[] = [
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

function buildWindowSeries(points: DailyTrafficPoint[], windowDays: WindowDays): DailyTrafficPoint[] {
  if (points.length === 0) return []
  const byDate = new Map<string, DailyTrafficPoint>()
  for (const p of points) {
    byDate.set(p.date, p)
  }

  const sortedDates = [...byDate.keys()].sort()
  const today = formatLocalDate(new Date())
  const latest = sortedDates[sortedDates.length - 1] > today ? sortedDates[sortedDates.length - 1] : today
  const start = addDays(latest, -(windowDays - 1))

  const out: DailyTrafficPoint[] = []
  let cur = start
  for (let i = 0; i < windowDays && cur <= latest; i++) {
    const existing = byDate.get(cur)
    out.push(existing ?? { date: cur, uplink_bytes: 0, downlink_bytes: 0 })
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

function getInitialWindowDays(): WindowDays {
  if (typeof window !== 'undefined' && window.innerWidth < 640) {
    return 7
  }
  return 30
}

function getInitialChartWidth(): number {
  if (typeof window !== 'undefined' && window.innerWidth < 640) {
    return Math.max(280, window.innerWidth - 56)
  }
  return 680
}

export const TrafficChart = memo(function TrafficChart({ points, title, tzLabel }: Props) {
  const uid = useId().replace(/:/g, '')
  const containerRef = useRef<HTMLDivElement | null>(null)
  const svgRef = useRef<SVGSVGElement | null>(null)
  const touchStartRef = useRef<{ x: number; y: number; active: boolean } | null>(null)

  const [windowDays, setWindowDays] = useState<WindowDays>(getInitialWindowDays)
  const [chartWidth, setChartWidth] = useState<number>(getInitialChartWidth)
  const [activeIdx, setActiveIdx] = useState<number | null>(null)

  // Measure real CSS pixel width via ResizeObserver so SVG renders 1:1 (no font/stroke scaling).
  useEffect(() => {
    const el = containerRef.current
    if (!el) return
    const update = () => {
      const next = Math.round(el.clientWidth)
      if (next > 0) {
        setChartWidth((prev) => (prev === next ? prev : next))
      }
    }
    update()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(update)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  const series = useMemo(() => buildWindowSeries(points, windowDays), [points, windowDays])

  // Keep activeIdx valid when switching time windows or reloading data.
  useEffect(() => {
    setActiveIdx(null)
  }, [windowDays, points.length])

  const { upMax, downMax, periodUp, periodDown } = useMemo(() => {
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
  }, [series])

  const activePoint = activeIdx !== null && series[activeIdx] ? series[activeIdx] : null

  // 1:1 real CSS pixel coordinate geometry
  const W = Math.max(260, chartWidth)
  const isCompact = W < 480
  const H = isCompact ? 228 : 260
  const padL = isCompact ? 8 : 64
  const padR = isCompact ? 8 : 14
  const padT = isCompact ? 22 : 18
  const padB = isCompact ? 26 : 28
  const plotW = Math.max(120, W - padL - padR)
  const plotH = H - padT - padB
  const midY = padT + plotH / 2
  const halfH = plotH / 2 - 6

  const count = series.length
  const xAt = (i: number) => (count <= 1 ? padL + plotW / 2 : padL + (i / (count - 1)) * plotW)
  const yUpAt = (v: number) => midY - (Math.max(0, v) / upMax) * halfH
  const yDownAt = (v: number) => midY + (Math.max(0, v) / downMax) * halfH

  const upLine = series.map((p, i) => `${xAt(i).toFixed(1)},${yUpAt(p.uplink_bytes).toFixed(1)}`).join(' ')
  const downLine = series.map((p, i) => `${xAt(i).toFixed(1)},${yDownAt(p.downlink_bytes).toFixed(1)}`).join(' ')

  const upArea =
    count > 0 ? `${xAt(0).toFixed(1)},${midY} ${upLine} ${xAt(count - 1).toFixed(1)},${midY}` : ''
  const downArea =
    count > 0 ? `${xAt(0).toFixed(1)},${midY} ${downLine} ${xAt(count - 1).toFixed(1)},${midY}` : ''

  // Dynamically thin X-axis labels based on real pixel width so MM-DD labels never collide.
  const labelIndices = useMemo(() => {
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
  }, [count, plotW, series])

  const indexFromClientX = (clientX: number): number | null => {
    const svg = svgRef.current
    if (!svg || count === 0) return null
    const rect = svg.getBoundingClientRect()
    if (rect.width <= 0) return null
    const relX = clientX - rect.left
    if (count === 1) return 0
    const ratio = (relX - padL) / plotW
    const clamped = Math.max(0, Math.min(1, ratio))
    return Math.round(clamped * (count - 1))
  }

  const handlePointerDown = (e: ReactPointerEvent<SVGSVGElement>) => {
    const idx = indexFromClientX(e.clientX)
    if (e.pointerType !== 'mouse') {
      touchStartRef.current = { x: e.clientX, y: e.clientY, active: true }
      if (idx !== null) setActiveIdx(idx)
    } else if (idx !== null) {
      setActiveIdx((prev) => (prev === idx ? null : idx))
    }
  }

  const handlePointerMove = (e: ReactPointerEvent<SVGSVGElement>) => {
    if (e.pointerType === 'mouse') {
      const idx = indexFromClientX(e.clientX)
      if (idx !== null) setActiveIdx(idx)
      return
    }
    const start = touchStartRef.current
    if (!start?.active) return
    const dx = Math.abs(e.clientX - start.x)
    const dy = Math.abs(e.clientY - start.y)
    // Only scrub horizontally; leave vertical gestures free for page scrolling.
    if (dx >= dy && dx > 4) {
      const idx = indexFromClientX(e.clientX)
      if (idx !== null) setActiveIdx(idx)
    }
  }

  const handlePointerUpOrCancel = (e: ReactPointerEvent<SVGSVGElement>) => {
    if (e.pointerType !== 'mouse') {
      touchStartRef.current = null
    }
  }

  const handlePointerLeave = (e: ReactPointerEvent<SVGSVGElement>) => {
    if (e.pointerType === 'mouse') {
      setActiveIdx(null)
    }
  }

  const gridLines = isCompact
    ? [
        { y: yUpAt(upMax), label: formatBytes(upMax), showLabel: true, dashed: true, color: 'var(--chart-up)', pos: 'above' as const },
        { y: yUpAt(upMax / 2), label: '', showLabel: false, dashed: true, color: 'var(--text-muted)', pos: 'above' as const },
        { y: midY, label: '0', showLabel: true, dashed: false, color: 'var(--text-secondary)', pos: 'above' as const },
        { y: yDownAt(downMax / 2), label: '', showLabel: false, dashed: true, color: 'var(--text-muted)', pos: 'below' as const },
        { y: yDownAt(downMax), label: formatBytes(downMax), showLabel: true, dashed: true, color: 'var(--chart-down)', pos: 'above' as const },
      ]
    : [
        { y: yUpAt(upMax), label: formatBytes(upMax), showLabel: true, dashed: true, color: 'var(--chart-up)', pos: 'left' as const },
        { y: yUpAt(upMax / 2), label: formatBytes(upMax / 2), showLabel: true, dashed: true, color: 'var(--text-muted)', pos: 'left' as const },
        { y: midY, label: '0', showLabel: true, dashed: false, color: 'var(--text-secondary)', pos: 'left' as const },
        { y: yDownAt(downMax / 2), label: formatBytes(downMax / 2), showLabel: true, dashed: true, color: 'var(--text-muted)', pos: 'left' as const },
        { y: yDownAt(downMax), label: formatBytes(downMax), showLabel: true, dashed: true, color: 'var(--chart-down)', pos: 'left' as const },
      ]

  const baseTitle = title.replace(/^近\s*\d+\s*天/, `近 ${windowDays} 天`)

  return (
    <div className="panel-card min-w-0 p-4 sm:p-5">
      {/* Header row: title + timezone pill + 7/14/30d window toggle */}
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="text-sm font-semibold">{baseTitle}</h3>
          {tzLabel && (
            <span
              className="rounded px-1.5 py-0.5 text-[10px] font-medium"
              style={{
                backgroundColor: 'var(--surface-subtle)',
                border: '1px solid var(--border)',
                color: 'var(--text-muted)',
              }}
            >
              {tzLabel}
            </span>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-2.5">
          {/* Window switcher (7d / 14d / 30d) */}
          <div
            className="inline-flex rounded-lg p-0.5 text-[11px]"
            style={{ backgroundColor: 'var(--surface-subtle)', border: '1px solid var(--border)' }}
            role="group"
            aria-label="切换统计天数"
          >
            {WINDOW_OPTIONS.map((opt) => {
              const active = windowDays === opt.days
              return (
                <button
                  key={opt.days}
                  type="button"
                  onClick={() => setWindowDays(opt.days)}
                  className="rounded-md px-2 py-0.5 font-medium transition-colors"
                  style={
                    active
                      ? {
                          backgroundColor: 'var(--surface)',
                          color: 'var(--accent-text)',
                          boxShadow: '0 1px 2px rgba(15, 23, 42, 0.08)',
                        }
                      : { color: 'var(--text-muted)' }
                  }
                >
                  {opt.label}
                </button>
              )
            })}
          </div>
        </div>
      </div>

      {/* Legend row */}
      <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2 text-[11px]" style={{ color: 'var(--text-muted)' }}>
        <div className="flex items-center gap-3">
          <span className="flex items-center gap-1.5">
            <span className="h-0.5 w-3 rounded-full" style={{ backgroundColor: 'var(--chart-up)' }} />
            上轴 · 上行
          </span>
          <span className="flex items-center gap-1.5">
            <span className="h-0.5 w-3 rounded-full" style={{ backgroundColor: 'var(--chart-down)' }} />
            下轴 · 下行
          </span>
        </div>
        <span style={{ opacity: 0.75 }}>上下独立刻度</span>
      </div>

      {series.length === 0 ? (
        <div
          className="flex h-44 items-center justify-center rounded-lg border border-dashed px-4 py-6 text-center text-xs leading-relaxed"
          style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}
        >
          暂无流量记录（后台每分钟自动从 Xray StatsService 采集累加）
        </div>
      ) : (
        <>
          {/* Fixed-height live detail strip: fixed 2-row grid on mobile, single row on desktop (0px height jump) */}
          <div className="panel-subtle mb-2.5 px-3 py-2 text-xs tabular-nums">
            {/* Mobile layout (< sm): always exactly 2 crisp non-wrapping rows */}
            <div className="space-y-1 sm:hidden">
              <div className="flex h-6 items-center justify-between gap-2">
                <span className="truncate font-mono font-semibold" style={{ color: activePoint ? 'var(--text)' : 'var(--text-secondary)' }}>
                  {activePoint ? activePoint.date : `近 ${series.length} 天累计`}
                </span>
                {activePoint ? (
                  <div className="flex shrink-0 items-center gap-2 whitespace-nowrap">
                    <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      合计 {formatBytes(activePoint.uplink_bytes + activePoint.downlink_bytes)}
                    </span>
                    <button
                      type="button"
                      onClick={() => setActiveIdx(null)}
                      className="rounded px-1.5 py-0.5 text-[10px] font-medium"
                      style={{
                        backgroundColor: 'var(--surface)',
                        border: '1px solid var(--border)',
                        color: 'var(--text-muted)',
                      }}
                    >
                      重置
                    </button>
                  </div>
                ) : (
                  <span className="shrink-0 whitespace-nowrap text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    左右滑动查看明细
                  </span>
                )}
              </div>
              <div className="grid grid-cols-2 gap-2 leading-5">
                <span className="truncate whitespace-nowrap" style={{ color: 'var(--chart-up)' }}>
                  ↑ 上行 <strong>{formatBytes(activePoint ? activePoint.uplink_bytes : periodUp)}</strong>
                </span>
                <span className="truncate whitespace-nowrap text-right" style={{ color: 'var(--chart-down)' }}>
                  ↓ 下行 <strong>{formatBytes(activePoint ? activePoint.downlink_bytes : periodDown)}</strong>
                </span>
              </div>
            </div>

            {/* Tablet / Desktop layout (>= sm): always a single crisp non-wrapping row */}
            <div className="hidden items-center justify-between gap-3 leading-5 sm:flex">
              <span className="truncate font-mono font-semibold" style={{ color: activePoint ? 'var(--text)' : 'var(--text-muted)' }}>
                {activePoint ? activePoint.date : `近 ${series.length} 天累计（悬停查看每日明细）`}
              </span>
              <div className="flex shrink-0 items-center gap-3.5 whitespace-nowrap">
                <span style={{ color: 'var(--chart-up)' }}>
                  ↑ 上行 <strong>{formatBytes(activePoint ? activePoint.uplink_bytes : periodUp)}</strong>
                </span>
                <span style={{ color: 'var(--chart-down)' }}>
                  ↓ 下行 <strong>{formatBytes(activePoint ? activePoint.downlink_bytes : periodDown)}</strong>
                </span>
                <span style={{ color: 'var(--text-muted)' }}>
                  合计 {formatBytes(activePoint ? activePoint.uplink_bytes + activePoint.downlink_bytes : periodUp + periodDown)}
                </span>
              </div>
            </div>
          </div>

          {/* 1:1 real-pixel responsive container (zero SVG text/stroke scaling) */}
          <div ref={containerRef} className="w-full overflow-hidden">
            <svg
              ref={svgRef}
              width={W}
              height={H}
              viewBox={`0 0 ${W} ${H}`}
              className="block w-full select-none"
              style={{ touchAction: 'pan-y' }}
              role="img"
              aria-label={`${baseTitle} 上下双轴折线图`}
              onPointerDown={handlePointerDown}
              onPointerMove={handlePointerMove}
              onPointerUp={handlePointerUpOrCancel}
              onPointerCancel={handlePointerUpOrCancel}
              onPointerLeave={handlePointerLeave}
            >
              <defs>
                <linearGradient id={`upGrad-${uid}`} x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0%" stopColor="var(--chart-up)" stopOpacity="0.26" />
                  <stop offset="100%" stopColor="var(--chart-up)" stopOpacity="0.02" />
                </linearGradient>
                <linearGradient id={`downGrad-${uid}`} x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0%" stopColor="var(--chart-down)" stopOpacity="0.02" />
                  <stop offset="100%" stopColor="var(--chart-down)" stopOpacity="0.26" />
                </linearGradient>
              </defs>

              {/* Horizontal gridlines */}
              {gridLines.map((g, idx) => (
                <line
                  key={`grid-${idx}`}
                  x1={padL}
                  x2={W - padR}
                  y1={g.y}
                  y2={g.y}
                  stroke="var(--border)"
                  strokeWidth={g.dashed ? 1 : 1.25}
                  strokeDasharray={g.dashed ? '3 4' : undefined}
                  opacity={g.dashed ? 0.72 : 1}
                />
              ))}

              {/* Upper (Upload) area & line */}
              <polygon points={upArea} fill={`url(#upGrad-${uid})`} />
              <polyline
                points={upLine}
                fill="none"
                stroke="var(--chart-up)"
                strokeWidth="2"
                strokeLinejoin="round"
                strokeLinecap="round"
              />

              {/* Lower (Download) area & line */}
              <polygon points={downArea} fill={`url(#downGrad-${uid})`} />
              <polyline
                points={downLine}
                fill="none"
                stroke="var(--chart-down)"
                strokeWidth="2"
                strokeLinejoin="round"
                strokeLinecap="round"
              />

              {/* Y-axis labels (rendered above areas so inline labels on compact screens remain crisp) */}
              {gridLines.map((g, idx) => {
                if (!g.showLabel) return null
                if (g.pos === 'left') {
                  return (
                    <text
                      key={`ylab-${idx}`}
                      x={padL - 8}
                      y={g.y + 3.5}
                      textAnchor="end"
                      fontSize="11"
                      fill={g.color}
                      opacity={g.dashed ? 0.88 : 1}
                    >
                      {g.label}
                    </text>
                  )
                }
                return (
                  <text
                    key={`ylab-${idx}`}
                    x={padL + 2}
                    y={g.y - 4}
                    textAnchor="start"
                    fontSize="10.5"
                    fontWeight="500"
                    fill={g.color}
                    stroke="var(--surface)"
                    strokeWidth="3"
                    paintOrder="stroke"
                    opacity={g.dashed ? 0.92 : 0.85}
                  >
                    {g.label}
                  </text>
                )
              })}

              {/* Subtle axis direction badges */}
              <text
                x={W - padR - 2}
                y={padT - 5}
                textAnchor="end"
                fontSize="10.5"
                fontWeight="600"
                fill="var(--chart-up)"
                opacity="0.88"
              >
                ↑ 上行
              </text>
              <text
                x={W - padR - 2}
                y={H - padB - 4}
                textAnchor="end"
                fontSize="10.5"
                fontWeight="600"
                fill="var(--chart-down)"
                stroke="var(--surface)"
                strokeWidth="3"
                paintOrder="stroke"
                opacity="0.88"
              >
                ↓ 下行
              </text>

              {/* Active vertical crosshair */}
              {activeIdx !== null && series[activeIdx] && (
                <line
                  x1={xAt(activeIdx)}
                  x2={xAt(activeIdx)}
                  y1={padT}
                  y2={H - padB}
                  stroke="var(--accent)"
                  strokeWidth="1.25"
                  strokeDasharray="3 3"
                  opacity="0.85"
                />
              )}

              {/* Data point markers & non-overlapping X-axis date labels */}
              {series.map((p, i) => {
                const cx = xAt(i)
                const cyU = yUpAt(p.uplink_bytes)
                const cyD = yDownAt(p.downlink_bytes)
                const isActive = activeIdx === i
                const showDot = isActive || count <= 14
                return (
                  <g key={p.date}>
                    {showDot && (
                      <>
                        {isActive && (
                          <circle cx={cx} cy={cyU} r="7" fill="var(--chart-up)" opacity="0.22" />
                        )}
                        <circle
                          cx={cx}
                          cy={cyU}
                          r={isActive ? 4 : 2.5}
                          fill="var(--chart-up)"
                          stroke="var(--surface)"
                          strokeWidth="1.4"
                        />
                        {isActive && (
                          <circle cx={cx} cy={cyD} r="7" fill="var(--chart-down)" opacity="0.22" />
                        )}
                        <circle
                          cx={cx}
                          cy={cyD}
                          r={isActive ? 4 : 2.5}
                          fill="var(--chart-down)"
                          stroke="var(--surface)"
                          strokeWidth="1.4"
                        />
                      </>
                    )}
                    {labelIndices.has(i) && (
                      <text
                        x={cx}
                        y={H - 8}
                        textAnchor={i === 0 ? 'start' : i === count - 1 ? 'end' : 'middle'}
                        fontSize="11"
                        fill={isActive ? 'var(--text)' : 'var(--text-muted)'}
                        fontWeight={isActive ? '600' : '400'}
                      >
                        {p.date.slice(5)}
                      </text>
                    )}
                  </g>
                )
              })}
            </svg>
          </div>
        </>
      )}
    </div>
  )
})
