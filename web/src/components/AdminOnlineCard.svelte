<script lang="ts">
  import RefreshCw from '@lucide/svelte/icons/refresh-cw'
  import type { OnlineSnapshot } from '../api/admin'
  import { formatDateTime } from '../api/client'
  import type { LiveStatus } from '../utils/favicon'

  interface Props {
    online: OnlineSnapshot | null
    loadingOnline: boolean
    autoRefreshOnline: boolean
    streamState: LiveStatus
    onToggleAutoRefresh: (enabled: boolean) => void
    onRefresh: () => void
  }

  let {
    online,
    loadingOnline,
    autoRefreshOnline,
    streamState,
    onToggleAutoRefresh,
    onRefresh,
  }: Props = $props()

  const COLLAPSED_LIMIT = 6
  let showAllOnlineUsers = $state(false)

  const visibleUsers = $derived(
    online ? (showAllOnlineUsers ? online.users : online.users.slice(0, COLLAPSED_LIMIT)) : [],
  )

  const dotColor = $derived(
    streamState === 'live'
      ? 'var(--ok)'
      : streamState === 'disconnected'
        ? 'var(--danger)'
        : streamState === 'paused'
          ? 'var(--text-muted)'
          : 'var(--warn)',
  )

  const badgeBg = $derived(
    streamState === 'live'
      ? 'var(--ok-soft)'
      : streamState === 'disconnected'
        ? 'var(--danger-soft)'
        : streamState === 'paused'
          ? 'var(--surface-subtle)'
          : 'var(--warn-soft)',
  )
  const badgeBorder = $derived(
    streamState === 'live'
      ? 'var(--ok-border)'
      : streamState === 'disconnected'
        ? 'var(--danger-border)'
        : streamState === 'paused'
          ? 'var(--border)'
          : 'var(--warn-border)',
  )
  const badgeLabel = $derived(
    streamState === 'live'
      ? 'SSE 实时'
      : streamState === 'connecting'
        ? '连接中…'
        : streamState === 'reconnecting'
          ? '重连中…'
          : streamState === 'disconnected'
            ? '已断开'
            : '已暂停',
  )
</script>

