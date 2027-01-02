<script lang="ts">
  import { onMount } from 'svelte'
  import Activity from '@lucide/svelte/icons/activity'
  import AlertTriangle from '@lucide/svelte/icons/alert-triangle'
  import Radio from '@lucide/svelte/icons/radio'
  import RefreshCw from '@lucide/svelte/icons/refresh-cw'
  import Server from '@lucide/svelte/icons/server'
  import Users from '@lucide/svelte/icons/users'
  import { formatBytes } from '../api/client'
  import AdminNodesTab from '../components/AdminNodesTab.svelte'
  import AdminServersTab from '../components/AdminServersTab.svelte'
  import AdminUsersTab from '../components/AdminUsersTab.svelte'
  import { adminStore } from '../stores/admin.svelte'
  import { routerStore } from '../stores/router.svelte'

  interface Props {
    currentUserId: number
  }

  let { currentUserId }: Props = $props()

  function subTabStyle(active: boolean): string {
    return active
      ? 'background-color: var(--accent-soft); color: var(--accent-text); border: 1px solid var(--accent-border)'
      : 'background-color: var(--surface); color: var(--text-muted); border: 1px solid var(--border)'
  }

  onMount(() => {
    adminStore.activate()
  })

  const data = $derived(adminStore.data)
  const online = $derived(adminStore.online)
  const subTab = $derived(routerStore.adminSubTab)
</script>

