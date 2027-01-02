<script lang="ts">
  import AlertTriangle from '@lucide/svelte/icons/alert-triangle'
  import ShieldCheck from '@lucide/svelte/icons/shield-check'
  import X from '@lucide/svelte/icons/x'
  import {
    adminApi,
    type AdminNode,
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
    MAX_REVOKE_DELAY_MINUTES,
    MIN_REVOKE_DELAY_MINUTES,
    REVOKE_DELAY_PRESETS,
  } from '../utils/revoke'

  interface Props {
    node: AdminNode
    data: AdminOverviewResponse
    onClose: (nodeId: number) => void
  }

  let { node, data, onClose }: Props = $props()

  const currentUserId = $derived(sessionStore.me?.user.id ?? 0)
  const isActorSeedAdmin = $derived(Boolean(sessionStore.me?.user.is_seed_admin))

  function isProtectedFromCoAdmin(u: UserAdminView): boolean {
    if (isActorSeedAdmin) return false
    return u.is_seed_admin || (u.role === 'admin' && u.id !== currentUserId)
  }

  let frozenBoundUsers = $state.raw<UserAdminView[] | null>(null)
  const liveBoundUsers = $derived(
    (data.users ?? []).filter((u) => (u.node_ids ?? []).includes(node.id)),
  )
  const boundUsers = $derived(frozenBoundUsers ?? liveBoundUsers)
  const manageableBoundUsers = $derived(boundUsers.filter((u) => !isProtectedFromCoAdmin(u)))
  const hasProtectedBoundUsers = $derived(boundUsers.length > manageableBoundUsers.length)

  let leaving = $state(false)
  let scopeMode = $state<'all' | 'selected'>('all')
  let selectedUserIds = $state<number[]>([])
  let revokeMode = $state<RevokeMode>('delayed')
  let delayValue = $state<number | null>(1)
  let delayUnit = $state<'minutes' | 'hours'>('hours')
  let saving = $state(false)
  let saveError = $state<string | null>(null)
  let exitTimer: number | null = null
  let destroyed = false

  const busy = $derived(saving || leaving)

  // Reactively enforce selected mode whenever protected admin bindings exist for a co-admin.
  $effect(() => {
    if (hasProtectedBoundUsers && scopeMode === 'all') {
      scopeMode = 'selected'
      selectedUserIds = manageableBoundUsers.map((u) => u.id)
    }
  })

  const dialogAttachment = modalDialog({
    onCancel: requestClose,
    onForceClose: () => onClose(node.id),
    canClose: () => !saving,
  })

  $effect(() => {
    return () => {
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
    const targetId = node.id
    exitTimer = window.setTimeout(() => {
      exitTimer = null
      if (!destroyed) {
        onClose(targetId)
      }
    }, 155)
  }

  function toggleUser(uid: number) {
    if (busy) return
    saveError = null
    if (selectedUserIds.includes(uid)) {
      selectedUserIds = selectedUserIds.filter((id) => id !== uid)
    } else {
      selectedUserIds = [...selectedUserIds, uid]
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

  const targetUsers = $derived.by(() => {
    if (scopeMode === 'all') {
      return hasProtectedBoundUsers ? manageableBoundUsers : boundUsers
    }
    const set = new Set(selectedUserIds)
    return manageableBoundUsers.filter((u) => set.has(u.id))
  })

  const batchPreview = $derived.by(() => {
    let exclusiveLostCount = 0
    let sharedKeptCount = 0
    const nodeInbounds = computeActiveInboundSetForNodes(
      [node.id],
      adminStore.nodeById,
      adminStore.inboundById,
    )
    for (const u of targetUsers) {
      if (!u.enabled || nodeInbounds.size === 0) continue
      const remainingNodeIds = (u.node_ids ?? []).filter((nid) => nid !== node.id)
      const remainingInbounds = computeActiveInboundSetForNodes(
        remainingNodeIds,
        adminStore.nodeById,
        adminStore.inboundById,
      )
      for (const ibId of nodeInbounds) {
        if (remainingInbounds.has(ibId)) {
          sharedKeptCount += 1
        } else {
          exclusiveLostCount += 1
        }
      }
    }
    return {
      userCount: targetUsers.length,
      exclusiveLostCount,
      sharedKeptCount,
    }
  })

  async function handleSubmit() {
    if (busy) return
    if (targetUsers.length === 0) {
      saveError = '请至少选择 1 位要解绑的用户'
      return
    }
    if (batchPreview.exclusiveLostCount > 0 && delayInvalid) {
      saveError = `延迟断开时间必须在 ${MIN_REVOKE_DELAY_MINUTES} 分钟至 ${MAX_REVOKE_DELAY_MINUTES} 分钟（7 天）之间`
      return
    }
    const sentDelayMinutes =
      batchPreview.exclusiveLostCount > 0 && revokeMode === 'delayed' && effectiveDelayMinutes !== null
        ? effectiveDelayMinutes
        : undefined
    saving = true
    saveError = null
    try {
      const payload: {
        user_ids?: number[]
        all?: boolean
        revoke_mode?: RevokeMode
        delay_minutes?: number
      } =
        scopeMode === 'all' && !hasProtectedBoundUsers
          ? { all: true }
          : { user_ids: targetUsers.map((u) => u.id) }

      if (batchPreview.exclusiveLostCount > 0) {
        payload.revoke_mode = revokeMode
        if (sentDelayMinutes !== undefined) {
          payload.delay_minutes = sentDelayMinutes
        }
      }

      const res = await adminApi.unbindUsersFromNode(node.id, payload)
      const affectedIds = res.result.affected_user_ids ?? []
      frozenBoundUsers = [...liveBoundUsers]
      adminStore.applyNodeUnbind(res.node, affectedIds)
      if (currentUserId && affectedIds.includes(currentUserId)) {
        sessionStore.scheduleMeRefresh(false)
      }
      const syncErrs =
        res.sync_report?.results
          .filter((r) => r.error)
          .map((r) => `${r.server_name}: ${r.error}`) ?? []
      const parts = [`已为「${node.name}」解绑 ${res.result.removed_bindings} 位用户`]
      if (res.result.delayed_inbound_count > 0 && sentDelayMinutes !== undefined) {
        parts.push(
          `${res.result.delayed_inbound_count} 项入站将于 ${formatDelayMinutes(sentDelayMinutes)} 后断开`,
        )
      }
      if (res.result.revoked_inbound_count > 0) {
        parts.push(`立即断开 ${res.result.revoked_inbound_count} 项入站`)
      }
      if (res.result.kept_shared_count > 0) {
        parts.push(`自动保留 ${res.result.kept_shared_count} 项共用入站`)
      }
      if (syncErrs.length > 0) {
        toastStore.show(`${parts.join('，')}，但 Xray 同步存在告警：${syncErrs.join('; ')}`, 'warn')
      } else {
        toastStore.show(parts.join('，'), 'ok')
      }
      saving = false
      if (!destroyed) {
        requestClose()
      }
    } catch (err) {
      saving = false
      if (!destroyed) {
        saveError = err instanceof Error ? err.message : '批量解绑失败'
      }
      sessionStore.handleMutationError(err, '批量解绑失败', { checkForbidden: true })
    }
  }
</script>

<dialog
  {@attach dialogAttachment}
  aria-labelledby="node-unbind-modal-title"
  class="subman-dialog {leaving
    ? 'confirm-backdrop-exit'
    : 'confirm-backdrop-enter'} items-end justify-center p-3 backdrop-blur-[2px] sm:items-center sm:p-4"
  style="background-color: var(--backdrop)"
>
  <div
    class="{leaving
      ? 'confirm-panel-exit'
      : 'confirm-panel-enter'} panel-card flex max-h-[86vh] w-full max-w-xl flex-col overflow-hidden"
    style="box-shadow: var(--shadow-toast)"
  >
    <div
      class="flex items-start justify-between gap-3 border-b px-4 py-3.5 sm:px-5"
      style="border-color: var(--border)"
    >
      <div class="min-w-0">
        <h3 id="node-unbind-modal-title" class="truncate text-sm font-semibold">
          批量解绑用户 — {node.name}
        </h3>
        <p class="mt-0.5 text-[11px]" style="color: var(--text-muted)">
          当前共 {boundUsers.length} 位用户绑定此模板；解绑时会自动检测每位用户其他已绑定模板是否共用相同 Inbound。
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
      {#if boundUsers.length === 0}
        <p class="py-6 text-center text-xs" style="color: var(--text-muted)">
          当前暂无用户绑定此节点模板。
        </p>
      {:else}
        <!-- Scope Selection -->
        <fieldset class="space-y-2">
          <legend class="text-[11px] font-semibold" style="color: var(--text-secondary)">
            解绑用户范围
          </legend>
          <div class="grid gap-2 sm:grid-cols-2">
            <label
              class="flex cursor-pointer items-start gap-2 rounded-lg p-2.5 text-xs transition {hasProtectedBoundUsers
                ? 'cursor-not-allowed opacity-55'
                : ''}"
              style={scopeMode === 'all'
                ? 'background-color: var(--accent-soft); border: 1px solid var(--accent-border)'
                : 'background-color: var(--surface-subtle); border: 1px solid var(--border)'}
            >
              <input
                type="radio"
                name="unbind-scope"
                value="all"
                disabled={busy || hasProtectedBoundUsers}
                bind:group={scopeMode}
              />
              <span>
                <strong class="block">解绑全部用户（{boundUsers.length} 人）</strong>
                <span class="text-[11px]" style="color: var(--text-muted)">
                  {hasProtectedBoundUsers
                    ? '含受保护管理员，协管员请改用勾选指定用户'
                    : '一键解除所有已绑定用户的该节点模板'}
                </span>
              </span>
            </label>
            <label
              class="flex cursor-pointer items-start gap-2 rounded-lg p-2.5 text-xs transition"
              style={scopeMode === 'selected'
                ? 'background-color: var(--accent-soft); border: 1px solid var(--accent-border)'
                : 'background-color: var(--surface-subtle); border: 1px solid var(--border)'}
            >
              <input
                type="radio"
                name="unbind-scope"
                value="selected"
                disabled={busy}
                bind:group={scopeMode}
              />
              <span>
                <strong class="block">勾选指定用户解绑</strong>
                <span class="text-[11px]" style="color: var(--text-muted)">
                  精确选择需要移出该模板的用户
                </span>
              </span>
            </label>
          </div>
        </fieldset>

        {#if scopeMode === 'selected'}
          <div class="space-y-2">
            <div class="flex items-center justify-between text-[11px]">
              <span style="color: var(--text-muted)">
                已选 <strong style="color: var(--accent-text)">{targetUsers.length}</strong> /
                {manageableBoundUsers.length} 位可操作用户
              </span>
              <div class="flex gap-1.5">
                <button
                  type="button"
                  disabled={busy}
                  onclick={() => (selectedUserIds = manageableBoundUsers.map((u) => u.id))}
                  class="btn-secondary px-2 py-0.5 text-[11px]"
                >
                  全选
                </button>
                <button
                  type="button"
                  disabled={busy}
                  onclick={() => (selectedUserIds = [])}
                  class="btn-secondary px-2 py-0.5 text-[11px]"
                >
                  清空
                </button>
              </div>
            </div>
            <div
              class="max-h-48 space-y-1.5 overflow-y-auto rounded-lg p-2.5"
              style="background-color: var(--surface-subtle); border: 1px solid var(--border)"
            >
              {#each boundUsers as u (u.id)}
                {const locked = $derived(isProtectedFromCoAdmin(u))}
                {const checked = $derived(!locked && selectedUserIds.includes(u.id))}
                <label
                  class="flex items-center justify-between gap-2 rounded-md px-2.5 py-1.5 text-xs {locked
                    ? 'cursor-not-allowed opacity-50'
                    : 'cursor-pointer'}"
                  style={checked
                    ? 'background-color: var(--accent-soft); border: 1px solid var(--accent-border)'
                    : 'background-color: var(--surface); border: 1px solid var(--border)'}
                >
                  <div class="flex min-w-0 items-center gap-2">
                    <input
                      type="checkbox"
                      disabled={busy || locked}
                      {checked}
                      onchange={() => toggleUser(u.id)}
                    />
                    <span class="truncate font-medium">{u.email}</span>
                  </div>
                  <div class="flex shrink-0 items-center gap-1.5 text-[10px]">
                    {#if !u.enabled}
                      <span
                        class="rounded px-1.5 py-0.5"
                        style="background-color: var(--danger-soft); color: var(--danger)"
                      >
                        已禁用
                      </span>
                    {/if}
                    {#if locked}
                      <span style="color: var(--text-muted)">仅种子超管</span>
                    {/if}
                  </div>
                </label>
              {/each}
            </div>
          </div>
        {/if}

        <!-- Shared Inbound Preview + Revoke Mode -->
        {#if batchPreview.userCount > 0}
          <div
            class="space-y-3 rounded-xl p-3.5 text-xs"
            style="background-color: var(--surface-subtle); border: 1px solid var(--border)"
          >
            <div class="space-y-1 text-[11px]">
              <p class="font-semibold">
                影响预览（{batchPreview.userCount} 位用户）：
              </p>
              {#if batchPreview.sharedKeptCount > 0}
                <p class="inline-flex items-center gap-1" style="color: var(--ok)">
                  <ShieldCheck class="h-3.5 w-3.5 shrink-0" />
                  自动保护 {batchPreview.sharedKeptCount} 人次共用 Inbound（仍被其他模板使用，不会断开）
                </p>
              {/if}
              {#if batchPreview.exclusiveLostCount > 0}
                <p style="color: var(--warn)">
                  需处理 {batchPreview.exclusiveLostCount} 人次独占 Inbound 断开
                </p>
              {:else}
                <p style="color: var(--text-muted)">
                  不涉及独占 Inbound 移除（仅从订阅列表移除此模板）。
                </p>
              {/if}
            </div>

            {#if batchPreview.exclusiveLostCount > 0}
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
                      name="node-revoke-mode"
                      value="delayed"
                      disabled={busy}
                      bind:group={revokeMode}
                    />
                    <span>
                      <strong class="block" style="color: var(--text)">延迟断开 Inbound（推荐）</strong>
                      <span style="color: var(--text-muted)">订阅立即移除，到期后移除 Xray 入站</span>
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
                      name="node-revoke-mode"
                      value="immediate"
                      disabled={busy}
                      bind:group={revokeMode}
                      class="panel-radio-danger"
                    />
                    <span>
                      <strong class="block" style="color: var(--danger)">立即断开 Inbound</strong>
                      <span style="color: var(--text-muted)">订阅与 Xray 入站同步立即移除</span>
                    </span>
                  </label>
                </div>

                {#if revokeMode === 'delayed'}
                  <div class="space-y-2">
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
                      <label for="node-revoke-delay" class="text-[11px]" style="color: var(--text-muted)">
                        自定义时长：
                      </label>
                      <input
                        id="node-revoke-delay"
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
          </div>
        {/if}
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
        disabled={busy ||
          targetUsers.length === 0 ||
          (batchPreview.exclusiveLostCount > 0 && delayInvalid)}
        onclick={() => void handleSubmit()}
        class="btn-danger px-4 py-1.5 text-xs"
      >
        {saving ? '解绑处理中...' : `确认解绑（${targetUsers.length} 人）`}
      </button>
    </div>
  </div>
</dialog>
