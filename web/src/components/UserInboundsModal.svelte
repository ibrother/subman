<script lang="ts">
  import AlertTriangle from '@lucide/svelte/icons/alert-triangle'
  import X from '@lucide/svelte/icons/x'
  import { adminApi, type AdminOverviewResponse, type UserAdminView } from '../api/admin'
  import { adminStore } from '../stores/admin.svelte'
  import { sessionStore } from '../stores/session.svelte'
  import { toastStore } from '../stores/toast.svelte'
  import { modalDialog } from '../utils/attachments'

  interface Props {
    user: UserAdminView
    currentUserId: number
    data: AdminOverviewResponse
    onClose: (userId: number) => void
  }

  let { user, currentUserId, data, onClose }: Props = $props()

  // Modal is mounted conditionally per open action, so copying initial inbound_ids on mount is intentional.
  const initialInbounds = () => [...(user.inbound_ids ?? [])]

  let leaving = $state(false)
  let selectedInbounds = $state<number[]>(initialInbounds())
  let saving = $state(false)
  let saveError = $state<string | null>(null)
  let exitTimer: number | null = null
  let destroyed = false

  const validSelectedInbounds = $derived(
    selectedInbounds.filter((id) => adminStore.inboundById.has(id)),
  )

  const dialogAttachment = modalDialog({
    onCancel: requestClose,
    onForceClose: () => onClose(user.id),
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
    if (destroyed || saving || leaving) return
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

  function toggleInbound(inboundId: number) {
    if (saving || leaving) return
    saveError = null
    if (selectedInbounds.includes(inboundId)) {
      selectedInbounds = selectedInbounds.filter((id) => id !== inboundId)
    } else {
      selectedInbounds = [...selectedInbounds, inboundId]
    }
  }

  async function handleSave() {
    if (saving || leaving) return
    const targetUser = user
    const payloadIds = validSelectedInbounds
    saving = true
    saveError = null
    try {
      const res = await adminApi.setUserInbounds(targetUser.id, payloadIds)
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
      saving = false
      if (!destroyed) {
        requestClose()
      }
    } catch (err) {
      saving = false
      if (!destroyed) {
        saveError = err instanceof Error ? err.message : '保存用户 Inbound 绑定失败'
      }
      sessionStore.handleMutationError(err, '保存用户 Inbound 绑定失败', { checkForbidden: true })
    }
  }

  const previewAccessibleCount = $derived.by(() => {
    const selectedSet = new Set(validSelectedInbounds)
    return data.nodes.filter((n) => {
      if (!n.enabled || !n.inbound_ids || n.inbound_ids.length === 0) return false
      return n.inbound_ids.every((id) => {
        if (!selectedSet.has(id)) return false
        const ib = adminStore.inboundById.get(id)
        return Boolean(ib && ib.server_enabled && ib.enabled)
      })
    }).length
  })
</script>

<dialog
  {@attach dialogAttachment}
  aria-labelledby="user-inbounds-modal-title"
  class="subman-dialog {leaving
    ? 'confirm-backdrop-exit'
    : 'confirm-backdrop-enter'} items-end justify-center p-3 backdrop-blur-[2px] sm:items-center sm:p-4"
  style="background-color: var(--backdrop)"
>
  <div
    class="{leaving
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
          管理用户 Inbound 绑定 — {user.email}
        </h3>
        <p class="mt-0.5 text-[11px]" style="color: var(--text-muted)">
          保存后将立即通过 gRPC 同步至对应 Xray 节点，并实时决定该用户的 Mihomo 订阅清单。
        </p>
      </div>
      <button
        type="button"
        disabled={saving || leaving}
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
        已勾选 <strong style="color: var(--accent-text)">{validSelectedInbounds.length}</strong> 个
        Inbound · 预计可用节点模板
        <strong style="color: var(--ok)">{previewAccessibleCount}</strong> / {data.nodes.length} 条
      </span>
      <div class="flex items-center gap-1.5">
        <button
          type="button"
          disabled={saving || leaving}
          onclick={() => {
            saveError = null
            selectedInbounds = data.server_inbounds
              .filter((ib) => ib.server_enabled && ib.enabled)
              .map((ib) => ib.id)
          }}
          class="btn-secondary px-2 py-1 text-[11px]"
        >
          全选已启用
        </button>
        <button
          type="button"
          disabled={saving || leaving}
          onclick={() => {
            saveError = null
            selectedInbounds = []
          }}
          class="btn-secondary px-2 py-1 text-[11px]"
        >
          全部清空
        </button>
      </div>
    </div>

    {#if saveError}
      <div
        role="alert"
        aria-live="assertive"
        class="flex items-start gap-2 border-b px-4 py-2.5 text-xs sm:px-5"
        style="border-color: var(--danger-border); background-color: var(--danger-soft); color: var(--danger)"
      >
        <AlertTriangle class="mt-0.5 h-3.5 w-3.5 shrink-0" />
        <span class="min-w-0 flex-1 leading-relaxed">{saveError}</span>
      </div>
    {/if}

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
                  {const checked = $derived(selectedInbounds.includes(ib.id))}
                  <label
                    class="flex cursor-pointer items-start gap-2.5 rounded-lg p-2.5 text-xs transition"
                    style={checked
                      ? 'background-color: var(--accent-soft); border: 1px solid var(--accent-border)'
                      : 'background-color: var(--surface-subtle); border: 1px solid var(--border)'}
                  >
                    <input
                      type="checkbox"
                      class="mt-0.5"
                      disabled={saving || leaving}
                      {checked}
                      onchange={() => toggleInbound(ib.id)}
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
        disabled={saving || leaving}
        onclick={requestClose}
        class="btn-secondary px-3.5 py-1.5 text-xs"
      >
        取消
      </button>
      <button
        type="button"
        disabled={saving || leaving}
        onclick={() => void handleSave()}
        class="btn-primary px-4 py-1.5 text-xs"
      >
        {saving ? '保存并同步中...' : '保存并同步 Xray'}
      </button>
    </div>
  </div>
</dialog>
