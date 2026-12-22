<script lang="ts">
  import Link2 from '@lucide/svelte/icons/link-2'
  import Search from '@lucide/svelte/icons/search'
  import Shield from '@lucide/svelte/icons/shield'
  import Trash2 from '@lucide/svelte/icons/trash-2'
  import X from '@lucide/svelte/icons/x'
  import { on } from 'svelte/events'
  import { MediaQuery, SvelteSet } from 'svelte/reactivity'
  import {
    adminApi,
    type AdminOverviewResponse,
    type OnlineUser,
    type UserAdminView,
  } from '../api/admin'
  import { formatBytes, formatDateTime, getBrowserTimezone } from '../api/client'
  import { adminStore } from '../stores/admin.svelte'
  import { confirmStore } from '../stores/confirm.svelte'
  import { sessionStore } from '../stores/session.svelte'
  import { toastStore } from '../stores/toast.svelte'
  import AdminOnlineCard from './AdminOnlineCard.svelte'
  import TrafficChart from './TrafficChart.svelte'

  type UserStatusFilter = 'all' | 'online' | 'offline' | 'disabled'

  interface Props {
    currentUserId: number
    data: AdminOverviewResponse
  }

  let { currentUserId, data }: Props = $props()

  const FOCUSABLE_SELECTOR =
    'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

  let userSearch = $state('')
  let userStatusFilter = $state<UserStatusFilter>('all')

  // User Inbound binding modal state (with smooth 155ms exit transition)
  let managingUser = $state<UserAdminView | null>(null)
  let managingUserLeaving = $state(false)
  let managingUserInbounds = $state<number[]>([])
  let savingUserInbounds = $state(false)
  const busyUserIds = new SvelteSet<number>()
  const desktopQuery = new MediaQuery('(min-width: 1024px)', true)

  let modalPanelEl = $state<HTMLDivElement | null>(null)
  let modalTriggerEl: HTMLElement | null = null
  let modalExitTimer: number | null = null

  const isActorSeedAdmin = $derived(Boolean(sessionStore.me?.user.is_seed_admin))

  function isProtectedFromCoAdmin(u: UserAdminView): boolean {
    if (isActorSeedAdmin) return false
    return u.is_seed_admin || (u.role === 'admin' && u.id !== currentUserId)
  }

  $effect(() => {
    return () => {
      if (modalExitTimer !== null) {
        window.clearTimeout(modalExitTimer)
      }
    }
  })

  function closeUserInboundsModal() {
    managingUserLeaving = true
    if (modalExitTimer !== null) {
      window.clearTimeout(modalExitTimer)
    }
    modalExitTimer = window.setTimeout(() => {
      modalExitTimer = null
      managingUser = null
      managingUserLeaving = false
      modalTriggerEl?.focus?.()
      modalTriggerEl = null
    }, 155)
  }

  $effect(() => {
    if (!managingUser) return
    const prevOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    const firstFocusable = modalPanelEl?.querySelector<HTMLElement>(FOCUSABLE_SELECTOR)
    firstFocusable?.focus()
    return () => {
      document.body.style.overflow = prevOverflow
    }
  })

  $effect(() => {
    if (!managingUser) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !savingUserInbounds && !managingUserLeaving) {
        closeUserInboundsModal()
        return
      }
      if (e.key === 'Tab' && modalPanelEl) {
        const focusables = Array.from(modalPanelEl.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR))
        if (focusables.length === 0) {
          e.preventDefault()
          modalPanelEl.focus()
          return
        }
        const first = focusables[0]
        const last = focusables[focusables.length - 1]
        const active = document.activeElement
        if (e.shiftKey) {
          if (active === first || !modalPanelEl.contains(active)) {
            e.preventDefault()
            last.focus()
          }
        } else if (active === last || !modalPanelEl.contains(active)) {
          e.preventDefault()
          first.focus()
        }
      }
    }
    return on(window, 'keydown', onKeyDown)
  })

  async function handleAdminToggleUser(u: UserAdminView) {
    if (busyUserIds.has(u.id)) return
    const wasEnabled = u.enabled
    busyUserIds.add(u.id)
    try {
      const res = await adminApi.toggleUser(u.id, !wasEnabled)
      adminStore.patchUser(u.id, { enabled: res.user?.enabled ?? !wasEnabled })
      toastStore.show(
        res.sync_warning || `已${wasEnabled ? '禁用并踢出' : '启用'} ${u.email}`,
        res.sync_warning ? 'warn' : 'ok',
      )
    } catch (e) {
      sessionStore.handleMutationError(e, '操作失败', { checkForbidden: true })
    } finally {
      busyUserIds.delete(u.id)
    }
  }

  async function handleAdminSetUserRole(u: UserAdminView) {
    if (busyUserIds.has(u.id)) return
    const nextRole = u.role === 'admin' ? 'user' : 'admin'
    busyUserIds.add(u.id)
    try {
      const res = await adminApi.setUserRole(u.id, nextRole)
      adminStore.patchUser(u.id, { role: res.user?.role ?? nextRole })
      toastStore.show(`已将 ${u.email} 设为 ${nextRole}`, 'ok')
    } catch (e) {
      sessionStore.handleMutationError(e, '操作失败', { checkForbidden: true })
    } finally {
      busyUserIds.delete(u.id)
    }
  }

  async function handleAdminDeleteUser(u: UserAdminView) {
    if (busyUserIds.has(u.id)) return
    const ok = await confirmStore.ask({
      title: `确认永久删除用户 ${u.email}？`,
      description: '将彻底删除该账号及其全部关联数据，此操作不可恢复。',
      details: [
        '级联删除该用户所有后量子公钥、Inbound 绑定与历史流量记录',
        '立即通过 gRPC 从所有已启用的 Xray 节点移除该用户 UUID',
        '若该邮箱仍在 Cloudflare Access 白名单中，下次登录会以全新 UUID 与订阅 Token 重新建号',
      ],
      confirmLabel: '确认删除用户',
      tone: 'danger',
    })
    if (!ok) return
    busyUserIds.add(u.id)
    try {
      const res = await adminApi.deleteUser(u.id)
      adminStore.removeUser(u.id)
      toastStore.show(res.sync_warning || `已删除用户 ${u.email}`, res.sync_warning ? 'warn' : 'ok')
    } catch (e) {
      sessionStore.handleMutationError(e, '删除用户失败', { checkForbidden: true })
    } finally {
      busyUserIds.delete(u.id)
    }
  }

  async function handleAdminResetUserUUID(u: UserAdminView) {
    if (busyUserIds.has(u.id)) return
    const ok = await confirmStore.ask({
      title: `强制重置 ${u.email} 的 UUID？`,
      description: '旧 UUID 将立即失效，新 UUID 会实时推送至该用户已绑定的启用 Xray 入站。',
      confirmLabel: '确认重置 UUID',
      tone: 'warn',
    })
    if (!ok) return
    busyUserIds.add(u.id)
    try {
      const res = await adminApi.adminResetUserUUID(u.id)
      adminStore.patchUser(u.id, { xray_uuid: res.xray_uuid })
      if (u.id === currentUserId) {
        sessionStore.scheduleMeRefresh(false)
      }
      toastStore.show(
        res.sync_warning || `已重置 ${u.email} 的 UUID`,
        res.sync_warning ? 'warn' : 'ok',
      )
    } catch (e) {
      sessionStore.handleMutationError(e, '重置失败', { checkForbidden: true })
    } finally {
      busyUserIds.delete(u.id)
    }
  }

  async function handleAdminResetUserSubToken(u: UserAdminView) {
    if (busyUserIds.has(u.id)) return
    const ok = await confirmStore.ask({
      title: `强制重置 ${u.email} 的订阅链接 Token？`,
      description: '旧订阅链接将立即失效并返回 404，该用户需更新客户端订阅 URL。',
      confirmLabel: '确认重置 Token',
      tone: 'warn',
    })
    if (!ok) return
    busyUserIds.add(u.id)
    try {
      await adminApi.adminResetUserSubToken(u.id)
      adminStore.scheduleBackgroundRefresh()
      if (u.id === currentUserId) {
        sessionStore.scheduleMeRefresh(false)
      }
      toastStore.show(`已重置 ${u.email} 的订阅 Token`, 'ok')
    } catch (e) {
      sessionStore.handleMutationError(e, '重置失败', { checkForbidden: true })
    } finally {
      busyUserIds.delete(u.id)
    }
  }

  function openUserInboundsModal(u: UserAdminView) {
    if (isProtectedFromCoAdmin(u)) return
    if (modalExitTimer !== null) {
      window.clearTimeout(modalExitTimer)
      modalExitTimer = null
    }
    modalTriggerEl = document.activeElement instanceof HTMLElement ? document.activeElement : null
    managingUserLeaving = false
    managingUser = u
    managingUserInbounds = [...(u.inbound_ids ?? [])]
  }

  function toggleManagingUserInbound(inboundId: number) {
    if (savingUserInbounds || managingUserLeaving) return
    if (managingUserInbounds.includes(inboundId)) {
      managingUserInbounds = managingUserInbounds.filter((id) => id !== inboundId)
    } else {
      managingUserInbounds = [...managingUserInbounds, inboundId]
    }
  }

  async function handleSaveUserInbounds() {
    if (!managingUser || savingUserInbounds || managingUserLeaving) return
    const targetUser = managingUser
    savingUserInbounds = true
    try {
      const res = await adminApi.setUserInbounds(targetUser.id, managingUserInbounds)
      adminStore.patchUser(targetUser.id, {
        inbound_ids: res.inbound_ids,
        accessible_node_count: res.accessible_node_count,
      })
      if (targetUser.id === currentUserId) {
        sessionStore.scheduleMeRefresh(false)
      }
      if (res.sync_warning) {
        toastStore.show(res.sync_warning, 'warn')
      } else {
        toastStore.show(
          `已更新 ${targetUser.email} 的 Inbound 绑定（${res.inbound_ids.length} 个入站，可用 ${res.accessible_node_count} 个节点）`,
          'ok',
        )
      }
      closeUserInboundsModal()
    } catch (err) {
      sessionStore.handleMutationError(err, '保存用户 Inbound 绑定失败', { checkForbidden: true })
    } finally {
      savingUserInbounds = false
    }
  }

  const userFilterCounts = $derived.by(() => {
    const allUsers = data.users ?? []
    let onlineCount = 0
    let offlineCount = 0
    let disabledCount = 0
    for (const u of allUsers) {
      if (!u.enabled) {
        disabledCount += 1
      } else if ((adminStore.onlineByUserId.get(u.id)?.online_count ?? 0) > 0) {
        onlineCount += 1
      } else {
        offlineCount += 1
      }
    }
    return {
      all: allUsers.length,
      online: onlineCount,
      offline: offlineCount,
      disabled: disabledCount,
    }
  })

  const filteredUsers = $derived.by(() => {
    const allUsers = data.users ?? []
    const q = userSearch.trim().toLowerCase()
    return allUsers.filter((u) => {
      if (userStatusFilter === 'disabled' && u.enabled) return false
      if (
        userStatusFilter === 'online' &&
        (!u.enabled || (adminStore.onlineByUserId.get(u.id)?.online_count ?? 0) === 0)
      ) {
        return false
      }
      if (
        userStatusFilter === 'offline' &&
        (!u.enabled || (adminStore.onlineByUserId.get(u.id)?.online_count ?? 0) > 0)
      ) {
        return false
      }
      if (q && !u.email.toLowerCase().includes(q) && !u.xray_uuid.toLowerCase().includes(q)) {
        return false
      }
      return true
    })
  })

  const previewAccessibleCount = $derived.by(() => {
    const selectedSet = new Set(managingUserInbounds)
    return data.nodes.filter((n) => {
      if (!n.enabled || !n.inbound_ids || n.inbound_ids.length === 0) return false
      return n.inbound_ids.every((id) => {
        if (!selectedSet.has(id)) return false
        const ib = adminStore.inboundById.get(id)
        return Boolean(ib && ib.server_enabled && ib.enabled)
      })
    }).length
  })

  const filterButtons = $derived([
    { id: 'all' as const, label: `全部 ${userFilterCounts.all}` },
    { id: 'online' as const, label: `在线 ${userFilterCounts.online}` },
    { id: 'offline' as const, label: `离线 ${userFilterCounts.offline}` },
    { id: 'disabled' as const, label: `已禁用 ${userFilterCounts.disabled}` },
  ])
