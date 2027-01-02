<script lang="ts">
  import AlertTriangle from '@lucide/svelte/icons/alert-triangle'
  import Clock from '@lucide/svelte/icons/clock'
  import ShieldCheck from '@lucide/svelte/icons/shield-check'
  import X from '@lucide/svelte/icons/x'
  import Zap from '@lucide/svelte/icons/zap'
  import { SvelteSet } from 'svelte/reactivity'
  import {
    adminApi,
    type AdminOverviewResponse,
    type RevokeMode,
    type UserAdminView,
  } from '../api/admin'
  import { adminStore } from '../stores/admin.svelte'
  import { sessionStore } from '../stores/session.svelte'
  import { toastStore } from '../stores/toast.svelte'
  import { modalDialog } from '../utils/attachments'
  import {
    computeActiveInboundSetForNodes,
    formatDelayMinutes,
    formatRemainingTime,
    isNodeUsable,
    MAX_REVOKE_DELAY_MINUTES,
    MIN_REVOKE_DELAY_MINUTES,
    REVOKE_DELAY_PRESETS,
  } from '../utils/revoke'

  interface Props {
    user: UserAdminView
    currentUserId: number
    data: AdminOverviewResponse
    onClose: (userId: number) => void
  }

  let { user, currentUserId, data, onClose }: Props = $props()

  function nodeIdsKey(ids: readonly number[] | undefined): string {
    return [...(ids ?? [])].sort((a, b) => a - b).join(',')
  }

  const initialNodes = () => [...(user.node_ids ?? [])]
  const initialKey = () => nodeIdsKey(user.node_ids)

  let leaving = $state(false)
  let selectedNodes = $state<number[]>(initialNodes())
  let baseNodesKey = $state(initialKey())
  let dirty = $state(false)
  let externalConflict = $state(false)
  let revokeMode = $state<RevokeMode>('delayed')
  let delayValue = $state<number | null>(1)
  let delayUnit = $state<'minutes' | 'hours'>('hours')
  let saving = $state(false)
  let saveError = $state<string | null>(null)
  const busyGraceIds = new SvelteSet<number>()
  let clearingAllGrace = $state(false)
  let nowMs = $state(Date.now())
  let exitTimer: number | null = null
  let destroyed = false

  const graceBusy = $derived(clearingAllGrace || busyGraceIds.size > 0)
  const busy = $derived(saving || leaving || graceBusy)
  const validSelectedNodes = $derived(selectedNodes.filter((id) => adminStore.nodeById.has(id)))

  // Track external SSE mutations to user.node_ids while the modal stays open.
  $effect(() => {
    if (leaving || saving) return
    const liveKey = nodeIdsKey(user.node_ids)
    if (liveKey === baseNodesKey) {
      externalConflict = false
      return
    }
    if (!dirty) {
      selectedNodes = [...(user.node_ids ?? [])]
      baseNodesKey = liveKey
      externalConflict = false
    } else {
      externalConflict = true
    }
  })

  const dialogAttachment = modalDialog({
    onCancel: requestClose,
    onForceClose: () => onClose(user.id),
    canClose: () => !saving && !graceBusy,
  })

  $effect(() => {
    const timer = window.setInterval(() => {
      nowMs = Date.now()
    }, 15000)
    return () => {
      window.clearInterval(timer)
      destroyed = true
      if (exitTimer !== null) {
        window.clearTimeout(exitTimer)
      }
    }
  })

  function requestClose() {
    if (destroyed || busy) return
    leaving = true
    if (exitTimer !== null) {
      window.clearTimeout(exitTimer)
    }
    const targetId = user.id
    exitTimer = window.setTimeout(() => {
      exitTimer = null
      if (!destroyed) {
        onClose(targetId)
      }
    }, 155)
  }

  function syncLatestExternalSelection() {
    if (busy) return
    selectedNodes = [...(user.node_ids ?? [])]
    baseNodesKey = nodeIdsKey(user.node_ids)
    dirty = false
    externalConflict = false
    saveError = null
  }

  function toggleNode(nodeId: number) {
    if (busy) return
    saveError = null
    dirty = true
    if (selectedNodes.includes(nodeId)) {
      selectedNodes = selectedNodes.filter((id) => id !== nodeId)
    } else {
      selectedNodes = [...selectedNodes, nodeId]
    }
  }

  function applyPreset(minutes: number) {
    if (busy) return
    saveError = null
    if (minutes >= 60 && minutes % 60 === 0) {
      delayUnit = 'hours'
      delayValue = minutes / 60
    } else {
      delayUnit = 'minutes'
      delayValue = minutes
    }
  }

  function handleDelayUnitChange(nextUnit: 'minutes' | 'hours') {
    if (busy || nextUnit === delayUnit) return
    saveError = null
    const cur = Number(delayValue)
    if (Number.isFinite(cur) && cur > 0) {
      if (nextUnit === 'hours') {
        delayValue = Math.min(168, Math.max(1, Math.round(cur / 60)))
      } else {
        delayValue = Math.min(MAX_REVOKE_DELAY_MINUTES, Math.max(1, Math.round(cur * 60)))
      }
    } else {
      delayValue = nextUnit === 'hours' ? 1 : 60
    }
    delayUnit = nextUnit
  }

  const effectiveDelayMinutes = $derived.by(() => {
    const raw = Number(delayValue)
    if (!Number.isFinite(raw) || raw <= 0) return null
    return Math.round(delayUnit === 'hours' ? raw * 60 : raw)
  })

  const delayInvalid = $derived(
    revokeMode === 'delayed' &&
      (effectiveDelayMinutes === null ||
        effectiveDelayMinutes < MIN_REVOKE_DELAY_MINUTES ||
        effectiveDelayMinutes > MAX_REVOKE_DELAY_MINUTES),
  )

  // Compute exact deduplicated inbound impact preview (matching backend 1:1 logic).
  const impactPreview = $derived.by(() => {
    const oldNodeIds = (user.node_ids ?? []).filter((id) => adminStore.nodeById.has(id))
    const newNodeSet = new Set(validSelectedNodes)
    const removedNodeIds = oldNodeIds.filter((id) => !newNodeSet.has(id))

    const oldActive = computeActiveInboundSetForNodes(
      oldNodeIds,
      adminStore.nodeById,
      adminStore.inboundById,
    )
    const newActive = computeActiveInboundSetForNodes(
      validSelectedNodes,
      adminStore.nodeById,
      adminStore.inboundById,
    )

    const removedNodeInbounds = computeActiveInboundSetForNodes(
      removedNodeIds,
      adminStore.nodeById,
      adminStore.inboundById,
    )

    const lostInboundIds: number[] = []
    for (const ibId of oldActive) {
      if (!newActive.has(ibId)) {
        lostInboundIds.push(ibId)
      }
    }

    const keptSharedInboundIds: number[] = []
    for (const ibId of removedNodeInbounds) {
      if (newActive.has(ibId)) {
        keptSharedInboundIds.push(ibId)
      }
    }

    const accessibleCount = validSelectedNodes.filter((nid) =>
      isNodeUsable(adminStore.nodeById.get(nid), adminStore.inboundById),
    ).length

    return {
      removedNodeCount: removedNodeIds.length,
      accessibleCount,
      mergedInboundCount: newActive.size,
      lostInboundIds,
      keptSharedInboundIds,
    }
  })

  const pendingGrace = $derived(user.pending_grace_inbounds ?? [])

  function inboundLabel(ibId: number): string {
    const ib = adminStore.inboundById.get(ibId)
    return ib ? `${ib.server_name}/${ib.inbound_tag}` : `#${ibId}`
  }

  async function handleClearGrace(inboundId?: number) {
    if (busy) return
    if (inboundId) {
      busyGraceIds.add(inboundId)
    } else {
      clearingAllGrace = true
    }
    saveError = null
    try {
      const res = await adminApi.clearUserGraceInbounds(user.id, inboundId)
      adminStore.patchUser(user.id, {
        pending_grace_inbounds: res.pending_grace_inbounds,
      })
      if (res.sync_warning) {
        toastStore.show(res.sync_warning, 'warn')
      } else {
        toastStore.show(
          inboundId
            ? `已立即断开 ${user.email} 的 ${inboundLabel(inboundId)}`
            : `已立即断开 ${user.email} 的全部 ${res.cleared} 个宽限入站`,
          'ok',
        )
      }
    } catch (err) {
      sessionStore.handleMutationError(err, '立即断开失败', { checkForbidden: true })
    } finally {
      if (inboundId) {
        busyGraceIds.delete(inboundId)
      } else {
        clearingAllGrace = false
      }
    }
  }

  async function handleSave() {
    if (busy) return
    const needsRevokeChoice = impactPreview.lostInboundIds.length > 0 && user.enabled
    if (needsRevokeChoice && delayInvalid) {
      saveError = `延迟断开时间必须在 ${MIN_REVOKE_DELAY_MINUTES} 分钟至 ${MAX_REVOKE_DELAY_MINUTES} 分钟（7 天）之间`
      return
    }
    const targetUser = user
    const sentDelayMinutes =
      needsRevokeChoice && revokeMode === 'delayed' && effectiveDelayMinutes !== null
        ? effectiveDelayMinutes
        : undefined
    const payload: { node_ids: number[]; revoke_mode?: RevokeMode; delay_minutes?: number } = {
      node_ids: validSelectedNodes,
    }
    if (needsRevokeChoice) {
      payload.revoke_mode = revokeMode
      if (sentDelayMinutes !== undefined) {
        payload.delay_minutes = sentDelayMinutes
      }
    }

    saving = true
    saveError = null
    try {
      const res = await adminApi.setUserNodes(targetUser.id, payload)
      adminStore.patchUser(targetUser.id, {
        node_ids: res.node_ids,
        accessible_node_count: res.accessible_node_count,
        pending_grace_inbounds: res.pending_grace_inbounds,
      })
      if (targetUser.id === currentUserId) {
        sessionStore.scheduleMeRefresh(false)
      }
      if (res.sync_warning) {
        toastStore.show(res.sync_warning, 'warn')
      } else {
        const parts: string[] = [
          `已绑定 ${res.node_ids.length} 模板（可用 ${res.accessible_node_count}）`,
        ]
        if (res.delayed_inbound_ids.length > 0 && sentDelayMinutes !== undefined) {
          parts.push(
            `${res.delayed_inbound_ids.length} 个入站将于 ${formatDelayMinutes(sentDelayMinutes)} 后断开`,
          )
        }
        if (res.revoked_inbound_ids.length > 0) {
          parts.push(`立即断开 ${res.revoked_inbound_ids.length} 个入站`)
        }
        if (res.kept_shared_inbound_ids.length > 0) {
          parts.push(`保留 ${res.kept_shared_inbound_ids.length} 个共用入站`)
        }
        toastStore.show(`${targetUser.email}：${parts.join('，')}`, 'ok')
      }
      selectedNodes = [...res.node_ids]
      baseNodesKey = nodeIdsKey(res.node_ids)
      dirty = false
      externalConflict = false
      saving = false
      if (!destroyed) {
        requestClose()
      }
    } catch (err) {
      saving = false
      if (!destroyed) {
        saveError = err instanceof Error ? err.message : '保存用户节点绑定失败'
      }
      sessionStore.handleMutationError(err, '保存用户节点绑定失败', { checkForbidden: true })
    }
  }
