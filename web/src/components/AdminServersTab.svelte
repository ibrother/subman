<script lang="ts">
  import AlertTriangle from '@lucide/svelte/icons/alert-triangle'
  import Check from '@lucide/svelte/icons/check'
  import Copy from '@lucide/svelte/icons/copy'
  import Edit3 from '@lucide/svelte/icons/edit-3'
  import ExternalLink from '@lucide/svelte/icons/external-link'
  import Gauge from '@lucide/svelte/icons/gauge'
  import KeyRound from '@lucide/svelte/icons/key-round'
  import Plus from '@lucide/svelte/icons/plus'
  import ShieldOff from '@lucide/svelte/icons/shield-off'
  import SlidersHorizontal from '@lucide/svelte/icons/sliders-horizontal'
  import Trash2 from '@lucide/svelte/icons/trash-2'
  import X from '@lucide/svelte/icons/x'
  import { tick } from 'svelte'
  import { on } from 'svelte/events'
  import { SvelteSet } from 'svelte/reactivity'
  import {
    adminApi,
    type AdminOverviewResponse,
    type AgentPairingResponse,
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
  import { prefersReducedMotion, sessionStore } from '../stores/session.svelte'
  import { toastStore } from '../stores/toast.svelte'
  import AdminAuditSection from './AdminAuditSection.svelte'
  import AdminStatusPill from './AdminStatusPill.svelte'
  import ServerErrorBanner from './ServerErrorBanner.svelte'
  import ServerQuotaEditor from './ServerQuotaEditor.svelte'
  import ServerStatusDot from './ServerStatusDot.svelte'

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

  // Server editor state (new servers open at top; existing servers edit inline on the card)
  let editingServer = $state<ServerInfo | null>(null)
  let showCreateServerForm = $state(false)
  let serverForm = $state({
    name: '',
    mode: 'direct' as 'direct' | 'agent',
    grpc_addr: '127.0.0.1:10085',
    enabled: false,
  })

  // One-time Agent Pairing Bundle panel (seed admin only, cleared once enrolled or dismissed)
  let activePairing = $state<AgentPairingResponse | null>(null)
  let copiedPairingField = $state<string | null>(null)
  let copiedPairingTimer: number | null = null
  let pairingNowMs = $state(Date.now())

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
    if (
      editingFlowInboundId === null &&
      quotaServerId === null &&
      calibrateServerId === null &&
      editingServer === null &&
      !showCreateServerForm
    ) {
      return
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== 'Escape' || e.isComposing || e.defaultPrevented || confirmStore.options) {
        return
      }
      editingFlowInboundId = null
      quotaServerId = null
      calibrateServerId = null
      if (!savingServer) {
        editingServer = null
        showCreateServerForm = false
      }
    }
    return on(window, 'keydown', onKeyDown)
  })

  function openQuotaEditor(sv: ServerInfo) {
    if (!isSeedAdmin) return
    calibrateServerId = null
    if (!savingServer) {
      editingServer = null
      showCreateServerForm = false
    }
    quotaServerId = quotaServerId === sv.id ? null : sv.id
  }

  function openCalibrateEditor(sv: ServerInfo) {
    if (!isSeedAdmin || sv.monthly_quota_bytes <= 0) return
    quotaServerId = null
    if (!savingServer) {
      editingServer = null
      showCreateServerForm = false
    }
    calibrateServerId = calibrateServerId === sv.id ? null : sv.id
  }

  $effect(() => {
    if (!activePairing) return
    const timer = window.setInterval(() => {
      pairingNowMs = Date.now()
    }, 1000)
    return () => window.clearInterval(timer)
  })

  $effect(() => {
    if (!activePairing) return
    const live = data.servers.find((s) => s.id === activePairing!.server.id)
    const superseded =
      live?.agent_state === 'pending' &&
      Boolean(activePairing.enroll_expires_at) &&
      live.enroll_expires_at !== activePairing.enroll_expires_at
    if (!live || live.agent_state === 'active' || live.agent_state === 'revoked' || superseded) {
      if (live?.agent_state === 'active') {
        toastStore.show(`远程 Agent「${live.name}」已完成抗量子配对`, 'ok')
      } else if (live?.agent_state === 'revoked') {
        toastStore.show(`远程 Agent「${live.name}」的凭证已被吊销，当前配对码已失效`, 'warn')
      } else if (superseded && live) {
        toastStore.show(`远程 Agent「${live.name}」的配对码已在其他会话重置，当前配对码已失效`, 'warn')
      }
      activePairing = null
    }
  })

  const pairingRemainingSec = $derived.by(() => {
    if (!activePairing?.enroll_expires_at) return null
    const exp = Date.parse(activePairing.enroll_expires_at)
    if (!Number.isFinite(exp)) return null
    return Math.max(0, Math.floor((exp - pairingNowMs) / 1000))
  })

  $effect(() => {
    void activePairing
    copiedPairingField = null
    if (copiedPairingTimer !== null) {
      window.clearTimeout(copiedPairingTimer)
      copiedPairingTimer = null
    }
    return () => {
      if (copiedPairingTimer !== null) {
        window.clearTimeout(copiedPairingTimer)
        copiedPairingTimer = null
      }
    }
  })

  async function scrollPairingIntoView(serverId: number) {
    await tick()
    const el = document.querySelector<HTMLElement>(`[data-pairing-server="${serverId}"]`)
    el?.scrollIntoView({
      behavior: prefersReducedMotion() ? 'auto' : 'smooth',
      block: 'nearest',
    })
  }

  async function copyPairingText(text: string, field: string) {
    try {
      await navigator.clipboard.writeText(text)
      copiedPairingField = field
      if (copiedPairingTimer !== null) {
        window.clearTimeout(copiedPairingTimer)
      }
      copiedPairingTimer = window.setTimeout(() => {
        copiedPairingTimer = null
        if (copiedPairingField === field) copiedPairingField = null
      }, 1800)
    } catch {
      toastStore.show('复制失败，请手动选中复制', 'warn')
    }
  }

  function openCreateServer() {
    if (!isSeedAdmin || savingServer) return
    editingServer = null
    quotaServerId = null
    calibrateServerId = null
    serverForm = {
      name: '',
      mode: 'direct',
      grpc_addr: '127.0.0.1:10085',
      enabled: false,
    }
    showCreateServerForm = true
  }

  function openEditServer(sv: ServerInfo) {
    if (savingServer || busyServerIds.has(sv.id)) return
    if (editingServer?.id === sv.id) {
      editingServer = null
      return
    }
    showCreateServerForm = false
    quotaServerId = null
    calibrateServerId = null
    editingServer = sv
    serverForm = {
      name: sv.name,
      mode: sv.mode === 'agent' ? 'agent' : 'direct',
      grpc_addr: sv.grpc_addr,
      enabled: sv.enabled,
    }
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
    if (!savingServer && editingServer && !editingServerLive) {
      editingServer = null
    } else if (editingServerProtected && editingServerLive) {
      serverForm.enabled = editingServerLive.enabled
    }
  })

  async function handleSaveServer(e: SubmitEvent) {
    e.preventDefault()
    if (savingServer) return
    const editTarget = editingServer
    if (editTarget && busyServerIds.has(editTarget.id)) return
    savingServer = true
    if (editTarget) {
      busyServerIds.add(editTarget.id)
    }
    try {
      if (editTarget) {
        const liveTarget = data.servers.find((s) => s.id === editTarget.id) ?? editTarget
        const isProtected = protectedInfra.serverIds.has(editTarget.id)
        const payload = {
          name: serverForm.name,
          grpc_addr:
            editTarget.mode === 'agent'
              ? editTarget.grpc_addr
              : !isSeedAdmin
                ? liveTarget.grpc_addr
                : serverForm.grpc_addr,
          enabled: isProtected ? liveTarget.enabled : serverForm.enabled,
        }
        const updated = await adminApi.updateServer(editTarget.id, payload)
        adminStore.upsertServer(updated)
        toastStore.show(
          payload.enabled ? 'Xray 节点已更新并触发探测同步' : 'Xray 节点已更新',
          'ok',
        )
        if (editingServer?.id === editTarget.id) {
          editingServer = null
        }
      } else if (serverForm.mode === 'agent') {
        const res = await adminApi.createAgentServer({
          name: serverForm.name,
          enabled: serverForm.enabled,
        })
        adminStore.upsertServer(res.server)
        activePairing = res
        pairingNowMs = Date.now()
        toastStore.show(
          `远程 Agent 节点「${res.server.name}」已创建，请在 10 分钟内完成配对`,
          'ok',
        )
        showCreateServerForm = false
        void scrollPairingIntoView(res.server.id)
      } else {
        const payload = {
          name: serverForm.name,
          mode: 'direct' as const,
          grpc_addr: serverForm.grpc_addr,
          enabled: serverForm.enabled,
        }
        const created = await adminApi.createServer(payload)
        adminStore.upsertServer(created)
        toastStore.show(
          payload.enabled
            ? 'Xray 节点已新增并自动探测 Inbound'
            : 'Xray 节点已新增（默认禁用，启用后将自动发现 Inbound）',
          'ok',
        )
        showCreateServerForm = false
      }
    } catch (err) {
      sessionStore.handleMutationError(err, '保存 Xray 节点失败', { checkForbidden: true })
    } finally {
      savingServer = false
      if (editTarget) {
        busyServerIds.delete(editTarget.id)
      }
    }
  }

  async function handleResetAgentPairing(sv: ServerInfo) {
    if (!isSeedAdmin || busyServerIds.has(sv.id)) return
    const isPending = sv.agent_state === 'pending'
    const isRevoked = sv.agent_state === 'revoked'
    const ok = await confirmStore.ask({
      title: isPending
        ? `重新生成「${sv.name}」的 Agent 配对码？`
        : isRevoked
          ? `为「${sv.name}」重新生成 Agent 配对码？`
          : `重置「${sv.name}」的 Agent 配对凭证？`,
      description: isPending
        ? '当前尚未使用的旧配对码将被立即作废，并生成新的 10 分钟一次性配对码。'
        : isRevoked
          ? '将为该已吊销节点生成新的 10 分钟一次性配对码，完成配对后恢复加密隧道通信。'
          : '旧的 Agent 后量子长期密钥将被立即吊销并断开在线连接，同时生成新的 10 分钟一次性配对码。',
      details: [
        '保留该服务器现有的流量配额、历史统计、Inbound 记录与节点模板绑定',
        '新配对码仅显示一次，用完即焚',
      ],
      confirmLabel: isPending ? '确认重新生成' : isRevoked ? '确认生成配对码' : '确认重置配对',
      tone: 'warn',
    })
    if (!ok) return
    busyServerIds.add(sv.id)
    try {
      const res = await adminApi.resetAgentPairing(sv.id)
      adminStore.upsertServer(res.server)
      showCreateServerForm = false
      if (!savingServer) {
        editingServer = null
      }
      quotaServerId = null
      calibrateServerId = null
      activePairing = res
      pairingNowMs = Date.now()
      toastStore.show(`已为「${sv.name}」生成新的一次性配对码（10 分钟有效）`, 'ok')
      void scrollPairingIntoView(res.server.id)
    } catch (err) {
      sessionStore.handleMutationError(err, '重置 Agent 配对失败', { checkForbidden: true })
    } finally {
      busyServerIds.delete(sv.id)
    }
  }

  async function handleRevokeAgent(sv: ServerInfo) {
    if (!isSeedAdmin || busyServerIds.has(sv.id)) return
    const ok = await confirmStore.ask({
      title: `吊销远程 Agent「${sv.name}」？`,
      description: '将立即断开该 Agent 的加密 WebSocket 连接并清除服务端保存的长期密钥，防止失陷节点继续通信。',
      details: [
        '远程 VPS 上现有的 Xray 进程内存状态不会被删除',
        '后续可通过「重新配对」为该服务器重新配对新 Agent',
      ],
      confirmLabel: '确认吊销凭证',
      tone: 'danger',
    })
    if (!ok) return
    busyServerIds.add(sv.id)
    try {
      const res = await adminApi.revokeAgent(sv.id)
      adminStore.upsertServer(res.server)
      if (activePairing?.server.id === sv.id) {
        activePairing = null
      }
      toastStore.show(`已吊销远程 Agent「${sv.name}」的凭证并断开连接`, 'ok')
    } catch (err) {
      sessionStore.handleMutationError(err, '吊销 Agent 失败', { checkForbidden: true })
    } finally {
      busyServerIds.delete(sv.id)
    }
  }

  async function handleToggleServerEnabled(sv: ServerInfo) {
    if (busyServerIds.has(sv.id) || protectedInfra.serverIds.has(sv.id)) return
    const nextEnabled = !sv.enabled
    if (!nextEnabled) {
      const isAgent = sv.mode === 'agent'
      const ok = await confirmStore.ask({
        title: `确认停用 Xray 节点「${sv.name}」？`,
        description: isAgent
          ? `停用后，面板将立即断开远程 Agent（${sv.agent_id || sv.name}）的加密 WebSocket 隧道并停止通信。`
          : `停用后，面板将彻底停止与 ${sv.grpc_addr} 的一切 gRPC 通信。`,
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
      if (editingServer?.id === sv.id) {
        serverForm.enabled = updated.enabled
      }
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
    const targetDesc =
      sv.mode === 'agent' ? `远程 Agent（${sv.agent_id || sv.name}）` : sv.grpc_addr
    const ok = await confirmStore.ask({
      title: `确认删除 Xray 节点「${sv.name}」？`,
      description: `将删除节点记录 ${targetDesc} 及其全部关联数据，此操作不可恢复。`,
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
      if (activePairing?.server.id === sv.id) activePairing = null
      if (quotaServerId === sv.id) quotaServerId = null
      if (calibrateServerId === sv.id) calibrateServerId = null
      if (editingServer?.id === sv.id) {
        editingServer = null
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
    <div class="mb-4 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
      <div class="min-w-0 flex-1">
        <div class="flex flex-wrap items-center gap-2">
          <h3 class="text-sm font-semibold">Xray Core 节点与 Inbound 管理</h3>
          {#if data.xray_latest_release?.version}
            <a
              href={data.xray_latest_release.url ||
                'https://github.com/XTLS/Xray-core/releases/latest'}
              target="_blank"
              rel="noreferrer"
              class="inline-flex items-center gap-1 rounded-full px-2.5 py-1 text-[11px] font-medium leading-[1.15] tabular-nums transition hover:opacity-85"
              style="background-color: var(--accent-soft); border: 1px solid var(--accent-border); color: var(--accent-text)"
            >
              <span>Xray-core GitHub 最新：{data.xray_latest_release.version}</span>
              <ExternalLink class="h-3 w-3 shrink-0" />
            </a>
          {:else if data.xray_latest_release?.error}
            <button
              type="button"
              onclick={() => toastStore.show(data.xray_latest_release.error!, 'warn')}
              class="inline-flex items-center rounded-full px-2.5 py-1 text-[10px] font-medium leading-[1.15] transition hover:opacity-85"
              style="background-color: var(--danger-soft); border: 1px solid var(--danger-border); color: var(--danger)"
              data-tip={data.xray_latest_release.error}
              data-tip-align="left"
              aria-label={`Xray-core 最新版获取失败：${data.xray_latest_release.error}`}
            >
              Xray-core 最新版获取失败
            </button>
          {/if}
        </div>
        <p class="mt-0.5 text-xs leading-relaxed" style="color: var(--text-muted)">
          仅对已启用节点执行 <code>ListInbounds</code> 自动发现（新发现 Inbound 默认停用，便于先配
          Flow 再启用）。用户权限与自动绑定已统一在「模板」页按节点模板管理。
        </p>
      </div>
      {#if isSeedAdmin}
        <button
          type="button"
          disabled={savingServer}
          onclick={openCreateServer}
          class="btn-primary inline-flex shrink-0 items-center gap-1.5 self-start px-3 py-1.5 text-xs sm:self-auto"
        >
          <Plus class="h-3.5 w-3.5" />
          新增 Xray 节点
        </button>
      {/if}
    </div>

    {#if data.discovery_errors && data.discovery_errors.length > 0}
      <div
        class="mb-4 wrap-anywhere rounded-lg px-3 py-2 text-xs"
        style="background-color: var(--warn-soft); border: 1px solid var(--warn-border); color: var(--warn)"
      >
        探测部分节点 Inbound 时存在异常：{data.discovery_errors.join('；')}
      </div>
    {/if}

    {#snippet pairingGuide(pairing: AgentPairingResponse)}
      <div
        data-pairing-server={pairing.server.id}
        class="space-y-3 border-b p-3.5 text-xs"
        style="border-color: var(--border); background-color: var(--accent-soft)"
      >
        <div class="flex items-start justify-between gap-2">
          <div class="min-w-0 flex-1">
            <h4 class="wrap-anywhere font-semibold" style="color: var(--accent-text)">
              一次性抗量子配对引导 — {pairing.server.name}
            </h4>
            <p class="mt-0.5 text-[11px] leading-relaxed tabular-nums" style="color: var(--text-muted)">
              此配对码仅显示一次、用完即焚。{pairingRemainingSec !== null
                ? pairingRemainingSec > 0
                  ? `剩余有效时间：${Math.floor(pairingRemainingSec / 60)} 分 ${pairingRemainingSec % 60} 秒`
                  : '已过期，请点击「重新配对」重新生成'
                : '有效期 10 分钟'}
              · 已包含 Server 公钥指纹（ML-KEM-1024 + X25519 防 MITM）{pairing.cf_token_included
                ? ' 与 CF Service Token'
                : !sessionStore.me?.dev_auth_enabled
                  ? '（未内嵌 CF Secret，配对时将交互隐藏输入）'
                  : ''}。
            </p>
          </div>
          <button
            type="button"
            onclick={() => (activePairing = null)}
            class="btn-secondary shrink-0 p-1"
            aria-label="关闭配对面板"
          >
            <X class="h-3.5 w-3.5" />
          </button>
        </div>

        <div class="space-y-2 rounded-lg p-3" style="background-color: var(--surface); border: 1px solid var(--border)">
          <div class="flex flex-col gap-1.5 sm:flex-row sm:items-center sm:justify-between">
            <span class="min-w-0 flex-1 font-medium leading-relaxed">步骤 1 · 在远程 VPS 安装轻量 Agent 后，以 subman-agent 用户无回显运行配对：</span>
            <button
              type="button"
              onclick={() => void copyPairingText('sudo -u subman-agent subman-agent enroll', 'cmd')}
              class="btn-secondary inline-flex shrink-0 items-center gap-1 self-start px-2 py-1 text-[11px] sm:self-auto"
            >
              {#if copiedPairingField === 'cmd'}
                <Check class="h-3 w-3" />已复制命令
              {:else}
                <Copy class="h-3 w-3" />复制命令
              {/if}
            </button>
          </div>
          <code class="block wrap-anywhere rounded px-2.5 py-1.5 font-mono text-[11px]" style="background-color: var(--surface-subtle)">
            sudo -u subman-agent subman-agent enroll
          </code>

          <div class="flex flex-col gap-1.5 pt-1 sm:flex-row sm:items-center sm:justify-between">
            <span class="min-w-0 flex-1 font-medium leading-relaxed">步骤 2 · 按提示粘贴以下一次性 Pairing Bundle（输入自动隐藏，不留 bash_history / ps）：</span>
            <button
              type="button"
              onclick={() => void copyPairingText(pairing.pairing_bundle, 'bundle')}
              class="btn-primary inline-flex shrink-0 items-center gap-1 self-start px-2.5 py-1 text-[11px] sm:self-auto"
            >
              {#if copiedPairingField === 'bundle'}
                <Check class="h-3 w-3" />已复制配对码
              {:else}
                <Copy class="h-3 w-3" />复制 Pairing Bundle
              {/if}
            </button>
          </div>
          <textarea
            readonly
            rows={2}
            value={pairing.pairing_bundle}
            aria-label="一次性 Pairing Bundle"
            class="panel-input w-full break-all p-2 font-mono text-[11px]"
          ></textarea>
          <p class="wrap-anywhere text-[11px]" style="color: var(--text-muted)">
            Server 公钥指纹 Pin：<code>{pairing.server_pub_pin}</code> · Agent ID：<code>{pairing.server.agent_id}</code>
          </p>
        </div>
      </div>
    {/snippet}

    {#if showCreateServerForm && !editingServer}
      <form
        onsubmit={(e) => void handleSaveServer(e)}
        class="panel-subtle mb-5 space-y-3 p-4"
        style="border-color: var(--accent-border)"
      >
        <h4 class="text-xs font-semibold" style="color: var(--accent-text)">
          新增 Xray Core 节点
        </h4>
        <fieldset class="space-y-1.5">
          <legend class="text-[11px]" style="color: var(--text-muted)">接入方式</legend>
          <div class="grid gap-2 sm:grid-cols-2">
            <label
              class="flex cursor-pointer items-start gap-2 rounded-lg p-2.5 text-xs transition"
              style={serverForm.mode === 'direct'
                ? 'background-color: var(--accent-soft); border: 1px solid var(--accent-border)'
                : 'background-color: var(--surface); border: 1px solid var(--border)'}
            >
              <input
                type="radio"
                name="sv-mode"
                value="direct"
                disabled={savingServer}
                bind:group={serverForm.mode}
                onchange={() => {
                  serverForm.enabled = false
                }}
              />
              <span>
                <strong class="block">直连 Xray gRPC</strong>
                <span class="text-[11px]" style="color: var(--text-muted)">适合本机 127.0.0.1 或内网直连</span>
              </span>
            </label>
            <label
              class="flex cursor-pointer items-start gap-2 rounded-lg p-2.5 text-xs transition"
              style={serverForm.mode === 'agent'
                ? 'background-color: var(--accent-soft); border: 1px solid var(--accent-border)'
                : 'background-color: var(--surface); border: 1px solid var(--border)'}
            >
              <input
                type="radio"
                name="sv-mode"
                value="agent"
                disabled={savingServer}
                bind:group={serverForm.mode}
                onchange={() => {
                  serverForm.enabled = true
                }}
              />
              <span>
                <strong class="block">远程 Agent（PQ 加密 WS）</strong>
                <span class="text-[11px]" style="color: var(--text-muted)">VPS 主动出站连回，无需公网开端口或组网</span>
              </span>
            </label>
          </div>
        </fieldset>
        {#if serverForm.mode === 'agent' && !data.agent_cf_auth_enabled}
          <p
            class="rounded-lg px-3 py-2 text-[11px]"
            style="background-color: var(--warn-soft); border: 1px solid var(--warn-border); color: var(--warn)"
          >
            当前生产环境尚未配置 <code>agent_cf_access_audience</code> 与 <code>agent_cf_client_id</code>，请先在服务端配置独立 CF Access Service Auth 应用后再创建远程 Agent（同机节点请直接使用「直连 Xray gRPC」模式）。
          </p>
        {/if}
        <div class="grid gap-3 {serverForm.mode === 'direct' ? 'sm:grid-cols-2' : ''}">
          <div>
            <label for="sv-create-name" class="mb-1 block text-[11px]" style="color: var(--text-muted)">
              节点名称
            </label>
            <input
              id="sv-create-name"
              required
              disabled={savingServer}
              bind:value={serverForm.name}
              placeholder="例如：local / jp-01"
              class="panel-input w-full px-3 py-2 text-base sm:text-xs"
            />
          </div>
          {#if serverForm.mode === 'direct'}
            <div>
              <label for="sv-create-grpc" class="mb-1 block text-[11px]" style="color: var(--text-muted)">
                Xray gRPC 地址
              </label>
              <input
                id="sv-create-grpc"
                required
                disabled={savingServer}
                bind:value={serverForm.grpc_addr}
                placeholder="127.0.0.1:10085"
                autocomplete="off"
                autocapitalize="off"
                spellcheck={false}
                class="panel-input w-full px-3 py-2 font-mono text-base sm:text-xs"
              />
            </div>
          {/if}
        </div>
        <div class="flex flex-wrap items-center gap-5 pt-1 text-xs">
          <label class="inline-flex cursor-pointer items-center gap-2">
            <input type="checkbox" disabled={savingServer} bind:checked={serverForm.enabled} />
            <span>启用节点（自动发现 Inbound 并同步用户）</span>
          </label>
        </div>
        <div class="flex justify-end gap-2 pt-1">
          <button
            type="button"
            disabled={savingServer}
            onclick={() => (showCreateServerForm = false)}
            class="btn-secondary px-3 py-1.5 text-xs"
          >
            取消
          </button>
          <button
            type="submit"
            disabled={savingServer || (serverForm.mode === 'agent' && !data.agent_cf_auth_enabled)}
            class="btn-primary px-4 py-1.5 text-xs"
          >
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
        {const isEditingServer = $derived(editingServer?.id === sv.id)}
        {const isShowingPairing = $derived(isSeedAdmin && activePairing?.server.id === sv.id)}
        {const showLiveRuntime = $derived(
          sv.enabled &&
            (sv.mode !== 'agent' || (sv.agent_state === 'active' && Boolean(sv.agent_online))),
        )}
        {const trimmedLastError = $derived((sv.last_error ?? '').trim())}
        {const showServerError = $derived(
          sv.enabled && !(sv.mode === 'agent' && sv.agent_state === 'pending') && trimmedLastError !== '',
        )}
        <div class="panel-subtle">
          <!-- Server Header -->
          <div
            class="rounded-t-lg border-b p-3.5 text-xs"
            style="border-color: var(--border); background-color: var(--surface)"
          >
            <div class="flex flex-col gap-3 lg:flex-row lg:items-start lg:justify-between">
              <div class="min-w-0 flex-1">
                <div class="flex flex-wrap items-center gap-2">
                  <ServerStatusDot server={sv} runtime={rt} />
                  <span class="min-w-0 wrap-anywhere text-sm font-semibold">{sv.name}</span>
                  {#if sv.mode === 'agent'}
                    <span
                      class="inline-flex items-center rounded px-1.5 py-1 text-[10px] font-semibold leading-[1.15] tabular-nums"
                      style="background-color: var(--accent-soft); border: 1px solid var(--accent-border); color: var(--accent-text)"
                    >
                      Agent WS · PQ{sv.enabled &&
                      sv.agent_state === 'active' &&
                      sv.agent_online &&
                      sv.agent_rtt_ms
                        ? ` · ${sv.agent_rtt_ms}ms`
                        : ''}
                    </span>
                    {#if sv.agent_version}
                      <span
                        class="inline-flex items-center rounded px-2 py-1 text-[10px] font-medium leading-[1.15] tabular-nums"
                        style="background-color: var(--surface-subtle); border: 1px solid var(--border); color: var(--text-muted)"
                      >
                        Agent {sv.agent_version}
                      </span>
                    {/if}
                  {:else}
                    <code class="break-all" style="color: var(--accent-text)">{sv.grpc_addr}</code>
                  {/if}

                  {#if sv.enabled && !(sv.mode === 'agent' && sv.agent_state === 'pending')}
                    {#if sv.mode === 'agent' && sv.agent_state === 'revoked'}
                      <span
                        class="inline-flex items-center rounded px-2 py-1 text-[10px] font-medium leading-[1.15]"
                        style="background-color: var(--danger-soft); border: 1px solid var(--danger-border); color: var(--danger)"
                      >
                        凭证已吊销
                      </span>
                    {:else if rt?.runtime_error}
                      <span
                        class="inline-flex items-center rounded px-2 py-1 text-[10px] font-medium leading-[1.15]"
                        style="background-color: var(--danger-soft); border: 1px solid var(--danger-border); color: var(--danger)"
                      >
                        {rt.version_note || '获取版本失败'}
                      </span>
                    {:else if curVer}
                      {#if isUpToDate}
                        <span
                          class="inline-flex items-center rounded px-2 py-1 text-[10px] font-medium leading-[1.15] tabular-nums"
                          style="background-color: var(--ok-soft); border: 1px solid var(--ok-border); color: var(--ok)"
                          data-tip="已是最新版本"
                        >
                          Xray {curVer}
                        </span>
                      {:else if hasUpdate}
                        <a
                          href={data.xray_latest_release.url ||
                            'https://github.com/XTLS/Xray-core/releases/latest'}
                          target="_blank"
                          rel="noreferrer"
                          class="inline-flex items-center gap-1 rounded px-2 py-1 text-[10px] font-medium leading-[1.15] tabular-nums transition hover:opacity-85"
                          style="background-color: var(--warn-soft); border: 1px solid var(--warn-border); color: var(--warn)"
                          data-tip={`可升级至 ${latestVer}`}
                          aria-label={`Xray ${curVer}，可升级至 ${latestVer}`}
                        >
                          Xray {curVer}
                          <ExternalLink class="h-2.5 w-2.5 shrink-0" />
                        </a>
                      {:else}
                        <span
                          class="inline-flex items-center rounded px-2 py-1 text-[10px] font-medium leading-[1.15] tabular-nums"
                          style="background-color: var(--surface-subtle); border: 1px solid var(--border)"
                        >
                          Xray {curVer}
                        </span>
                      {/if}
                    {/if}
                  {/if}
                </div>
                <p class="mt-1 text-[11px] tabular-nums" style="color: var(--text-muted)">
                  {#if sv.mode === 'agent' && sv.agent_state === 'pending' && !sv.last_seen_at}
                    等待远程 Agent 完成首次配对{sv.enroll_expires_at
                      ? ` · 配对码截止：${formatDateTime(sv.enroll_expires_at)}`
                      : ''}
                  {:else}
                    最近健康时间：{formatDateTime(sv.last_seen_at)}{showLiveRuntime && rt && rt.uptime_sec > 0
                      ? ` · 运行时长：${formatUptime(rt.uptime_sec)}`
                      : ''}{showLiveRuntime && rt && rt.alloc_bytes > 0
                      ? ` · 内存：${formatMemoryBytes(rt.alloc_bytes)}`
                      : ''}
                  {/if}
                </p>
              </div>

              <div class="flex flex-wrap items-center gap-1.5 lg:ml-auto lg:shrink-0 lg:justify-end">
                {const serverProtected = $derived(protectedInfra.serverIds.has(sv.id))}
                <AdminStatusPill
                  checked={sv.enabled}
                  label={sv.enabled ? '节点启用' : '节点停用'}
                  tone="ok"
                  disabled={serverBusy || serverProtected}
                  tip={serverProtected
                    ? '该服务器已关联种子超管或其他管理员，仅种子超管可启停'
                    : sv.enabled
                      ? sv.mode === 'agent'
                        ? '点击停用此节点（断开 Agent 加密隧道并隐藏关联模板）'
                        : '点击停用此节点（停止全部 gRPC 通信并隐藏关联模板）'
                      : sv.mode === 'agent'
                        ? '点击启用此节点（允许远程 Agent 接入并自动发现 Inbound）'
                        : '点击启用此节点并立即自动发现 Inbound'}
                  tipAlign="lg-right"
                  onclick={() => void handleToggleServerEnabled(sv)}
                />
                {#if isSeedAdmin}
                  {#if sv.mode === 'agent'}
                    <button
                      type="button"
                      disabled={serverBusy}
                      onclick={() => void handleResetAgentPairing(sv)}
                      class="btn-secondary inline-flex items-center gap-1 px-2.5 py-1 text-[11px]"
                      data-tip={sv.agent_state === 'pending'
                        ? '作废当前未使用的配对码并生成新的 10 分钟一次性配对码（仅种子超管）'
                        : sv.agent_state === 'revoked'
                          ? '为已吊销节点生成新的 10 分钟一次性配对码（仅种子超管）'
                          : '吊销旧密钥并生成新的 10 分钟一次性配对码（仅种子超管）'}
                      data-tip-align="lg-right"
                    >
                      <KeyRound class="h-3 w-3" />
                      {sv.agent_state === 'active' ? '重置配对' : '重新配对'}
                    </button>
                    {#if sv.agent_state === 'active' || sv.agent_state === 'pending'}
                      <button
                        type="button"
                        disabled={serverBusy}
                        onclick={() => void handleRevokeAgent(sv)}
                        class="btn-danger inline-flex items-center gap-1 px-2.5 py-1 text-[11px]"
                        data-tip={sv.agent_state === 'pending'
                          ? '立即作废待使用的一次性配对码（仅种子超管）'
                          : '立即断开该 Agent 并作废其长期密钥（仅种子超管）'}
                        data-tip-align="lg-right"
                      >
                        <ShieldOff class="h-3 w-3" />
                        吊销
                      </button>
                    {/if}
                  {/if}
                  <button
                    type="button"
                    disabled={serverBusy}
                    aria-expanded={isEditingQuota}
                    onclick={() => openQuotaEditor(sv)}
                    class="btn-secondary inline-flex items-center gap-1 px-2.5 py-1 text-[11px]"
                    data-tip="仅种子超管可配置月度套餐流量与重置周期"
                    data-tip-align="lg-right"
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
                      data-tip-align="lg-right"
                    >
                      <SlidersHorizontal class="h-3 w-3" />
                      校准
                    </button>
                  {/if}
                {/if}
                <button
                  type="button"
                  disabled={serverBusy || savingServer}
                  aria-expanded={isEditingServer}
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
            {#if showServerError}
              <ServerErrorBanner serverId={sv.id} message={trimmedLastError} />
            {/if}
          </div>

          <!-- Quota Status Strip (visible to all admins; edit/calibrate restricted to seed admins) -->
          {#if qs}
            <div
              class="border-b px-3.5 py-2.5 text-xs tabular-nums"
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
                      class="inline-flex items-center rounded-full px-2 py-1 text-[10px] font-medium leading-[1.15]"
                      style="background-color: var(--danger-soft); color: var(--danger)"
                    >
                      配额已耗尽
                    </span>
                  {/if}
                  {#if qs.calibrated}
                    <span
                      class="inline-flex items-center rounded-full px-2 py-1 text-[10px] font-medium leading-[1.15]"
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

          <!-- Seed-Admin Inline Agent Pairing Guide -->
          {#if isShowingPairing && activePairing}
            {@render pairingGuide(activePairing)}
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

          <!-- Inline Server Editor -->
          {#if isEditingServer}
            {const editLocked = $derived(savingServer || serverBusy)}
            <form
              onsubmit={(e) => void handleSaveServer(e)}
              class="space-y-3 border-b p-3.5 text-xs"
              style="border-color: var(--border); background-color: var(--surface)"
            >
              <div class="flex flex-wrap items-center justify-between gap-2">
                <span class="font-semibold">
                  编辑 Xray 节点「{sv.name}」{sv.mode === 'agent' ? '（远程 Agent 模式）' : ''}
                </span>
                <span class="text-[11px]" style="color: var(--text-muted)">
                  按 Esc 或点击取消关闭
                </span>
              </div>
              <div class="grid gap-3 {serverForm.mode === 'direct' ? 'sm:grid-cols-2' : ''}">
                <div>
                  <label
                    for={`sv-name-${sv.id}`}
                    class="mb-1 block text-[11px]"
                    style="color: var(--text-muted)"
                  >
                    节点名称
                  </label>
                  <input
                    id={`sv-name-${sv.id}`}
                    required
                    disabled={editLocked}
                    bind:value={serverForm.name}
                    placeholder="例如：local / jp-01"
                    class="panel-input w-full px-2.5 py-1.5 text-base sm:text-xs"
                  />
                </div>
                {#if serverForm.mode === 'direct'}
                  <div>
                    <label
                      for={`sv-grpc-${sv.id}`}
                      class="mb-1 block text-[11px]"
                      style="color: var(--text-muted)"
                    >
                      Xray gRPC 地址{!isSeedAdmin ? '（仅种子超管可修改）' : ''}
                    </label>
                    <input
                      id={`sv-grpc-${sv.id}`}
                      required
                      disabled={!isSeedAdmin || editLocked}
                      bind:value={serverForm.grpc_addr}
                      placeholder="127.0.0.1:10085"
                      autocomplete="off"
                      autocapitalize="off"
                      spellcheck={false}
                      class="panel-input w-full px-2.5 py-1.5 font-mono text-base sm:text-xs"
                    />
                  </div>
                {/if}
              </div>
              <div class="flex flex-wrap items-center justify-between gap-3 pt-0.5">
                <label
                  class="inline-flex items-center gap-2 {editingServerProtected || editLocked
                    ? 'cursor-not-allowed opacity-60'
                    : 'cursor-pointer'}"
                >
                  <input
                    type="checkbox"
                    disabled={editingServerProtected || editLocked}
                    bind:checked={serverForm.enabled}
                  />
                  <span>
                    启用节点（自动发现 Inbound 并同步用户）{editingServerProtected
                      ? '（已关联受保护管理员，仅种子超管可启停）'
                      : ''}
                  </span>
                </label>
                <div class="flex items-center gap-2">
                  <button
                    type="submit"
                    disabled={editLocked}
                    class="btn-primary px-3 py-1.5 text-xs"
                  >
                    {savingServer ? '保存中…' : '保存节点'}
                  </button>
                  <button
                    type="button"
                    disabled={savingServer}
                    onclick={() => (editingServer = null)}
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
                  <div
                    class="rounded-lg p-3 text-xs"
                    style="background-color: var(--surface); border: 1px solid var(--border); opacity: {sv.enabled
                      ? 1
                      : 0.72}"
                  >
                    <div class="flex flex-col gap-2.5 lg:flex-row lg:items-center lg:justify-between">
                      <div class="min-w-0 flex-1 space-y-1">
                        <div class="flex flex-wrap items-center gap-2">
                          <span class="break-all font-mono font-semibold" style="color: var(--accent-text)">
                            {ib.inbound_tag}
                          </span>
                          <span
                            class="inline-flex items-center rounded px-1.5 py-1 text-[10px] font-semibold uppercase leading-[1.15] tracking-wide"
                            style="background-color: var(--ok-soft); color: var(--ok)"
                          >
                            {ib.protocol}
                          </span>
                          {#if !ib.present_in_xray}
                            <span
                              class="inline-flex items-center gap-1 rounded px-1.5 py-1 text-[10px] font-medium leading-[1.15]"
                              style="background-color: var(--warn-soft); border: 1px solid var(--warn-border); color: var(--warn)"
                              data-tip="最近一次探测未在 Xray 中发现该 tag；已保留模板依赖关系，如需彻底清理可点击删除残留"
                              data-tip-align="left"
                            >
                              <AlertTriangle class="h-3 w-3 shrink-0" />
                              未在 Xray 中发现
                            </span>
                          {/if}
                          <span class="text-[11px] tabular-nums" style="color: var(--text-muted)">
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

                      <div class="flex flex-wrap items-center gap-2 lg:shrink-0">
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
                          tipAlign="lg-right"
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
