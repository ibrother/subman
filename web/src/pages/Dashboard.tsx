import { useState } from 'react'
import { AlertTriangle, KeyRound, RefreshCw, ShieldCheck, Server } from 'lucide-react'
import { api, formatBytes, MeResponse } from '../api/client'
import { CopyButton } from '../components/CopyButton'
import { TrafficChart } from '../components/TrafficChart'

interface Props {
  me: MeResponse
  onRefresh: () => Promise<void>
  onGoKeys: () => void
  onNotice: (msg: string, tone?: 'ok' | 'warn' | 'err') => void
}

export function Dashboard({ me, onRefresh, onGoKeys, onNotice }: Props) {
  const [resettingUUID, setResettingUUID] = useState(false)
  const [resettingToken, setResettingToken] = useState(false)

  const handleResetUUID = async () => {
    if (!window.confirm('确认重置你的 Xray UUID？\n重置后会通过 gRPC 立即更新所有在线节点，旧 UUID 将立刻失效，Mihomo 客户端需重新拉取订阅。')) {
      return
    }
    setResettingUUID(true)
    try {
      const res = await api.resetMyUUID()
      if (res.sync_warning) {
        onNotice(res.sync_warning, 'warn')
      } else {
        onNotice('UUID 已重置并实时同步到 Xray 节点，请刷新 Mihomo 订阅', 'ok')
      }
      await onRefresh()
    } catch (e) {
      onNotice(e instanceof Error ? e.message : '重置失败', 'err')
    } finally {
      setResettingUUID(false)
    }
  }

  const handleResetSubToken = async () => {
    if (!window.confirm('确认重置订阅链接 Token？旧订阅链接将立即失效，需更新各设备 proxy-providers 中的 url。')) {
      return
    }
    setResettingToken(true)
    try {
      await api.resetMySubToken()
      onNotice('订阅链接已重置，旧链接已失效', 'ok')
      await onRefresh()
    } catch (e) {
      onNotice(e instanceof Error ? e.message : '重置失败', 'err')
    } finally {
      setResettingToken(false)
    }
  }

  const hasKeys = me.public_keys.length > 0
  const t = me.traffic_totals

  return (
    <div className="space-y-6">
      {!hasKeys && (
        <div className="flex flex-col gap-3 rounded-xl border border-amber-500/40 bg-amber-500/10 p-4 sm:flex-row sm:items-center sm:justify-between">
          <div className="flex items-start gap-3">
            <AlertTriangle className="mt-0.5 h-5 w-5 shrink-0 text-amber-400" />
            <div className="text-sm">
              <p className="font-semibold text-amber-200">尚未绑定后量子 age 公钥，加密订阅暂未启用</p>
              <p className="mt-0.5 text-amber-200/80">
                为杜绝明文泄露，订阅端点在绑定至少 1 把 <code className="rounded bg-amber-950/60 px-1.5 py-0.5 text-xs">age1pq1...</code> 公钥前将统一返回 404。
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onGoKeys}
            className="inline-flex shrink-0 items-center gap-1.5 rounded-lg bg-amber-400 px-3.5 py-2 text-xs font-semibold text-slate-950 transition hover:bg-amber-300"
          >
            <KeyRound className="h-3.5 w-3.5" />
            前往绑定公钥
          </button>
        </div>
      )}

      {/* Traffic summary cards */}
      <div className="grid gap-4 sm:grid-cols-3">
        <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-4">
          <p className="text-xs font-medium text-slate-400">今日流量（UTC）</p>
          <p className="mt-2 text-2xl font-bold text-slate-100">
            {formatBytes(t.today_uplink_bytes + t.today_downlink_bytes)}
          </p>
          <p className="mt-1 text-xs text-slate-400">
            ↑ {formatBytes(t.today_uplink_bytes)} · ↓ {formatBytes(t.today_downlink_bytes)}
          </p>
        </div>
        <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-4">
          <p className="text-xs font-medium text-slate-400">本月流量</p>
          <p className="mt-2 text-2xl font-bold text-cyan-300">
            {formatBytes(t.month_uplink_bytes + t.month_downlink_bytes)}
          </p>
          <p className="mt-1 text-xs text-slate-400">
            ↑ {formatBytes(t.month_uplink_bytes)} · ↓ {formatBytes(t.month_downlink_bytes)}
          </p>
        </div>
        <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-4">
          <p className="text-xs font-medium text-slate-400">历史总计</p>
          <p className="mt-2 text-2xl font-bold text-slate-100">
            {formatBytes(t.total_uplink_bytes + t.total_downlink_bytes)}
          </p>
          <p className="mt-1 text-xs text-slate-400">
            已绑公钥 {me.public_keys.length} / {me.max_public_keys} · 可用节点 {me.enabled_nodes.length}
          </p>
        </div>
      </div>

      {/* Credentials & Encrypted Subscription */}
      <div className="grid gap-4 lg:grid-cols-2">
        <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-5">
          <div className="flex items-center justify-between">
            <div>
              <h3 className="text-sm font-semibold text-slate-100">Xray 专属 UUID</h3>
              <p className="mt-0.5 text-xs text-slate-400">通过 gRPC 与服务端实时同步，重置后旧 UUID 立刻失效</p>
            </div>
            <span className="inline-flex items-center gap-1 rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2.5 py-0.5 text-xs text-emerald-300">
              <ShieldCheck className="h-3.5 w-3.5" />
              运行中
            </span>
          </div>

          <div className="mt-4 flex items-center justify-between gap-2 rounded-lg border border-slate-800 bg-slate-950 px-3 py-2.5">
            <code className="truncate text-xs text-cyan-300">{me.user.xray_uuid}</code>
            <CopyButton text={me.user.xray_uuid} />
          </div>

          <div className="mt-4 flex items-center justify-between">
            <span className="text-xs text-slate-500">
              {me.uuid_reset_cooldown_remaining_sec > 0
                ? `冷却中：${me.uuid_reset_cooldown_remaining_sec} 秒后可再次重置`
                : '怀疑泄露时可随时自助重置'}
            </span>
            <button
              type="button"
              disabled={resettingUUID || me.uuid_reset_cooldown_remaining_sec > 0}
              onClick={handleResetUUID}
              className="inline-flex items-center gap-1.5 rounded-lg border border-rose-500/40 bg-rose-500/10 px-3 py-1.5 text-xs font-medium text-rose-200 transition hover:bg-rose-500/20 disabled:cursor-not-allowed disabled:opacity-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${resettingUUID ? 'animate-spin' : ''}`} />
              重置 UUID
            </button>
          </div>
        </div>

        <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-5">
          <div className="flex items-center justify-between">
            <div>
              <h3 className="text-sm font-semibold text-slate-100">后量子加密节点订阅 URL</h3>
              <p className="mt-0.5 text-xs text-slate-400">
                仅输出 age ASCII Armor 密文节点列表，无任何明文流量响应头
              </p>
            </div>
            <span
              className={`rounded-full px-2.5 py-0.5 text-xs font-medium ${
                hasKeys
                  ? 'border border-cyan-500/30 bg-cyan-500/10 text-cyan-300'
                  : 'border border-amber-500/30 bg-amber-500/10 text-amber-300'
              }`}
            >
              {hasKeys ? `${me.public_keys.length} 台设备可解密` : '待绑定公钥'}
            </span>
          </div>

          <div className="mt-4 flex items-center justify-between gap-2 rounded-lg border border-slate-800 bg-slate-950 px-3 py-2.5">
            <code className="truncate text-xs text-slate-200">{me.sub_url}</code>
            <CopyButton text={me.sub_url} />
          </div>

          <div className="mt-4 flex items-center justify-between">
            <span className="text-xs text-slate-500">URL 走 CF Access Bypass，由 256-bit 随机 Token 保护</span>
            <button
              type="button"
              disabled={resettingToken}
              onClick={handleResetSubToken}
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-800 px-3 py-1.5 text-xs font-medium text-slate-200 transition hover:border-amber-500/50 hover:text-amber-200 disabled:opacity-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${resettingToken ? 'animate-spin' : ''}`} />
              重置链接 Token
            </button>
          </div>
        </div>
      </div>

      {/* Mihomo proxy-providers snippet */}
      <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-5">
        <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
          <div>
            <h3 className="text-sm font-semibold text-slate-100">Mihomo proxy-providers 配置片段</h3>
            <p className="mt-0.5 text-xs text-slate-400">
              复制到你的 Mihomo 配置中，并将 <code className="text-cyan-300">age-secret-key</code> 替换为你本机保存的 <code className="text-cyan-300">AGE-SECRET-KEY-PQ-1...</code> 私钥
            </p>
          </div>
          <CopyButton text={me.provider_snippet} label="复制 YAML 片段" />
        </div>
        <pre className="overflow-x-auto rounded-lg border border-slate-800 bg-slate-950 p-4 text-xs leading-relaxed text-slate-200">
          {me.provider_snippet}
        </pre>
      </div>

      {/* Traffic trend & available nodes */}
      <div className="grid gap-4 lg:grid-cols-3">
        <div className="lg:col-span-2">
          <TrafficChart points={me.traffic_daily} title="近 30 天个人流量趋势（UTC）" />
        </div>

        <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-5">
          <div className="mb-3 flex items-center gap-2">
            <Server className="h-4 w-4 text-cyan-400" />
            <h3 className="text-sm font-semibold text-slate-200">已启用节点清单（{me.enabled_nodes.length}）</h3>
          </div>
          {me.enabled_nodes.length === 0 ? (
            <p className="text-xs text-slate-500">管理员尚未配置可用节点</p>
          ) : (
            <ul className="space-y-2">
              {me.enabled_nodes.map((n) => (
                <li
                  key={n.id}
                  className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950/70 px-3 py-2 text-xs"
                >
                  <span className="font-medium text-slate-200">{n.name}</span>
                  <div className="flex items-center gap-2">
                    <span className="rounded bg-slate-800 px-1.5 py-0.5 uppercase text-[10px] text-cyan-300">
                      {n.protocol}
                    </span>
                    <span className="text-slate-500">{n.server_name}</span>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </div>
      </div>
    </div>
  )
}
