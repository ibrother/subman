<script lang="ts">
  import AlertTriangle from '@lucide/svelte/icons/alert-triangle'
  import Edit3 from '@lucide/svelte/icons/edit-3'
  import ExternalLink from '@lucide/svelte/icons/external-link'
  import Gauge from '@lucide/svelte/icons/gauge'
  import Plus from '@lucide/svelte/icons/plus'
  import SlidersHorizontal from '@lucide/svelte/icons/sliders-horizontal'
  import Trash2 from '@lucide/svelte/icons/trash-2'
  import { on } from 'svelte/events'
  import { SvelteSet } from 'svelte/reactivity'
  import {
    adminApi,
    type AdminOverviewResponse,
    type ServerInbound,
    type ServerInfo,
    type UserAdminView,
  } from '../api/admin'
  import {
    formatBytes,
    formatDateTime,
    formatDateYMD,
    formatMemoryBytes,
    formatUptime,
  } from '../api/client'
  import { adminStore } from '../stores/admin.svelte'
  import { confirmStore } from '../stores/confirm.svelte'
  import { sessionStore } from '../stores/session.svelte'
  import { toastStore } from '../stores/toast.svelte'
  import AdminAuditSection from './AdminAuditSection.svelte'
  import AdminStatusPill from './AdminStatusPill.svelte'
  import ServerQuotaEditor from './ServerQuotaEditor.svelte'

  interface Props {
    data: AdminOverviewResponse
  }

  let { data }: Props = $props()

  const currentUserId = $derived(sessionStore.me?.user.id ?? 0)
  const isSeedAdmin = $derived(Boolean(sessionStore.me?.user.is_seed_admin))

  function isProtectedFromCoAdmin(u: UserAdminView): boolean {
    if (isSeedAdmin) return false
    return u.is_seed_admin || (u.role === 'admin' && u.id !== currentUserId)
  }

  const protectedInfra = $derived.by(() => {
    const inboundIds = new Set<number>()
    const serverIds = new Set<number>()
    if (isSeedAdmin) return { inboundIds, serverIds }
    for (const u of data.users ?? []) {
      if (!isProtectedFromCoAdmin(u)) continue
      for (const nid of u.node_ids ?? []) {
        const node = adminStore.nodeById.get(nid)
        for (const ibId of node?.inbound_ids ?? []) {
          inboundIds.add(ibId)
          const ib = adminStore.inboundById.get(ibId)
          if (ib) {
            serverIds.add(ib.server_id)
          }
        }
      }
      for (const g of u.pending_grace_inbounds ?? []) {
        inboundIds.add(g.inbound_id)
        serverIds.add(g.server_id)
      }
    }
    return { inboundIds, serverIds }
  })

  // Server editor state (new servers default to disabled)
  let editingServer = $state<ServerInfo | null>(null)
  let showServerForm = $state(false)
  let serverForm = $state({
    name: '',
    grpc_addr: '127.0.0.1:10085',
    enabled: false,
  })

  const editingServerLive = $derived(
    editingServer ? (data.servers.find((s) => s.id === editingServer!.id) ?? null) : null,
  )
  const editingServerProtected = $derived(
    editingServer !== null && protectedInfra.serverIds.has(editingServer.id),
  )

  // Seed-admin-only inline quota / calibration editor state
  let quotaServerId = $state<number | null>(null)
  let calibrateServerId = $state<number | null>(null)

  // Explicit flow editing & inline busy indicators for persisted inbounds / servers
  let editingFlowInboundId = $state<number | null>(null)
  let editingFlowVal = $state('')
  const busyServerIds = new SvelteSet<number>()
  const busyInboundIds = new SvelteSet<number>()
  let savingServer = $state(false)

  $effect(() => {
    if (editingFlowInboundId === null && quotaServerId === null && calibrateServerId === null) {
      return
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !confirmStore.options) {
        editingFlowInboundId = null
        quotaServerId = null
        calibrateServerId = null
      }
    }
    return on(window, 'keydown', onKeyDown)
  })

  function openQuotaEditor(sv: ServerInfo) {
    if (!isSeedAdmin) return
    calibrateServerId = null
    quotaServerId = quotaServerId === sv.id ? null : sv.id
  }

  function openCalibrateEditor(sv: ServerInfo) {
    if (!isSeedAdmin || sv.monthly_quota_bytes <= 0) return
    quotaServerId = null
    calibrateServerId = calibrateServerId === sv.id ? null : sv.id
  }

  function openCreateServer() {
    if (!isSeedAdmin) return
    editingServer = null
    serverForm = {
      name: '',
      grpc_addr: '127.0.0.1:10085',
      enabled: false,
    }
    showServerForm = true
  }

  function openEditServer(sv: ServerInfo) {
    editingServer = sv
    serverForm = {
      name: sv.name,
      grpc_addr: sv.grpc_addr,
      enabled: sv.enabled,
    }
    showServerForm = true
  }

  $effect(() => {
    if (editingFlowInboundId !== null) {
      if (
        !adminStore.inboundById.has(editingFlowInboundId) ||
        protectedInfra.inboundIds.has(editingFlowInboundId)
      ) {
        editingFlowInboundId = null
      }
    }
  })

  $effect(() => {
    if (!savingServer && showServerForm && editingServer && !editingServerLive) {
      editingServer = null
      showServerForm = false
    } else if (editingServerProtected && editingServerLive) {
      serverForm.enabled = editingServerLive.enabled
    }
  })

  async function handleSaveServer(e: SubmitEvent) {
    e.preventDefault()
    if (savingServer) return
    savingServer = true
    try {
      const payload = {
        name: serverForm.name,
        grpc_addr: !isSeedAdmin && editingServerLive ? editingServerLive.grpc_addr : serverForm.grpc_addr,
        enabled: editingServerProtected && editingServerLive ? editingServerLive.enabled : serverForm.enabled,
      }
      if (editingServer) {
        const updated = await adminApi.updateServer(editingServer.id, payload)
        adminStore.upsertServer(updated)
        toastStore.show(
          payload.enabled ? 'Xray 节点已更新并触发探测同步' : 'Xray 节点已更新',
          'ok',
        )
      } else {
        const created = await adminApi.createServer(payload)
        adminStore.upsertServer(created)
        toastStore.show(
          payload.enabled
            ? 'Xray 节点已新增并自动探测 Inbound'
            : 'Xray 节点已新增（默认禁用，启用后将自动发现 Inbound）',
          'ok',
        )
      }
      showServerForm = false
    } catch (err) {
      sessionStore.handleMutationError(err, '保存 Xray 节点失败', { checkForbidden: true })
    } finally {
      savingServer = false
    }
  }

  async function handleToggleServerEnabled(sv: ServerInfo) {
    if (busyServerIds.has(sv.id) || protectedInfra.serverIds.has(sv.id)) return
    const nextEnabled = !sv.enabled
    if (!nextEnabled) {
      const ok = await confirmStore.ask({
        title: `确认停用 Xray 节点「${sv.name}」？`,
        description: `停用后，面板将彻底停止与 ${sv.grpc_addr} 的一切 gRPC 通信。`,
        details: [
          '停止该节点的 Inbound 自动发现、用户同步、流量采集与在线查询',
          '所有依赖此节点下任意 Inbound 的 Mihomo 模板将从订阅中隐藏',
          '远程 Xray 进程当前内存中的状态保持不动，重新启用后立即恢复对账',
        ],
        confirmLabel: '确认停用节点',
        tone: 'warn',
      })
      if (!ok) return
    }
    busyServerIds.add(sv.id)
    adminStore.patchServers((prev) =>
      prev.map((item) => (item.id === sv.id ? { ...item, enabled: nextEnabled } : item)),
    )
    try {
      const updated = await adminApi.updateServer(sv.id, {
        name: sv.name,
        grpc_addr: sv.grpc_addr,
        enabled: nextEnabled,
      })
      adminStore.upsertServer(updated)
      toastStore.show(
        nextEnabled
          ? `已启用 Xray 节点「${sv.name}」并完成 Inbound 自动发现`
          : `已停用 Xray 节点「${sv.name}」`,
        'ok',
      )
    } catch (err) {
      adminStore.patchServers((prev) => prev.map((item) => (item.id === sv.id ? sv : item)))
      sessionStore.handleMutationError(err, '更新节点开关失败', { checkForbidden: true })
    } finally {
      busyServerIds.delete(sv.id)
    }
  }

  async function handleDeleteServer(sv: ServerInfo) {
    if (!isSeedAdmin || busyServerIds.has(sv.id)) return
    const ok = await confirmStore.ask({
      title: `确认删除 Xray 节点「${sv.name}」？`,
      description: `将删除节点记录 ${sv.grpc_addr} 及其全部关联数据，此操作不可恢复。`,
      details: [
        '级联删除该节点名下所有持久化 Inbound 记录与待延迟断开队列',
        '自动停用并解绑依赖这些 Inbound 的节点模板关联',
        '不会修改远程 Xray 进程本身',
      ],
      confirmLabel: '确认删除节点',
      tone: 'danger',
    })
    if (!ok) return
    busyServerIds.add(sv.id)
    try {
      const childInboundIds = new Set(
        (adminStore.inboundsByServer.get(sv.id) ?? []).map((item) => item.id),
      )
      await adminApi.deleteServer(sv.id)
      adminStore.removeServer(sv.id)
      if (quotaServerId === sv.id) quotaServerId = null
      if (calibrateServerId === sv.id) calibrateServerId = null
      if (editingServer?.id === sv.id) {
        editingServer = null
        showServerForm = false
      }
      if (editingFlowInboundId !== null && childInboundIds.has(editingFlowInboundId)) {
        editingFlowInboundId = null
      }
      toastStore.show(`已删除 Xray 节点「${sv.name}」`, 'ok')
    } catch (err) {
      sessionStore.handleMutationError(err, '删除 Xray 节点失败', { checkForbidden: true })
    } finally {
      busyServerIds.delete(sv.id)
    }
  }

  async function handleUpdateInbound(
    ib: ServerInbound,
    patch: { flow?: string; enabled?: boolean },
    successMsg: string,
  ) {
    if (busyInboundIds.has(ib.id) || protectedInfra.inboundIds.has(ib.id)) return
    busyInboundIds.add(ib.id)
    const nextFlow = patch.flow !== undefined ? patch.flow : ib.flow
    const nextEnabled = patch.enabled !== undefined ? patch.enabled : ib.enabled
    adminStore.patchInbounds((prev) =>
      prev.map((item) =>
        item.id === ib.id ? { ...item, flow: nextFlow, enabled: nextEnabled } : item,
      ),
    )
    try {
      const res = await adminApi.updateInbound(ib.id, {
        flow: nextFlow,
        enabled: nextEnabled,
      })
      adminStore.upsertInbound(res.inbound)
      if (res.sync_result?.error) {
        toastStore.show(`${successMsg}，但 Xray 同步存在告警：${res.sync_result.error}`, 'warn')
      } else {
        toastStore.show(successMsg, 'ok')
      }
      if (patch.flow !== undefined) {
        editingFlowInboundId = null
      }
    } catch (err) {
      adminStore.patchInbounds((prev) => prev.map((item) => (item.id === ib.id ? ib : item)))
      sessionStore.handleMutationError(err, '更新 Inbound 失败', { checkForbidden: true })
    } finally {
      busyInboundIds.delete(ib.id)
    }
  }

  async function handleDeleteInbound(ib: ServerInbound) {
    if (!isSeedAdmin || busyInboundIds.has(ib.id)) return
    const ok = await confirmStore.ask({
      title: `确认删除残留 Inbound「${ib.inbound_tag}」？`,
      description: `将从数据库移除 ${ib.server_name} / ${ib.inbound_tag} 的历史记录。`,
      details: [
        `自动停用并清理节点模板对该 Inbound 的依赖（当前 ${ib.dependent_node_count} 条模板）`,
        '不会修改 Xray 服务端配置或运行状态',
      ],
      confirmLabel: '确认删除残留',
      tone: 'danger',
    })
    if (!ok) return
    busyInboundIds.add(ib.id)
    try {
      await adminApi.deleteInbound(ib.id)
      adminStore.removeInbound(ib.id)
      if (editingFlowInboundId === ib.id) {
        editingFlowInboundId = null
      }
      toastStore.show(`已删除 Inbound 记录 ${ib.inbound_tag}`, 'ok')
    } catch (err) {
      sessionStore.handleMutationError(err, '删除 Inbound 记录失败', { checkForbidden: true })
    } finally {
      busyInboundIds.delete(ib.id)
    }
  }

  async function handleToggleInboundEnabled(ib: ServerInbound) {
    if (busyInboundIds.has(ib.id) || protectedInfra.inboundIds.has(ib.id)) return
    if (ib.enabled) {
      const ok = await confirmStore.ask({
        title: `确认停用 Inbound「${ib.inbound_tag}」？`,
        description: `将停用 ${ib.server_name} 上的 ${ib.inbound_tag}（${ib.protocol.toUpperCase()}）入站。`,
        details: [
          '主动从 Xray 该入站移除全部面板托管用户（u_*），静态配置用户不受影响',
          `依赖此 Inbound 的 Mihomo 节点模板（当前 ${ib.dependent_node_count} 条）将从订阅中隐藏`,
          '用户的节点模板绑定关系保持不变，重新启用后自动回放注册',
        ],
        confirmLabel: '确认停用 Inbound',
        tone: 'warn',
      })
      if (!ok) return
    }
    await handleUpdateInbound(
      ib,
      { enabled: !ib.enabled },
      ib.enabled
        ? `已停用 ${ib.inbound_tag} 并同步清理 Xray 面板用户`
        : `已启用 ${ib.inbound_tag} 并同步关联模板用户`,
    )
  }
