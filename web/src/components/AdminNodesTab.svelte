<script lang="ts">
  import AlertTriangle from '@lucide/svelte/icons/alert-triangle'
  import Edit3 from '@lucide/svelte/icons/edit-3'
  import Plus from '@lucide/svelte/icons/plus'
  import Trash2 from '@lucide/svelte/icons/trash-2'
  import UserMinus from '@lucide/svelte/icons/user-minus'
  import UserPlus from '@lucide/svelte/icons/user-plus'
  import { on } from 'svelte/events'
  import { MediaQuery, SvelteSet } from 'svelte/reactivity'
  import {
    adminApi,
    type AdminNode,
    type AdminOverviewResponse,
    type UserAdminView,
  } from '../api/admin'
  import { adminStore } from '../stores/admin.svelte'
  import { confirmStore } from '../stores/confirm.svelte'
  import { sessionStore } from '../stores/session.svelte'
  import { toastStore } from '../stores/toast.svelte'
  import AdminStatusPill from './AdminStatusPill.svelte'
  import NodeUnbindModal from './NodeUnbindModal.svelte'

  interface Props {
    data: AdminOverviewResponse
    onNavigateToServers: () => void
  }

  let { data, onNavigateToServers }: Props = $props()

  const isDesktop = new MediaQuery('(min-width: 64rem)')
  let editingNode = $state<AdminNode | null>(null)
  let showCreateNodeForm = $state(false)
  let unbindingNodeId = $state<number | null>(null)
  const busyNodeIds = new SvelteSet<number>()
  let savingNode = $state(false)
  const formLocked = $derived(
    savingNode || (editingNode !== null && busyNodeIds.has(editingNode.id)),
  )

  let nodeForm = $state({
    name: '',
    mihomo_yaml_template: '',
    sort_order: 0,
    enabled: true,
    auto_bind_new_users: false,
    inbound_ids: [] as number[],
  })

  const currentUserId = $derived(sessionStore.me?.user.id ?? 0)
  const isActorSeedAdmin = $derived(Boolean(sessionStore.me?.user.is_seed_admin))

  function isProtectedFromCoAdmin(u: UserAdminView): boolean {
    if (isActorSeedAdmin) return false
    return u.is_seed_admin || (u.role === 'admin' && u.id !== currentUserId)
  }

  const nodeAccessSummary = $derived.by(() => {
    const protectedIds = new Set<number>()
    const manageableCounts = new Map<number, number>()
    for (const u of data.users ?? []) {
      const protectedUser = isProtectedFromCoAdmin(u)
      for (const nid of u.node_ids ?? []) {
        if (protectedUser) {
          protectedIds.add(nid)
        } else {
          manageableCounts.set(nid, (manageableCounts.get(nid) ?? 0) + 1)
        }
      }
    }
    return { protectedIds, manageableCounts }
  })

  const validFormInboundIds = $derived(
    nodeForm.inbound_ids.filter((id) => adminStore.inboundById.has(id)),
  )

  const unbindingNode = $derived(
    unbindingNodeId === null
      ? null
      : (data.nodes.find((n) => n.id === unbindingNodeId) ?? null),
  )

  $effect(() => {
    if (unbindingNodeId !== null && unbindingNode === null) {
      unbindingNodeId = null
    }
  })

  $effect(() => {
    if (savingNode || !editingNode) return
    const exists = data.nodes.some((n) => n.id === editingNode!.id)
    if (!exists || nodeAccessSummary.protectedIds.has(editingNode.id)) {
      editingNode = null
    }
  })

  $effect(() => {
    if (!editingNode && !showCreateNodeForm) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (
        e.key !== 'Escape' ||
        e.isComposing ||
        e.defaultPrevented ||
        savingNode ||
        confirmStore.options ||
        unbindingNodeId !== null
      ) {
        return
      }
      editingNode = null
      showCreateNodeForm = false
    }
    return on(window, 'keydown', onKeyDown)
  })

  function openCreateNode() {
    if (savingNode) return
    const activeInbounds = (data.server_inbounds ?? []).filter(
      (ib) => ib.server_enabled && ib.enabled,
    )
    editingNode = null
    nodeForm = {
      name: '',
      mihomo_yaml_template: '',
      sort_order: (data.nodes.length ?? 0) + 1,
      enabled: true,
      auto_bind_new_users: false,
      inbound_ids: activeInbounds.length === 1 ? [activeInbounds[0].id] : [],
    }
    showCreateNodeForm = true
  }

  function openEditNode(n: AdminNode, forceOpen = false) {
    if (savingNode || busyNodeIds.has(n.id) || nodeAccessSummary.protectedIds.has(n.id)) return
    if (editingNode?.id === n.id) {
      if (!forceOpen) {
        editingNode = null
      }
      return
    }
    showCreateNodeForm = false
    editingNode = n
    nodeForm = {
      name: n.name,
      mihomo_yaml_template: n.mihomo_yaml_template,
      sort_order: n.sort_order,
      enabled: n.enabled,
      auto_bind_new_users: n.auto_bind_new_users,
      inbound_ids: [...(n.inbound_ids ?? [])],
    }
  }

  function toggleNodeInbound(inboundId: number) {
    if (formLocked) return
    if (nodeForm.inbound_ids.includes(inboundId)) {
      nodeForm.inbound_ids = nodeForm.inbound_ids.filter((id) => id !== inboundId)
    } else {
      nodeForm.inbound_ids = [...nodeForm.inbound_ids, inboundId]
    }
  }

  async function handleSaveNode(e: SubmitEvent) {
    e.preventDefault()
    if (savingNode) return
    const inboundIDs = [...validFormInboundIds]
    if (inboundIDs.length === 0) {
      toastStore.show('请至少勾选 1 个依赖的 Xray Inbound', 'warn')
      return
    }
    const editId = editingNode?.id ?? null
    if (editId !== null && (busyNodeIds.has(editId) || nodeAccessSummary.protectedIds.has(editId))) {
      return
    }
    savingNode = true
    if (editId !== null) {
      busyNodeIds.add(editId)
    }
    try {
      const payload = {
        name: nodeForm.name,
        mihomo_yaml_template: nodeForm.mihomo_yaml_template,
        sort_order: Number(nodeForm.sort_order) || 0,
        enabled: nodeForm.enabled,
        auto_bind_new_users: nodeForm.auto_bind_new_users,
        inbound_ids: inboundIDs,
      }
      if (editId !== null) {
        const updated = await adminApi.updateNode(editId, payload)
        adminStore.upsertNode(updated)
        toastStore.show('节点模板已更新并同步 Xray', 'ok')
      } else {
        const created = await adminApi.createNode(payload)
        adminStore.upsertNode(created)
        toastStore.show('节点模板已创建', 'ok')
      }
      if (editId !== null) {
        if (editingNode?.id === editId) {
          editingNode = null
        }
      } else {
        showCreateNodeForm = false
      }
    } catch (err) {
      sessionStore.handleMutationError(err, '保存节点模板失败', { checkForbidden: true })
    } finally {
      savingNode = false
      if (editId !== null) {
        busyNodeIds.delete(editId)
      }
    }
  }

  async function handleDeleteNode(n: AdminNode) {
    if (busyNodeIds.has(n.id) || nodeAccessSummary.protectedIds.has(n.id)) return
    const ok = await confirmStore.ask({
      title: `确认删除节点模板「${n.name}」？`,
      description: '删除后该模板将立即从所有已绑定用户的 Mihomo 订阅中移除，且不可恢复。',
      details:
        n.bound_user_count > 0
          ? [
              `当前有 ${n.bound_user_count} 位用户绑定此模板，将同步解除绑定`,
              '自动重算受影响用户的去重 Inbound 并同步 Xray（被其他模板共用的 Inbound 会保留）',
            ]
          : undefined,
      confirmLabel: '确认删除',
      tone: 'danger',
    })
    if (!ok) return
    busyNodeIds.add(n.id)
    try {
      await adminApi.deleteNode(n.id)
      adminStore.removeNode(n.id)
      if (editingNode?.id === n.id) {
        editingNode = null
      }
      if (unbindingNodeId === n.id) {
        unbindingNodeId = null
      }
      toastStore.show('节点模板已删除', 'ok')
    } catch (err) {
      sessionStore.handleMutationError(err, '删除节点模板失败', { checkForbidden: true })
    } finally {
      busyNodeIds.delete(n.id)
    }
  }

  async function handleQuickToggleNode(
    n: AdminNode,
    field: 'enabled' | 'auto_bind_new_users',
  ) {
    if (busyNodeIds.has(n.id) || nodeAccessSummary.protectedIds.has(n.id)) return
    const depIds = n.inbound_ids ?? []
    if (depIds.length === 0) {
      toastStore.show(`模板「${n.name}」尚未绑定依赖 Inbound，请先勾选至少 1 个 Inbound 后保存`, 'warn')
      openEditNode(n, true)
      return
    }
    const nextEnabled = field === 'enabled' ? !n.enabled : n.enabled
    const nextAutoBind =
      field === 'auto_bind_new_users' ? !n.auto_bind_new_users : n.auto_bind_new_users
    busyNodeIds.add(n.id)
    adminStore.patchNodes((prev) =>
      prev.map((item) =>
        item.id === n.id
          ? { ...item, enabled: nextEnabled, auto_bind_new_users: nextAutoBind }
          : item,
      ),
    )
    try {
      const updated = await adminApi.updateNode(n.id, {
        name: n.name,
        mihomo_yaml_template: n.mihomo_yaml_template,
        sort_order: n.sort_order,
        enabled: nextEnabled,
        auto_bind_new_users: nextAutoBind,
        inbound_ids: depIds,
      })
      adminStore.upsertNode(updated)
      if (editingNode?.id === n.id) {
        if (field === 'enabled') {
          nodeForm.enabled = updated.enabled
        } else {
          nodeForm.auto_bind_new_users = updated.auto_bind_new_users
        }
      }
      if (field === 'enabled') {
        toastStore.show(
          `节点模板「${n.name}」已${nextEnabled ? '启用' : '停用'}${n.bound_user_count > 0 ? '并同步 Xray' : ''}`,
          'ok',
        )
      } else {
        toastStore.show(
          `已${nextAutoBind ? '开启' : '关闭'}「${n.name}」的新用户自动绑定`,
          'ok',
        )
      }
    } catch (err) {
      adminStore.patchNodes((prev) => prev.map((item) => (item.id === n.id ? n : item)))
      sessionStore.handleMutationError(err, '更新模板开关失败', { checkForbidden: true })
    } finally {
      busyNodeIds.delete(n.id)
    }
  }

  async function handleBindAllUsersToNode(n: AdminNode) {
    if (busyNodeIds.has(n.id)) return
    const ok = await confirmStore.ask({
      title: `全员绑定至节点模板「${n.name}」？`,
      description: `将当前所有已启用用户批量绑定到此节点模板（已绑定用户自动跳过）。`,
      details: n.enabled
        ? [
            '自动合并去重该模板依赖的 Xray Inbound 并立即 JIT 注册用户 UUID / Flow',
            '新绑定用户刷新 Mihomo 订阅即可获取该节点',
          ]
        : [
            '该模板当前处于停用状态，绑定记录将先保存在数据库中',
            '启用该模板后将自动同步至 Xray 并下发到订阅',
          ],
      confirmLabel: '确认绑定全员',
      tone: 'accent',
    })
    if (!ok) return
    busyNodeIds.add(n.id)
    try {
      const res = await adminApi.bindAllUsersToNode(n.id)
      const affectedIds = res.affected_user_ids ?? []
      adminStore.applyNodeBindAll(res.node, affectedIds)
      const myId = sessionStore.me?.user.id
      if (myId && affectedIds.includes(myId)) {
        sessionStore.scheduleMeRefresh(false)
      }
      const syncErrs =
        res.sync_report?.results
          .filter((r) => r.error)
          .map((r) => `${r.server_name}: ${r.error}`) ?? []
      if (syncErrs.length > 0) {
        toastStore.show(
          `已新增绑定 ${res.added_bindings} 人，但 Xray 同步存在告警：${syncErrs.join('; ')}`,
          'warn',
        )
      } else {
        toastStore.show(
          `已为「${n.name}」新增绑定 ${res.added_bindings} 名用户${res.added_bindings > 0 && n.enabled ? '并同步 Xray' : ''}`,
          'ok',
        )
      }
    } catch (err) {
      sessionStore.handleMutationError(err, '批量绑定失败', { checkForbidden: true })
    } finally {
      busyNodeIds.delete(n.id)
    }
  }