{#if !data && !adminStore.loading}
  <div class="panel-card mx-auto max-w-lg p-6 text-center">
    <div
      class="mx-auto flex h-11 w-11 items-center justify-center rounded-xl"
      style="background-color: var(--danger-soft); border: 1px solid var(--danger-border); color: var(--danger)"
    >
      <AlertTriangle class="h-5 w-5" />
    </div>
    <h2 class="mt-3 text-base font-semibold">加载管理后台失败</h2>
    <p class="mt-1.5 text-xs leading-relaxed" style="color: var(--text-muted)">
      {adminStore.loadError || '网络波动或服务暂不可达，请稍后重试。'}
    </p>
    <button
      type="button"
      onclick={() => {
        adminStore.loading = true
        adminStore.loadError = null
        void adminStore.loadOverview()
      }}
      class="btn-primary mt-4 inline-flex items-center gap-1.5 px-4 py-2 text-xs"
    >
      <RefreshCw class="h-3.5 w-3.5" />
      重新加载
    </button>
  </div>
{:else if adminStore.loading || !data}
  <div class="space-y-4 sm:space-y-6">
    <div class="flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
      <div class="grid grid-cols-3 gap-1.5 sm:flex sm:gap-2">
        {#each [0, 1, 2] as i (i)}
          <div class="skeleton h-9 w-full sm:h-8 sm:w-24"></div>
        {/each}
      </div>
      <div class="skeleton h-9 w-full sm:w-44"></div>
    </div>
    <div class="grid grid-cols-2 gap-3 sm:grid-cols-3 sm:gap-4 lg:grid-cols-5">
      {#each [0, 1, 2, 3, 4] as i (i)}
        <div
          class="panel-card space-y-2 p-3.5 sm:p-4 {i === 0 ? 'col-span-2 sm:col-span-1' : ''}"
        >
          <div class="skeleton h-3 w-20"></div>
          <div class="skeleton h-6 w-24"></div>
          <div class="skeleton h-3 w-28"></div>
        </div>
      {/each}
    </div>
    <div class="panel-card space-y-3 p-5">
      <div class="flex items-center justify-between">
        <div class="skeleton h-4 w-40"></div>
        <div class="skeleton h-7 w-28"></div>
      </div>
      <div class="skeleton h-20 w-full"></div>
    </div>
    <div class="panel-card space-y-3 p-5">
      <div class="skeleton h-4 w-32"></div>
      <div class="space-y-2.5">
        {#each [0, 1, 2] as i (i)}
          <div class="skeleton h-12 w-full"></div>
        {/each}
      </div>
    </div>
  </div>
{:else}
  {const gt = $derived(data.global_traffic_totals)}
  <div class="space-y-4 sm:space-y-6">
    <!-- Top sub-navigation + Sync button -->
    <div
      class="flex flex-col gap-2.5 sm:flex-row sm:flex-wrap sm:items-center sm:justify-between sm:gap-3"
    >
      <div class="grid grid-cols-3 gap-1.5 tabular-nums sm:flex sm:flex-wrap sm:items-center sm:gap-2">
        <button
          type="button"
          aria-current={subTab === 'users' ? 'page' : undefined}
          onclick={() => routerStore.setAdminSubTab('users')}
          style={subTabStyle(subTab === 'users')}
          class="inline-flex min-h-[38px] items-center justify-center gap-1 rounded-lg px-2 py-1.5 text-[11px] font-medium transition sm:min-h-0 sm:gap-1.5 sm:px-3 sm:text-xs"
        >
          <Users class="h-3.5 w-3.5 shrink-0" />
          <span class="truncate">用户({data.users.length})</span>
        </button>
        <button
          type="button"
          aria-current={subTab === 'nodes' ? 'page' : undefined}
          onclick={() => routerStore.setAdminSubTab('nodes')}
          style={subTabStyle(subTab === 'nodes')}
          class="inline-flex min-h-[38px] items-center justify-center gap-1 rounded-lg px-2 py-1.5 text-[11px] font-medium transition sm:min-h-0 sm:gap-1.5 sm:px-3 sm:text-xs"
        >
          <Server class="h-3.5 w-3.5 shrink-0" />
          <span class="truncate">模板({data.nodes.length})</span>
        </button>
        <button
          type="button"
          aria-current={subTab === 'servers' ? 'page' : undefined}
          onclick={() => routerStore.setAdminSubTab('servers')}
          style={subTabStyle(subTab === 'servers')}
          class="inline-flex min-h-[38px] items-center justify-center gap-1 rounded-lg px-2 py-1.5 text-[11px] font-medium transition sm:min-h-0 sm:gap-1.5 sm:px-3 sm:text-xs"
        >
          <Activity class="h-3.5 w-3.5 shrink-0" />
          <span class="truncate">
            入站({adminStore.enabledInboundsCount}/{data.server_inbounds.length})
          </span>
        </button>
      </div>

      <button
        type="button"
        disabled={adminStore.syncing}
        onclick={() => void adminStore.syncNow()}
        class="btn-primary inline-flex w-full items-center justify-center gap-1.5 px-3.5 py-2.5 text-xs sm:w-auto sm:py-2"
      >
        <RefreshCw class="h-3.5 w-3.5 {adminStore.syncing ? 'motion-safe:animate-spin' : ''}" />
        立即同步 Xray & 采集流量
      </button>
    </div>

    <!-- Global Metrics Bar -->
    <div class="grid grid-cols-2 gap-3 tabular-nums sm:grid-cols-3 sm:gap-4 lg:grid-cols-5">
      <div
        class="panel-card col-span-2 p-3.5 sm:col-span-1 sm:p-4"
        style="border-color: var(--ok-border); background-color: var(--ok-soft)"
      >
        <div class="flex items-center justify-between">
          <p class="text-xs font-medium" style="color: var(--ok)">当前实时在线</p>
          <Radio class="h-3.5 w-3.5" style="color: var(--ok)" />
        </div>
        <p class="mt-1 text-lg font-bold tracking-tight sm:mt-1.5 sm:text-xl" style="color: var(--ok)">
          {online ? `${online.online_users_count} 人` : '—'}
        </p>
        <p class="mt-1 text-[11px]" style="color: var(--text-muted)">
          {online ? `活跃 IP ${online.online_ips_count} 个` : '查询 Xray 中...'}
        </p>
      </div>

      <div class="panel-card p-3.5 sm:p-4">
        <p class="text-xs" style="color: var(--text-muted)">全站今日流量</p>
        <p class="mt-1 text-lg font-bold tracking-tight sm:mt-1.5 sm:text-xl">
          {formatBytes(gt.today_uplink_bytes + gt.today_downlink_bytes)}
        </p>
        <p class="mt-1 text-[11px]" style="color: var(--text-muted)">
          ↑ {formatBytes(gt.today_uplink_bytes)} · ↓ {formatBytes(gt.today_downlink_bytes)}
        </p>
      </div>

      <div class="panel-card p-3.5 sm:p-4">
        <p class="text-xs" style="color: var(--text-muted)">全站本月流量</p>
        <p
          class="mt-1 text-lg font-bold tracking-tight sm:mt-1.5 sm:text-xl"
          style="color: var(--accent-text)"
        >
          {formatBytes(gt.month_uplink_bytes + gt.month_downlink_bytes)}
        </p>
        <p class="mt-1 text-[11px]" style="color: var(--text-muted)">
          ↑ {formatBytes(gt.month_uplink_bytes)} · ↓ {formatBytes(gt.month_downlink_bytes)}
        </p>
      </div>

      <div class="panel-card p-3.5 sm:p-4">
        <p class="text-xs" style="color: var(--text-muted)">全站历史总流量</p>
        <p class="mt-1 text-lg font-bold tracking-tight sm:mt-1.5 sm:text-xl">
          {formatBytes(gt.total_uplink_bytes + gt.total_downlink_bytes)}
        </p>
        <p class="mt-1 text-[11px]" style="color: var(--text-muted)">
          启用用户 {adminStore.enabledUsersCount} / {data.users.length}
        </p>
      </div>

      <div class="panel-card p-3.5 sm:p-4">
        <p class="text-xs" style="color: var(--text-muted)">已启用 Xray 入站</p>
        <p class="mt-1 text-lg font-bold tracking-tight sm:mt-1.5 sm:text-xl" style="color: var(--ok)">
          {adminStore.enabledInboundsCount} / {data.server_inbounds.length} 个
        </p>
        <p class="mt-1 text-[11px]" style="color: var(--text-muted)">
          就绪模板 {adminStore.readyNodesCount} / {data.nodes.length} 条
        </p>
      </div>
    </div>

    {#if subTab === 'users'}
      <AdminUsersTab {currentUserId} {data} />
    {:else if subTab === 'nodes'}
      <AdminNodesTab {data} onNavigateToServers={() => routerStore.setAdminSubTab('servers')} />
    {:else if subTab === 'servers'}
      <AdminServersTab {data} />
    {/if}
  </div>
{/if}
