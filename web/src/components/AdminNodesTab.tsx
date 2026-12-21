import { FormEvent, useState } from 'react'
import { AlertTriangle, BookOpen, Edit3, Plus, Trash2 } from 'lucide-react'
import {
  AdminNode,
  AdminOverviewResponse,
  api,
  NodePreset,
  ServerInbound,
} from '../api/client'
import { StatusSwitchPill } from './AdminStatusPill'
import { CodeBlock } from './CodeBlock'
import { ConfirmFn } from './ConfirmDialog'
import { CopyButton } from './CopyButton'

interface Props {
  data: AdminOverviewResponse
  inboundById: Map<number, ServerInbound>
  inboundsByServer: Map<number, ServerInbound[]>
  onPatchNodes: (updater: (prev: AdminNode[]) => AdminNode[]) => void
  onReloadOverview: () => Promise<void>
  onNavigateToServers: () => void
  onNotice: (msg: string, tone?: 'ok' | 'warn' | 'err') => void
  onConfirm: ConfirmFn
}

const pillStyle = (active: boolean) =>
  active
    ? {
        backgroundColor: 'var(--accent-soft)',
        color: 'var(--accent-text)',
        border: '1px solid var(--accent-border)',
      }
    : {
        backgroundColor: 'var(--surface)',
        color: 'var(--text-muted)',
        border: '1px solid var(--border)',
      }

