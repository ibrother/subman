<script lang="ts">
  import type { AuditLog, InboundTrafficSummary } from '../api/admin'
  import { formatBytes, formatDateTime } from '../api/client'

  interface Props {
    inboundTraffic: InboundTrafficSummary[]
    auditLogs: AuditLog[]
  }

  let { inboundTraffic, auditLogs }: Props = $props()
</script>

<!-- Inbound Traffic -->
<div class="panel-card p-4 sm:p-5">
  <h3 class="mb-3 text-sm font-semibold">各 Inbound 入站流量统计</h3>
  {#if inboundTraffic.length === 0}
    <p class="text-xs" style="color: var(--text-muted)">暂无入站流量数据</p>
  {:else}
    <div class="space-y-2.5 md:hidden">
      {#each inboundTraffic as item (`${item.server_id}-${item.inbound_tag}`)}
        <div class="panel-subtle space-y-2 p-3 text-xs tabular-nums">
          <div class="flex items-center justify-between gap-2">
            <span class="min-w-0 truncate font-mono font-semibold" style="color: var(--accent-text)">
              {item.inbound_tag}
            </span>
            <span class="min-w-0 truncate text-[11px]" style="color: var(--text-muted)">
              {item.server_name}
            </span>
          </div>
          <div class="grid grid-cols-3 gap-2 text-[11px]">
            <div>
              <span class="block" style="color: var(--text-muted)">今日</span>
              <span class="font-semibold">
                {formatBytes(item.today_uplink_bytes + item.today_downlink_bytes)}
              </span>
            </div>
            <div>
              <span class="block" style="color: var(--text-muted)">本月</span>
              <span class="font-semibold" style="color: var(--accent-text)">
                {formatBytes(item.month_uplink_bytes + item.month_downlink_bytes)}
              </span>
            </div>
            <div>
              <span class="block" style="color: var(--text-muted)">累计</span>
              <span class="font-semibold">
                {formatBytes(item.total_uplink_bytes + item.total_downlink_bytes)}
              </span>
            </div>
          </div>
        </div>
      {/each}
    </div>
    <div class="hidden overflow-x-auto md:block">
      <table class="w-full text-left text-xs tabular-nums">
        <thead>
          <tr class="border-b" style="border-color: var(--border); color: var(--text-muted)">
            <th class="py-2 pr-4 font-medium">服务器</th>
            <th class="py-2 pr-4 font-medium">Inbound Tag</th>
            <th class="py-2 pr-4 font-medium">今日流量</th>
            <th class="py-2 pr-4 font-medium">本月流量</th>
            <th class="py-2 font-medium">历史累计</th>
          </tr>
        </thead>
        <tbody>
          {#each inboundTraffic as item (`${item.server_id}-${item.inbound_tag}`)}
            <tr class="border-b last:border-b-0" style="border-color: var(--border)">
              <td class="py-2.5 pr-4">{item.server_name}</td>
              <td class="py-2.5 pr-4 font-mono" style="color: var(--accent-text)">
                {item.inbound_tag}
              </td>
              <td class="py-2.5 pr-4">{formatBytes(item.today_uplink_bytes + item.today_downlink_bytes)}</td>
              <td class="py-2.5 pr-4 font-medium" style="color: var(--accent-text)">
                {formatBytes(item.month_uplink_bytes + item.month_downlink_bytes)}
              </td>
              <td class="py-2.5">{formatBytes(item.total_uplink_bytes + item.total_downlink_bytes)}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</div>

<!-- Audit Logs -->
<div class="panel-card p-4 sm:p-5">
  <h3 class="mb-3 text-sm font-semibold">最近操作审计日志</h3>

  <div class="space-y-2 md:hidden">
    {#each auditLogs as l (l.id)}
      <div class="panel-subtle space-y-1 p-3 text-xs">
        <div class="flex flex-wrap items-center justify-between gap-1.5">
          <span class="font-mono font-semibold" style="color: var(--accent-text)">
            {l.action}
          </span>
          <span class="text-[11px] tabular-nums" style="color: var(--text-muted)">
            {formatDateTime(l.created_at)}
          </span>
        </div>
        <p class="truncate text-[11px]">{l.actor_email} → {l.target}</p>
        {#if l.detail}
          <p class="truncate text-[11px]" style="color: var(--text-muted)">{l.detail}</p>
        {/if}
      </div>
    {/each}
  </div>

  <div class="hidden overflow-x-auto md:block">
    <table class="w-full text-left text-xs">
      <thead>
        <tr class="border-b" style="border-color: var(--border); color: var(--text-muted)">
          <th class="py-2 pr-4 font-medium">时间</th>
          <th class="py-2 pr-4 font-medium">操作者</th>
          <th class="py-2 pr-4 font-medium">动作</th>
          <th class="py-2 pr-4 font-medium">对象</th>
          <th class="py-2 font-medium">详情</th>
        </tr>
      </thead>
      <tbody>
          {#each auditLogs as l (l.id)}
            <tr class="border-b last:border-b-0" style="border-color: var(--border)">
              <td class="py-2 pr-4 whitespace-nowrap tabular-nums" style="color: var(--text-muted)">
                {formatDateTime(l.created_at)}
              </td>
              <td class="py-2 pr-4">{l.actor_email}</td>
              <td class="py-2 pr-4 font-mono" style="color: var(--accent-text)">{l.action}</td>
              <td class="py-2 pr-4">{l.target}</td>
              <td class="max-w-md wrap-anywhere py-2" style="color: var(--text-muted)">{l.detail}</td>
            </tr>
          {/each}
      </tbody>
    </table>
  </div>
</div>
