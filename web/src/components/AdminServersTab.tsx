import { FormEvent, useEffect, useState } from 'react'
import { AlertTriangle, Edit3, ExternalLink, Plus, Trash2, UserPlus } from 'lucide-react'
import {
  AdminOverviewResponse,
  api,
  formatBytes,
  formatDateTime,
  formatUptime,
  ServerInbound,
  ServerInfo,
} from '../api/client'
import { AdminAuditSection } from './AdminAuditSection'
import { StatusSwitchPill } from './AdminStatusPill'
import { ConfirmFn } from './ConfirmDialog'

interface Props {
  data: AdminOverviewResponse
  inboundsByServer: Map<number, ServerInbound[]>
  onPatchServers: (updater: (prev: ServerInfo[]) => ServerInfo[]) => void
  onPatchInbounds: (updater: (prev: ServerInbound[]) => ServerInbound[]) => void
  onReloadOverview: () => Promise<void>
  onNotice: (msg: string, tone?: 'ok' | 'warn' | 'err') => void
  onConfirm: ConfirmFn
}

export function AdminServersTab({
  data,
  inboundsByServer,
  onPatchServers,
  onPatchInbounds,
  onReloadOverview,
  onNotice,
  onConfirm,
}: Props) {
  // Server editor state (new servers default to disabled + auto_bind off)
  const [editingServer, setEditingServer] = useState<ServerInfo | null>(null)
  const [showServerForm, setShowServerForm] = useState(false)
  const [serverForm, setServerForm] = useState({
    name: '',
    grpc_addr: '127.0.0.1:10085',
    enabled: false,
    auto_bind_new_users: false,
  })

  // Explicit flow editing & inline busy indicators for persisted inbounds / servers
  const [editingFlowInboundId, setEditingFlowInboundId] = useState<number | null>(null)
  const [editingFlowVal, setEditingFlowVal] = useState('')
  const [busyServerIds, setBusyServerIds] = useState<Set<number>>(() => new Set())
  const [busyInboundIds, setBusyInboundIds] = useState<Set<number>>(() => new Set())
  const [savingServer, setSavingServer] = useState(false)

  const markServerBusy = (id: number, busy: boolean) => {
    setBusyServerIds((prev) => {
      const next = new Set(prev)
      if (busy) next.add(id)
      else next.delete(id)
      return next
    })
  }
  const markInboundBusy = (id: number, busy: boolean) => {
    setBusyInboundIds((prev) => {
      const next = new Set(prev)
      if (busy) next.add(id)
      else next.delete(id)
      return next
    })
  }

  useEffect(() => {
    if (editingFlowInboundId === null) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setEditingFlowInboundId(null)
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [editingFlowInboundId])

  const openCreateServer = () => {
    setEditingServer(null)
    setServerForm({
      name: '',
      grpc_addr: '127.0.0.1:10085',
      enabled: false,
      auto_bind_new_users: false,
    })
    setShowServerForm(true)
  }

  const openEditServer = (sv: ServerInfo) => {
    setEditingServer(sv)
    setServerForm({
      name: sv.name,
      grpc_addr: sv.grpc_addr,
      enabled: sv.enabled,
      auto_bind_new_users: sv.auto_bind_new_users,
    })
    setShowServerForm(true)
  }

  const handleSaveServer = async (e: FormEvent) => {
    e.preventDefault()
    if (savingServer) return
    setSavingServer(true)
    try {
      if (editingServer) {
        await api.updateServer(editingServer.id, serverForm)
        onNotice(serverForm.enabled ? 'Xray 节点已更新并触发探测同步' : 'Xray 节点已更新', 'ok')
      } else {
        await api.createServer(serverForm)
        onNotice(
          serverForm.enabled
            ? 'Xray 节点已新增并自动探测 Inbound'
            : 'Xray 节点已新增（默认禁用，启用后将自动发现 Inbound）',
          'ok',
        )
      }
      setShowServerForm(false)
      await onReloadOverview()
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '保存 Xray 节点失败', 'err')
    } finally {
      setSavingServer(false)
    }
  }

  const handleQuickToggleServer = async (sv: ServerInfo, field: 'enabled' | 'auto_bind_new_users') => {
    if (busyServerIds.has(sv.id)) return
    const nextEnabled = field === 'enabled' ? !sv.enabled : sv.enabled
    const nextAutoBind = field === 'auto_bind_new_users' ? !sv.auto_bind_new_users : sv.auto_bind_new_users
    if (field === 'enabled' && !nextEnabled) {
      const ok = await onConfirm({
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
    markServerBusy(sv.id, true)
    onPatchServers((prev) =>
      prev.map((item) =>
        item.id === sv.id ? { ...item, enabled: nextEnabled, auto_bind_new_users: nextAutoBind } : item,
      ),
    )
    try {
      await api.updateServer(sv.id, {
        name: sv.name,
        grpc_addr: sv.grpc_addr,
        enabled: nextEnabled,
        auto_bind_new_users: nextAutoBind,
      })
      if (field === 'enabled') {
        onNotice(
          nextEnabled
            ? `已启用 Xray 节点「${sv.name}」并完成 Inbound 自动发现`
            : `已停用 Xray 节点「${sv.name}」`,
          'ok',
        )
      } else {
        onNotice(`已${nextAutoBind ? '开启' : '关闭'}「${sv.name}」的新用户自动绑定`, 'ok')
      }
      await onReloadOverview()
    } catch (err) {
      onPatchServers((prev) => prev.map((item) => (item.id === sv.id ? sv : item)))
      onNotice(err instanceof Error ? err.message : '更新节点开关失败', 'err')
    } finally {
      markServerBusy(sv.id, false)
    }
  }

  const handleDeleteServer = async (sv: ServerInfo) => {
    if (busyServerIds.has(sv.id)) return
    const ok = await onConfirm({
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
    markServerBusy(sv.id, true)
    try {
      await api.deleteServer(sv.id)
      onNotice(`已删除 Xray 节点「${sv.name}」`, 'ok')
      await onReloadOverview()
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '删除 Xray 节点失败', 'err')
    } finally {
      markServerBusy(sv.id, false)
    }
  }

  const handleUpdateInbound = async (
    ib: ServerInbound,
    patch: { flow?: string; enabled?: boolean; auto_bind_new_users?: boolean },
    successMsg: string,
  ) => {
    if (busyInboundIds.has(ib.id)) return
    markInboundBusy(ib.id, true)
    const nextFlow = patch.flow !== undefined ? patch.flow : ib.flow
    const nextEnabled = patch.enabled !== undefined ? patch.enabled : ib.enabled
    const nextAutoBind = patch.auto_bind_new_users !== undefined ? patch.auto_bind_new_users : ib.auto_bind_new_users
    onPatchInbounds((prev) =>
      prev.map((item) =>
        item.id === ib.id
          ? { ...item, flow: nextFlow, enabled: nextEnabled, auto_bind_new_users: nextAutoBind }
          : item,
      ),
    )
    try {
      const res = await api.updateInbound(ib.id, {
        flow: nextFlow,
        enabled: nextEnabled,
        auto_bind_new_users: nextAutoBind,
      })
      if (res.sync_result?.error) {
        onNotice(`${successMsg}，但 Xray 同步存在告警：${res.sync_result.error}`, 'warn')
      } else {
        onNotice(successMsg, 'ok')
      }
      if (patch.flow !== undefined) {
        setEditingFlowInboundId(null)
      }
      await onReloadOverview()
    } catch (err) {
      onPatchInbounds((prev) => prev.map((item) => (item.id === ib.id ? ib : item)))
      onNotice(err instanceof Error ? err.message : '更新 Inbound 失败', 'err')
    } finally {
      markInboundBusy(ib.id, false)
    }
  }

  const handleBindAllUsersToInbound = async (ib: ServerInbound) => {
    if (busyInboundIds.has(ib.id)) return
    const ok = await onConfirm({
      title: `一键绑定全员至「${ib.inbound_tag}」？`,
      description: `将当前所有已启用用户批量绑定到 ${ib.server_name} / ${ib.inbound_tag}（已绑定用户自动跳过）。`,
      details:
        ib.enabled && ib.server_enabled
          ? ['保存后将立即通过 gRPC 同步至该 Xray 入站', '依赖此 Inbound 的节点模板将对符合条件的用户立即生效']
          : ['当前该 Inbound 或所属节点未启用，绑定记录将先保存在数据库中', '启用节点与该 Inbound 后将自动同步至 Xray'],
      confirmLabel: '确认绑定全员',
      tone: 'accent',
    })
    if (!ok) return
    markInboundBusy(ib.id, true)
    try {
      const res = await api.bindAllUsersToInbound(ib.id)
      if (res.sync_result?.error) {
        onNotice(`已新增绑定 ${res.added_bindings} 人，但 Xray 同步存在告警：${res.sync_result.error}`, 'warn')
      } else {
        onNotice(`已为 ${ib.inbound_tag} 批量新增绑定 ${res.added_bindings} 名用户`, 'ok')
      }
      await onReloadOverview()
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '批量绑定失败', 'err')
    } finally {
      markInboundBusy(ib.id, false)
    }
  }

  const handleDeleteInbound = async (ib: ServerInbound) => {
    if (busyInboundIds.has(ib.id)) return
    const ok = await onConfirm({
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
    markInboundBusy(ib.id, true)
    try {
      await api.deleteInbound(ib.id)
      onNotice(`已删除 Inbound 记录 ${ib.inbound_tag}`, 'ok')
      await onReloadOverview()
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '删除 Inbound 记录失败', 'err')
    } finally {
      markInboundBusy(ib.id, false)
    }
  }

  return (
    <div className="space-y-6">
      {/* Xray Servers + Nested Persisted Inbounds */}
      <div className="panel-card p-4 sm:p-5">
        <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
          <div>
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="text-sm font-semibold">Xray Core 节点与 Inbound 管理</h3>
              {data.xray_latest_release?.version ? (
                <a
                  href={data.xray_latest_release.url || 'https://github.com/XTLS/Xray-core/releases/latest'}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex items-center gap-1 rounded-full px-2.5 py-0.5 font-mono text-[11px] font-medium transition hover:opacity-85"
                  style={{ backgroundColor: 'var(--accent-soft)', border: '1px solid var(--accent-border)', color: 'var(--accent-text)' }}
                >
                  Xray-core GitHub 最新：{data.xray_latest_release.version}
                  <ExternalLink className="h-3 w-3" />
                </a>
              ) : data.xray_latest_release?.error ? (
                <span
                  className="rounded-full px-2 py-0.5 text-[10px]"
                  style={{ backgroundColor: 'var(--surface-subtle)', color: 'var(--text-muted)' }}
                >
                  GitHub 最新版暂不可查：{data.xray_latest_release.error}
                </span>
              ) : null}
            </div>
            <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
              仅对已启用节点执行 <code>ListInbounds</code> 自动发现（新发现 Inbound 默认停用，便于先配 Flow 再启用）。新用户自动绑定采用节点与 Inbound 双重开关「同时开启」门禁。
            </p>
          </div>
          <button
            type="button"
            onClick={openCreateServer}
            className="btn-primary inline-flex items-center gap-1.5 px-3 py-1.5 text-xs"
          >
            <Plus className="h-3.5 w-3.5" />
            新增 Xray 节点
          </button>
        </div>

        {data.discovery_errors && data.discovery_errors.length > 0 && (
          <div
            className="mb-4 rounded-lg px-3 py-2 text-xs"
            style={{ backgroundColor: 'var(--warn-soft)', border: '1px solid var(--warn-border)', color: 'var(--warn)' }}
          >
            探测部分节点 Inbound 时存在异常：{data.discovery_errors.join('；')}
          </div>
        )}

        {showServerForm && (
          <form
            onSubmit={handleSaveServer}
            className="panel-subtle mb-5 space-y-3 p-4"
            style={{ borderColor: 'var(--accent-border)' }}
          >
            <h4 className="text-xs font-semibold" style={{ color: 'var(--accent-text)' }}>
              {editingServer ? `编辑 Xray 节点：${editingServer.name}` : '新增 Xray Core 节点（默认停用，避免误连）'}
            </h4>
            <div className="grid gap-3 sm:grid-cols-2">
              <div>
                <label className="mb-1 block text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  节点名称
                </label>
                <input
                  required
                  value={serverForm.name}
                  onChange={(e) => setServerForm({ ...serverForm, name: e.target.value })}
                  placeholder="例如：local / jp-01"
                  className="panel-input w-full px-3 py-2 text-base sm:text-xs"
                />
              </div>
              <div>
                <label className="mb-1 block text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  Xray gRPC 地址
                </label>
                <input
                  required
                  value={serverForm.grpc_addr}
                  onChange={(e) => setServerForm({ ...serverForm, grpc_addr: e.target.value })}
                  placeholder="127.0.0.1:10085"
                  autoComplete="off"
                  autoCorrect="off"
                  autoCapitalize="off"
                  spellCheck={false}
                  className="panel-input w-full px-3 py-2 font-mono text-base sm:text-xs"
                />
              </div>
            </div>
            <div className="flex flex-wrap items-center gap-5 pt-1 text-xs">
              <label className="inline-flex cursor-pointer items-center gap-2">
                <input
                  type="checkbox"
                  checked={serverForm.enabled}
                  onChange={(e) => setServerForm({ ...serverForm, enabled: e.target.checked })}
                />
                <span>启用节点（自动发现 Inbound 并同步用户）</span>
              </label>
              <label className="inline-flex cursor-pointer items-center gap-2">
                <input
                  type="checkbox"
                  checked={serverForm.auto_bind_new_users}
                  onChange={(e) => setServerForm({ ...serverForm, auto_bind_new_users: e.target.checked })}
                />
                <span>新用户自动绑定（与 Inbound 开关取交集）</span>
              </label>
            </div>
            <div className="flex justify-end gap-2 pt-1">
              <button
                type="button"
                onClick={() => setShowServerForm(false)}
                className="btn-secondary px-3 py-1.5 text-xs"
              >
                取消
              </button>
              <button type="submit" disabled={savingServer} className="btn-primary px-4 py-1.5 text-xs">
                {savingServer ? '保存中...' : '保存'}
              </button>
            </div>
          </form>
        )}

        <div className="space-y-4">
          {data.servers.map((sv) => {
            const rt = data.server_runtime?.[String(sv.id)]
            const curVer = rt?.xray_version || ''
            const latestVer = data.xray_latest_release?.version || ''
            const isUpToDate =
              curVer !== '' && latestVer !== '' && curVer.toLowerCase() === latestVer.toLowerCase()
            const hasUpdate =
              curVer !== '' && latestVer !== '' && curVer.toLowerCase() !== latestVer.toLowerCase()
            const svInbounds = inboundsByServer.get(sv.id) ?? []
            const serverBusy = busyServerIds.has(sv.id)

            return (
              <div key={sv.id} className="panel-subtle">
                {/* Server Header */}
                <div
                  className="flex flex-col gap-3 rounded-t-lg border-b p-3.5 text-xs sm:flex-row sm:items-start sm:justify-between"
                  style={{ borderColor: 'var(--border)', backgroundColor: 'var(--surface)' }}
                >
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-sm font-semibold">{sv.name}</span>
                      <code style={{ color: 'var(--accent-text)' }}>{sv.grpc_addr}</code>
                      <span
                        className="rounded-full px-2 py-0.5 text-[10px] font-medium"
                        style={
                          !sv.enabled
                            ? { backgroundColor: 'var(--surface-subtle)', color: 'var(--text-muted)' }
                            : sv.last_error
                              ? { backgroundColor: 'var(--danger-soft)', color: 'var(--danger)' }
                              : sv.last_seen_at
                                ? { backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }
                                : { backgroundColor: 'var(--warn-soft)', color: 'var(--warn)' }
                        }
                      >
                        {!sv.enabled ? '已停用' : sv.last_error ? '异常' : sv.last_seen_at ? '正常' : '待探测'}
                      </span>

                      {curVer ? (
                        <span
                          className="rounded px-2 py-0.5 font-mono text-[10px] font-medium"
                          style={{ backgroundColor: 'var(--surface-subtle)', border: '1px solid var(--border)' }}
                        >
                          Xray {curVer}
                        </span>
                      ) : rt?.version_note ? (
                        <span className="text-[10px]" style={{ color: 'var(--text-muted)' }}>
                          {rt.version_note}
                        </span>
                      ) : null}

                      {isUpToDate && (
                        <span
                          className="rounded-full px-2 py-0.5 text-[10px] font-medium"
                          style={{ backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }}
                        >
                          已是最新
                        </span>
                      )}
                      {hasUpdate && (
                        <a
                          href={data.xray_latest_release.url || 'https://github.com/XTLS/Xray-core/releases/latest'}
                          target="_blank"
                          rel="noreferrer"
                          className="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[10px] font-medium hover:opacity-85"
                          style={{ backgroundColor: 'var(--warn-soft)', border: '1px solid var(--warn-border)', color: 'var(--warn)' }}
                        >
                          可更新至 {latestVer}
                          <ExternalLink className="h-2.5 w-2.5" />
                        </a>
                      )}
                    </div>
                    <p className="mt-1 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      最近健康时间：{formatDateTime(sv.last_seen_at)}
                      {rt && rt.uptime_sec > 0 ? ` · 运行时长：${formatUptime(rt.uptime_sec)}` : ''}
                      {rt && rt.alloc_bytes > 0 ? ` · 内存：${formatBytes(rt.alloc_bytes)}` : ''}
                      {sv.last_error ? ` · 错误：${sv.last_error}` : ''}
                    </p>
                  </div>

                  <div className="flex flex-wrap items-center gap-2">
                    <StatusSwitchPill
                      checked={sv.enabled}
                      label={sv.enabled ? '节点启用' : '节点停用'}
                      tone="ok"
                      disabled={serverBusy}
                      tip={sv.enabled ? '点击停用此节点（停止全部 gRPC 通信并隐藏关联模板）' : '点击启用此节点并立即自动发现 Inbound'}
                      tipAlign="right"
                      onClick={() => void handleQuickToggleServer(sv, 'enabled')}
                    />
                    <StatusSwitchPill
                      checked={sv.auto_bind_new_users}
                      label="新用户自动绑定"
                      tone="accent"
                      dashedInactive={!sv.enabled}
                      disabled={serverBusy}
                      tip="开启后，新注册用户会自动绑定此节点下同样开启自动绑定的启用 Inbound"
                      tipAlign="right"
                      onClick={() => void handleQuickToggleServer(sv, 'auto_bind_new_users')}
                    />
                    <div className="inline-flex items-center gap-1.5">
                      <button
                        type="button"
                        disabled={serverBusy}
                        onClick={() => openEditServer(sv)}
                        className="btn-secondary inline-flex items-center gap-1 px-2.5 py-1 text-[11px]"
                      >
                        <Edit3 className="h-3 w-3" />
                        编辑
                      </button>
                      <button
                        type="button"
                        disabled={serverBusy}
                        onClick={() => void handleDeleteServer(sv)}
                        className="btn-danger inline-flex items-center gap-1 px-2.5 py-1 text-[11px]"
                      >
                        <Trash2 className="h-3 w-3" />
                        删除
                      </button>
                    </div>
                  </div>
                </div>

                {/* Nested Server Inbounds */}
                <div className="p-3.5">
                  {svInbounds.length === 0 ? (
                    <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
                      {sv.enabled
                        ? '暂未从此节点发现受支持的 vless / vmess 入站（请确认 Xray 已开启 HandlerService）'
                        : '节点当前已停用；启用后将自动发现受支持的 vless / vmess 入站。'}
                    </p>
                  ) : (
                    <div className="space-y-2.5">
                      {svInbounds.map((ib) => {
                        const isEditingFlow = editingFlowInboundId === ib.id
                        const inboundBusy = busyInboundIds.has(ib.id)
                        const autoBindEffective =
                          sv.enabled && sv.auto_bind_new_users && ib.enabled && ib.auto_bind_new_users

                        return (
                          <div
                            key={ib.id}
                            className="rounded-lg p-3 text-xs"
                            style={{
                              backgroundColor: 'var(--surface)',
                              border: '1px solid var(--border)',
                              opacity: sv.enabled ? 1 : 0.72,
                            }}
                          >
                            <div className="flex flex-col gap-2.5 lg:flex-row lg:items-center lg:justify-between">
                              <div className="min-w-0 space-y-1">
                                <div className="flex flex-wrap items-center gap-2">
                                  <span className="font-mono font-semibold" style={{ color: 'var(--accent-text)' }}>
                                    {ib.inbound_tag}
                                  </span>
                                  <span
                                    className="rounded px-1.5 py-0.5 text-[10px] font-semibold uppercase"
                                    style={{ backgroundColor: 'var(--ok-soft)', color: 'var(--ok)' }}
                                  >
                                    {ib.protocol}
                                  </span>
                                  {!ib.present_in_xray && (
                                    <span
                                      className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[10px] font-medium"
                                      style={{ backgroundColor: 'var(--warn-soft)', border: '1px solid var(--warn-border)', color: 'var(--warn)' }}
                                      data-tip="最近一次探测未在 Xray 中发现该 tag；已保留绑定关系，如需彻底清理可点击删除残留"
                                      data-tip-align="left"
                                    >
                                      <AlertTriangle className="h-3 w-3" />
                                      未在 Xray 中发现
                                    </span>
                                  )}
                                  <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                                    已绑 {ib.bound_user_count} 人 · 关联 {ib.dependent_node_count} 模板
                                  </span>
                                </div>

                                {ib.protocol === 'vless' && !isEditingFlow && (
                                  <div className="flex flex-wrap items-center gap-2 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                                    <span>
                                      Flow：
                                      <code style={{ color: ib.flow ? 'var(--text)' : 'var(--text-muted)' }}>
                                        {ib.flow || '（空）'}
                                      </code>
                                    </span>
                                    <button
                                      type="button"
                                      disabled={inboundBusy}
                                      onClick={() => {
                                        setEditingFlowInboundId(ib.id)
                                        setEditingFlowVal(ib.flow || '')
                                      }}
                                      className="underline decoration-dotted underline-offset-2 hover:opacity-80"
                                      style={{ color: 'var(--accent-text)' }}
                                    >
                                      设置 Flow
                                    </button>
                                  </div>
                                )}
                              </div>

                              <div className="flex flex-wrap items-center gap-2">
                                <StatusSwitchPill
                                  checked={ib.enabled}
                                  label={ib.enabled ? '已启用' : '已停用'}
                                  tone="ok"
                                  disabled={inboundBusy}
                                  tip={ib.enabled ? '点击停用此 Inbound（主动清理 Xray 中的面板用户 u_*）' : '点击启用此 Inbound 并同步已绑定用户'}
                                  tipAlign="right"
                                  onClick={async () => {
                                    if (ib.enabled) {
                                      const ok = await onConfirm({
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
                                  }}
                                />

                                <StatusSwitchPill
                                  checked={ib.auto_bind_new_users}
                                  label="自动绑定"
                                  suffix={ib.auto_bind_new_users && !autoBindEffective ? ' (未生效)' : undefined}
                                  tone="accent"
                                  dashedInactive={!autoBindEffective}
                                  disabled={inboundBusy}
                                  tip={
                                    autoBindEffective
                                      ? '当前对新注册用户生效（节点与 Inbound 均已启用且开启自动绑定）'
                                      : '需节点启用 + 节点自动绑定 + Inbound 启用 + Inbound 自动绑定四项同时开启才会对新用户生效'
                                  }
                                  tipAlign="right"
                                  onClick={() =>
                                    void handleUpdateInbound(
                                      ib,
                                      { auto_bind_new_users: !ib.auto_bind_new_users },
                                      `已${ib.auto_bind_new_users ? '关闭' : '开启'} ${ib.inbound_tag} 的新用户自动绑定`,
                                    )
                                  }
                                />

                                <div className="inline-flex items-center gap-1.5">
                                  <button
                                    type="button"
                                    disabled={inboundBusy}
                                    onClick={() => void handleBindAllUsersToInbound(ib)}
                                    className="btn-secondary inline-flex items-center gap-1 px-2.5 py-1 text-[11px]"
                                    data-tip="将当前所有已启用用户一键绑定到此 Inbound"
                                    data-tip-align="right"
                                  >
                                    <UserPlus className="h-3 w-3" />
                                    绑定全员
                                  </button>

                                  {(!ib.present_in_xray || !sv.enabled) && (
                                    <button
                                      type="button"
                                      disabled={inboundBusy}
                                      onClick={() => void handleDeleteInbound(ib)}
                                      className="btn-danger inline-flex items-center gap-1 px-2.5 py-1 text-[11px]"
                                    >
                                      <Trash2 className="h-3 w-3" />
                                      删除残留
                                    </button>
                                  )}
                                </div>
                              </div>
                            </div>

                            {isEditingFlow && (
                              <div
                                className="mt-2.5 flex flex-wrap items-center gap-1.5 border-t pt-2.5"
                                style={{ borderColor: 'var(--border)' }}
                              >
                                <input
                                  value={editingFlowVal}
                                  onChange={(e) => setEditingFlowVal(e.target.value)}
                                  placeholder="留空或 xtls-rprx-vision"
                                  autoComplete="off"
                                  autoCorrect="off"
                                  autoCapitalize="off"
                                  spellCheck={false}
                                  className="panel-input min-w-[180px] flex-1 px-2.5 py-1.5 font-mono text-base sm:max-w-xs sm:text-xs"
                                />
                                <button
                                  type="button"
                                  onClick={() => setEditingFlowVal('xtls-rprx-vision')}
                                  className="btn-secondary px-2.5 py-1 text-[11px]"
                                >
                                  Vision
                                </button>
                                <button
                                  type="button"
                                  onClick={() => setEditingFlowVal('')}
                                  className="btn-secondary px-2.5 py-1 text-[11px]"
                                >
                                  清空
                                </button>
                                <button
                                  type="button"
                                  disabled={inboundBusy}
                                  onClick={() =>
                                    void handleUpdateInbound(
                                      ib,
                                      { flow: editingFlowVal.trim() },
                                      `已更新 ${ib.inbound_tag} 的 Flow 并同步 Xray`,
                                    )
                                  }
                                  className="btn-primary px-3 py-1 text-[11px]"
                                >
                                  保存 Flow
                                </button>
                                <button
                                  type="button"
                                  onClick={() => setEditingFlowInboundId(null)}
                                  className="btn-secondary px-2.5 py-1 text-[11px]"
                                >
                                  取消
                                </button>
                              </div>
                            )}
                          </div>
                        )
                      })}
                    </div>
                  )}
                </div>
              </div>
            )
          })}
        </div>
      </div>

      <AdminAuditSection inboundTraffic={data.inbound_traffic} auditLogs={data.audit_logs} />
    </div>
  )
}
