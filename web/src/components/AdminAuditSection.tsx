import { memo } from 'react'
import { AuditLog, formatBytes, formatDateTime, InboundTrafficSummary } from '../api/client'

interface AdminAuditSectionProps {
  inboundTraffic: InboundTrafficSummary[]
  auditLogs: AuditLog[]
}

export const AdminAuditSection = memo(function AdminAuditSection({
  inboundTraffic,
  auditLogs,
}: AdminAuditSectionProps) {
  return (
    <>
      {/* Inbound Traffic */}
      <div className="panel-card p-4 sm:p-5">
        <h3 className="mb-3 text-sm font-semibold">各 Inbound 入站流量统计</h3>
        {inboundTraffic.length === 0 ? (
          <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
            暂无入站流量数据
          </p>
        ) : (
          <>
            <div className="space-y-2.5 md:hidden">
              {inboundTraffic.map((item) => (
                <div key={`${item.server_id}-${item.inbound_tag}`} className="panel-subtle space-y-2 p-3 text-xs">
                  <div className="flex items-center justify-between">
                    <span className="font-mono font-semibold" style={{ color: 'var(--accent-text)' }}>
                      {item.inbound_tag}
                    </span>
                    <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      {item.server_name}
                    </span>
                  </div>
                  <div className="grid grid-cols-3 gap-2 text-[11px]">
                    <div>
                      <span className="block" style={{ color: 'var(--text-muted)' }}>
                        今日
                      </span>
                      <span className="font-semibold">
                        {formatBytes(item.today_uplink_bytes + item.today_downlink_bytes)}
                      </span>
                    </div>
                    <div>
                      <span className="block" style={{ color: 'var(--text-muted)' }}>
                        本月
                      </span>
                      <span className="font-semibold" style={{ color: 'var(--accent-text)' }}>
                        {formatBytes(item.month_uplink_bytes + item.month_downlink_bytes)}
                      </span>
                    </div>
                    <div>
                      <span className="block" style={{ color: 'var(--text-muted)' }}>
                        累计
                      </span>
                      <span className="font-semibold">
                        {formatBytes(item.total_uplink_bytes + item.total_downlink_bytes)}
                      </span>
                    </div>
                  </div>
                </div>
              ))}
            </div>
            <div className="hidden overflow-x-auto md:block">
              <table className="w-full text-left text-xs">
                <thead>
                  <tr className="border-b" style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}>
                    <th className="py-2 pr-4 font-medium">服务器</th>
                    <th className="py-2 pr-4 font-medium">Inbound Tag</th>
                    <th className="py-2 pr-4 font-medium">今日流量</th>
                    <th className="py-2 pr-4 font-medium">本月流量</th>
                    <th className="py-2 font-medium">历史累计</th>
                  </tr>
                </thead>
                <tbody>
                  {inboundTraffic.map((item) => (
                    <tr
                      key={`${item.server_id}-${item.inbound_tag}`}
                      className="border-b last:border-b-0"
                      style={{ borderColor: 'var(--border)' }}
                    >
                      <td className="py-2.5 pr-4">{item.server_name}</td>
                      <td className="py-2.5 pr-4 font-mono" style={{ color: 'var(--accent-text)' }}>
                        {item.inbound_tag}
                      </td>
                      <td className="py-2.5 pr-4">{formatBytes(item.today_uplink_bytes + item.today_downlink_bytes)}</td>
                      <td className="py-2.5 pr-4 font-medium" style={{ color: 'var(--accent-text)' }}>
                        {formatBytes(item.month_uplink_bytes + item.month_downlink_bytes)}
                      </td>
                      <td className="py-2.5">{formatBytes(item.total_uplink_bytes + item.total_downlink_bytes)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </>
        )}
      </div>

      {/* Audit Logs */}
      <div className="panel-card p-4 sm:p-5">
        <h3 className="mb-3 text-sm font-semibold">最近操作审计日志</h3>

        <div className="space-y-2 md:hidden">
          {auditLogs.map((l) => (
            <div key={l.id} className="panel-subtle space-y-1 p-3 text-xs">
              <div className="flex flex-wrap items-center justify-between gap-1.5">
                <span className="font-mono font-semibold" style={{ color: 'var(--accent-text)' }}>
                  {l.action}
                </span>
                <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  {formatDateTime(l.created_at)}
                </span>
              </div>
              <p className="truncate text-[11px]">
                {l.actor_email} → {l.target}
              </p>
              {l.detail && (
                <p className="truncate text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  {l.detail}
                </p>
              )}
            </div>
          ))}
        </div>

        <div className="hidden overflow-x-auto md:block">
          <table className="w-full text-left text-xs">
            <thead>
              <tr className="border-b" style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}>
                <th className="py-2 pr-4 font-medium">时间</th>
                <th className="py-2 pr-4 font-medium">操作者</th>
                <th className="py-2 pr-4 font-medium">动作</th>
                <th className="py-2 pr-4 font-medium">对象</th>
                <th className="py-2 font-medium">详情</th>
              </tr>
            </thead>
            <tbody>
              {auditLogs.map((l) => (
                <tr key={l.id} className="border-b last:border-b-0" style={{ borderColor: 'var(--border)' }}>
                  <td className="py-2 pr-4 whitespace-nowrap" style={{ color: 'var(--text-muted)' }}>
                    {formatDateTime(l.created_at)}
                  </td>
                  <td className="py-2 pr-4">{l.actor_email}</td>
                  <td className="py-2 pr-4 font-mono" style={{ color: 'var(--accent-text)' }}>
                    {l.action}
                  </td>
                  <td className="py-2 pr-4">{l.target}</td>
                  <td className="py-2" style={{ color: 'var(--text-muted)' }}>
                    {l.detail}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    </>
  )
})
