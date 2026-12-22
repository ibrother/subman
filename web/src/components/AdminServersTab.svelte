<script lang="ts">
  import AlertTriangle from '@lucide/svelte/icons/alert-triangle'
  import Edit3 from '@lucide/svelte/icons/edit-3'
  import ExternalLink from '@lucide/svelte/icons/external-link'
  import Gauge from '@lucide/svelte/icons/gauge'
  import Plus from '@lucide/svelte/icons/plus'
  import SlidersHorizontal from '@lucide/svelte/icons/sliders-horizontal'
  import Trash2 from '@lucide/svelte/icons/trash-2'
  import UserPlus from '@lucide/svelte/icons/user-plus'
  import { on } from 'svelte/events'
  import { SvelteSet } from 'svelte/reactivity'
  import {
    adminApi,
    type AdminOverviewResponse,
    type ServerInbound,
    type ServerInfo,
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

  interface Props {
    data: AdminOverviewResponse
  }

  let { data }: Props = $props()

  const DECIMAL_GB = 1_000_000_000
  const MAX_QUOTA_GB = 1_000_000
  const QUOTA_TIMEZONE_OPTIONS = [
    { value: 'UTC', label: 'UTC（默认）' },
    { value: 'Asia/Shanghai', label: 'Asia/Shanghai (UTC+8)' },
    { value: 'America/Los_Angeles', label: 'America/Los_Angeles (美西 PST/PDT)' },
    { value: 'America/New_York', label: 'America/New_York (美东 EST/EDT)' },
    { value: 'Asia/Tokyo', label: 'Asia/Tokyo (UTC+9)' },
    { value: 'Europe/London', label: 'Europe/London (UTC+0/+1)' },
  ] as const

  const isSeedAdmin = $derived(Boolean(sessionStore.me?.user.is_seed_admin))

  // Server editor state (new servers default to disabled + auto_bind off)
  let editingServer = $state<ServerInfo | null>(null)
  let showServerForm = $state(false)
  let serverForm = $state({
    name: '',
    grpc_addr: '127.0.0.1:10085',
    enabled: false,
    auto_bind_new_users: false,
  })

  // Seed-admin-only quota & calibration panel state (inline per server)
  let quotaServerId = $state<number | null>(null)
  let quotaForm = $state({
    monthlyQuotaGB: '',
    trafficMultiplier: 2,
    resetCycleType: 'monthly_day' as 'monthly_day' | 'rolling_30d',
    resetDay: 1,
    resetAnchorDate: '',
    resetTimezone: 'UTC',
  })
  let savingQuota = $state(false)

  let calibrateServerId = $state<number | null>(null)
  let calibrateForm = $state({
    mode: 'remaining' as 'remaining' | 'used',
    valueGB: '',
  })
  let savingCalibrate = $state(false)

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

  function bytesToGBInput(bytes: number, allowZero = false): string {
    if (!bytes || bytes <= 0) return allowZero ? '0' : ''
    const gb = bytes / DECIMAL_GB
    return Number(gb.toFixed(6)).toString()
  }

  function openQuotaEditor(sv: ServerInfo) {
    if (!isSeedAdmin) return
    calibrateServerId = null
    if (quotaServerId === sv.id) {
      quotaServerId = null
      return
    }
    quotaServerId = sv.id
    quotaForm = {
      monthlyQuotaGB: bytesToGBInput(sv.monthly_quota_bytes),
      trafficMultiplier: sv.traffic_multiplier === 1 ? 1 : 2,
      resetCycleType: sv.reset_cycle_type === 'rolling_30d' ? 'rolling_30d' : 'monthly_day',
      resetDay: sv.reset_day >= 1 && sv.reset_day <= 31 ? sv.reset_day : 1,
      resetAnchorDate: sv.reset_anchor_date || formatDateYMD(sv.created_at, sv.reset_timezone || 'UTC'),
      resetTimezone: sv.reset_timezone || 'UTC',
    }
  }

  function openCalibrateEditor(sv: ServerInfo) {
    if (!isSeedAdmin || sv.monthly_quota_bytes <= 0) return
    quotaServerId = null
    if (calibrateServerId === sv.id) {
      calibrateServerId = null
      return
    }
    calibrateServerId = sv.id
    calibrateForm = {
      mode: 'remaining',
      valueGB: bytesToGBInput(
        Math.min(sv.quota_status?.raw_remaining_bytes ?? sv.monthly_quota_bytes, sv.monthly_quota_bytes),
        true,
      ),
    }
  }

  async function handleSaveQuota(e: SubmitEvent, sv: ServerInfo) {
    e.preventDefault()
    if (savingQuota || !isSeedAdmin) return
    const rawStr = String(quotaForm.monthlyQuotaGB ?? '').trim()
    const gb = rawStr === '' ? 0 : Number(rawStr)
    if (!Number.isFinite(gb) || gb < 0 || gb > MAX_QUOTA_GB) {
      toastStore.show(`请输入有效的月度流量配额（0 ~ ${MAX_QUOTA_GB} GB，0 或留空表示不限）`, 'err')
      return
    }
    const day = Number(quotaForm.resetDay)
    if (quotaForm.resetCycleType === 'monthly_day' && (!Number.isInteger(day) || day < 1 || day > 31)) {
      toastStore.show('账单重置日必须是 1 到 31 之间的整数', 'err')
      return
    }
    if (quotaForm.resetCycleType === 'rolling_30d' && !/^\d{4}-\d{2}-\d{2}$/.test(quotaForm.resetAnchorDate.trim())) {
      toastStore.show('固定 30 天周期请填写有效的起始参考日期（YYYY-MM-DD）', 'err')
      return
    }
    savingQuota = true
    try {
      const updated = await adminApi.updateServerQuota(sv.id, {
        monthly_quota_bytes: Math.round(gb * DECIMAL_GB),
        traffic_multiplier: quotaForm.trafficMultiplier,
        reset_cycle_type: quotaForm.resetCycleType,
        reset_day: quotaForm.resetCycleType === 'monthly_day' ? day : 1,
        reset_anchor_date:
          quotaForm.resetCycleType === 'rolling_30d' ? quotaForm.resetAnchorDate.trim() : '',
        reset_timezone: quotaForm.resetTimezone,
      })
      adminStore.upsertServer(updated)
      sessionStore.scheduleMeRefresh(false)
      quotaServerId = null
      toastStore.show(
        updated.monthly_quota_bytes > 0
          ? `已保存「${sv.name}」的月度流量配额（${formatBytes(updated.monthly_quota_bytes)}）`
          : `已清除「${sv.name}」的月度流量配额限制`,
        'ok',
      )
    } catch (err) {
      sessionStore.handleMutationError(err, '保存流量配额失败', { checkForbidden: true })
    } finally {
      savingQuota = false
    }
  }

  async function handleSaveCalibration(e: SubmitEvent, sv: ServerInfo) {
    e.preventDefault()
    if (savingCalibrate || !isSeedAdmin) return
    const rawStr = String(calibrateForm.valueGB ?? '').trim()
    if (rawStr === '') {
      toastStore.show('请输入有效的校准流量（GB，非负数）', 'err')
      return
    }
    const gb = Number(rawStr)
    if (!Number.isFinite(gb) || gb < 0 || gb > MAX_QUOTA_GB) {
      toastStore.show(`请输入有效的校准流量（0 ~ ${MAX_QUOTA_GB} GB）`, 'err')
      return
    }
    const valueBytes = Math.round(gb * DECIMAL_GB)
    if (calibrateForm.mode === 'remaining' && valueBytes > sv.monthly_quota_bytes) {
      toastStore.show(
        `剩余流量不能大于月度总配额（${formatBytes(sv.monthly_quota_bytes)}）`,
        'err',
      )
      return
    }
    savingCalibrate = true
    try {
      const updated = await adminApi.calibrateServerQuota(sv.id, {
        mode: calibrateForm.mode,
        value_bytes: valueBytes,
      })
      adminStore.upsertServer(updated)
      sessionStore.scheduleMeRefresh(false)
      calibrateServerId = null
      toastStore.show(
        `已完成「${sv.name}」本周期流量校准，当前 DMIT 剩余 ${formatBytes(updated.quota_status?.raw_remaining_bytes ?? 0)}`,
        'ok',
      )
    } catch (err) {
      sessionStore.handleMutationError(err, '校准流量失败', { checkForbidden: true })
    } finally {
      savingCalibrate = false
    }
  }

  function openCreateServer() {
    if (!isSeedAdmin) return
    editingServer = null
    serverForm = {
      name: '',
      grpc_addr: '127.0.0.1:10085',
      enabled: false,
      auto_bind_new_users: false,
    }
    showServerForm = true
  }

  function openEditServer(sv: ServerInfo) {
    editingServer = sv
    serverForm = {
      name: sv.name,
      grpc_addr: sv.grpc_addr,
      enabled: sv.enabled,
      auto_bind_new_users: sv.auto_bind_new_users,
    }
    showServerForm = true
  }

  async function handleSaveServer(e: SubmitEvent) {
    e.preventDefault()
    if (savingServer) return
    savingServer = true
    try {
      const payload = {
        name: serverForm.name,
        grpc_addr: serverForm.grpc_addr,
        enabled: serverForm.enabled,
        auto_bind_new_users: serverForm.auto_bind_new_users,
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

  async function handleQuickToggleServer(sv: ServerInfo, field: 'enabled' | 'auto_bind_new_users') {
    if (busyServerIds.has(sv.id)) return
    const nextEnabled = field === 'enabled' ? !sv.enabled : sv.enabled
    const nextAutoBind =
      field === 'auto_bind_new_users' ? !sv.auto_bind_new_users : sv.auto_bind_new_users
    if (field === 'enabled' && !nextEnabled) {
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
      prev.map((item) =>
        item.id === sv.id
          ? { ...item, enabled: nextEnabled, auto_bind_new_users: nextAutoBind }
          : item,
      ),
    )
    try {
      const updated = await adminApi.updateServer(sv.id, {
        name: sv.name,
        grpc_addr: sv.grpc_addr,
        enabled: nextEnabled,
        auto_bind_new_users: nextAutoBind,
      })
      adminStore.upsertServer(updated)
      if (field === 'enabled') {
        toastStore.show(
          nextEnabled
            ? `已启用 Xray 节点「${sv.name}」并完成 Inbound 自动发现`
            : `已停用 Xray 节点「${sv.name}」`,
          'ok',
        )
      } else {
        toastStore.show(`已${nextAutoBind ? '开启' : '关闭'}「${sv.name}」的新用户自动绑定`, 'ok')
      }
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
        '级联删除该节点名下所有持久化 Inbound 记录',
        '级联清理对应的用户 Inbound 绑定与节点模板依赖关系',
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
    patch: { flow?: string; enabled?: boolean; auto_bind_new_users?: boolean },
    successMsg: string,
  ) {
    if (busyInboundIds.has(ib.id)) return
    busyInboundIds.add(ib.id)
    const nextFlow = patch.flow !== undefined ? patch.flow : ib.flow
    const nextEnabled = patch.enabled !== undefined ? patch.enabled : ib.enabled
    const nextAutoBind =
      patch.auto_bind_new_users !== undefined ? patch.auto_bind_new_users : ib.auto_bind_new_users
    adminStore.patchInbounds((prev) =>
      prev.map((item) =>
        item.id === ib.id
          ? { ...item, flow: nextFlow, enabled: nextEnabled, auto_bind_new_users: nextAutoBind }
          : item,
      ),
    )
    try {
      const res = await adminApi.updateInbound(ib.id, {
        flow: nextFlow,
        enabled: nextEnabled,
        auto_bind_new_users: nextAutoBind,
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

  async function handleBindAllUsersToInbound(ib: ServerInbound) {
    if (busyInboundIds.has(ib.id)) return
    const ok = await confirmStore.ask({
      title: `一键绑定全员至「${ib.inbound_tag}」？`,
      description: `将当前所有已启用用户批量绑定到 ${ib.server_name} / ${ib.inbound_tag}（已绑定用户自动跳过）。`,
      details:
        ib.enabled && ib.server_enabled
          ? [
              '保存后将立即通过 gRPC 同步至该 Xray 入站',
              '依赖此 Inbound 的节点模板将对符合条件的用户立即生效',
            ]
          : [
              '当前该 Inbound 或所属节点未启用，绑定记录将先保存在数据库中',
              '启用节点与该 Inbound 后将自动同步至 Xray',
            ],
      confirmLabel: '确认绑定全员',
      tone: 'accent',
    })
    if (!ok) return
    busyInboundIds.add(ib.id)
    try {
      const res = await adminApi.bindAllUsersToInbound(ib.id)
      adminStore.upsertInbound(res.inbound)
      if (res.sync_result?.error) {
        toastStore.show(
          `已新增绑定 ${res.added_bindings} 人，但 Xray 同步存在告警：${res.sync_result.error}`,
          'warn',
        )
      } else {
        toastStore.show(`已为 ${ib.inbound_tag} 批量新增绑定 ${res.added_bindings} 名用户`, 'ok')
      }
    } catch (err) {
      sessionStore.handleMutationError(err, '批量绑定失败', { checkForbidden: true })
    } finally {
      busyInboundIds.delete(ib.id)
    }
  }

  async function handleDeleteInbound(ib: ServerInbound) {
    if (busyInboundIds.has(ib.id)) return
    const ok = await confirmStore.ask({
      title: `确认删除残留 Inbound「${ib.inbound_tag}」？`,
      description: `将从数据库移除 ${ib.server_name} / ${ib.inbound_tag} 的历史记录。`,
      details: [
        `级联清理该 Inbound 的用户绑定（当前 ${ib.bound_user_count} 人）`,
        `级联清理节点模板对该 Inbound 的依赖（当前 ${ib.dependent_node_count} 条模板）`,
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
    if (ib.enabled) {
      const ok = await confirmStore.ask({
        title: `确认停用 Inbound「${ib.inbound_tag}」？`,
        description: `将停用 ${ib.server_name} 上的 ${ib.inbound_tag}（${ib.protocol.toUpperCase()}）入站。`,
        details: [
          '主动从 Xray 该入站移除全部面板托管用户（u_*），静态配置用户不受影响',
          `依赖此 Inbound 的 Mihomo 节点模板（当前 ${ib.dependent_node_count} 条）将从订阅中隐藏`,
          `已绑定的用户记录（当前 ${ib.bound_user_count} 人）会保留，重新启用后自动回放`,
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
        : `已启用 ${ib.inbound_tag} 并同步已绑定用户`,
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
          Flow 再启用）。新用户自动绑定采用节点与 Inbound 双重开关「同时开启」门禁。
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
          <label class="inline-flex cursor-pointer items-center gap-2">
            <input type="checkbox" bind:checked={serverForm.enabled} />
            <span>启用节点（自动发现 Inbound 并同步用户）</span>
          </label>
          <label class="inline-flex cursor-pointer items-center gap-2">
            <input type="checkbox" bind:checked={serverForm.auto_bind_new_users} />
            <span>新用户自动绑定（与 Inbound 开关取交集）</span>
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
              <AdminStatusPill
                checked={sv.enabled}
                label={sv.enabled ? '节点启用' : '节点停用'}
                tone="ok"
                disabled={serverBusy}
                tip={sv.enabled
                  ? '点击停用此节点（停止全部 gRPC 通信并隐藏关联模板）'
                  : '点击启用此节点并立即自动发现 Inbound'}
                tipAlign="right"
                onclick={() => void handleQuickToggleServer(sv, 'enabled')}
              />
              <AdminStatusPill
                checked={sv.auto_bind_new_users}
                label="新用户自动绑定"
                tone="accent"
                dashedInactive={!sv.enabled}
                disabled={serverBusy}
                tip="开启后，新注册用户会自动绑定此节点下同样开启自动绑定的启用 Inbound"
                tipAlign="right"
                onclick={() => void handleQuickToggleServer(sv, 'auto_bind_new_users')}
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

          <!-- Seed-Admin Inline Quota Configuration Form -->
          {#if isSeedAdmin && isEditingQuota}
            <form
              onsubmit={(e) => void handleSaveQuota(e, sv)}
              class="space-y-3 border-b p-3.5 text-xs"
              style="border-color: var(--border); background-color: var(--surface)"
            >
              <div class="flex flex-wrap items-center justify-between gap-2">
                <span class="font-semibold">配置「{sv.name}」月度套餐流量与重置周期（原始 VPS 视角）</span>
                <span class="text-[11px]" style="color: var(--text-muted)">
                  十进制 GB（1000 GB = 1 TB），填 0 或留空表示不设配额
                </span>
              </div>
              <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
                <div>
                  <label for={`quota-gb-${sv.id}`} class="mb-1 block text-[11px]" style="color: var(--text-muted)">
                    月度总配额（GB）
                  </label>
                  <input
                    id={`quota-gb-${sv.id}`}
                    type="text"
                    inputmode="decimal"
                    bind:value={quotaForm.monthlyQuotaGB}
                    placeholder="如 1000（0=不限）"
                    autocomplete="off"
                    class="panel-input w-full px-2.5 py-1.5 text-base sm:text-xs"
                  />
                </div>
                <div>
                  <label for={`quota-mult-${sv.id}`} class="mb-1 block text-[11px]" style="color: var(--text-muted)">
                    VPS 计费方式
                  </label>
                  <select
                    id={`quota-mult-${sv.id}`}
                    bind:value={quotaForm.trafficMultiplier}
                    class="panel-input w-full px-2.5 py-1.5 text-base sm:text-xs"
                  >
                    <option value={2}>双向计费（默认，用户可用 ÷2）</option>
                    <option value={1}>单向计费（用户可用 ÷1）</option>
                  </select>
                </div>
                <div>
                  <label for={`quota-cycle-${sv.id}`} class="mb-1 block text-[11px]" style="color: var(--text-muted)">
                    重置周期类型
                  </label>
                  <select
                    id={`quota-cycle-${sv.id}`}
                    bind:value={quotaForm.resetCycleType}
                    class="panel-input w-full px-2.5 py-1.5 text-base sm:text-xs"
                  >
                    <option value="monthly_day">按月账单日（DMIT，月末自动截断）</option>
                    <option value="rolling_30d">固定 30 天滚动</option>
                  </select>
                </div>
                {#if quotaForm.resetCycleType === 'monthly_day'}
                  <div>
                    <label for={`quota-day-${sv.id}`} class="mb-1 block text-[11px]" style="color: var(--text-muted)">
                      每月重置日（1-31）
                    </label>
                    <input
                      id={`quota-day-${sv.id}`}
                      type="number"
                      min="1"
                      max="31"
                      bind:value={quotaForm.resetDay}
                      class="panel-input w-full px-2.5 py-1.5 text-base sm:text-xs"
                    />
                  </div>
                {:else}
                  <div>
                    <label for={`quota-anchor-${sv.id}`} class="mb-1 block text-[11px]" style="color: var(--text-muted)">
                      起始参考日期
                    </label>
                    <input
                      id={`quota-anchor-${sv.id}`}
                      type="date"
                      bind:value={quotaForm.resetAnchorDate}
                      class="panel-input w-full px-2.5 py-1.5 text-base sm:text-xs"
                    />
                  </div>
                {/if}
              </div>
              <div class="flex flex-wrap items-end justify-between gap-3">
                <div class="w-full sm:w-64">
                  <label for={`quota-tz-${sv.id}`} class="mb-1 block text-[11px]" style="color: var(--text-muted)">
                    周期基准时区（00:00 重置）
                  </label>
                  <select
                    id={`quota-tz-${sv.id}`}
                    bind:value={quotaForm.resetTimezone}
                    class="panel-input w-full px-2.5 py-1.5 text-base sm:text-xs"
                  >
                    {#each QUOTA_TIMEZONE_OPTIONS as opt (opt.value)}
                      <option value={opt.value}>{opt.label}</option>
                    {/each}
                    {#if !QUOTA_TIMEZONE_OPTIONS.some((opt) => opt.value === quotaForm.resetTimezone)}
                      <option value={quotaForm.resetTimezone}>{quotaForm.resetTimezone}</option>
                    {/if}
                  </select>
                </div>
                <div class="flex items-center gap-2">
                  <button type="submit" disabled={savingQuota} class="btn-primary px-3 py-1.5 text-xs">
                    {savingQuota ? '保存中…' : '保存配额'}
                  </button>
                  <button
                    type="button"
                    onclick={() => (quotaServerId = null)}
                    class="btn-secondary px-3 py-1.5 text-xs"
                  >
                    取消
                  </button>
                </div>
              </div>
            </form>
          {/if}

          <!-- Seed-Admin Inline Calibration Form -->
          {#if isSeedAdmin && isCalibrating && sv.monthly_quota_bytes > 0}
            <form
              onsubmit={(e) => void handleSaveCalibration(e, sv)}
              class="space-y-3 border-b p-3.5 text-xs"
              style="border-color: var(--border); background-color: var(--surface)"
            >
              <div class="flex flex-wrap items-center justify-between gap-2">
                <span class="font-semibold">校准「{sv.name}」本周期流量（DMIT 后台原始数值）</span>
                <span class="text-[11px]" style="color: var(--text-muted)">
                  月度总额 {formatBytes(sv.monthly_quota_bytes)} · 自动对齐并跨周期清零
                </span>
              </div>
              <div class="flex flex-wrap items-end gap-3">
                <div>
                  <label for={`cal-mode-${sv.id}`} class="mb-1 block text-[11px]" style="color: var(--text-muted)">
                    录入口径
                  </label>
                  <select
                    id={`cal-mode-${sv.id}`}
                    bind:value={calibrateForm.mode}
                    onchange={() => {
                      if (!qs) return
                      calibrateForm.valueGB = bytesToGBInput(
                        calibrateForm.mode === 'remaining'
                          ? Math.min(qs.raw_remaining_bytes, sv.monthly_quota_bytes)
                          : qs.raw_used_bytes,
                        true,
                      )
                    }}
                    class="panel-input px-2.5 py-1.5 text-base sm:text-xs"
                  >
                    <option value="remaining">DMIT 当前剩余流量</option>
                    <option value="used">DMIT 当前已用流量</option>
                  </select>
                </div>
                <div class="min-w-[160px] flex-1 sm:max-w-xs">
                  <label for={`cal-val-${sv.id}`} class="mb-1 block text-[11px]" style="color: var(--text-muted)">
                    数值（GB，十进制）
                  </label>
                  <input
                    id={`cal-val-${sv.id}`}
                    type="text"
                    inputmode="decimal"
                    required
                    bind:value={calibrateForm.valueGB}
                    placeholder="如 620.5"
                    autocomplete="off"
                    class="panel-input w-full px-2.5 py-1.5 text-base sm:text-xs"
                  />
                </div>
                <div class="flex items-center gap-2">
                  <button type="submit" disabled={savingCalibrate} class="btn-primary px-3 py-1.5 text-xs">
                    {savingCalibrate ? '校准中…' : '应用校准'}
                  </button>
                  <button
                    type="button"
                    onclick={() => (calibrateServerId = null)}
                    class="btn-secondary px-3 py-1.5 text-xs"
                  >
                    取消
                  </button>
                </div>
              </div>
            </form>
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
                  {const autoBindEffective = $derived(
                    sv.enabled && sv.auto_bind_new_users && ib.enabled && ib.auto_bind_new_users,
                  )}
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
                              data-tip="最近一次探测未在 Xray 中发现该 tag；已保留绑定关系，如需彻底清理可点击删除残留"
                              data-tip-align="left"
                            >
                              <AlertTriangle class="h-3 w-3" />
                              未在 Xray 中发现
                            </span>
                          {/if}
                          <span class="text-[11px]" style="color: var(--text-muted)">
                            已绑 {ib.bound_user_count} 人 · 关联 {ib.dependent_node_count} 模板
                          </span>
                        </div>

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
                              disabled={inboundBusy}
                              onclick={() => {
                                editingFlowInboundId = ib.id
                                editingFlowVal = ib.flow || ''
                              }}
                              class="underline decoration-dotted underline-offset-2 hover:opacity-80"
                              style="color: var(--accent-text)"
                            >
                              设置 Flow
                            </button>
                          </div>
                        {/if}
                      </div>

                      <div class="flex flex-wrap items-center gap-2">
                        <AdminStatusPill
                          checked={ib.enabled}
                          label={ib.enabled ? '已启用' : '已停用'}
                          tone="ok"
                          disabled={inboundBusy}
                          tip={ib.enabled
                            ? '点击停用此 Inbound（主动清理 Xray 中的面板用户 u_*）'
                            : '点击启用此 Inbound 并同步已绑定用户'}
                          tipAlign="right"
                          onclick={() => void handleToggleInboundEnabled(ib)}
                        />

                        <AdminStatusPill
                          checked={ib.auto_bind_new_users}
                          label="自动绑定"
                          suffix={ib.auto_bind_new_users && !autoBindEffective
                            ? ' (未生效)'
                            : undefined}
                          tone="accent"
                          dashedInactive={!autoBindEffective}
                          disabled={inboundBusy}
                          tip={autoBindEffective
                            ? '当前对新注册用户生效（节点与 Inbound 均已启用且开启自动绑定）'
                            : '需节点启用 + 节点自动绑定 + Inbound 启用 + Inbound 自动绑定四项同时开启才会对新用户生效'}
                          tipAlign="right"
                          onclick={() =>
                            void handleUpdateInbound(
                              ib,
                              { auto_bind_new_users: !ib.auto_bind_new_users },
                              `已${ib.auto_bind_new_users ? '关闭' : '开启'} ${ib.inbound_tag} 的新用户自动绑定`,
                            )}
                        />

                        <div class="inline-flex items-center gap-1.5">
                          <button
                            type="button"
                            disabled={inboundBusy}
                            onclick={() => void handleBindAllUsersToInbound(ib)}
                            class="btn-secondary inline-flex items-center gap-1 px-2.5 py-1 text-[11px]"
                            data-tip="将当前所有已启用用户一键绑定到此 Inbound"
                            data-tip-align="right"
                          >
                            <UserPlus class="h-3 w-3" />
                            绑定全员
                          </button>

                          {#if !ib.present_in_xray || !sv.enabled}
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
