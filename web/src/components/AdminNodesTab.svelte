<script lang="ts">
  import AlertTriangle from '@lucide/svelte/icons/alert-triangle'
  import BookOpen from '@lucide/svelte/icons/book-open'
  import Edit3 from '@lucide/svelte/icons/edit-3'
  import Plus from '@lucide/svelte/icons/plus'
  import Trash2 from '@lucide/svelte/icons/trash-2'
  import { SvelteSet } from 'svelte/reactivity'
  import {
    adminApi,
    type AdminNode,
    type AdminOverviewResponse,
    type NodePreset,
  } from '../api/admin'
  import { adminStore } from '../stores/admin.svelte'
  import { confirmStore } from '../stores/confirm.svelte'
  import { sessionStore } from '../stores/session.svelte'
  import { toastStore } from '../stores/toast.svelte'
  import AdminStatusPill from './AdminStatusPill.svelte'
  import CodeBlock from './CodeBlock.svelte'
  import CopyButton from './CopyButton.svelte'

  interface Props {
    data: AdminOverviewResponse
    onNavigateToServers: () => void
  }

  let { data, onNavigateToServers }: Props = $props()

  function pillStyle(active: boolean): string {
    return active
      ? 'background-color: var(--accent-soft); color: var(--accent-text); border: 1px solid var(--accent-border)'
      : 'background-color: var(--surface); color: var(--text-muted); border: 1px solid var(--border)'
  }

  let selectedRefPreset = $state('vless-reality-vision')
  let editingNode = $state<AdminNode | null>(null)
  let showNodeForm = $state(false)
  const busyNodeIds = new SvelteSet<number>()
  let savingNode = $state(false)

  let nodeForm = $state({
    name: '',
    mihomo_yaml_template: '',
    sort_order: 0,
    enabled: true,
    inbound_ids: [] as number[],
  })

  const activeRefPreset = $derived(
    data.node_presets.find((p) => p.id === selectedRefPreset) ?? data.node_presets[0],
  )

  function openCreateNode(preset?: NodePreset) {
    const chosen = preset ?? data.node_presets[0]
    const activeInbounds = (data.server_inbounds ?? []).filter((ib) => ib.server_enabled && ib.enabled)
    editingNode = null
    nodeForm = {
      name: '',
      mihomo_yaml_template: chosen?.template ?? '',
      sort_order: (data.nodes.length ?? 0) + 1,
      enabled: true,
      inbound_ids: activeInbounds.length === 1 ? [activeInbounds[0].id] : [],
    }
    showNodeForm = true
  }

  function openEditNode(n: AdminNode) {
    editingNode = n
    nodeForm = {
      name: n.name,
      mihomo_yaml_template: n.mihomo_yaml_template,
      sort_order: n.sort_order,
      enabled: n.enabled,
      inbound_ids: [...(n.inbound_ids ?? [])],
    }
    showNodeForm = true
  }

  function applyPreset(p: NodePreset) {
    nodeForm.mihomo_yaml_template = p.template
  }

  function toggleNodeInbound(inboundId: number) {
    if (nodeForm.inbound_ids.includes(inboundId)) {
      nodeForm.inbound_ids = nodeForm.inbound_ids.filter((id) => id !== inboundId)
    } else {
      nodeForm.inbound_ids = [...nodeForm.inbound_ids, inboundId]
    }
  }

  async function handleSaveNode(e: SubmitEvent) {
    e.preventDefault()
    if (savingNode) return
    if (nodeForm.inbound_ids.length === 0) {
      toastStore.show('请至少勾选 1 个依赖的 Xray Inbound', 'warn')
      return
    }
    savingNode = true
    try {
      const payload = {
        name: nodeForm.name,
        mihomo_yaml_template: nodeForm.mihomo_yaml_template,
        sort_order: Number(nodeForm.sort_order),
        enabled: nodeForm.enabled,
        inbound_ids: [...nodeForm.inbound_ids],
      }
      if (editingNode) {
        const updated = await adminApi.updateNode(editingNode.id, payload)
        adminStore.upsertNode(updated)
        toastStore.show('节点模板已更新', 'ok')
      } else {
        const created = await adminApi.createNode(payload)
        adminStore.upsertNode(created)
        toastStore.show('节点模板已创建', 'ok')
      }
      showNodeForm = false
    } catch (err) {
      sessionStore.handleMutationError(err, '保存节点模板失败', { checkForbidden: true })
    } finally {
      savingNode = false
    }
  }

  async function handleDeleteNode(n: AdminNode) {
    if (busyNodeIds.has(n.id)) return
    const ok = await confirmStore.ask({
      title: `确认删除节点模板「${n.name}」？`,
      description: '删除后该模板将立即从所有用户的 Mihomo 订阅中移除，且不可恢复。',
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
        showNodeForm = false
      }
      toastStore.show('节点模板已删除', 'ok')
    } catch (err) {
      sessionStore.handleMutationError(err, '删除节点模板失败', { checkForbidden: true })
    } finally {
      busyNodeIds.delete(n.id)
    }
  }

  async function handleToggleNodeEnabled(n: AdminNode) {
    if (busyNodeIds.has(n.id)) return
    const depIds = n.inbound_ids ?? []
    if (depIds.length === 0) {
      toastStore.show(`模板「${n.name}」尚未绑定依赖 Inbound，请先勾选至少 1 个 Inbound 后保存`, 'warn')
      openEditNode(n)
      return
    }
    const nextEnabled = !n.enabled
    busyNodeIds.add(n.id)
    adminStore.patchNodes((prev) =>
      prev.map((item) => (item.id === n.id ? { ...item, enabled: nextEnabled } : item)),
    )
    try {
      const updated = await adminApi.updateNode(n.id, {
        name: n.name,
        mihomo_yaml_template: n.mihomo_yaml_template,
        sort_order: n.sort_order,
        enabled: nextEnabled,
        inbound_ids: depIds,
      })
      adminStore.upsertNode(updated)
      toastStore.show(`节点模板「${n.name}」已${nextEnabled ? '启用' : '停用'}`, 'ok')
    } catch (err) {
      adminStore.patchNodes((prev) =>
        prev.map((item) => (item.id === n.id ? { ...item, enabled: n.enabled } : item)),
      )
      sessionStore.handleMutationError(err, '切换模板状态失败', { checkForbidden: true })
    } finally {
      busyNodeIds.delete(n.id)
    }
  }
