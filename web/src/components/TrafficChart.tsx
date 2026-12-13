import { useId, useMemo, useState } from 'react'
import { DailyTrafficPoint, formatBytes } from '../api/client'

interface Props {
  points: DailyTrafficPoint[]
  title: string
  tzLabel?: string
}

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

function buildContinuousSeries(points: DailyTrafficPoint[]): DailyTrafficPoint[] {
  if (points.length === 0) return []
  const byDate = new Map<string, DailyTrafficPoint>()
  for (const p of points) {
    byDate.set(p.date, p)
  }

  const sortedDates = [...byDate.keys()].sort()
  const today = formatLocalDate(new Date())
  const latest = sortedDates[sortedDates.length - 1] > today ? sortedDates[sortedDates.length - 1] : today
  const minWindowStart = addDays(latest, -6) // show at least 7 continuous days for clean line rendering
  const maxWindowStart = addDays(latest, -29) // cap at 30 days

  let start = sortedDates[0] < minWindowStart ? sortedDates[0] : minWindowStart
  if (start < maxWindowStart) start = maxWindowStart

  const out: DailyTrafficPoint[] = []
  let cur = start
  for (let guard = 0; guard < 31 && cur <= latest; guard++) {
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
  const steps = [1, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10, 15, 20, 25, 30, 40, 50, 60, 80, 100, 150, 200, 250, 300, 400, 500, 600, 800, 1024]
  const nice = steps.find((s) => s >= scaled) ?? Math.ceil(scaled)
  return nice * unit
}

export function TrafficChart({ points, title, tzLabel }: Props) {
  const uid = useId().replace(/:/g, '')
  const [activeIdx, setActiveIdx] = useState<number | null>(null)

  const series = useMemo(() => buildContinuousSeries(points), [points])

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

  // Responsive SVG coordinate space
  const W = 720
  const H = 264
  const padL = 66
  const padR = 16
  const padT = 16
  const padB = 30
  const plotW = W - padL - padR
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
    count > 0
      ? `${xAt(0).toFixed(1)},${midY} ${upLine} ${xAt(count - 1).toFixed(1)},${midY}`
      : ''
  const downArea =
    count > 0
      ? `${xAt(0).toFixed(1)},${midY} ${downLine} ${xAt(count - 1).toFixed(1)},${midY}`
      : ''

  // Pick at most ~7 evenly spaced X-axis labels so dates never overlap
  const labelIndices = useMemo(() => {
    if (count === 0) return new Set<number>()
    if (count <= 7) return new Set(series.map((_, i) => i))
    const step = Math.ceil((count - 1) / 6)
    const s = new Set<number>([0, count - 1])
    for (let i = step; i < count - 1; i += step) {
      if (count - 1 - i >= Math.floor(step / 2)) {
        s.add(i)
      }
    }
    return s
  }, [count, series])

  const slotW = count <= 1 ? plotW : plotW / (count - 1)

  return (
    <div className="panel-card min-w-0 p-4 sm:p-5">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="text-sm font-semibold">{title}</h3>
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
        <div className="flex flex-wrap items-center gap-3 text-xs" style={{ color: 'var(--text-muted)' }}>
          <span className="flex items-center gap-1.5">
            <span className="h-0.5 w-3 rounded-full" style={{ backgroundColor: 'var(--chart-up)' }} />
            上轴 · 上行
          </span>
          <span className="flex items-center gap-1.5">
            <span className="h-0.5 w-3 rounded-full" style={{ backgroundColor: 'var(--chart-down)' }} />
            下轴 · 下行
          </span>
          <span className="hidden text-[11px] sm:inline" style={{ opacity: 0.75 }}>
            （上下独立刻度）
          </span>
        </div>
      </div>

      {series.length === 0 ? (
        <div
          className="flex h-44 items-center justify-center rounded-lg border border-dashed text-xs"
          style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}
        >
          暂无流量记录（后台每分钟自动从 Xray StatsService 采集累加）
        </div>
      ) : (
        <>
          {/* Live interactive detail strip (hover on desktop, tap on mobile) */}
          <div className="panel-subtle mb-3 flex flex-wrap items-center justify-between gap-x-4 gap-y-1 px-3 py-2 text-xs">
            {activePoint ? (
              <>
                <span className="font-mono font-semibold" style={{ color: 'var(--text)' }}>
                  {activePoint.date}
                </span>
                <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5">
                  <span style={{ color: 'var(--chart-up)' }}>
                    ↑ 上行 <strong>{formatBytes(activePoint.uplink_bytes)}</strong>
                  </span>
                  <span style={{ color: 'var(--chart-down)' }}>
                    ↓ 下行 <strong>{formatBytes(activePoint.downlink_bytes)}</strong>
                  </span>
                  <span style={{ color: 'var(--text-muted)' }}>
                    合计 {formatBytes(activePoint.uplink_bytes + activePoint.downlink_bytes)}
                  </span>
                </div>
              </>
            ) : (
              <>
                <span style={{ color: 'var(--text-muted)' }}>
                  近 {series.length} 天累计（悬停或点击日期查看明细）
                </span>
                <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5">
                  <span style={{ color: 'var(--chart-up)' }}>
                    ↑ <strong>{formatBytes(periodUp)}</strong>
                  </span>
                  <span style={{ color: 'var(--chart-down)' }}>
                    ↓ <strong>{formatBytes(periodDown)}</strong>
                  </span>
                </div>
              </>
            )}
          </div>

          {/* Mirrored Upper (Upload) / Lower (Download) Line Chart */}
          <div className="w-full overflow-x-auto" onMouseLeave={() => setActiveIdx(null)}>
            <svg
              viewBox={`0 0 ${W} ${H}`}
              className="block h-56 w-full min-w-[340px] select-none sm:h-64"
              role="img"
              aria-label={`${title} 上下双轴折线图`}
            >
              <defs>
                <linearGradient id={`upGrad-${uid}`} x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0%" stopColor="var(--chart-up)" stopOpacity="0.28" />
                  <stop offset="100%" stopColor="var(--chart-up)" stopOpacity="0.02" />
                </linearGradient>
                <linearGradient id={`downGrad-${uid}`} x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0%" stopColor="var(--chart-down)" stopOpacity="0.02" />
                  <stop offset="100%" stopColor="var(--chart-down)" stopOpacity="0.28" />
                </linearGradient>
              </defs>

              {/* Horizontal gridlines & independent Y-axis labels */}
              {[
                { y: yUpAt(upMax), label: formatBytes(upMax), dashed: true, color: 'var(--chart-up)' },
                { y: yUpAt(upMax / 2), label: formatBytes(upMax / 2), dashed: true, color: 'var(--text-muted)' },
                { y: midY, label: '0', dashed: false, color: 'var(--text-secondary)' },
                { y: yDownAt(downMax / 2), label: formatBytes(downMax / 2), dashed: true, color: 'var(--text-muted)' },
                { y: yDownAt(downMax), label: formatBytes(downMax), dashed: true, color: 'var(--chart-down)' },
              ].map((g, idx) => (
                <g key={idx}>
                  <line
                    x1={padL}
                    x2={W - padR}
                    y1={g.y}
                    y2={g.y}
                    stroke="var(--border)"
                    strokeWidth={g.dashed ? 1 : 1.35}
                    strokeDasharray={g.dashed ? '3 4' : undefined}
                    opacity={g.dashed ? 0.75 : 1}
                  />
                  <text
                    x={padL - 8}
                    y={g.y + 3.5}
                    textAnchor="end"
                    fontSize="10"
                    fill={g.color}
                    opacity={g.dashed ? 0.85 : 1}
                  >
                    {g.label}
                  </text>
                </g>
              ))}

              {/* Subtle axis direction badges */}
              <text
                x={W - padR - 2}
                y={padT + 10}
                textAnchor="end"
                fontSize="10"
                fontWeight="600"
                fill="var(--chart-up)"
                opacity="0.85"
              >
                ↑ 上行
              </text>
              <text
                x={W - padR - 2}
                y={H - padB - 4}
                textAnchor="end"
                fontSize="10"
                fontWeight="600"
                fill="var(--chart-down)"
                opacity="0.85"
              >
                ↓ 下行
              </text>

              {/* Upper (Upload) area & line */}
              <polygon points={upArea} fill={`url(#upGrad-${uid})`} />
              <polyline
                points={upLine}
                fill="none"
                stroke="var(--chart-up)"
                strokeWidth="2.2"
                strokeLinejoin="round"
                strokeLinecap="round"
              />

              {/* Lower (Download) area & line */}
              <polygon points={downArea} fill={`url(#downGrad-${uid})`} />
              <polyline
                points={downLine}
                fill="none"
                stroke="var(--chart-down)"
                strokeWidth="2.2"
                strokeLinejoin="round"
                strokeLinecap="round"
              />

              {/* Active vertical crosshair */}
              {activeIdx !== null && series[activeIdx] && (
                <line
                  x1={xAt(activeIdx)}
                  x2={xAt(activeIdx)}
                  y1={padT}
                  y2={H - padB}
                  stroke="var(--accent)"
                  strokeWidth="1.2"
                  strokeDasharray="3 3"
                  opacity="0.8"
                />
              )}

              {/* Data point markers */}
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
                          <circle cx={cx} cy={cyU} r="6.5" fill="var(--chart-up)" opacity="0.22" />
                        )}
                        <circle
                          cx={cx}
                          cy={cyU}
                          r={isActive ? 4 : 2.3}
                          fill="var(--chart-up)"
                          stroke="var(--surface)"
                          strokeWidth="1.2"
                        />
                        {isActive && (
                          <circle cx={cx} cy={cyD} r="6.5" fill="var(--chart-down)" opacity="0.22" />
                        )}
                        <circle
                          cx={cx}
                          cy={cyD}
                          r={isActive ? 4 : 2.3}
                          fill="var(--chart-down)"
                          stroke="var(--surface)"
                          strokeWidth="1.2"
                        />
                      </>
                    )}
                    {labelIndices.has(i) && (
                      <text
                        x={cx}
                        y={H - 10}
                        textAnchor={i === 0 ? 'start' : i === count - 1 ? 'end' : 'middle'}
                        fontSize="10"
                        fill={isActive ? 'var(--text)' : 'var(--text-muted)'}
                        fontWeight={isActive ? '600' : '400'}
                      >
                        {p.date.slice(5)}
                      </text>
                    )}
                  </g>
                )
              })}

              {/* Transparent interactive hit targets (hover + mobile tap) */}
              {series.map((p, i) => {
                const cx = xAt(i)
                const left = Math.max(padL, cx - slotW / 2)
                const right = Math.min(W - padR, cx + slotW / 2)
                return (
                  <rect
                    key={`hit-${p.date}`}
                    x={left}
                    y={padT}
                    width={Math.max(8, right - left)}
                    height={plotH + padB}
                    fill="transparent"
                    className="cursor-pointer"
                    onMouseEnter={() => setActiveIdx(i)}
                    onClick={() => setActiveIdx((prev) => (prev === i ? null : i))}
                  />
                )
              })}
            </svg>
          </div>
        </>
      )}
    </div>
  )
}