<div class="panel-card min-w-0 p-4 sm:p-5">
  <div class="mb-3 flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
    <div class="min-w-0 flex-1">
      <div class="flex flex-wrap items-center gap-2">
        <span class="relative flex h-2.5 w-2.5 shrink-0 items-center justify-center">
          {#if streamState === 'live'}
            <span
              class="absolute inline-flex h-full w-full motion-safe:animate-ping rounded-full opacity-60"
              style="background-color: var(--ok)"
            ></span>
          {/if}
          <span class="relative inline-flex h-2 w-2 rounded-full" style:background-color={dotColor}></span>
        </span>
        <h3 class="text-sm font-semibold">实时在线用户与活跃 IP</h3>
        <span
          class="inline-flex items-center whitespace-nowrap rounded-full px-2 py-1 text-[10px] font-medium leading-[1.15]"
          data-tip="通过单条 SSE 实时推送在线状态、节点对账、流量采集与审计动态，切至后台自动暂停"
          data-tip-align="left"
          style:background-color={badgeBg}
          style:color={dotColor}
          style:border="1px solid {badgeBorder}"
        >
          {badgeLabel}
        </span>
      </div>
      <p class="mt-0.5 wrap-anywhere text-[11px]" style="color: var(--text-muted)">
        来自 Xray <code>GetUsersStats</code>（需开启 <code>statsUserOnline: true</code>）
        {#if online?.timestamp}
          · 最近更新：{formatDateTime(online.timestamp)}
        {/if}
      </p>
    </div>
    <div class="flex shrink-0 flex-wrap items-center justify-between gap-3 sm:justify-end">
      <label
        class="inline-flex cursor-pointer items-center gap-2 text-xs select-none"
        style="color: var(--text-muted)"
        data-tip="开启后通过 SSE 实时推送在线与后台变更，切后台自动断开省资源"
        data-tip-align="right"
      >
        <input
          type="checkbox"
          class="panel-switch"
          checked={autoRefreshOnline}
          onchange={(e) => onToggleAutoRefresh(e.currentTarget.checked)}
        />
        实时推送
      </label>
      <button
        type="button"
        disabled={loadingOnline}
        onclick={onRefresh}
        class="btn-secondary inline-flex items-center gap-1 px-2.5 py-1.5 text-xs"
      >
        <RefreshCw class="h-3 w-3 {loadingOnline ? 'motion-safe:animate-spin' : ''}" />
        刷新在线
      </button>
    </div>
  </div>

  {#if online?.errors && online.errors.length > 0}
    <div
      class="mb-3 wrap-anywhere rounded-lg px-3 py-2 text-xs"
      style="background-color: var(--warn-soft); border: 1px solid var(--warn-border); color: var(--warn)"
    >
      部分 Xray 服务端在线状态查询异常：{online.errors.join('；')}
    </div>
  {/if}

  {#if !online || online.users.length === 0}
    <p
      class="rounded-lg border border-dashed px-4 py-5 text-center text-xs leading-relaxed"
      style="border-color: var(--border); color: var(--text-muted)"
    >
      当前暂无在线用户（或 Xray 尚未开启 statsUserOnline）
    </p>
  {:else}
    <div class="grid grid-cols-1 gap-2.5 sm:gap-3 md:grid-cols-2">
      {#each visibleUsers as ou (ou.user_id)}
        <div class="panel-subtle min-w-0 overflow-hidden p-3 sm:p-3.5" style="border-color: var(--ok-border)">
          <div class="flex min-w-0 items-center justify-between gap-2">
            <span class="min-w-0 flex-1 truncate text-xs font-semibold" title={ou.email}>
              {ou.email}
            </span>
            <span
              class="inline-flex shrink-0 items-center whitespace-nowrap rounded-full px-2 py-1 text-[11px] font-medium leading-[1.15] tabular-nums"
              style="background-color: var(--ok-soft); color: var(--ok)"
            >
              {ou.online_count} 个活跃 IP
            </span>
          </div>
          {#if ou.ips.length > 0}
            <div class="mt-2.5 flex flex-wrap gap-1.5">
              {#each ou.ips as item (`${item.server_id}-${item.ip}`)}
                <span
                  title={item.last_seen_unix > 0
                    ? `${item.ip} (${item.server_name}) · 最近活跃：${formatDateTime(new Date(item.last_seen_unix * 1000).toISOString())}`
                    : `${item.ip} (${item.server_name})`}
                  class="inline-flex max-w-full min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 rounded px-2 py-1 font-mono text-[11px] leading-snug"
                  style="background-color: var(--surface); border: 1px solid var(--border); color: var(--accent-text)"
                >
                  <span class="min-w-0 break-all">{item.ip}</span>
                  <span class="max-w-full shrink-0 truncate font-sans text-[10px]" style="color: var(--text-muted)">
                    {item.server_name}
                  </span>
                </span>
              {/each}
            </div>
          {:else}
            <p class="mt-2 text-[11px]" style="color: var(--text-muted)">
              当前 Xray 版本仅返回在线计数，未返回 IP 列表
            </p>
          {/if}
        </div>
      {/each}
    </div>
    {#if online.users.length > COLLAPSED_LIMIT}
      <button
        type="button"
        onclick={() => (showAllOnlineUsers = !showAllOnlineUsers)}
        class="btn-secondary mt-3 w-full py-1.5 text-center text-xs"
      >
        {showAllOnlineUsers
          ? `收起在线列表（仅展示前 ${COLLAPSED_LIMIT} 位）`
          : `展开全部 ${online.users.length} 位在线用户（还有 ${online.users.length - COLLAPSED_LIMIT} 位）`}
      </button>
    {/if}
  {/if}
</div>