</script>

<div class="grid gap-4 sm:gap-6 lg:grid-cols-5">
  <!-- Left: Node templates CRUD -->
  <div class="min-w-0 space-y-4 sm:space-y-6 lg:col-span-3">
    <div class="panel-card p-4 sm:p-5">
      <div class="mb-4 flex flex-wrap items-center justify-between gap-2">
        <div>
          <h3 class="text-sm font-semibold">Mihomo 节点配置模板</h3>
          <p class="mt-0.5 text-xs" style="color: var(--text-muted)">
            每个模板需绑定至少 1 个依赖的 Xray Inbound（上下行分离模板可勾选多个 Inbound）；用户仅在绑定全部依赖且节点与
            Inbound 均启用时才会下发。
          </p>
        </div>
        <button
          type="button"
          onclick={() => openCreateNode()}
          class="btn-primary inline-flex items-center gap-1.5 px-3 py-1.5 text-xs"
        >
          <Plus class="h-3.5 w-3.5" />
          新增节点模板
        </button>
      </div>

      {#if showNodeForm}
        <form
          onsubmit={(e) => void handleSaveNode(e)}
          class="panel-subtle mb-6 space-y-4 p-4"
          style="border-color: var(--accent-border)"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <h4 class="text-xs font-semibold" style="color: var(--accent-text)">
              {editingNode ? `编辑节点模板：${editingNode.name}` : '新增 Mihomo 节点模板'}
            </h4>
            <div class="flex flex-wrap items-center gap-1.5">
              <span class="text-[11px]" style="color: var(--text-muted)">一键填入参考：</span>
              {#each data.node_presets as p (p.id)}
                <button
                  type="button"
                  onclick={() => applyPreset(p)}
                  class="btn-secondary px-2 py-1 text-[11px]"
                >
                  {p.label}
                </button>
              {/each}
            </div>
          </div>

          <div class="grid gap-3 sm:grid-cols-3">
            <div class="sm:col-span-2">
              <label for="node-name" class="mb-1 block text-[11px]" style="color: var(--text-muted)">
                展示名称（选填，留空自动使用 YAML 中的 name）
              </label>
              <input
                id="node-name"
                bind:value={nodeForm.name}
                placeholder="例如：JP-Tokyo-Reality（留空自动读取 YAML name）"
                class="panel-input w-full px-3 py-2 text-base sm:text-xs"
              />
            </div>
            <div class="flex items-end gap-3">
              <div class="w-20">
                <label
                  for="node-sort"
                  class="mb-1 block text-[11px]"
                  style="color: var(--text-muted)"
                >
                  排序
                </label>
                <input
                  id="node-sort"
                  type="number"
                  bind:value={nodeForm.sort_order}
                  class="panel-input w-full px-2.5 py-2 text-base sm:text-xs"
                />
              </div>
              <label class="mb-2 inline-flex cursor-pointer items-center gap-2 text-xs select-none">
                <input type="checkbox" bind:checked={nodeForm.enabled} />
                启用
              </label>
            </div>
          </div>

          <div>
            <div class="mb-1.5 flex flex-wrap items-center justify-between gap-2">
              <span class="text-[11px] font-medium" style="color: var(--text-muted)">
                依赖的 Xray Inbound（必选 ≥ 1 项；上下行分离可多选）
              </span>
              <span class="text-[11px]" style="color: var(--accent-text)">
                已选 {nodeForm.inbound_ids.length} 项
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
                    showNodeForm = false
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
                      <div class="flex items-center gap-2 text-[11px] font-semibold">
                        <span>{sv.name}</span>
                        <code class="font-normal" style="color: var(--text-muted)">
                          {sv.grpc_addr}
                        </code>
                        {#if !sv.enabled}
                          <span
                            class="rounded px-1.5 py-0.5 text-[10px]"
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
                              {checked}
                              onchange={() => toggleNodeInbound(ib.id)}
                            />
                            <span class="font-mono font-medium">{ib.inbound_tag}</span>
                            <span class="text-[10px] uppercase opacity-75">{ib.protocol}</span>
                            {#if !ib.enabled}
                              <span
                                class="rounded px-1 text-[10px]"
                                style="background-color: var(--surface); color: var(--text-muted)"
                              >
                                停用
                              </span>
                            {/if}
                            {#if !ib.present_in_xray}
                              <span
                                class="rounded px-1 text-[10px]"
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
            <label for="node-yaml" class="mb-1 block text-[11px]" style="color: var(--text-muted)">
              Mihomo 单节点 YAML 模板（必填 <code>name</code> / <code>type</code> /
              <code>server</code> / <code>port</code>，且包含 <code>{'{{UUID}}'}</code>）
            </label>
            <textarea
              id="node-yaml"
              required
              rows={13}
              bind:value={nodeForm.mihomo_yaml_template}
              autocomplete="off"
              autocapitalize="off"
              spellcheck={false}
              class="panel-input w-full p-3 font-mono text-base leading-relaxed sm:text-xs"
            ></textarea>
          </div>

          <div class="flex justify-end gap-2">
            <button
              type="button"
              onclick={() => (showNodeForm = false)}
              class="btn-secondary flex-1 py-2 text-xs sm:flex-none sm:px-3 sm:py-1.5"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={savingNode}
              class="btn-primary flex-1 py-2 text-xs sm:flex-none sm:px-4 sm:py-1.5"
            >
              {savingNode ? '保存中...' : '保存模板'}
            </button>
          </div>
        </form>
      {/if}

      {#if data.nodes.length === 0}
        <p
          class="rounded-lg border border-dashed px-4 py-8 text-center text-xs leading-relaxed"
          style="border-color: var(--border); color: var(--text-muted)"
        >
          还没有配置节点模板。点击「新增节点模板」或从参考中一键导入。
        </p>
      {:else}
        <!-- Mobile cards (< sm) -->
        <div class="space-y-2.5 sm:hidden">
          {#each data.nodes as n (n.id)}
            {const depIds = $derived(n.inbound_ids ?? [])}
            <div class="panel-subtle space-y-2.5 p-3 text-xs">
              <div class="flex items-center justify-between gap-2">
                <div class="flex min-w-0 items-center gap-2">
                  <span class="truncate font-semibold">{n.name}</span>
                  <span
                    class="shrink-0 rounded px-1.5 py-0.5 text-[10px] font-semibold uppercase"
                    style="background-color: var(--accent-soft); color: var(--accent-text)"
                  >
                    {n.protocol || 'proxy'}
                  </span>
                  <span class="shrink-0 text-[10px]" style="color: var(--text-muted)">
                    #{n.sort_order}
                  </span>
                </div>
                <AdminStatusPill
                  checked={n.enabled}
                  label={n.enabled ? '已启用' : '已停用'}
                  tone="ok"
                  dashedInactive={depIds.length === 0}
                  disabled={busyNodeIds.has(n.id)}
                  onclick={() => void handleToggleNodeEnabled(n)}
                />
              </div>
              <div class="flex flex-wrap gap-1">
                {#if depIds.length === 0}
                  <span
                    class="inline-flex items-center gap-1 rounded px-2 py-0.5 text-[10px] font-medium"
                    style="background-color: var(--warn-soft); color: var(--warn); border: 1px solid var(--warn-border)"
                  >
                    <AlertTriangle class="h-3 w-3" />
                    待绑定 Inbound 依赖（暂不下发）
                  </span>
                {:else}
                  {#each depIds as id (id)}
                    {const ib = $derived(adminStore.inboundById.get(id))}
                    {const active = $derived(Boolean(ib && ib.server_enabled && ib.enabled))}
                    <span
                      class="rounded px-1.5 py-0.5 font-mono text-[10px]"
                      style={active
                        ? 'background-color: var(--surface); border: 1px solid var(--border); color: var(--accent-text)'
                        : 'background-color: var(--surface); border: 1px dashed var(--border); color: var(--text-muted)'}
                    >
                      {ib ? `${ib.server_name}/${ib.inbound_tag}` : `#${id}`}
                      {ib && (!ib.server_enabled || !ib.enabled) ? ' (停用)' : ''}
                    </span>
                  {/each}
                {/if}
              </div>
              <div class="flex gap-2">
                <button
                  type="button"
                  onclick={() => openEditNode(n)}
                  class="btn-secondary inline-flex flex-1 items-center justify-center gap-1 py-1.5 text-xs"
                >
                  <Edit3 class="h-3.5 w-3.5" />
                  编辑
                </button>
                <button
                  type="button"
                  disabled={busyNodeIds.has(n.id)}
                  onclick={() => void handleDeleteNode(n)}
                  class="btn-danger inline-flex flex-1 items-center justify-center gap-1 py-1.5 text-xs"
                >
                  <Trash2 class="h-3.5 w-3.5" />
                  删除
                </button>
              </div>
            </div>
          {/each}
        </div>

        <!-- Tablet/Desktop table (>= sm) -->
        <div class="hidden overflow-x-auto sm:block">
          <table class="w-full text-left text-xs">
            <thead>
              <tr class="border-b" style="border-color: var(--border); color: var(--text-muted)">
                <th class="py-2.5 pr-4 font-medium">节点名称</th>
                <th class="py-2.5 pr-4 font-medium">类型</th>
                <th class="py-2.5 pr-4 font-medium">依赖 Inbound</th>
                <th class="py-2.5 pr-4 font-medium">排序</th>
                <th class="py-2.5 pr-4 font-medium">状态</th>
                <th class="py-2.5 text-right font-medium">操作</th>
              </tr>
            </thead>
            <tbody>
              {#each data.nodes as n (n.id)}
                {const depIds = $derived(n.inbound_ids ?? [])}
                <tr class="border-b last:border-b-0" style="border-color: var(--border)">
                  <td class="py-3 pr-4 font-medium">{n.name}</td>
                  <td class="py-3 pr-4">
                    <span
                      class="rounded px-1.5 py-0.5 text-[10px] font-semibold uppercase"
                      style="background-color: var(--accent-soft); color: var(--accent-text)"
                    >
                      {n.protocol || 'proxy'}
                    </span>
                  </td>
                  <td class="py-3 pr-4">
                    {#if depIds.length === 0}
                      <span
                        class="inline-flex items-center gap-1 rounded px-2 py-0.5 text-[10px] font-medium"
                        style="background-color: var(--warn-soft); color: var(--warn); border: 1px solid var(--warn-border)"
                      >
                        <AlertTriangle class="h-3 w-3" />
                        待绑定依赖
                      </span>
                    {:else}
                      <div class="flex flex-wrap gap-1">
                        {#each depIds as id (id)}
                          {const ib = $derived(adminStore.inboundById.get(id))}
                          {const active = $derived(Boolean(ib && ib.server_enabled && ib.enabled))}
                          <span
                            class="rounded px-1.5 py-0.5 font-mono text-[10px]"
                            style={active
                              ? 'background-color: var(--surface-subtle); border: 1px solid var(--border); color: var(--accent-text)'
                              : 'background-color: var(--surface-subtle); border: 1px dashed var(--border); color: var(--text-muted)'}
                          >
                            {ib ? `${ib.server_name}/${ib.inbound_tag}` : `#${id}`}
                            {ib && (!ib.server_enabled || !ib.enabled) ? ' (停用)' : ''}
                          </span>
                        {/each}
                      </div>
                    {/if}
                  </td>
                  <td class="py-3 pr-4" style="color: var(--text-muted)">{n.sort_order}</td>
                  <td class="py-3 pr-4">
                    <AdminStatusPill
                      checked={n.enabled}
                      label={n.enabled ? '已启用' : '已停用'}
                      tone="ok"
                      dashedInactive={depIds.length === 0}
                      disabled={busyNodeIds.has(n.id)}
                      onclick={() => void handleToggleNodeEnabled(n)}
                    />
                  </td>
                  <td class="py-3 text-right">
                    <div class="inline-flex gap-1.5">
                      <button
                        type="button"
                        onclick={() => openEditNode(n)}
                        class="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-[11px]"
                      >
                        <Edit3 class="h-3 w-3" />
                        编辑
                      </button>
                      <button
                        type="button"
                        disabled={busyNodeIds.has(n.id)}
                        onclick={() => void handleDeleteNode(n)}
                        class="btn-danger inline-flex items-center gap-1 px-2 py-1 text-[11px]"
                      >
                        <Trash2 class="h-3 w-3" />
                        删除
                      </button>
                    </div>
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </div>
  </div>

  <!-- Right: Mihomo Template Reference Panel -->
  <div class="min-w-0 space-y-4 lg:col-span-2">
    <div class="panel-card p-4 sm:p-5">
      <div class="mb-3 flex items-center gap-2">
        <BookOpen class="h-4 w-4" style="color: var(--accent-text)" />
        <h3 class="text-sm font-semibold">Mihomo 节点模板配置参考</h3>
      </div>
      <p class="mb-3 text-xs" style="color: var(--text-muted)">
        所有模板只需将用户 UUID 留作 <code>{'{{UUID}}'}</code> 占位符，其余字段与标准 Mihomo
        <code>proxies</code> 单节点配置完全一致。
      </p>

      <div class="mb-3 flex flex-wrap gap-1.5">
        {#each data.node_presets as p (p.id)}
          {const active = $derived(activeRefPreset?.id === p.id)}
          <button
            type="button"
            onclick={() => (selectedRefPreset = p.id)}
            style={pillStyle(active)}
            class="rounded-lg px-2.5 py-1 text-[11px] font-medium transition"
          >
            {p.label}
          </button>
        {/each}
      </div>

      {#if activeRefPreset}
        <div class="space-y-2.5">
          <p class="text-xs" style="color: var(--text-secondary)">{activeRefPreset.summary}</p>
          <CodeBlock code={activeRefPreset.template} language="yaml" class="text-[11px]" />
          <div class="flex items-center justify-end gap-2">
            <CopyButton text={activeRefPreset.template} label="复制参考" />
            <button
              type="button"
              onclick={() => openCreateNode(activeRefPreset)}
              class="btn-primary px-3 py-1.5 text-xs"
            >
              以此模板新建
            </button>
          </div>
        </div>
      {/if}
    </div>
  </div>
</div>