</script>

<div class="space-y-6">
  <!-- Xray Servers + Nested Persisted Inbounds -->
  <div class="panel-card p-4 sm:p-5">
    <div class="mb-4 flex flex-wrap items-center justify-between gap-3">
      <div>
        <div class="flex flex-wrap items-center gap-2">
          <h3 class="text-sm font-semibold">Xray Core 节点与 Inbound 管理</h3>
          {#if data.xray_latest_release?.version}
            <a
              href={data.xray_latest_release.url ||
                'https://github.com/XTLS/Xray-core/releases/latest'}
              target="_blank"
              rel="noreferrer"
              class="inline-flex items-center gap-1 rounded-full px-2.5 py-0.5 font-mono text-[11px] font-medium transition hover:opacity-85"
              style="background-color: var(--accent-soft); border: 1px solid var(--accent-border); color: var(--accent-text)"
            >
              Xray-core GitHub 最新：{data.xray_latest_release.version}
              <ExternalLink class="h-3 w-3" />
            </a>
          {:else if data.xray_latest_release?.error}
            <span
              class="rounded-full px-2 py-0.5 text-[10px]"
              style="background-color: var(--surface-subtle); color: var(--text-muted)"
            >
              GitHub 最新版暂不可查：{data.xray_latest_release.error}
            </span>
          {/if}
        </div>
        <p class="mt-0.5 text-xs" style="color: var(--text-muted)">
          仅对已启用节点执行 <code>ListInbounds</code> 自动发现（新发现 Inbound 默认停用，便于先配
          Flow 再启用）。用户权限与自动绑定已统一在「模板」页按节点模板管理。
        </p>
      </div>
      {#if isSeedAdmin}
        <button
          type="button"
          onclick={openCreateServer}
          class="btn-primary inline-flex items-center gap-1.5 px-3 py-1.5 text-xs"
        >
          <Plus class="h-3.5 w-3.5" />
          新增 Xray 节点
        </button>
      {/if}
    </div>

    {#if data.discovery_errors && data.discovery_errors.length > 0}
      <div
        class="mb-4 rounded-lg px-3 py-2 text-xs"
        style="background-color: var(--warn-soft); border: 1px solid var(--warn-border); color: var(--warn)"
      >
        探测部分节点 Inbound 时存在异常：{data.discovery_errors.join('；')}
      </div>
    {/if}

    {#if showServerForm}
      <form
        onsubmit={(e) => void handleSaveServer(e)}
        class="panel-subtle mb-5 space-y-3 p-4"
        style="border-color: var(--accent-border)"
      >
        <h4 class="text-xs font-semibold" style="color: var(--accent-text)">
          {editingServer
            ? `编辑 Xray 节点：${editingServer.name}`
            : '新增 Xray Core 节点（默认停用，避免误连）'}
        </h4>
        <div class="grid gap-3 sm:grid-cols-2">
          <div>
            <label for="sv-name" class="mb-1 block text-[11px]" style="color: var(--text-muted)">
              节点名称
            </label>
            <input
              id="sv-name"
              required
              bind:value={serverForm.name}
              placeholder="例如：local / jp-01"
              class="panel-input w-full px-3 py-2 text-base sm:text-xs"
            />
          </div>
          <div>
            <label for="sv-grpc" class="mb-1 block text-[11px]" style="color: var(--text-muted)">
              Xray gRPC 地址{!isSeedAdmin ? '（仅种子超管可修改）' : ''}
            </label>
            <input
              id="sv-grpc"
              required
              disabled={!isSeedAdmin}
              bind:value={serverForm.grpc_addr}
              placeholder="127.0.0.1:10085"
              autocomplete="off"
              autocapitalize="off"
              spellcheck={false}
              class="panel-input w-full px-3 py-2 font-mono text-base sm:text-xs"
            />
          </div>
        </div>
        <div class="flex flex-wrap items-center gap-5 pt-1 text-xs">
          <label
            class="inline-flex items-center gap-2 {editingServerProtected
              ? 'cursor-not-allowed opacity-60'
              : 'cursor-pointer'}"
          >
            <input
              type="checkbox"
              disabled={editingServerProtected}
              bind:checked={serverForm.enabled}
            />
            <span>
              启用节点（自动发现 Inbound 并同步用户）{editingServerProtected
                ? '（已关联受保护管理员，仅种子超管可启停）'
                : ''}
            </span>
          </label>
        </div>
        <div class="flex justify-end gap-2 pt-1">
          <button
            type="button"
            onclick={() => (showServerForm = false)}
            class="btn-secondary px-3 py-1.5 text-xs"
          >
            取消
          </button>
          <button type="submit" disabled={savingServer} class="btn-primary px-4 py-1.5 text-xs">
            {savingServer ? '保存中...' : '保存'}
          </button>
        </div>
      </form>
    {/if}

    <div class="space-y-4">
      {#each data.servers as sv (sv.id)}
        {const rt = $derived(data.server_runtime?.[String(sv.id)])}
        {const curVer = $derived(rt?.xray_version || '')}
        {const latestVer = $derived(data.xray_latest_release?.version || '')}
        {const isUpToDate = $derived(
          curVer !== '' && latestVer !== '' && curVer.toLowerCase() === latestVer.toLowerCase(),
        )}
        {const hasUpdate = $derived(
          curVer !== '' && latestVer !== '' && curVer.toLowerCase() !== latestVer.toLowerCase(),
        )}
        {const svInbounds = $derived(adminStore.inboundsByServer.get(sv.id) ?? [])}
        {const serverBusy = $derived(busyServerIds.has(sv.id))}
        {const qs = $derived(sv.quota_status ?? null)}
        {const quotaUsedPct = $derived(
          qs && qs.raw_quota_bytes > 0
            ? Math.min(100, Math.round((qs.raw_used_bytes / qs.raw_quota_bytes) * 100))
            : 0,
        )}
        {const isEditingQuota = $derived(quotaServerId === sv.id)}
        {const isCalibrating = $derived(calibrateServerId === sv.id)}
        <div class="panel-subtle">
          <!-- Server Header -->
          <div
            class="flex flex-col gap-3 rounded-t-lg border-b p-3.5 text-xs sm:flex-row sm:items-start sm:justify-between"
            style="border-color: var(--border); background-color: var(--surface)"
          >
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-2">
                <span class="text-sm font-semibold">{sv.name}</span>
                <code style="color: var(--accent-text)">{sv.grpc_addr}</code>
                <span
                  class="rounded-full px-2 py-0.5 text-[10px] font-medium"
                  style={!sv.enabled
                    ? 'background-color: var(--surface-subtle); color: var(--text-muted)'
                    : sv.last_error
                      ? 'background-color: var(--danger-soft); color: var(--danger)'
                      : sv.last_seen_at
                        ? 'background-color: var(--ok-soft); color: var(--ok)'
                        : 'background-color: var(--warn-soft); color: var(--warn)'}
                >
                  {!sv.enabled
                    ? '已停用'
                    : sv.last_error
                      ? '异常'
                      : sv.last_seen_at
                        ? '正常'
                        : '待探测'}
                </span>

                {#if curVer}
                  <span
                    class="rounded px-2 py-0.5 font-mono text-[10px] font-medium"
                    style="background-color: var(--surface-subtle); border: 1px solid var(--border)"
                  >
                    Xray {curVer}
                  </span>
                {:else if rt?.version_note}
                  <span class="text-[10px]" style="color: var(--text-muted)">
                    {rt.version_note}
                  </span>
                {/if}

                {#if isUpToDate}
                  <span
                    class="rounded-full px-2 py-0.5 text-[10px] font-medium"
                    style="background-color: var(--ok-soft); color: var(--ok)"
                  >
                    已是最新
                  </span>
                {/if}
                {#if hasUpdate}
                  <a
                    href={data.xray_latest_release.url ||
                      'https://github.com/XTLS/Xray-core/releases/latest'}
                    target="_blank"
                    rel="noreferrer"
                    class="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[10px] font-medium hover:opacity-85"
                    style="background-color: var(--warn-soft); border: 1px solid var(--warn-border); color: var(--warn)"
                  >
                    可更新至 {latestVer}
                    <ExternalLink class="h-2.5 w-2.5" />
                  </a>
                {/if}
              </div>
              <p class="mt-1 text-[11px]" style="color: var(--text-muted)">
                最近健康时间：{formatDateTime(sv.last_seen_at)}{rt && rt.uptime_sec > 0
                  ? ` · 运行时长：${formatUptime(rt.uptime_sec)}`
                  : ''}{rt && rt.alloc_bytes > 0
                  ? ` · 内存：${formatMemoryBytes(rt.alloc_bytes)}`
                  : ''}{sv.last_error ? ` · 错误：${sv.last_error}` : ''}
              </p>
            </div>

            <div class="flex flex-wrap items-center gap-2">
              {const serverProtected = $derived(protectedInfra.serverIds.has(sv.id))}
              <AdminStatusPill
                checked={sv.enabled}
                label={sv.enabled ? '节点启用' : '节点停用'}
                tone="ok"
                disabled={serverBusy || serverProtected}
                tip={serverProtected
                  ? '该服务器已关联种子超管或其他管理员，仅种子超管可启停'
                  : sv.enabled
                    ? '点击停用此节点（停止全部 gRPC 通信并隐藏关联模板）'
                    : '点击启用此节点并立即自动发现 Inbound'}
                tipAlign="right"
                onclick={() => void handleToggleServerEnabled(sv)}
              />
              <div class="inline-flex flex-wrap items-center gap-1.5">
                {#if isSeedAdmin}
                  <button
                    type="button"
                    disabled={serverBusy}
                    aria-expanded={isEditingQuota}
                    onclick={() => openQuotaEditor(sv)}
                    class="btn-secondary inline-flex items-center gap-1 px-2.5 py-1 text-[11px]"
                    data-tip="仅种子超管可配置月度套餐流量与重置周期"
                    data-tip-align="right"
                  >
                    <Gauge class="h-3 w-3" />
                    配额
                  </button>
                  {#if sv.monthly_quota_bytes > 0}
                    <button
                      type="button"
                      disabled={serverBusy}
                      aria-expanded={isCalibrating}
                      onclick={() => openCalibrateEditor(sv)}
                      class="btn-secondary inline-flex items-center gap-1 px-2.5 py-1 text-[11px]"
                      data-tip="按 DMIT 后台当前剩余/已用流量校准本周期统计（跨周期自动归零）"
                      data-tip-align="right"
                    >
                      <SlidersHorizontal class="h-3 w-3" />
                      校准
                    </button>
                  {/if}
                {/if}
                <button
                  type="button"
                  disabled={serverBusy}
                  onclick={() => openEditServer(sv)}
                  class="btn-secondary inline-flex items-center gap-1 px-2.5 py-1 text-[11px]"
                >
                  <Edit3 class="h-3 w-3" />
                  编辑
                </button>
                {#if isSeedAdmin}
                  <button
                    type="button"
                    disabled={serverBusy}
                    onclick={() => void handleDeleteServer(sv)}
                    class="btn-danger inline-flex items-center gap-1 px-2.5 py-1 text-[11px]"
                  >
                    <Trash2 class="h-3 w-3" />
                    删除
                  </button>
                {/if}
              </div>
            </div>
          </div>

          <!-- Quota Status Strip (visible to all admins; edit/calibrate restricted to seed admins) -->
          {#if qs}
            <div
              class="border-b px-3.5 py-2.5 text-xs"
              style="border-color: var(--border); background-color: var(--surface-subtle)"
            >
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div class="flex flex-wrap items-center gap-2">
                  <span class="font-medium" style="color: var(--text-secondary)">
                    套餐剩余：
                    <strong style="color: {qs.exhausted ? 'var(--danger)' : 'var(--text)'}">
                      {formatBytes(qs.raw_remaining_bytes)}
                    </strong>
                    / {formatBytes(qs.raw_quota_bytes)}
                  </span>
                  <span class="text-[11px]" style="color: var(--text-muted)">
                    （已用 {formatBytes(qs.raw_used_bytes)} · {sv.traffic_multiplier === 2
                      ? '双向 ÷2'
                      : '单向 ÷1'} → 客户端可用 {formatBytes(qs.usable_remaining_bytes)}）
                  </span>
                  {#if qs.exhausted}
                    <span
                      class="rounded-full px-2 py-0.5 text-[10px] font-medium"
                      style="background-color: var(--danger-soft); color: var(--danger)"
                    >
                      配额已耗尽
                    </span>
                  {/if}
                  {#if qs.calibrated}
                    <span
                      class="rounded-full px-2 py-0.5 text-[10px] font-medium"
                      style="background-color: var(--accent-soft); color: var(--accent-text)"
                      data-tip={qs.calibrated_at
                        ? `本周期已于 ${formatDateTime(qs.calibrated_at)} 手动校准，跨入下个重置周期自动归零`
                        : '本周期已手动校准'}
                      data-tip-align="left"
                    >
                      已校准
                    </span>
                  {/if}
                </div>
                <span class="text-[11px] tabular-nums" style="color: var(--text-muted)">
                  {sv.reset_cycle_type === 'rolling_30d'
                    ? '固定 30 天'
                    : `每月 ${sv.reset_day} 日`}（{sv.reset_timezone}）· 下次重置 {formatDateYMD(
                    qs.next_reset_at,
                    sv.reset_timezone,
                  )}
                </span>
              </div>
              <div
                role="progressbar"
                aria-label={`${sv.name} 月度流量使用进度`}
                aria-valuenow={quotaUsedPct}
                aria-valuemin={0}
                aria-valuemax={100}
                class="mt-2 h-1.5 w-full overflow-hidden rounded-full"
                style="background-color: var(--border)"
              >
                <div
                  class="h-full rounded-full transition-all"
                  style="width: {quotaUsedPct}%; background-color: {qs.exhausted
                    ? 'var(--danger)'
                    : quotaUsedPct >= 85
                      ? 'var(--warn)'
                      : 'var(--accent)'}"
                ></div>
              </div>
            </div>
          {/if}

          <!-- Seed-Admin Inline Quota / Calibration Editor -->
          {#if isSeedAdmin && (isEditingQuota || (isCalibrating && sv.monthly_quota_bytes > 0))}
            {const editorMode = $derived<'quota' | 'calibrate'>(isEditingQuota ? 'quota' : 'calibrate')}
            {#key `${sv.id}:${editorMode}`}
              <ServerQuotaEditor
                server={sv}
                mode={editorMode}
                onClose={() => {
                  quotaServerId = null
                  calibrateServerId = null
                }}
              />
            {/key}
          {/if}

          <!-- Nested Server Inbounds -->
          <div class="p-3.5">
            {#if svInbounds.length === 0}
              <p class="text-xs" style="color: var(--text-muted)">
                {sv.enabled
                  ? '暂未从此节点发现受支持的 vless / vmess 入站（请确认 Xray 已开启 HandlerService）'
                  : '节点当前已停用；启用后将自动发现受支持的 vless / vmess 入站。'}
              </p>
            {:else}
              <div class="space-y-2.5">
                {#each svInbounds as ib (ib.id)}
                  {const isEditingFlow = $derived(editingFlowInboundId === ib.id)}
                  {const inboundBusy = $derived(busyInboundIds.has(ib.id))}
                  <div
                    class="rounded-lg p-3 text-xs"
                    style="background-color: var(--surface); border: 1px solid var(--border); opacity: {sv.enabled
                      ? 1
                      : 0.72}"
                  >
                    <div class="flex flex-col gap-2.5 lg:flex-row lg:items-center lg:justify-between">
                      <div class="min-w-0 space-y-1">
                        <div class="flex flex-wrap items-center gap-2">
                          <span class="font-mono font-semibold" style="color: var(--accent-text)">
                            {ib.inbound_tag}
                          </span>
                          <span
                            class="rounded px-1.5 py-0.5 text-[10px] font-semibold uppercase"
                            style="background-color: var(--ok-soft); color: var(--ok)"
                          >
                            {ib.protocol}
                          </span>
                          {#if !ib.present_in_xray}
                            <span
                              class="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[10px] font-medium"
                              style="background-color: var(--warn-soft); border: 1px solid var(--warn-border); color: var(--warn)"
                              data-tip="最近一次探测未在 Xray 中发现该 tag；已保留模板依赖关系，如需彻底清理可点击删除残留"
                              data-tip-align="left"
                            >
                              <AlertTriangle class="h-3 w-3" />
                              未在 Xray 中发现
                            </span>
                          {/if}
                          <span class="text-[11px]" style="color: var(--text-muted)">
                            关联 {ib.dependent_node_count} 模板
                          </span>
                        </div>

                        {const inboundProtected = $derived(protectedInfra.inboundIds.has(ib.id))}
                        {#if ib.protocol === 'vless' && !isEditingFlow}
                          <div
                            class="flex flex-wrap items-center gap-2 text-[11px]"
                            style="color: var(--text-muted)"
                          >
                            <span>
                              Flow：
                              <code
                                style="color: {ib.flow ? 'var(--text)' : 'var(--text-muted)'}"
                              >
                                {ib.flow || '（空）'}
                              </code>
                            </span>
                            <button
                              type="button"
                              disabled={inboundBusy || inboundProtected}
                              onclick={() => {
                                if (inboundProtected) return
                                editingFlowInboundId = ib.id
                                editingFlowVal = ib.flow || ''
                              }}
                              data-tip={inboundProtected
                                ? '该 Inbound 已关联种子超管或其他管理员，仅种子超管可修改 Flow'
                                : undefined}
                              class="underline decoration-dotted underline-offset-2 hover:opacity-80 disabled:cursor-not-allowed disabled:opacity-45"
                              style="color: var(--accent-text)"
                            >
                              设置 Flow
                            </button>
                          </div>
                        {/if}
                      </div>

                      <div class="flex flex-wrap items-center gap-2">
                        {const inboundProtectedBtn = $derived(protectedInfra.inboundIds.has(ib.id))}
                        <AdminStatusPill
                          checked={ib.enabled}
                          label={ib.enabled ? '已启用' : '已停用'}
                          tone="ok"
                          disabled={inboundBusy || inboundProtectedBtn}
                          tip={inboundProtectedBtn
                            ? '该 Inbound 已关联种子超管或其他管理员，仅种子超管可启停'
                            : ib.enabled
                              ? '点击停用此 Inbound（主动清理 Xray 中的面板用户 u_*）'
                              : '点击启用此 Inbound 并同步关联模板用户'}
                          tipAlign="right"
                          onclick={() => void handleToggleInboundEnabled(ib)}
                        />

                        {#if isSeedAdmin && (!ib.present_in_xray || !sv.enabled)}
                          <button
                            type="button"
                            disabled={inboundBusy}
                            onclick={() => void handleDeleteInbound(ib)}
                            class="btn-danger inline-flex items-center gap-1 px-2.5 py-1 text-[11px]"
                          >
                            <Trash2 class="h-3 w-3" />
                            删除残留
                          </button>
                        {/if}
                      </div>
                    </div>

                    {#if isEditingFlow}
                      <form
                        onsubmit={(e) => {
                          e.preventDefault()
                          void handleUpdateInbound(
                            ib,
                            { flow: editingFlowVal.trim() },
                            `已更新 ${ib.inbound_tag} 的 Flow 并同步 Xray`,
                          )
                        }}
                        class="mt-2.5 flex flex-wrap items-center gap-1.5 border-t pt-2.5"
                        style="border-color: var(--border)"
                      >
                        <input
                          bind:value={editingFlowVal}
                          aria-label="VLESS Flow 流控值"
                          placeholder="留空或 xtls-rprx-vision"
                          autocomplete="off"
                          autocapitalize="off"
                          spellcheck={false}
                          class="panel-input min-w-[180px] flex-1 px-2.5 py-1.5 font-mono text-base sm:max-w-xs sm:text-xs"
                        />
                        <button
                          type="button"
                          onclick={() => (editingFlowVal = 'xtls-rprx-vision')}
                          class="btn-secondary px-2.5 py-1 text-[11px]"
                        >
                          Vision
                        </button>
                        <button
                          type="button"
                          onclick={() => (editingFlowVal = '')}
                          class="btn-secondary px-2.5 py-1 text-[11px]"
                        >
                          清空
                        </button>
                        <button
                          type="submit"
                          disabled={inboundBusy}
                          class="btn-primary px-3 py-1 text-[11px]"
                        >
                          保存 Flow
                        </button>
                        <button
                          type="button"
                          onclick={() => (editingFlowInboundId = null)}
                          class="btn-secondary px-2.5 py-1 text-[11px]"
                        >
                          取消
                        </button>
                      </form>
                    {/if}
                  </div>
                {/each}
              </div>
            {/if}
          </div>
        </div>
      {/each}
    </div>
  </div>

  <AdminAuditSection inboundTraffic={data.inbound_traffic} auditLogs={data.audit_logs} />
</div>