</script>

<dialog
  {@attach dialogAttachment}
  aria-labelledby="user-nodes-modal-title"
  class="subman-dialog {leaving
    ? 'confirm-backdrop-exit'
    : 'confirm-backdrop-enter'} items-end justify-center p-3 backdrop-blur-[2px] sm:items-center sm:p-4"
  style="background-color: var(--backdrop)"
>
  <div
    class="{leaving
      ? 'confirm-panel-exit'
      : 'confirm-panel-enter'} panel-card flex max-h-[88vh] w-full max-w-2xl flex-col overflow-hidden"
    style="box-shadow: var(--shadow-toast)"
  >
    <div
      class="flex items-start justify-between gap-3 border-b px-4 py-3.5 sm:px-5"
      style="border-color: var(--border)"
    >
      <div class="min-w-0">
        <h3 id="user-nodes-modal-title" class="truncate text-sm font-semibold">
          节点模板绑定 — {user.email}
        </h3>
        <p class="mt-0.5 text-[11px]" style="color: var(--text-muted)">
          勾选节点模板后将自动合并去重所依赖的 Xray Inbound 并完成 JIT 注册；取消绑定时会自动保护被其他已绑定模板共用的 Inbound。
        </p>
      </div>
      <button
        type="button"
        disabled={busy}
        onclick={requestClose}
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
        已选 <strong style="color: var(--accent-text)">{validSelectedNodes.length}</strong> /
        {data.nodes.length} 模板 · 可用
        <strong style="color: var(--ok)">{impactPreview.accessibleCount}</strong> · 合并去重
        <strong>{impactPreview.mergedInboundCount}</strong> 个启用 Inbound
      </span>
      <div class="flex items-center gap-1.5">
        <button
          type="button"
          disabled={busy}
          onclick={() => {
            saveError = null
            dirty = true
            selectedNodes = data.nodes.filter((n) => n.enabled).map((n) => n.id)
          }}
          class="btn-secondary px-2 py-1 text-[11px]"
        >
          全选已启用
        </button>
        <button
          type="button"
          disabled={busy}
          onclick={() => {
            saveError = null
            dirty = true
            selectedNodes = []
          }}
          class="btn-secondary px-2 py-1 text-[11px]"
        >
          全部清空
        </button>
      </div>
    </div>

    {#if externalConflict}
      <div
        role="alert"
        class="flex flex-wrap items-center justify-between gap-2 border-b px-4 py-2 text-xs sm:px-5"
        style="border-color: var(--warn-border); background-color: var(--warn-soft); color: var(--warn)"
      >
        <span class="inline-flex items-center gap-1.5">
          <AlertTriangle class="h-3.5 w-3.5 shrink-0" />
          该用户的节点绑定已在其他页面更新，继续保存将覆盖最新配置。
        </span>
        <button
          type="button"
          disabled={busy}
          onclick={syncLatestExternalSelection}
          class="btn-secondary px-2 py-0.5 text-[11px]"
        >
          同步最新绑定
        </button>
      </div>
    {/if}

    {#if saveError}
      <div
        role="alert"
        aria-live="assertive"
        class="flex items-start gap-2 border-b px-4 py-2.5 text-xs leading-relaxed sm:px-5"
        style="border-color: var(--danger-border); background-color: var(--danger-soft); color: var(--danger)"
      >
        <span class="inline-flex h-[1lh] shrink-0 items-center" aria-hidden="true">
          <AlertTriangle class="h-3.5 w-3.5" />
        </span>
        <span class="min-w-0 flex-1 wrap-anywhere">{saveError}</span>
      </div>
    {/if}

    <div class="flex-1 space-y-4 overflow-y-auto p-4 sm:p-5">
      <!-- Pending Delayed Disconnect Queue -->
      {#if pendingGrace.length > 0}
        <div
          class="space-y-2 rounded-xl p-3 text-xs"
          style="background-color: var(--warn-soft); border: 1px solid var(--warn-border)"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span
              class="inline-flex items-center gap-1.5 font-semibold"
              style="color: var(--warn)"
            >
              <Clock class="h-3.5 w-3.5 shrink-0" />
              待延迟断开的 Inbound（{pendingGrace.length} 个，订阅已移除，连接宽限中）
            </span>
            <button
              type="button"
              disabled={busy}
              onclick={() => void handleClearGrace()}
              class="btn-danger inline-flex items-center gap-1 px-2 py-1 text-[11px]"
            >
              <Zap class="h-3 w-3" />
              {clearingAllGrace ? '断开中...' : '全部立即断开'}
            </button>
          </div>
          <div class="space-y-1.5">
            {#each pendingGrace as g (g.inbound_id)}
              <div
                class="flex flex-col gap-2 rounded-lg px-2.5 py-1.5 sm:flex-row sm:items-center sm:justify-between"
                style="background-color: var(--surface); border: 1px solid var(--border)"
              >
                <div class="flex min-w-0 flex-1 flex-wrap items-center gap-1.5 text-[11px] tabular-nums">
                  <span class="wrap-anywhere font-semibold" style="color: var(--accent-text)">
                    {g.server_name}/{g.inbound_tag}
                  </span>
                  <span class="uppercase tracking-wide" style="color: var(--text-muted)">{g.protocol}</span>
                  <span style="color: var(--warn)">
                    剩余 {formatRemainingTime(g.expires_at, nowMs)}
                  </span>
                </div>
                <button
                  type="button"
                  disabled={busy}
                  onclick={() => void handleClearGrace(g.inbound_id)}
                  class="btn-danger shrink-0 self-start px-2 py-0.5 text-[11px] sm:self-auto"
                >
                  {busyGraceIds.has(g.inbound_id) ? '处理中...' : '立即断开'}
                </button>
              </div>
            {/each}
          </div>
        </div>
      {/if}

      <!-- Node Template Checkboxes -->
      {#if data.nodes.length === 0}
        <p class="py-6 text-center text-xs" style="color: var(--text-muted)">
          暂无已创建的节点模板。请先在「模板」页新增 Mihomo 节点模板。
        </p>
      {:else}
        <div class="grid gap-2.5 sm:grid-cols-2">
          {#each data.nodes as n (n.id)}
            {const checked = $derived(selectedNodes.includes(n.id))}
            {const depIds = $derived(n.inbound_ids ?? [])}
            {const usable = $derived(isNodeUsable(n, adminStore.inboundById))}
            <label
              class="flex cursor-pointer items-start gap-2.5 rounded-xl p-3 text-xs transition"
              style={checked
                ? 'background-color: var(--accent-soft); border: 1px solid var(--accent-border)'
                : 'background-color: var(--surface-subtle); border: 1px solid var(--border)'}
            >
              <input
                type="checkbox"
                class="mt-0.5"
                disabled={busy}
                {checked}
                onchange={() => toggleNode(n.id)}
              />
              <div class="min-w-0 flex-1 space-y-1">
                <div class="flex flex-wrap items-center gap-1.5">
                  <span class="truncate font-semibold">{n.name}</span>
                  <span
                    class="inline-flex items-center rounded px-1.5 py-1 text-[10px] font-semibold uppercase leading-[1.15] tracking-wide"
                    style="background-color: var(--surface); border: 1px solid var(--border); color: var(--accent-text)"
                  >
                    {n.protocol || 'proxy'}
                  </span>
                  {#if !n.enabled}
                    <span
                      class="inline-flex items-center rounded px-1.5 py-0.5 text-[10px] leading-[1.15]"
                      style="background-color: var(--surface); color: var(--text-muted)"
                    >
                      已停用
                    </span>
                  {:else if !usable}
                    <span
                      class="inline-flex items-center rounded px-1.5 py-0.5 text-[10px] leading-[1.15]"
                      style="background-color: var(--warn-soft); color: var(--warn)"
                    >
                      依赖未就绪
                    </span>
                  {/if}
                </div>
                <div class="flex flex-wrap gap-1">
                  {#each depIds as ibId (ibId)}
                    {const ib = $derived(adminStore.inboundById.get(ibId))}
                    {const ibOk = $derived(Boolean(ib && ib.server_enabled && ib.enabled))}
                    <span
                      class="inline-flex max-w-full items-center wrap-anywhere rounded px-1.5 py-1 text-[10px] leading-snug tabular-nums"
                      style={ibOk
                        ? 'background-color: var(--surface); border: 1px solid var(--border); color: var(--text-secondary)'
                        : 'background-color: var(--surface); border: 1px dashed var(--border); color: var(--text-muted)'}
                    >
                      {ib ? `${ib.server_name}/${ib.inbound_tag}` : `#${ibId}`}
                    </span>
                  {/each}
                </div>
              </div>
            </label>
          {/each}
        </div>
      {/if}

      <!-- Unbind Inbound Revocation Strategy + Shared Inbound Preview -->
      {#if impactPreview.removedNodeCount > 0}
        <div
          class="space-y-3 rounded-xl p-3.5 text-xs"
          style="background-color: var(--surface-subtle); border: 1px solid var(--border)"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="font-semibold">
              已取消勾选 {impactPreview.removedNodeCount} 个模板 · Inbound 依赖检测预览
            </span>
          </div>

          {#if impactPreview.keptSharedInboundIds.length > 0}
            <div
              class="space-y-1 rounded-lg p-2.5 text-[11px]"
              style="background-color: var(--ok-soft); border: 1px solid var(--ok-border)"
            >
              <div class="flex items-center gap-1.5 font-medium" style="color: var(--ok)">
                <ShieldCheck class="h-3.5 w-3.5 shrink-0" />
                以下 Inbound 仍被该用户其他已绑定模板共用，将自动保留不断开：
              </div>
              <div class="flex flex-wrap gap-1 pt-0.5">
                {#each impactPreview.keptSharedInboundIds as ibId (ibId)}
                  <span
                    class="inline-flex max-w-full items-center wrap-anywhere rounded px-1.5 py-1 text-[10px] leading-snug tabular-nums"
                    style="background-color: var(--surface); border: 1px solid var(--ok-border); color: var(--ok)"
                  >
                    {inboundLabel(ibId)}
                  </span>
                {/each}
              </div>
            </div>
          {/if}

          {#if impactPreview.lostInboundIds.length === 0}
            <p class="text-[11px]" style="color: var(--text-muted)">
              本次解绑不涉及独占 Inbound 移除（仅更新订阅清单）。
            </p>
          {:else}
            <div class="space-y-1.5">
              <p class="text-[11px] font-medium" style="color: var(--text-secondary)">
                以下 {impactPreview.lostInboundIds.length} 个独占 Inbound 将失去模板依赖：
              </p>
              <div class="flex flex-wrap gap-1">
                {#each impactPreview.lostInboundIds as ibId (ibId)}
                  <span
                    class="inline-flex max-w-full items-center wrap-anywhere rounded px-1.5 py-1 text-[10px] leading-snug tabular-nums"
                    style="background-color: var(--warn-soft); border: 1px solid var(--warn-border); color: var(--warn)"
                  >
                    {inboundLabel(ibId)}
                  </span>
                {/each}
              </div>
            </div>

            {#if user.enabled}
              <fieldset class="space-y-2.5 border-t pt-2.5" style="border-color: var(--border)">
                <legend class="text-[11px] font-semibold" style="color: var(--text-secondary)">
                  选择独占 Inbound 断开方式：
                </legend>
                <div class="grid gap-2 sm:grid-cols-2">
                  <label
                    class="flex cursor-pointer items-start gap-2 rounded-lg p-2.5 text-[11px] transition"
                    style={revokeMode === 'delayed'
                      ? 'background-color: var(--accent-soft); border: 1px solid var(--accent-border)'
                      : 'background-color: var(--surface); border: 1px solid var(--border)'}
                  >
                    <input
                      type="radio"
                      name="user-revoke-mode"
                      value="delayed"
                      disabled={busy}
                      bind:group={revokeMode}
                    />
                    <span>
                      <strong class="block" style="color: var(--text)">延迟断开 Inbound（推荐）</strong>
                      <span style="color: var(--text-muted)">
                        订阅模板立即生效，给客户端刷新缓冲后再移除 Xray 入站
                      </span>
                    </span>
                  </label>
                  <label
                    class="flex cursor-pointer items-start gap-2 rounded-lg p-2.5 text-[11px] transition"
                    style={revokeMode === 'immediate'
                      ? 'background-color: var(--danger-soft); border: 1px solid var(--danger-border)'
                      : 'background-color: var(--surface); border: 1px solid var(--border)'}
                  >
                    <input
                      type="radio"
                      name="user-revoke-mode"
                      value="immediate"
                      disabled={busy}
                      bind:group={revokeMode}
                      class="panel-radio-danger"
                    />
                    <span>
                      <strong class="block" style="color: var(--danger)">立即断开 Inbound</strong>
                      <span style="color: var(--text-muted)">
                        订阅移除的同时立刻通过 gRPC 从 Xray 踢出连接
                      </span>
                    </span>
                  </label>
                </div>

                {#if revokeMode === 'delayed'}
                  <div class="space-y-2 pt-0.5">
                    <div class="flex flex-wrap items-center gap-1.5">
                      {#each REVOKE_DELAY_PRESETS as p (p.minutes)}
                        {const active = $derived(effectiveDelayMinutes === p.minutes)}
                        <button
                          type="button"
                          disabled={busy}
                          onclick={() => applyPreset(p.minutes)}
                          class="rounded-md px-2 py-1 text-[11px] font-medium transition"
                          style={active
                            ? 'background-color: var(--accent-soft); border: 1px solid var(--accent-border); color: var(--accent-text)'
                            : 'background-color: var(--surface); border: 1px solid var(--border); color: var(--text-muted)'}
                        >
                          {p.label}
                        </button>
                      {/each}
                    </div>
                    <div class="flex flex-wrap items-center gap-2">
                      <label for="user-revoke-delay" class="text-[11px]" style="color: var(--text-muted)">
                        自定义时长：
                      </label>
                      <input
                        id="user-revoke-delay"
                        type="number"
                        disabled={busy}
                        min={1}
                        max={delayUnit === 'hours' ? 168 : MAX_REVOKE_DELAY_MINUTES}
                        bind:value={delayValue}
                        class="panel-input w-24 px-2.5 py-1 text-base sm:text-xs"
                      />
                      <select
                        aria-label="延迟时间单位"
                        disabled={busy}
                        value={delayUnit}
                        onchange={(e) =>
                          handleDelayUnitChange(
                            (e.currentTarget as HTMLSelectElement).value as 'minutes' | 'hours',
                          )}
                        class="panel-input py-1 pl-2 pr-7 text-base sm:text-xs"
                      >
                        <option value="minutes">分钟</option>
                        <option value="hours">小时</option>
                      </select>
                      {#if effectiveDelayMinutes !== null && !delayInvalid}
                        <span class="text-[11px]" style="color: var(--accent-text)">
                          约 {formatDelayMinutes(effectiveDelayMinutes)}后断开
                        </span>
                      {:else}
                        <span class="text-[11px]" style="color: var(--danger)">
                          范围 1 分钟 ~ 7 天
                        </span>
                      {/if}
                    </div>
                  </div>
                {/if}
              </fieldset>
            {/if}
          {/if}
        </div>
      {/if}
    </div>

    <div
      class="flex justify-end gap-2 border-t px-4 py-3 sm:px-5"
      style="border-color: var(--border)"
    >
      <button
        type="button"
        disabled={busy}
        onclick={requestClose}
        class="btn-secondary px-3.5 py-1.5 text-xs"
      >
        取消
      </button>
      <button
        type="button"
        disabled={busy || (impactPreview.lostInboundIds.length > 0 && user.enabled && delayInvalid)}
        onclick={() => void handleSave()}
        class="btn-primary px-4 py-1.5 text-xs"
      >
        {saving ? '保存并同步中...' : '保存节点绑定'}
      </button>
    </div>
  </div>
</dialog>