</script>

{#snippet userOnlineStatus(
  u: UserAdminView,
  ou: OnlineUser | undefined,
  withTip: boolean,
  tipPos?: 'bottom',
)}
  {#if !u.enabled}
    <span
      class="inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-2 py-0.5 text-[11px] font-medium"
      style="background-color: var(--danger-soft); color: var(--danger); border: 1px solid var(--danger-border)"
    >
      <span class="h-1.5 w-1.5 rounded-full" style="background-color: var(--danger)"></span>
      已禁用
    </span>
  {:else if ou && ou.online_count > 0}
    <span
      data-tip={withTip ? ou.ips.map((i) => `${i.ip} (${i.server_name})`).join('\n') : undefined}
      data-tip-pos={withTip ? tipPos : undefined}
      class="inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-2 py-0.5 text-[11px] font-medium"
      style="background-color: var(--ok-soft); color: var(--ok); border: 1px solid var(--ok-border)"
    >
      <span class="h-1.5 w-1.5 rounded-full" style="background-color: var(--ok)"></span>
      {ou.online_count} IP 在线
    </span>
  {:else}
    <span
      class="inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-2 py-0.5 text-[11px] font-medium"
      style="background-color: var(--warn-soft); color: var(--warn); border: 1px solid var(--warn-border)"
    >
      <span class="h-1.5 w-1.5 rounded-full" style="background-color: var(--warn)"></span>
      离线
    </span>
  {/if}
{/snippet}

<div class="space-y-6">
  <!-- Live Online Users Card -->
  <AdminOnlineCard
    online={adminStore.online}
    loadingOnline={adminStore.loadingOnline}
    autoRefreshOnline={adminStore.autoRefreshOnline}
    streamState={adminStore.streamState}
    onToggleAutoRefresh={adminStore.toggleAutoRefresh}
    onRefresh={() => void adminStore.loadOnline()}
  />

  <TrafficChart
    points={data.global_traffic_daily}
    title="近 30 天全站流量趋势"
    tzLabel={getBrowserTimezone().displayLabel}
    bind:windowDays={adminStore.chartDays}
  />

  <div class="panel-card overflow-hidden">
    <div
      class="flex flex-col gap-3 border-b px-4 py-3.5 sm:px-5 lg:flex-row lg:items-center lg:justify-between"
      style="border-color: var(--border)"
    >
      <div class="flex flex-wrap items-center gap-2">
        <h3 class="text-sm font-semibold">全部用户管理</h3>
        {#if userSearch.trim() !== '' || userStatusFilter !== 'all'}
          <span
            class="rounded-full px-2 py-0.5 text-[11px] font-medium"
            style="background-color: var(--accent-soft); color: var(--accent-text)"
          >
            已筛选 {filteredUsers.length} / {data.users.length}
          </span>
        {/if}
      </div>

      <div class="flex flex-col gap-2 sm:flex-row sm:flex-wrap sm:items-center">
        <div class="relative w-full sm:w-56">
          <Search
            class="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2"
            style="color: var(--text-muted)"
          />
          <input
            type="text"
            aria-label="搜索邮箱或 UUID"
            bind:value={userSearch}
            placeholder="搜索邮箱或 UUID..."
            class="panel-input w-full py-1.5 pr-7 pl-8 text-base sm:text-xs"
          />
          {#if userSearch}
            <button
              type="button"
              onclick={() => (userSearch = '')}
              aria-label="清空搜索"
              class="absolute top-1/2 right-2 -translate-y-1/2 rounded p-0.5 transition hover:opacity-80"
              style="color: var(--text-muted)"
            >
              <X class="h-3.5 w-3.5" />
            </button>
          {/if}
        </div>

        <div class="flex flex-wrap items-center gap-1.5">
          {#each filterButtons as item (item.id)}
            {const active = $derived(userStatusFilter === item.id)}
            <button
              type="button"
              aria-pressed={active}
              onclick={() => (userStatusFilter = item.id)}
              class="rounded-full px-2.5 py-1 text-[11px] font-medium transition"
              style={active
                ? 'background-color: var(--accent-soft); border: 1px solid var(--accent-border); color: var(--accent-text)'
                : 'background-color: var(--surface-subtle); border: 1px solid var(--border); color: var(--text-muted)'}
            >
              {item.label}
            </button>
          {/each}
        </div>
      </div>
    </div>

    <!-- Render only the active viewport layout so online SSE pushes avoid 2x DOM & formatDateTime work -->
    {#if !desktopQuery.current}
      <div class="divide-y" style="border-color: var(--border)">
        {#if filteredUsers.length === 0}
          <div class="px-4 py-8 text-center text-xs" style="color: var(--text-muted)">
            <p>没有符合筛选条件的用户</p>
            <button
              type="button"
              onclick={() => {
                userSearch = ''
                userStatusFilter = 'all'
              }}
              class="btn-secondary mt-3 px-3 py-1.5 text-xs"
            >
              重置筛选
            </button>
          </div>
        {:else}
          {#each filteredUsers as u (u.id)}
            {const protectedAdmin = $derived(u.is_seed_admin || u.id === currentUserId)}
            {const cannotManageAdminTarget = $derived(isProtectedFromCoAdmin(u))}
            {const cannotToggleAdmin = $derived(!isActorSeedAdmin && u.role === 'admin')}
            {const ou = $derived(adminStore.onlineByUserId.get(u.id))}
            <div class="space-y-3 p-4 text-xs">
              <div class="flex flex-wrap items-start justify-between gap-2">
                <div class="min-w-0 flex-1">
                  <div class="flex flex-wrap items-center gap-1.5">
                    <span class="truncate font-semibold">{u.email}</span>
                    {#if u.is_seed_admin}
                      <span
                        class="rounded px-1.5 py-0.5 text-[10px] font-semibold"
                        style="background-color: var(--accent-soft); color: var(--accent-text)"
                      >
                        种子超管
                      </span>
                    {:else if u.role === 'admin'}
                      <span
                        class="rounded px-1.5 py-0.5 text-[10px] font-semibold"
                        style="background-color: var(--ok-soft); color: var(--ok)"
                      >
                        管理员
                      </span>
                    {/if}
                  </div>
                  <code class="mt-1 block truncate text-[11px]" style="color: var(--text-muted)">
                    {u.xray_uuid}
                  </code>
                </div>
                <div class="flex shrink-0 items-center">
                  {@render userOnlineStatus(u, ou, false)}
                </div>
              </div>

              <div class="panel-subtle grid grid-cols-2 gap-2 p-2.5 text-[11px] sm:grid-cols-4">
                <button
                  type="button"
                  disabled={cannotManageAdminTarget}
                  onclick={() => openUserInboundsModal(u)}
                  class="text-left transition hover:opacity-80 disabled:cursor-not-allowed disabled:opacity-50"
                >
                  <span class="block" style="color: var(--text-muted)">Inbound / 节点</span>
                  <span
                    class="inline-flex items-center gap-1 font-semibold"
                    style="color: {(u.inbound_ids?.length ?? 0) > 0
                      ? 'var(--accent-text)'
                      : 'var(--text-secondary)'}"
                  >
                    <Link2 class="h-3 w-3 shrink-0" />
                    {u.inbound_ids?.length ?? 0} 入站 · {u.accessible_node_count} 节点
                  </span>
                </button>
                <div>
                  <span class="block" style="color: var(--text-muted)">公钥数</span>
                  <span class="font-semibold">{u.public_key_count}</span>
                </div>
                <div>
                  <span class="block" style="color: var(--text-muted)">本月流量</span>
                  <span class="font-semibold" style="color: var(--accent-text)">
                    {formatBytes(u.month_uplink_bytes + u.month_downlink_bytes)}
                  </span>
                </div>
                <div>
                  <span class="block" style="color: var(--text-muted)">累计流量</span>
                  <span class="font-semibold">
                    {formatBytes(u.total_uplink_bytes + u.total_downlink_bytes)}
                  </span>
                </div>
              </div>

              <p class="text-[11px]" style="color: var(--text-muted)">
                最近登录：{formatDateTime(u.last_login_at)}
              </p>

              <div class="grid grid-cols-2 gap-1.5 sm:flex sm:flex-wrap">
                <button
                  type="button"
                  disabled={busyUserIds.has(u.id) || (protectedAdmin && u.enabled) || cannotToggleAdmin}
                  onclick={() => void handleAdminToggleUser(u)}
                  class="btn-secondary py-1.5 text-center text-xs sm:px-3"
                >
                  {u.enabled ? '禁用账号' : '启用账号'}
                </button>
                <button
                  type="button"
                  disabled={busyUserIds.has(u.id) || protectedAdmin || !isActorSeedAdmin}
                  onclick={() => void handleAdminDeleteUser(u)}
                  class="btn-danger inline-flex items-center justify-center gap-1 py-1.5 text-xs sm:px-3"
                >
                  <Trash2 class="h-3 w-3" />
                  删除账号
                </button>
                <button
                  type="button"
                  disabled={busyUserIds.has(u.id) || !isActorSeedAdmin || (protectedAdmin && u.role === 'admin')}
                  onclick={() => void handleAdminSetUserRole(u)}
                  class="btn-secondary inline-flex items-center justify-center gap-1 py-1.5 text-xs sm:px-3"
                >
                  <Shield class="h-3 w-3" />
                  {u.role === 'admin' ? '降级用户' : '设为管理'}
                </button>
                <button
                  type="button"
                  disabled={busyUserIds.has(u.id) || cannotManageAdminTarget}
                  onclick={() => void handleAdminResetUserUUID(u)}
                  class="btn-secondary py-1.5 text-center text-xs sm:px-3"
                  style="color: var(--warn); border-color: var(--warn-border); background-color: var(--warn-soft)"
                >
                  重置 UUID
                </button>
                <button
                  type="button"
                  disabled={busyUserIds.has(u.id) || cannotManageAdminTarget}
                  onclick={() => void handleAdminResetUserSubToken(u)}
                  class="btn-secondary col-span-2 py-1.5 text-center text-xs sm:col-span-1 sm:px-3"
                >
                  重置 Token
                </button>
              </div>
            </div>
          {/each}
        {/if}
      </div>
    {:else}
      <div class="overflow-x-auto {filteredUsers.length === 1 ? 'pb-8' : ''}">
        <table class="w-full text-left text-xs">
          <thead style="background-color: var(--surface-subtle); color: var(--text-muted)">
            <tr class="border-b" style="border-color: var(--border)">
              <th class="px-4 py-3 font-medium">邮箱 / 角色</th>
              <th class="px-4 py-3 font-medium">在线状态</th>
              <th class="px-4 py-3 font-medium">Inbound / 节点</th>
              <th class="px-4 py-3 font-medium">公钥数</th>
              <th class="px-4 py-3 font-medium">本月流量</th>
              <th class="px-4 py-3 font-medium">累计流量</th>
              <th class="px-4 py-3 font-medium">最近登录</th>
              <th class="px-4 py-3 text-right font-medium">操作</th>
            </tr>
          </thead>
          <tbody>
            {#if filteredUsers.length === 0}
              <tr>
                <td colspan={8} class="px-4 py-8 text-center text-xs" style="color: var(--text-muted)">
                  <span>没有符合筛选条件的用户</span>
                  <button
                    type="button"
                    onclick={() => {
                      userSearch = ''
                      userStatusFilter = 'all'
                    }}
                    class="btn-secondary ml-3 px-2.5 py-1 text-xs"
                  >
                    重置筛选
                  </button>
                </td>
              </tr>
            {:else}
              {#each filteredUsers as u, idx (u.id)}
                {const protectedAdmin = $derived(u.is_seed_admin || u.id === currentUserId)}
                {const cannotManageAdminTarget = $derived(isProtectedFromCoAdmin(u))}
                {const cannotToggleAdmin = $derived(!isActorSeedAdmin && u.role === 'admin')}
                {const ou = $derived(adminStore.onlineByUserId.get(u.id))}
                {const rowTipPos = $derived(idx === 0 ? ('bottom' as const) : undefined)}
                <tr class="border-b last:border-b-0" style="border-color: var(--border)">
                  <td class="px-4 py-3">
                    <div class="flex items-center gap-2">
                      <span class="font-medium">{u.email}</span>
                      {#if u.is_seed_admin}
                        <span
                          class="rounded px-1.5 py-0.5 text-[10px] font-semibold"
                          style="background-color: var(--accent-soft); color: var(--accent-text)"
                        >
                          种子超管
                        </span>
                      {:else if u.role === 'admin'}
                        <span
                          class="rounded px-1.5 py-0.5 text-[10px] font-semibold"
                          style="background-color: var(--ok-soft); color: var(--ok)"
                        >
                          管理员
                        </span>
                      {/if}
                    </div>
                    <code class="mt-0.5 block text-[11px]" style="color: var(--text-muted)">
                      {u.xray_uuid}
                    </code>
                  </td>
                  <td class="px-4 py-3">
                    {@render userOnlineStatus(u, ou, true, rowTipPos)}
                  </td>
                  <td class="px-4 py-3">
                    <button
                      type="button"
                      disabled={cannotManageAdminTarget}
                      onclick={() => openUserInboundsModal(u)}
                      class="inline-flex items-center gap-1 rounded-md px-2 py-1 text-[11px] font-medium transition hover:opacity-85 disabled:cursor-not-allowed disabled:opacity-45"
                      style="background-color: {(u.inbound_ids?.length ?? 0) > 0
                        ? 'var(--accent-soft)'
                        : 'var(--surface-subtle)'}; color: {(u.inbound_ids?.length ?? 0) > 0
                        ? 'var(--accent-text)'
                        : 'var(--text-muted)'}; border: 1px solid var(--border)"
                      data-tip={cannotManageAdminTarget
                        ? '仅种子超管可修改种子超管或其他管理员的 Inbound 绑定'
                        : '点击管理该用户绑定的 Inbound'}
                      data-tip-pos={rowTipPos}
                    >
                      <Link2 class="h-3 w-3" />
                      <span>
                        {u.inbound_ids?.length ?? 0} 入站 · {u.accessible_node_count} 节点
                      </span>
                    </button>
                  </td>
                  <td class="px-4 py-3">{u.public_key_count}</td>
                  <td class="px-4 py-3 font-medium" style="color: var(--accent-text)">
                    {formatBytes(u.month_uplink_bytes + u.month_downlink_bytes)}
                  </td>
                  <td class="px-4 py-3">
                    {formatBytes(u.total_uplink_bytes + u.total_downlink_bytes)}
                  </td>
                  <td class="px-4 py-3" style="color: var(--text-muted)">
                    {formatDateTime(u.last_login_at)}
                  </td>
                  <td class="px-4 py-3 text-right">
                    <div class="inline-flex flex-wrap justify-end gap-1.5">
                      <button
                        type="button"
                        disabled={busyUserIds.has(u.id) || (protectedAdmin && u.enabled) || cannotToggleAdmin}
                        data-tip={protectedAdmin
                          ? '种子超管或当前登录账号受保护'
                          : cannotToggleAdmin
                            ? '仅种子超管可启用或禁用管理员账号'
                            : undefined}
                        data-tip-pos={rowTipPos}
                        data-tip-align="right"
                        onclick={() => void handleAdminToggleUser(u)}
                        class="btn-secondary px-2 py-1 text-[11px]"
                      >
                        {u.enabled ? '禁用' : '启用'}
                      </button>
                      <button
                        type="button"
                        disabled={busyUserIds.has(u.id) || protectedAdmin || !isActorSeedAdmin}
                        data-tip={!isActorSeedAdmin
                          ? '仅种子超管可删除用户账号'
                          : protectedAdmin
                            ? '种子超管或当前登录账号不可删除'
                            : undefined}
                        data-tip-pos={rowTipPos}
                        data-tip-align="right"
                        onclick={() => void handleAdminDeleteUser(u)}
                        class="btn-danger inline-flex items-center gap-1 px-2 py-1 text-[11px]"
                      >
                        <Trash2 class="h-3 w-3" />
                        删除
                      </button>
                      <button
                        type="button"
                        disabled={busyUserIds.has(u.id) || !isActorSeedAdmin || (protectedAdmin && u.role === 'admin')}
                        data-tip={!isActorSeedAdmin
                          ? '仅种子超管可变更管理员角色（协管员权限不可传递）'
                          : protectedAdmin && u.role === 'admin'
                            ? '种子超管或当前登录账号不可降级'
                            : undefined}
                        data-tip-pos={rowTipPos}
                        data-tip-align="right"
                        onclick={() => void handleAdminSetUserRole(u)}
                        class="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-[11px]"
                      >
                        <Shield class="h-3 w-3" />
                        {u.role === 'admin' ? '降级' : '提权'}
                      </button>
                      <button
                        type="button"
                        disabled={busyUserIds.has(u.id) || cannotManageAdminTarget}
                        data-tip={cannotManageAdminTarget
                          ? '仅种子超管可重置种子超管或其他管理员的 UUID'
                          : undefined}
                        data-tip-pos={rowTipPos}
                        data-tip-align="right"
                        onclick={() => void handleAdminResetUserUUID(u)}
                        class="btn-secondary px-2 py-1 text-[11px]"
                        style="color: var(--warn); border-color: var(--warn-border); background-color: var(--warn-soft)"
                      >
                        重置 UUID
                      </button>
                      <button
                        type="button"
                        disabled={busyUserIds.has(u.id) || cannotManageAdminTarget}
                        data-tip={cannotManageAdminTarget
                          ? '仅种子超管可重置种子超管或其他管理员的订阅 Token'
                          : undefined}
                        data-tip-pos={rowTipPos}
                        data-tip-align="right"
                        onclick={() => void handleAdminResetUserSubToken(u)}
                        class="btn-secondary px-2 py-1 text-[11px]"
                      >
                        重置 Token
                      </button>
                    </div>
                  </td>
                </tr>
              {/each}
            {/if}
          </tbody>
        </table>
      </div>
    {/if}
  </div>
</div>

<!-- User Inbound Binding Modal -->
{#if managingUser}
  <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
  <div
    class="{managingUserLeaving
      ? 'confirm-backdrop-exit'
      : 'confirm-backdrop-enter'} fixed inset-0 z-50 flex items-end justify-center p-3 backdrop-blur-[2px] sm:items-center sm:p-4"
    style="background-color: var(--backdrop)"
    onclick={(e) => {
      if (e.target === e.currentTarget && !savingUserInbounds && !managingUserLeaving) {
        closeUserInboundsModal()
      }
    }}
  >
    <div
      bind:this={modalPanelEl}
      role="dialog"
      aria-modal="true"
      aria-labelledby="user-inbounds-modal-title"
      tabindex="-1"
      class="{managingUserLeaving
        ? 'confirm-panel-exit'
        : 'confirm-panel-enter'} panel-card flex max-h-[85vh] w-full max-w-xl flex-col overflow-hidden"
      style="box-shadow: var(--shadow-toast)"
    >
      <div
        class="flex items-start justify-between gap-3 border-b px-4 py-3.5 sm:px-5"
        style="border-color: var(--border)"
      >
        <div class="min-w-0">
          <h3 id="user-inbounds-modal-title" class="truncate text-sm font-semibold">
            管理用户 Inbound 绑定 — {managingUser.email}
          </h3>
          <p class="mt-0.5 text-[11px]" style="color: var(--text-muted)">
            保存后将立即通过 gRPC 同步至对应 Xray 节点，并实时决定该用户的 Mihomo 订阅清单。
          </p>
        </div>
        <button
          type="button"
          disabled={savingUserInbounds || managingUserLeaving}
          onclick={closeUserInboundsModal}
          class="btn-secondary shrink-0 p-1.5"
          aria-label="关闭"
        >
          <X class="h-4 w-4" />
        </button>
      </div>

      <div
        class="flex flex-wrap items-center justify-between gap-2 border-b px-4 py-2.5 text-xs sm:px-5"
        style="border-color: var(--border); background-color: var(--surface-subtle)"
      >
        <span style="color: var(--text-secondary)">
          已勾选 <strong style="color: var(--accent-text)">{managingUserInbounds.length}</strong> 个
          Inbound · 预计可用节点模板
          <strong style="color: var(--ok)">{previewAccessibleCount}</strong> / {data.nodes.length} 条
        </span>
        <div class="flex items-center gap-1.5">
          <button
            type="button"
            disabled={savingUserInbounds || managingUserLeaving}
            onclick={() => {
              managingUserInbounds = data.server_inbounds
                .filter((ib) => ib.server_enabled && ib.enabled)
                .map((ib) => ib.id)
            }}
            class="btn-secondary px-2 py-1 text-[11px]"
          >
            全选已启用
          </button>
          <button
            type="button"
            disabled={savingUserInbounds || managingUserLeaving}
            onclick={() => (managingUserInbounds = [])}
            class="btn-secondary px-2 py-1 text-[11px]"
          >
            全部清空
          </button>
        </div>
      </div>

      <div class="flex-1 space-y-4 overflow-y-auto p-4 sm:p-5">
        {#if data.server_inbounds.length === 0}
          <p class="py-6 text-center text-xs" style="color: var(--text-muted)">
            暂无已发现的 Xray Inbound。请先在「入站」页启用 Xray 节点。
          </p>
        {:else}
          {#each data.servers as sv (sv.id)}
            {const list = $derived(adminStore.inboundsByServer.get(sv.id) ?? [])}
            {#if list.length > 0}
              <div class="space-y-2">
                <div class="flex flex-wrap items-center gap-2 text-xs font-semibold">
                  <span>{sv.name}</span>
                  <code class="text-[11px] font-normal" style="color: var(--text-muted)">
                    {sv.grpc_addr}
                  </code>
                  {#if !sv.enabled}
                    <span
                      class="rounded px-1.5 py-0.5 text-[10px]"
                      style="background-color: var(--surface-subtle); color: var(--text-muted)"
                    >
                      节点已停用
                    </span>
                  {/if}
                </div>
                <div class="grid gap-2 sm:grid-cols-2">
                  {#each list as ib (ib.id)}
                    {const checked = $derived(managingUserInbounds.includes(ib.id))}
                    <label
                      class="flex cursor-pointer items-start gap-2.5 rounded-lg p-2.5 text-xs transition"
                      style={checked
                        ? 'background-color: var(--accent-soft); border: 1px solid var(--accent-border)'
                        : 'background-color: var(--surface-subtle); border: 1px solid var(--border)'}
                    >
                      <input
                        type="checkbox"
                        class="mt-0.5"
                        disabled={savingUserInbounds || managingUserLeaving}
                        {checked}
                        onchange={() => toggleManagingUserInbound(ib.id)}
                      />
                      <div class="min-w-0 flex-1">
                        <div class="flex flex-wrap items-center gap-1.5">
                          <span
                            class="truncate font-mono font-semibold"
                            style="color: var(--accent-text)"
                          >
                            {ib.inbound_tag}
                          </span>
                          <span class="text-[10px] uppercase" style="color: var(--text-muted)">
                            {ib.protocol}
                          </span>
                        </div>
                        <div
                          class="mt-0.5 flex flex-wrap items-center gap-1.5 text-[10px]"
                          style="color: var(--text-muted)"
                        >
                          {#if ib.flow}
                            <code>{ib.flow}</code>
                          {/if}
                          {#if !ib.enabled}
                            <span
                              class="rounded px-1"
                              style="background-color: var(--surface); color: var(--text-muted)"
                            >
                              已停用
                            </span>
                          {/if}
                          {#if !ib.present_in_xray}
                            <span
                              class="rounded px-1"
                              style="background-color: var(--warn-soft); color: var(--warn)"
                            >
                              未发现
                            </span>
                          {/if}
                          <span>关联 {ib.dependent_node_count} 模板</span>
                        </div>
                      </div>
                    </label>
                  {/each}
                </div>
              </div>
            {/if}
          {/each}
        {/if}
      </div>

      <div
        class="flex justify-end gap-2 border-t px-4 py-3 sm:px-5"
        style="border-color: var(--border)"
      >
        <button
          type="button"
          disabled={savingUserInbounds || managingUserLeaving}
          onclick={closeUserInboundsModal}
          class="btn-secondary px-3.5 py-1.5 text-xs"
        >
          取消
        </button>
        <button
          type="button"
          disabled={savingUserInbounds || managingUserLeaving}
          onclick={() => void handleSaveUserInbounds()}
          class="btn-primary px-4 py-1.5 text-xs"
        >
          {savingUserInbounds ? '保存并同步中...' : '保存并同步 Xray'}
        </button>
      </div>
    </div>
  </div>
{/if}
