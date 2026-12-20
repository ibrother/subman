import { memo, useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { formatDateTime, OnlineSnapshot } from '../api/client'
import { LiveStatus } from '../utils/favicon'

interface AdminOnlineCardProps {
  online: OnlineSnapshot | null
  loadingOnline: boolean
  autoRefreshOnline: boolean
  streamState: LiveStatus
  onToggleAutoRefresh: (enabled: boolean) => void
  onRefresh: () => void
}

const COLLAPSED_LIMIT = 6

export const AdminOnlineCard = memo(function AdminOnlineCard({
  online,
  loadingOnline,
  autoRefreshOnline,
  streamState,
  onToggleAutoRefresh,
  onRefresh,
}: AdminOnlineCardProps) {
  const [showAllOnlineUsers, setShowAllOnlineUsers] = useState(false)

  return (
    <div className="panel-card min-w-0 p-4 sm:p-5">
      <div className="mb-3 flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <span className="relative flex h-2.5 w-2.5 shrink-0 items-center justify-center">
              {streamState === 'live' && (
                <span
                  className="absolute inline-flex h-full w-full motion-safe:animate-ping rounded-full opacity-60"
                  style={{ backgroundColor: 'var(--ok)' }}
                />
              )}
              <span
                className="relative inline-flex h-2 w-2 rounded-full"
                style={{
                  backgroundColor:
                    streamState === 'live'
                      ? 'var(--ok)'
                      : streamState === 'disconnected'
                        ? 'var(--danger)'
                        : streamState === 'paused'
                          ? 'var(--text-muted)'
                          : 'var(--warn)',
                }}
              />
            </span>
            <h3 className="text-sm font-semibold">实时在线用户与活跃 IP</h3>
            <span
              className="rounded-full px-2 py-0.5 text-[10px] font-medium whitespace-nowrap"
              data-tip="通过单条 SSE 实时推送在线状态、节点对账、流量采集与审计动态，切至后台自动暂停"
              data-tip-align="left"
              style={
                streamState === 'live'
                  ? { backgroundColor: 'var(--ok-soft)', color: 'var(--ok)', border: '1px solid var(--ok-border)' }
                  : streamState === 'disconnected'
                    ? { backgroundColor: 'var(--danger-soft)', color: 'var(--danger)', border: '1px solid var(--danger-border)' }
                    : streamState === 'paused'
                      ? { backgroundColor: 'var(--surface-subtle)', color: 'var(--text-muted)', border: '1px solid var(--border)' }
                      : { backgroundColor: 'var(--warn-soft)', color: 'var(--warn)', border: '1px solid var(--warn-border)' }
              }
            >
              {streamState === 'live'
                ? 'SSE 实时'
                : streamState === 'connecting'
                  ? '连接中…'
                  : streamState === 'reconnecting'
                    ? '重连中…'
                    : streamState === 'disconnected'
                      ? '已断开'
                      : '已暂停'}
            </span>
          </div>
          <p className="mt-0.5 break-words text-[11px]" style={{ color: 'var(--text-muted)' }}>
            来自 Xray <code>GetUsersStats</code>（自动兼容旧版，需开启 <code>statsUserOnline: true</code>）
            {online?.timestamp ? ` · 最近更新：${formatDateTime(online.timestamp)}` : ''}
          </p>
        </div>
        <div className="flex shrink-0 flex-wrap items-center justify-between gap-3 sm:justify-end">
          <label
            className="inline-flex cursor-pointer items-center gap-2 text-xs select-none"
            style={{ color: 'var(--text-muted)' }}
            data-tip="开启后通过 SSE 实时推送在线与后台变更，切后台自动断开省资源"
            data-tip-align="right"
          >
            <input
              type="checkbox"
              className="panel-switch"
              checked={autoRefreshOnline}
              onChange={(e) => onToggleAutoRefresh(e.target.checked)}
            />
            实时推送
          </label>
          <button
            type="button"
            disabled={loadingOnline}
            onClick={onRefresh}
            className="btn-secondary inline-flex items-center gap-1 px-2.5 py-1.5 text-xs"
          >
            <RefreshCw className={`h-3 w-3 ${loadingOnline ? 'animate-spin' : ''}`} />
            刷新在线
          </button>
        </div>
      </div>

      {online?.errors && online.errors.length > 0 && (
        <div
          className="mb-3 break-words rounded-lg px-3 py-2 text-xs"
          style={{ backgroundColor: 'var(--warn-soft)', border: '1px solid var(--warn-border)', color: 'var(--warn)' }}
        >
          部分 Xray 服务端在线状态查询异常：{online.errors.join('；')}
        </div>
      )}

      {!online || online.users.length === 0 ? (
        <p
          className="rounded-lg border border-dashed px-4 py-5 text-center text-xs leading-relaxed"
          style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}
        >
          当前暂无在线用户（或 Xray 尚未开启 statsUserOnline）
        </p>
      ) : (
        <>
          <div className="grid grid-cols-1 gap-2.5 sm:gap-3 md:grid-cols-2">
            {(showAllOnlineUsers ? online.users : online.users.slice(0, COLLAPSED_LIMIT)).map((ou) => (
              <div
                key={ou.user_id}
                className="panel-subtle min-w-0 overflow-hidden p-3 sm:p-3.5"
                style={{ borderColor: 'var(--ok-border)' }}
              >
                <div className="flex min-w-0 items-center justify-between gap-2">
                  <span className="min-w-0 flex-1 truncate text-xs font-semibold" title={ou.email}>
                    {ou.email}
                  </span>
                  <span
                    className="shrink-0 whitespace-nowrap rounded-full px-2 py-0.5 text-[11px] font-medium"
                    style={{ backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }}
                  >
                    {ou.online_count} 个活跃 IP
                  </span>
                </div>
                {ou.ips.length > 0 ? (
                  <div className="mt-2.5 flex flex-wrap gap-1.5">
                    {ou.ips.map((item) => (
                      <span
                        key={`${item.server_id}-${item.ip}`}
                        title={
                          item.last_seen_unix > 0
                            ? `${item.ip} (${item.server_name}) · 最近活跃：${new Date(item.last_seen_unix * 1000).toLocaleString('zh-CN', { hour12: false })}`
                            : `${item.ip} (${item.server_name})`
                        }
                        className="inline-flex max-w-full min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 rounded px-2 py-1 font-mono text-[11px] leading-snug"
                        style={{ backgroundColor: 'var(--surface)', border: '1px solid var(--border)', color: 'var(--accent-text)' }}
                      >
                        <span className="min-w-0 break-all">{item.ip}</span>
                        <span className="max-w-full shrink-0 truncate font-sans text-[10px]" style={{ color: 'var(--text-muted)' }}>
                          {item.server_name}
                        </span>
                      </span>
                    ))}
                  </div>
                ) : (
                  <p className="mt-2 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    当前 Xray 版本仅返回在线计数，未返回 IP 列表
                  </p>
                )}
              </div>
            ))}
          </div>
          {online.users.length > COLLAPSED_LIMIT && (
            <button
              type="button"
              onClick={() => setShowAllOnlineUsers((prev) => !prev)}
              className="btn-secondary mt-3 w-full py-1.5 text-center text-xs"
            >
              {showAllOnlineUsers
                ? `收起在线列表（仅展示前 ${COLLAPSED_LIMIT} 位）`
                : `展开全部 ${online.users.length} 位在线用户（还有 ${online.users.length - COLLAPSED_LIMIT} 位）`}
            </button>
          )}
        </>
      )}
    </div>
  )
})
