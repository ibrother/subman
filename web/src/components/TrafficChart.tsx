import { DailyTrafficPoint, formatBytes } from '../api/client'

interface Props {
  points: DailyTrafficPoint[]
  title: string
}

export function TrafficChart({ points, title }: Props) {
  const maxVal = Math.max(
    1,
    ...points.map((p) => p.uplink_bytes + p.downlink_bytes),
  )

  return (
    <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-5">
      <div className="mb-4 flex items-center justify-between">
        <h3 className="text-sm font-semibold text-slate-200">{title}</h3>
        <div className="flex items-center gap-4 text-xs text-slate-400">
          <span className="flex items-center gap-1.5">
            <span className="h-2.5 w-2.5 rounded-sm bg-cyan-400" />
            下行
          </span>
          <span className="flex items-center gap-1.5">
            <span className="h-2.5 w-2.5 rounded-sm bg-indigo-400" />
            上行
          </span>
        </div>
      </div>

      {points.length === 0 ? (
        <div className="flex h-36 items-center justify-center rounded-lg border border-dashed border-slate-800 text-xs text-slate-500">
          暂无流量记录（后台每分钟自动从 Xray StatsService 采集累加）
        </div>
      ) : (
        <div className="flex h-40 items-end gap-1.5 overflow-x-auto pb-2 pt-2">
          {points.map((p) => {
            const total = p.uplink_bytes + p.downlink_bytes
            const downH = Math.max(total > 0 ? 2 : 0, Math.round((p.downlink_bytes / maxVal) * 100))
            const upH = Math.max(p.uplink_bytes > 0 ? 2 : 0, Math.round((p.uplink_bytes / maxVal) * 100))
            return (
              <div
                key={p.date}
                className="group relative flex h-full min-w-[18px] flex-1 flex-col items-center justify-end gap-1"
                title={`${p.date}\n下行: ${formatBytes(p.downlink_bytes)}\n上行: ${formatBytes(p.uplink_bytes)}\n合计: ${formatBytes(total)}`}
              >
                <div className="flex h-full w-full max-w-[24px] flex-col justify-end overflow-hidden rounded-t bg-slate-800/60">
                  {p.uplink_bytes > 0 && (
                    <div
                      className="w-full bg-indigo-400/90 transition-all group-hover:bg-indigo-300"
                      style={{ height: `${Math.min(100, upH)}%` }}
                    />
                  )}
                  {p.downlink_bytes > 0 && (
                    <div
                      className="w-full bg-cyan-400/90 transition-all group-hover:bg-cyan-300"
                      style={{ height: `${Math.min(100, downH)}%` }}
                    />
                  )}
                </div>
                <span className="text-[10px] text-slate-500">{p.date.slice(5)}</span>
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