</script>

<div class="panel-card p-4 sm:p-5">
  <div class="mb-4 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
    <div class="min-w-0 flex-1">
      <h3 class="text-sm font-semibold">Mihomo 节点配置模板</h3>
      <p class="mt-0.5 text-xs leading-relaxed" style="color: var(--text-muted)">
        用户直接绑定节点模板；系统按模板依赖的 Xray Inbound 自动合并去重并执行 JIT 注册。支持「自动绑定新用户」与「全员绑定 / 批量解绑（立即或延迟断开 Inbound）」。
      </p>
    </div>
    <button
      type="button"
      disabled={savingNode}
      onclick={openCreateNode}
      class="btn-primary inline-flex shrink-0 items-center gap-1.5 self-start px-3 py-1.5 text-xs sm:self-auto"
    >
      <Plus class="h-3.5 w-3.5" />
      新增节点模板
    </button>
  </div>

  {#snippet nodeEditorForm(idPrefix: string, inline: boolean)}
    <form
      onsubmit={(e) => void handleSaveNode(e)}
      class={inline ? 'space-y-4 text-xs' : 'panel-subtle mb-6 space-y-4 p-4'}
      style={inline ? undefined : 'border-color: var(--accent-border)'}
    >
      <div class="flex flex-wrap items-center justify-between gap-2">
        <h4 class="text-xs font-semibold" style="color: var(--accent-text)">
          {editingNode ? `编辑节点模板：${editingNode.name}` : '新增 Mihomo 节点模板'}
        </h4>
        <span class="text-[11px]" style="color: var(--text-muted)">
          按 Esc 或点击取消关闭
        </span>
      </div>

      <div class="grid gap-3 sm:grid-cols-3">
        <div class="sm:col-span-2">
          <label
            for={`${idPrefix}-name`}
            class="mb-1 block text-[11px]"
            style="color: var(--text-muted)"
          >
            展示名称（选填，留空自动使用 YAML 中的 name）
          </label>
          <input
            id={`${idPrefix}-name`}
            disabled={formLocked}
            bind:value={nodeForm.name}
            placeholder="例如：JP-Tokyo-Reality（留空自动读取 YAML name）"
            class="panel-input w-full px-3 py-2 text-base sm:text-xs"
          />
        </div>
        <div class="flex flex-wrap items-end gap-3">
          <div class="w-20">
            <label
              for={`${idPrefix}-sort`}
              class="mb-1 block text-[11px]"
              style="color: var(--text-muted)"
            >
              排序
            </label>
            <input
              id={`${idPrefix}-sort`}
              type="number"
              disabled={formLocked}
              bind:value={nodeForm.sort_order}
              class="panel-input w-full px-2.5 py-2 text-base sm:text-xs"
            />
          </div>
          <label class="mb-2 inline-flex cursor-pointer items-center gap-1.5 text-xs select-none">
            <input type="checkbox" disabled={formLocked} bind:checked={nodeForm.enabled} />
            启用
          </label>
          <label class="mb-2 inline-flex cursor-pointer items-center gap-1.5 text-xs select-none">
            <input
              type="checkbox"
              disabled={formLocked}
              bind:checked={nodeForm.auto_bind_new_users}
            />
            新用户自动绑定
          </label>
        </div>
      </div>

      <div>
        <div class="mb-1.5 flex flex-wrap items-center justify-between gap-2">
          <span class="text-[11px] font-medium" style="color: var(--text-muted)">
            依赖的 Xray Inbound（必选 ≥ 1 项；上下行分离可多选）
          </span>
          <span class="text-[11px]" style="color: var(--accent-text)">
            已选 {validFormInboundIds.length} 项
          </span>
        </div>
        {#if data.server_inbounds.length === 0}
          <div
            class="flex flex-wrap items-center justify-between gap-2 rounded-lg p-3 text-xs"
            style="background-color: var(--warn-soft); border: 1px solid var(--warn-border); color: var(--warn)"
          >
            <span>暂无可用 Inbound。请先在「入站」页启用 Xray 节点以自动发现 Inbound。</span>
            <button
              type="button"
              onclick={() => {
                editingNode = null
                showCreateNodeForm = false
                onNavigateToServers()
              }}
              class="btn-secondary px-2.5 py-1 text-[11px]"
            >
              前往配置 Xray 节点
            </button>
          </div>
        {:else}
          <div
            class="max-h-52 space-y-2.5 overflow-y-auto rounded-lg p-3"
            style="background-color: var(--surface); border: 1px solid var(--border)"
          >
            {#each data.servers as sv (sv.id)}
              {const list = $derived(adminStore.inboundsByServer.get(sv.id) ?? [])}
              {#if list.length > 0}
                <div class="space-y-1.5">
                  <div class="flex flex-wrap items-center gap-2 text-[11px] font-semibold">
                    <span class="min-w-0 wrap-anywhere">{sv.name}</span>
                    {#if sv.mode === 'agent'}
                      <span
                        class="inline-flex items-center rounded px-1.5 py-1 text-[10px] font-medium leading-[1.15]"
                        style="background-color: var(--accent-soft); color: var(--accent-text)"
                      >
                        Agent WS
                      </span>
                    {:else}
                      <code class="break-all font-normal" style="color: var(--text-muted)">
                        {sv.grpc_addr}
                      </code>
                    {/if}
                    {#if !sv.enabled}
                      <span
                        class="inline-flex items-center rounded px-1.5 py-1 text-[10px] font-normal leading-[1.15]"
                        style="background-color: var(--surface-subtle); color: var(--text-muted)"
                      >
                        节点已禁用
                      </span>
                    {/if}
                  </div>
                  <div class="flex flex-wrap gap-2">
                    {#each list as ib (ib.id)}
                      {const checked = $derived(nodeForm.inbound_ids.includes(ib.id))}
                      <label
                        class="inline-flex cursor-pointer items-center gap-1.5 rounded-lg px-2.5 py-1.5 text-xs transition"
                        style={checked
                          ? 'background-color: var(--accent-soft); border: 1px solid var(--accent-border); color: var(--accent-text)'
                          : 'background-color: var(--surface-subtle); border: 1px solid var(--border)'}
                      >
                        <input
                          type="checkbox"
                          disabled={formLocked}
                          {checked}
                          onchange={() => toggleNodeInbound(ib.id)}
                        />
                        <span class="break-all font-mono font-medium">{ib.inbound_tag}</span>
                        <span class="text-[10px] uppercase tracking-wide opacity-75">{ib.protocol}</span>
                        {#if !ib.enabled}
                          <span
                            class="inline-flex items-center rounded px-1.5 py-0.5 text-[10px] leading-[1.15]"
                            style="background-color: var(--surface); color: var(--text-muted)"
                          >
                            停用
                          </span>
                        {/if}
                        {#if !ib.present_in_xray}
                          <span
                            class="inline-flex items-center rounded px-1.5 py-0.5 text-[10px] leading-[1.15]"
                            style="background-color: var(--warn-soft); color: var(--warn)"
                          >
                            未发现
                          </span>
                        {/if}
                      </label>
                    {/each}
                  </div>
                </div>
              {/if}
            {/each}
          </div>
        {/if}
      </div>

      <div>
        <label
          for={`${idPrefix}-yaml`}
          class="mb-1 block text-[11px]"
          style="color: var(--text-muted)"
        >
          Mihomo 单节点 YAML 模板（必填 <code>name</code> / <code>type</code> /
          <code>server</code> / <code>port</code>，且包含 <code>{'{{UUID}}'}</code>）
        </label>
        <textarea
          id={`${idPrefix}-yaml`}
          required
          disabled={formLocked}
          rows={12}
          bind:value={nodeForm.mihomo_yaml_template}
          placeholder={`name: "JP-Reality"\ntype: vless\nserver: jp.example.com\nport: 443\nuuid: {{UUID}}\ntls: true`}
          autocomplete="off"
          autocapitalize="off"
          spellcheck={false}
          class="panel-input w-full p-3 font-mono text-base leading-relaxed sm:text-xs"
        ></textarea>
      </div>

      <div class="flex justify-end gap-2">
        <button
          type="button"
          disabled={savingNode}
          onclick={() => {
            editingNode = null
            showCreateNodeForm = false
          }}
          class="btn-secondary flex-1 py-2 text-xs sm:flex-none sm:px-3 sm:py-1.5"
        >
          取消
        </button>
        <button
          type="submit"
          disabled={formLocked}
          class="btn-primary flex-1 py-2 text-xs sm:flex-none sm:px-4 sm:py-1.5"
        >
          {savingNode ? '保存中...' : '保存模板'}
        </button>
      </div>
    </form>
  {/snippet}

  {#if showCreateNodeForm && !editingNode}
    {@render nodeEditorForm('node-create', false)}
  {/if}

  {#if data.nodes.length === 0}
    <p
      class="rounded-lg border border-dashed px-4 py-8 text-center text-xs leading-relaxed"
      style="border-color: var(--border); color: var(--text-muted)"
    >
      还没有配置节点模板。点击右上角「新增节点模板」创建。
    </p>
  {:else if !isDesktop.current}
    <!-- Mobile cards (< 64rem) -->
    <div class="space-y-3">
      {#each data.nodes as n (n.id)}
        {const depIds = $derived(n.inbound_ids ?? [])}
        {const autoBindEffective = $derived(n.enabled && n.auto_bind_new_users)}
        {const nodeBusy = $derived(busyNodeIds.has(n.id))}
        {const nodeProtected = $derived(nodeAccessSummary.protectedIds.has(n.id))}
        {const manageableBoundCount = $derived(nodeAccessSummary.manageableCounts.get(n.id) ?? 0)}
        {const isEditingNode = $derived(editingNode?.id === n.id)}
        <div class="panel-subtle space-y-2.5 p-3 text-xs">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex min-w-0 items-center gap-2">
              <span class="truncate font-semibold">{n.name}</span>
              <span
                class="inline-flex shrink-0 items-center rounded px-1.5 py-1 text-[10px] font-semibold uppercase leading-[1.15] tracking-wide"
                style="background-color: var(--accent-soft); color: var(--accent-text)"
              >
                {n.protocol || 'proxy'}
              </span>
              <span class="shrink-0 text-[10px] tabular-nums" style="color: var(--text-muted)">
                #{n.sort_order} · 已绑 {n.bound_user_count} 人
              </span>
            </div>
            <div class="flex flex-wrap items-center gap-1.5">
              <AdminStatusPill
                checked={n.auto_bind_new_users}
                label="自动绑定"
                suffix={n.auto_bind_new_users && !autoBindEffective ? ' (未生效)' : undefined}
                tone="accent"
                dashedInactive={!autoBindEffective}
                disabled={nodeBusy || nodeProtected}
                tip={nodeProtected ? '该模板已绑定种子超管或其他管理员，仅种子超管可修改' : undefined}
                onclick={() => void handleQuickToggleNode(n, 'auto_bind_new_users')}
              />
              <AdminStatusPill
                checked={n.enabled}
                label={n.enabled ? '已启用' : '已停用'}
                tone="ok"
                dashedInactive={depIds.length === 0}
                disabled={nodeBusy || nodeProtected}
                tip={nodeProtected ? '该模板已绑定种子超管或其他管理员，仅种子超管可修改' : undefined}
                onclick={() => void handleQuickToggleNode(n, 'enabled')}
              />
            </div>
          </div>

          <div class="flex flex-wrap gap-1">
            {#if depIds.length === 0}
              <span
                class="inline-flex items-center gap-1 rounded px-2 py-1 text-[10px] font-medium leading-[1.15]"
                style="background-color: var(--warn-soft); color: var(--warn); border: 1px solid var(--warn-border)"
              >
                <AlertTriangle class="h-3 w-3 shrink-0" />
                待绑定 Inbound 依赖（暂不下发）
              </span>
            {:else}
              {#each depIds as id (id)}
                {const ib = $derived(adminStore.inboundById.get(id))}
                {const active = $derived(Boolean(ib && ib.server_enabled && ib.enabled))}
                <span
                  class="inline-flex max-w-full items-center gap-1 wrap-anywhere rounded px-1.5 py-1 text-[10px] leading-snug tabular-nums"
                  style={active
                    ? 'background-color: var(--surface); border: 1px solid var(--border); color: var(--accent-text)'
                    : 'background-color: var(--surface); border: 1px dashed var(--border); color: var(--text-muted)'}
                >
                  <span>{ib ? `${ib.server_name}/${ib.inbound_tag}` : `#${id}`}</span>
                  {#if ib && (!ib.server_enabled || !ib.enabled)}
                    <span class="shrink-0">(停用)</span>
                  {/if}
                </span>
              {/each}
            {/if}
          </div>

          <div class="grid grid-cols-2 gap-1.5 sm:flex sm:flex-wrap">
            <button
              type="button"
              disabled={nodeBusy}
              onclick={() => void handleBindAllUsersToNode(n)}
              class="btn-secondary inline-flex items-center justify-center gap-1 py-1.5 text-xs sm:px-2.5"
            >
              <UserPlus class="h-3.5 w-3.5" />
              全员绑定
            </button>
            <button
              type="button"
              disabled={nodeBusy || manageableBoundCount === 0}
              onclick={() => (unbindingNodeId = n.id)}
              class="btn-secondary inline-flex items-center justify-center gap-1 py-1.5 text-xs sm:px-2.5"
              data-tip={n.bound_user_count > 0 && manageableBoundCount === 0
                ? '已绑定用户均为受保护管理员，仅种子超管可解绑'
                : undefined}
            >
              <UserMinus class="h-3.5 w-3.5" />
              批量解绑
            </button>
            <button
              type="button"
              disabled={savingNode || nodeBusy || nodeProtected}
              aria-expanded={isEditingNode}
              onclick={() => openEditNode(n)}
              class="btn-secondary inline-flex items-center justify-center gap-1 py-1.5 text-xs sm:px-2.5"
              data-tip={nodeProtected ? '该模板已绑定种子超管或其他管理员，仅种子超管可编辑' : undefined}
            >
              <Edit3 class="h-3.5 w-3.5" />
              编辑
            </button>
            <button
              type="button"
              disabled={nodeBusy || nodeProtected}
              onclick={() => void handleDeleteNode(n)}
              class="btn-danger inline-flex items-center justify-center gap-1 py-1.5 text-xs sm:px-2.5"
              data-tip={nodeProtected ? '该模板已绑定种子超管或其他管理员，仅种子超管可删除' : undefined}
            >
              <Trash2 class="h-3.5 w-3.5" />
              删除
            </button>
          </div>

          {#if isEditingNode}
            <div class="border-t pt-3" style="border-color: var(--border)">
              {@render nodeEditorForm(`node-m-${n.id}`, true)}
            </div>
          {/if}
        </div>
      {/each}
    </div>
  {:else}
    <!-- Desktop table (>= 64rem) -->
    <div class="overflow-x-auto {data.nodes.length === 1 && !editingNode ? 'pb-20' : ''}">
      <table class="w-full text-left text-xs">
        <thead>
          <tr class="border-b" style="border-color: var(--border); color: var(--text-muted)">
            <th class="py-2.5 pr-4 font-medium">节点名称</th>
            <th class="py-2.5 pr-4 font-medium">类型</th>
            <th class="py-2.5 pr-4 font-medium">依赖 Inbound</th>
            <th class="py-2.5 pr-4 font-medium">绑定用户</th>
            <th class="py-2.5 pr-4 font-medium">新用户自动绑定</th>
            <th class="py-2.5 pr-4 font-medium">排序</th>
            <th class="py-2.5 pr-4 font-medium">状态</th>
            <th class="py-2.5 text-right font-medium">操作</th>
          </tr>
        </thead>
        <tbody>
          {#each data.nodes as n, idx (n.id)}
            {const depIds = $derived(n.inbound_ids ?? [])}
            {const autoBindEffective = $derived(n.enabled && n.auto_bind_new_users)}
            {const nodeBusy = $derived(busyNodeIds.has(n.id))}
            {const nodeProtected = $derived(nodeAccessSummary.protectedIds.has(n.id))}
            {const manageableBoundCount = $derived(nodeAccessSummary.manageableCounts.get(n.id) ?? 0)}
            {const isEditingNode = $derived(editingNode?.id === n.id)}
            {const rowTipPos = $derived(idx === 0 ? ('bottom' as const) : undefined)}
            <tr class="border-b last:border-b-0" style="border-color: var(--border)">
              <td class="py-3 pr-4 font-medium">{n.name}</td>
              <td class="py-3 pr-4">
                <span
                  class="inline-flex items-center rounded px-1.5 py-1 text-[10px] font-semibold uppercase leading-[1.15] tracking-wide"
                  style="background-color: var(--accent-soft); color: var(--accent-text)"
                >
                  {n.protocol || 'proxy'}
                </span>
              </td>
              <td class="py-3 pr-4">
                {#if depIds.length === 0}
                  <span
                    class="inline-flex items-center gap-1 rounded px-2 py-1 text-[10px] font-medium leading-[1.15]"
                    style="background-color: var(--warn-soft); color: var(--warn); border: 1px solid var(--warn-border)"
                  >
                    <AlertTriangle class="h-3 w-3 shrink-0" />
                    待绑定依赖
                  </span>
                {:else}
                  <div class="flex flex-wrap gap-1">
                    {#each depIds as id (id)}
                      {const ib = $derived(adminStore.inboundById.get(id))}
                      {const active = $derived(Boolean(ib && ib.server_enabled && ib.enabled))}
                      <span
                        class="inline-flex max-w-full items-center gap-1 wrap-anywhere rounded px-1.5 py-1 text-[10px] leading-snug tabular-nums"
                        style={active
                          ? 'background-color: var(--surface-subtle); border: 1px solid var(--border); color: var(--accent-text)'
                          : 'background-color: var(--surface-subtle); border: 1px dashed var(--border); color: var(--text-muted)'}
                      >
                        <span>{ib ? `${ib.server_name}/${ib.inbound_tag}` : `#${id}`}</span>
                        {#if ib && (!ib.server_enabled || !ib.enabled)}
                          <span class="shrink-0">(停用)</span>
                        {/if}
                      </span>
                    {/each}
                  </div>
                {/if}
              </td>
              <td class="py-3 pr-4 whitespace-nowrap font-medium tabular-nums">
                <span style="color: {n.bound_user_count > 0 ? 'var(--accent-text)' : 'var(--text-muted)'}">
                  {n.bound_user_count} 人
                </span>
              </td>
              <td class="py-3 pr-4">
                <AdminStatusPill
                  checked={n.auto_bind_new_users}
                  label={n.auto_bind_new_users ? '自动绑定' : '手动分配'}
                  suffix={n.auto_bind_new_users && !autoBindEffective ? ' (模板未启用)' : undefined}
                  tone="accent"
                  dashedInactive={!autoBindEffective}
                  disabled={nodeBusy || nodeProtected}
                  tip={nodeProtected
                    ? '该模板已绑定种子超管或其他管理员，仅种子超管可修改'
                    : '开启后，新首次登录注册的用户会自动绑定此节点模板（仅对未来新用户生效）'}
                  tipPos={rowTipPos}
                  onclick={() => void handleQuickToggleNode(n, 'auto_bind_new_users')}
                />
              </td>
              <td class="py-3 pr-4 tabular-nums" style="color: var(--text-muted)">{n.sort_order}</td>
              <td class="py-3 pr-4">
                <AdminStatusPill
                  checked={n.enabled}
                  label={n.enabled ? '已启用' : '已停用'}
                  tone="ok"
                  dashedInactive={depIds.length === 0}
                  disabled={nodeBusy || nodeProtected}
                  tip={nodeProtected ? '该模板已绑定种子超管或其他管理员，仅种子超管可修改' : undefined}
                  tipPos={rowTipPos}
                  onclick={() => void handleQuickToggleNode(n, 'enabled')}
                />
              </td>
              <td class="py-3 text-right">
                <div class="inline-flex flex-wrap justify-end gap-1.5">
                  <button
                    type="button"
                    disabled={nodeBusy}
                    onclick={() => void handleBindAllUsersToNode(n)}
                    class="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-[11px]"
                    data-tip="将当前所有已启用用户一键绑定到此节点模板"
                    data-tip-pos={rowTipPos}
                    data-tip-align="right"
                  >
                    <UserPlus class="h-3 w-3" />
                    全员绑定
                  </button>
                  <button
                    type="button"
                    disabled={nodeBusy || manageableBoundCount === 0}
                    onclick={() => (unbindingNodeId = n.id)}
                    class="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-[11px]"
                    data-tip={n.bound_user_count > 0 && manageableBoundCount === 0
                      ? '已绑定用户均为受保护管理员，仅种子超管可解绑'
                      : '批量解绑该模板的已绑定用户（支持全员或勾选指定用户，可选立即或延迟断开 Inbound）'}
                    data-tip-pos={rowTipPos}
                    data-tip-align="right"
                  >
                    <UserMinus class="h-3 w-3" />
                    批量解绑
                  </button>
                  <button
                    type="button"
                    disabled={savingNode || nodeBusy || nodeProtected}
                    aria-expanded={isEditingNode}
                    onclick={() => openEditNode(n)}
                    class="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-[11px]"
                    data-tip={nodeProtected ? '该模板已绑定种子超管或其他管理员，仅种子超管可编辑' : undefined}
                    data-tip-pos={rowTipPos}
                    data-tip-align="right"
                  >
                    <Edit3 class="h-3 w-3" />
                    编辑
                  </button>
                  <button
                    type="button"
                    disabled={nodeBusy || nodeProtected}
                    onclick={() => void handleDeleteNode(n)}
                    class="btn-danger inline-flex items-center gap-1 px-2 py-1 text-[11px]"
                    data-tip={nodeProtected ? '该模板已绑定种子超管或其他管理员，仅种子超管可删除' : undefined}
                    data-tip-pos={rowTipPos}
                    data-tip-align="right"
                  >
                    <Trash2 class="h-3 w-3" />
                    删除
                  </button>
                </div>
              </td>
            </tr>
            {#if isEditingNode}
              <tr
                class="border-b last:border-b-0"
                style="border-color: var(--border); background-color: var(--surface-subtle)"
              >
                <td colspan="8" class="p-4">
                  {@render nodeEditorForm(`node-d-${n.id}`, true)}
                </td>
              </tr>
            {/if}
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</div>

{#if unbindingNode}
  {#key unbindingNode.id}
    <NodeUnbindModal
      node={unbindingNode}
      {data}
      onClose={(closedId) => {
        if (unbindingNodeId === closedId) unbindingNodeId = null
      }}
    />
  {/key}
{/if}