export function AdminNodesTab({
  data,
  inboundById,
  inboundsByServer,
  onPatchNodes,
  onReloadOverview,
  onNavigateToServers,
  onNotice,
  onConfirm,
}: Props) {
  const [selectedRefPreset, setSelectedRefPreset] = useState<string>('vless-reality-vision')
  const [editingNode, setEditingNode] = useState<AdminNode | null>(null)
  const [showNodeForm, setShowNodeForm] = useState(false)
  const [busyNodeIds, setBusyNodeIds] = useState<Set<number>>(() => new Set())
  const markNodeBusy = (id: number, busy: boolean) => {
    setBusyNodeIds((prev) => {
      const next = new Set(prev)
      if (busy) next.add(id)
      else next.delete(id)
      return next
    })
  }
  const [savingNode, setSavingNode] = useState(false)
  const [nodeForm, setNodeForm] = useState({
    name: '',
    mihomo_yaml_template: '',
    sort_order: 0,
    enabled: true,
    inbound_ids: [] as number[],
  })

  const activeRefPreset =
    data.node_presets.find((p) => p.id === selectedRefPreset) ?? data.node_presets[0]

  const openCreateNode = (preset?: NodePreset) => {
    const chosen = preset ?? data.node_presets[0]
    const activeInbounds = (data.server_inbounds ?? []).filter((ib) => ib.server_enabled && ib.enabled)
    setEditingNode(null)
    setNodeForm({
      name: '',
      mihomo_yaml_template: chosen?.template ?? '',
      sort_order: (data.nodes.length ?? 0) + 1,
      enabled: true,
      inbound_ids: activeInbounds.length === 1 ? [activeInbounds[0].id] : [],
    })
    setShowNodeForm(true)
  }

  const openEditNode = (n: AdminNode) => {
    setEditingNode(n)
    setNodeForm({
      name: n.name,
      mihomo_yaml_template: n.mihomo_yaml_template,
      sort_order: n.sort_order,
      enabled: n.enabled,
      inbound_ids: [...(n.inbound_ids ?? [])],
    })
    setShowNodeForm(true)
  }

  const applyPreset = (p: NodePreset) => {
    setNodeForm((prev) => ({
      ...prev,
      mihomo_yaml_template: p.template,
    }))
  }

  const toggleNodeInbound = (inboundId: number) => {
    setNodeForm((prev) => {
      const exists = prev.inbound_ids.includes(inboundId)
      return {
        ...prev,
        inbound_ids: exists
          ? prev.inbound_ids.filter((id) => id !== inboundId)
          : [...prev.inbound_ids, inboundId],
      }
    })
  }

  const handleSaveNode = async (e: FormEvent) => {
    e.preventDefault()
    if (savingNode) return
    if (nodeForm.inbound_ids.length === 0) {
      onNotice('请至少勾选 1 个依赖的 Xray Inbound', 'warn')
      return
    }
    setSavingNode(true)
    try {
      if (editingNode) {
        await api.updateNode(editingNode.id, nodeForm)
        onNotice('节点模板已更新', 'ok')
      } else {
        await api.createNode(nodeForm)
        onNotice('节点模板已创建', 'ok')
      }
      setShowNodeForm(false)
      await onReloadOverview()
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '保存节点模板失败', 'err')
    } finally {
      setSavingNode(false)
    }
  }

  const handleDeleteNode = async (n: AdminNode) => {
    if (busyNodeIds.has(n.id)) return
    const ok = await onConfirm({
      title: `确认删除节点模板「${n.name}」？`,
      description: '删除后该模板将立即从所有用户的 Mihomo 订阅中移除，且不可恢复。',
      confirmLabel: '确认删除',
      tone: 'danger',
    })
    if (!ok) return
    markNodeBusy(n.id, true)
    try {
      await api.deleteNode(n.id)
      onNotice('节点模板已删除', 'ok')
      await onReloadOverview()
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '删除节点模板失败', 'err')
    } finally {
      markNodeBusy(n.id, false)
    }
  }

  const handleToggleNodeEnabled = async (n: AdminNode) => {
    if (busyNodeIds.has(n.id)) return
    const depIds = n.inbound_ids ?? []
    if (depIds.length === 0) {
      onNotice(`模板「${n.name}」尚未绑定依赖 Inbound，请先勾选至少 1 个 Inbound 后保存`, 'warn')
      openEditNode(n)
      return
    }
    const nextEnabled = !n.enabled
    markNodeBusy(n.id, true)
    onPatchNodes((prev) => prev.map((item) => (item.id === n.id ? { ...item, enabled: nextEnabled } : item)))
    try {
      await api.updateNode(n.id, {
        name: n.name,
        mihomo_yaml_template: n.mihomo_yaml_template,
        sort_order: n.sort_order,
        enabled: nextEnabled,
        inbound_ids: depIds,
      })
      onNotice(`节点模板「${n.name}」已${nextEnabled ? '启用' : '停用'}`, 'ok')
      await onReloadOverview()
    } catch (err) {
      onPatchNodes((prev) => prev.map((item) => (item.id === n.id ? { ...item, enabled: n.enabled } : item)))
      onNotice(err instanceof Error ? err.message : '切换模板状态失败', 'err')
    } finally {
      markNodeBusy(n.id, false)
    }
  }

  return (
    <div className="grid gap-4 sm:gap-6 lg:grid-cols-5">
      {/* Left: Node templates CRUD */}
      <div className="min-w-0 space-y-4 sm:space-y-6 lg:col-span-3">
        <div className="panel-card p-4 sm:p-5">
          <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
            <div>
              <h3 className="text-sm font-semibold">Mihomo 节点配置模板</h3>
              <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                每个模板需绑定至少 1 个依赖的 Xray Inbound（上下行分离模板可勾选多个 Inbound）；用户仅在绑定全部依赖且节点与 Inbound 均启用时才会下发。
              </p>
            </div>
            <button
              type="button"
              onClick={() => openCreateNode()}
              className="btn-primary inline-flex items-center gap-1.5 px-3 py-1.5 text-xs"
            >
              <Plus className="h-3.5 w-3.5" />
              新增节点模板
            </button>
          </div>

          {showNodeForm && (
            <form
              onSubmit={handleSaveNode}
              className="panel-subtle mb-6 space-y-4 p-4"
              style={{ borderColor: 'var(--accent-border)' }}
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h4 className="text-xs font-semibold" style={{ color: 'var(--accent-text)' }}>
                  {editingNode ? `编辑节点模板：${editingNode.name}` : '新增 Mihomo 节点模板'}
                </h4>
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    一键填入参考：
                  </span>
                  {data.node_presets.map((p) => (
                    <button
                      key={p.id}
                      type="button"
                      onClick={() => applyPreset(p)}
                      className="btn-secondary px-2 py-1 text-[11px]"
                    >
                      {p.label}
                    </button>
                  ))}
                </div>
              </div>

              <div className="grid gap-3 sm:grid-cols-3">
                <div className="sm:col-span-2">
                  <label className="mb-1 block text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    展示名称（选填，留空自动使用 YAML 中的 name）
                  </label>
                  <input
                    value={nodeForm.name}
                    onChange={(e) => setNodeForm({ ...nodeForm, name: e.target.value })}
                    placeholder="例如：JP-Tokyo-Reality（留空自动读取 YAML name）"
                    className="panel-input w-full px-3 py-2 text-base sm:text-xs"
                  />
                </div>
                <div className="flex items-end gap-3">
                  <div className="w-20">
                    <label className="mb-1 block text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      排序
                    </label>
                    <input
                      type="number"
                      value={nodeForm.sort_order}
                      onChange={(e) => setNodeForm({ ...nodeForm, sort_order: Number(e.target.value) })}
                      className="panel-input w-full px-2.5 py-2 text-base sm:text-xs"
                    />
                  </div>
                  <label className="mb-2 inline-flex cursor-pointer items-center gap-2 text-xs select-none">
                    <input
                      type="checkbox"
                      checked={nodeForm.enabled}
                      onChange={(e) => setNodeForm({ ...nodeForm, enabled: e.target.checked })}
                    />
                    启用
                  </label>
                </div>
              </div>

              <div>
                <div className="mb-1.5 flex flex-wrap items-center justify-between gap-2">
                  <label className="text-[11px] font-medium" style={{ color: 'var(--text-muted)' }}>
                    依赖的 Xray Inbound（必选 ≥ 1 项；上下行分离可多选）
                  </label>
                  <span className="text-[11px]" style={{ color: 'var(--accent-text)' }}>
                    已选 {nodeForm.inbound_ids.length} 项
                  </span>
                </div>
                {data.server_inbounds.length === 0 ? (
                  <div
                    className="flex flex-wrap items-center justify-between gap-2 rounded-lg p-3 text-xs"
                    style={{ backgroundColor: 'var(--warn-soft)', border: '1px solid var(--warn-border)', color: 'var(--warn)' }}
                  >
                    <span>暂无可用 Inbound。请先在「入站」页启用 Xray 节点以自动发现 Inbound。</span>
                    <button
                      type="button"
                      onClick={() => {
                        setShowNodeForm(false)
                        onNavigateToServers()
                      }}
                      className="btn-secondary px-2.5 py-1 text-[11px]"
                    >
                      前往配置 Xray 节点
                    </button>
                  </div>
                ) : (
                  <div
                    className="max-h-52 space-y-2.5 overflow-y-auto rounded-lg p-3"
                    style={{ backgroundColor: 'var(--surface)', border: '1px solid var(--border)' }}
                  >
                    {data.servers.map((sv) => {
                      const list = inboundsByServer.get(sv.id) ?? []
                      if (list.length === 0) return null
                      return (
                        <div key={sv.id} className="space-y-1.5">
                          <div className="flex items-center gap-2 text-[11px] font-semibold">
                            <span>{sv.name}</span>
                            <code className="font-normal" style={{ color: 'var(--text-muted)' }}>
                              {sv.grpc_addr}
                            </code>
                            {!sv.enabled && (
                              <span
                                className="rounded px-1.5 py-0.5 text-[10px]"
                                style={{ backgroundColor: 'var(--surface-subtle)', color: 'var(--text-muted)' }}
                              >
                                节点已禁用
                              </span>
                            )}
                          </div>
                          <div className="flex flex-wrap gap-2">
                            {list.map((ib) => {
                              const checked = nodeForm.inbound_ids.includes(ib.id)
                              return (
                                <label
                                  key={ib.id}
                                  className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg px-2.5 py-1.5 text-xs transition"
                                  style={
                                    checked
                                      ? {
                                          backgroundColor: 'var(--accent-soft)',
                                          border: '1px solid var(--accent-border)',
                                          color: 'var(--accent-text)',
                                        }
                                      : {
                                          backgroundColor: 'var(--surface-subtle)',
                                          border: '1px solid var(--border)',
                                        }
                                  }
                                >
                                  <input
                                    type="checkbox"
                                    checked={checked}
                                    onChange={() => toggleNodeInbound(ib.id)}
                                  />
                                  <span className="font-mono font-medium">{ib.inbound_tag}</span>
                                  <span className="text-[10px] uppercase opacity-75">{ib.protocol}</span>
                                  {!ib.enabled && (
                                    <span
                                      className="rounded px-1 text-[10px]"
                                      style={{ backgroundColor: 'var(--surface)', color: 'var(--text-muted)' }}
                                    >
                                      停用
                                    </span>
                                  )}
                                  {!ib.present_in_xray && (
                                    <span
                                      className="rounded px-1 text-[10px]"
                                      style={{ backgroundColor: 'var(--warn-soft)', color: 'var(--warn)' }}
                                    >
                                      未发现
                                    </span>
                                  )}
                                </label>
                              )
                            })}
                          </div>
                        </div>
                      )
                    })}
                  </div>
                )}
              </div>

              <div>
                <label className="mb-1 block text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  Mihomo 单节点 YAML 模板（必填 <code>name</code> / <code>type</code> / <code>server</code> / <code>port</code>，且包含 <code>{'{{UUID}}'}</code>）
                </label>
                <textarea
                  required
                  rows={13}
                  value={nodeForm.mihomo_yaml_template}
                  onChange={(e) => setNodeForm({ ...nodeForm, mihomo_yaml_template: e.target.value })}
                  autoComplete="off"
                  autoCorrect="off"
                  autoCapitalize="off"
                  spellCheck={false}
                  className="panel-input w-full p-3 font-mono text-base leading-relaxed sm:text-xs"
                />
              </div>

              <div className="flex justify-end gap-2">
                <button
                  type="button"
                  onClick={() => setShowNodeForm(false)}
                  className="btn-secondary flex-1 py-2 text-xs sm:flex-none sm:px-3 sm:py-1.5"
                >
                  取消
                </button>
                <button
                  type="submit"
                  disabled={savingNode}
                  className="btn-primary flex-1 py-2 text-xs sm:flex-none sm:px-4 sm:py-1.5"
                >
                  {savingNode ? '保存中...' : '保存模板'}
                </button>
              </div>
            </form>
          )}

          {data.nodes.length === 0 ? (
            <p
              className="rounded-lg border border-dashed px-4 py-8 text-center text-xs leading-relaxed"
              style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}
            >
              还没有配置节点模板。点击「新增节点模板」或从参考中一键导入。
            </p>
          ) : (
            <>
              {/* Mobile cards (< sm) */}
              <div className="space-y-2.5 sm:hidden">
                {data.nodes.map((n) => {
                  const depIds = n.inbound_ids ?? []
                  return (
                    <div key={n.id} className="panel-subtle space-y-2.5 p-3 text-xs">
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex min-w-0 items-center gap-2">
                          <span className="truncate font-semibold">{n.name}</span>
                          <span
                            className="shrink-0 rounded px-1.5 py-0.5 text-[10px] font-semibold uppercase"
                            style={{ backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }}
                          >
                            {n.protocol || 'proxy'}
                          </span>
                          <span className="shrink-0 text-[10px]" style={{ color: 'var(--text-muted)' }}>
                            #{n.sort_order}
                          </span>
                        </div>
                        <StatusSwitchPill
                          checked={n.enabled}
                          label={n.enabled ? '已启用' : '已停用'}
                          tone="ok"
                          dashedInactive={depIds.length === 0}
                          disabled={busyNodeIds.has(n.id)}
                          onClick={() => void handleToggleNodeEnabled(n)}
                        />
                      </div>
                      <div className="flex flex-wrap gap-1">
                        {depIds.length === 0 ? (
                          <span
                            className="inline-flex items-center gap-1 rounded px-2 py-0.5 text-[10px] font-medium"
                            style={{ backgroundColor: 'var(--warn-soft)', color: 'var(--warn)', border: '1px solid var(--warn-border)' }}
                          >
                            <AlertTriangle className="h-3 w-3" />
                            待绑定 Inbound 依赖（暂不下发）
                          </span>
                        ) : (
                          depIds.map((id) => {
                            const ib = inboundById.get(id)
                            const active = Boolean(ib && ib.server_enabled && ib.enabled)
                            return (
                              <span
                                key={id}
                                className="rounded px-1.5 py-0.5 font-mono text-[10px]"
                                style={
                                  active
                                    ? { backgroundColor: 'var(--surface)', border: '1px solid var(--border)', color: 'var(--accent-text)' }
                                    : { backgroundColor: 'var(--surface)', border: '1px dashed var(--border)', color: 'var(--text-muted)' }
                                }
                              >
                                {ib ? `${ib.server_name}/${ib.inbound_tag}` : `#${id}`}
                                {ib && (!ib.server_enabled || !ib.enabled) ? ' (停用)' : ''}
                              </span>
                            )
                          })
                        )}
                      </div>
                      <div className="flex gap-2">
                        <button
                          type="button"
                          onClick={() => openEditNode(n)}
                          className="btn-secondary inline-flex flex-1 items-center justify-center gap-1 py-1.5 text-xs"
                        >
                          <Edit3 className="h-3.5 w-3.5" />
                          编辑
                        </button>
                        <button
                          type="button"
                          disabled={busyNodeIds.has(n.id)}
                          onClick={() => void handleDeleteNode(n)}
                          className="btn-danger inline-flex flex-1 items-center justify-center gap-1 py-1.5 text-xs"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                          删除
                        </button>
                      </div>
                    </div>
                  )
                })}
              </div>

              {/* Tablet/Desktop table (>= sm) */}
              <div className="hidden overflow-x-auto sm:block">
                <table className="w-full text-left text-xs">
                  <thead>
                    <tr className="border-b" style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}>
                      <th className="py-2.5 pr-4 font-medium">节点名称</th>
                      <th className="py-2.5 pr-4 font-medium">类型</th>
                      <th className="py-2.5 pr-4 font-medium">依赖 Inbound</th>
                      <th className="py-2.5 pr-4 font-medium">排序</th>
                      <th className="py-2.5 pr-4 font-medium">状态</th>
                      <th className="py-2.5 text-right font-medium">操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {data.nodes.map((n) => {
                      const depIds = n.inbound_ids ?? []
                      return (
                        <tr key={n.id} className="border-b last:border-b-0" style={{ borderColor: 'var(--border)' }}>
                          <td className="py-3 pr-4 font-medium">{n.name}</td>
                          <td className="py-3 pr-4">
                            <span
                              className="rounded px-1.5 py-0.5 text-[10px] font-semibold uppercase"
                              style={{ backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }}
                            >
                              {n.protocol || 'proxy'}
                            </span>
                          </td>
                          <td className="py-3 pr-4">
                            {depIds.length === 0 ? (
                              <span
                                className="inline-flex items-center gap-1 rounded px-2 py-0.5 text-[10px] font-medium"
                                style={{ backgroundColor: 'var(--warn-soft)', color: 'var(--warn)', border: '1px solid var(--warn-border)' }}
                              >
                                <AlertTriangle className="h-3 w-3" />
                                待绑定依赖
                              </span>
                            ) : (
                              <div className="flex flex-wrap gap-1">
                                {depIds.map((id) => {
                                  const ib = inboundById.get(id)
                                  const active = Boolean(ib && ib.server_enabled && ib.enabled)
                                  return (
                                    <span
                                      key={id}
                                      className="rounded px-1.5 py-0.5 font-mono text-[10px]"
                                      style={
                                        active
                                          ? { backgroundColor: 'var(--surface-subtle)', border: '1px solid var(--border)', color: 'var(--accent-text)' }
                                          : { backgroundColor: 'var(--surface-subtle)', border: '1px dashed var(--border)', color: 'var(--text-muted)' }
                                      }
                                    >
                                      {ib ? `${ib.server_name}/${ib.inbound_tag}` : `#${id}`}
                                      {ib && (!ib.server_enabled || !ib.enabled) ? ' (停用)' : ''}
                                    </span>
                                  )
                                })}
                              </div>
                            )}
                          </td>
                          <td className="py-3 pr-4" style={{ color: 'var(--text-muted)' }}>
                            {n.sort_order}
                          </td>
                          <td className="py-3 pr-4">
                            <StatusSwitchPill
                              checked={n.enabled}
                              label={n.enabled ? '已启用' : '已停用'}
                              tone="ok"
                              dashedInactive={depIds.length === 0}
                              disabled={busyNodeIds.has(n.id)}
                              onClick={() => void handleToggleNodeEnabled(n)}
                            />
                          </td>
                          <td className="py-3 text-right">
                            <div className="inline-flex gap-1.5">
                              <button
                                type="button"
                                onClick={() => openEditNode(n)}
                                className="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-[11px]"
                              >
                                <Edit3 className="h-3 w-3" />
                                编辑
                              </button>
                              <button
                                type="button"
                                disabled={busyNodeIds.has(n.id)}
                                onClick={() => void handleDeleteNode(n)}
                                className="btn-danger inline-flex items-center gap-1 px-2 py-1 text-[11px]"
                              >
                                <Trash2 className="h-3 w-3" />
                                删除
                              </button>
                            </div>
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            </>
          )}
        </div>
      </div>

      {/* Right: Mihomo Template Reference Panel */}
      <div className="min-w-0 space-y-4 lg:col-span-2">
        <div className="panel-card p-4 sm:p-5">
          <div className="mb-3 flex items-center gap-2">
            <BookOpen className="h-4 w-4" style={{ color: 'var(--accent-text)' }} />
            <h3 className="text-sm font-semibold">Mihomo 节点模板配置参考</h3>
          </div>
          <p className="mb-3 text-xs" style={{ color: 'var(--text-muted)' }}>
            所有模板只需将用户 UUID 留作 <code>{'{{UUID}}'}</code> 占位符，其余字段与标准 Mihomo <code>proxies</code> 单节点配置完全一致。
          </p>

          <div className="mb-3 flex flex-wrap gap-1.5">
            {data.node_presets.map((p) => {
              const active = activeRefPreset?.id === p.id
              return (
                <button
                  key={p.id}
                  type="button"
                  onClick={() => setSelectedRefPreset(p.id)}
                  style={pillStyle(active)}
                  className="rounded-lg px-2.5 py-1 text-[11px] font-medium transition"
                >
                  {p.label}
                </button>
              )
            })}
          </div>

          {activeRefPreset && (
            <div className="space-y-2.5">
              <p className="text-xs" style={{ color: 'var(--text-secondary)' }}>
                {activeRefPreset.summary}
              </p>
              <CodeBlock
                code={activeRefPreset.template}
                language="yaml"
                className="text-[11px]"
              />
              <div className="flex items-center justify-end gap-2">
                <CopyButton text={activeRefPreset.template} label="复制参考" />
                <button
                  type="button"
                  onClick={() => openCreateNode(activeRefPreset)}
                  className="btn-primary px-3 py-1.5 text-xs"
                >
                  以此模板新建
                </button>
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}
