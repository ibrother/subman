import { useEffect, useRef, useState } from 'react'
import { AlertTriangle, KeyRound, RefreshCw, Server, ShieldCheck } from 'lucide-react'
import { api, formatBytes, getBrowserTimezone, MeResponse } from '../api/client'
import { CodeBlock } from '../components/CodeBlock'
import { ConfirmFn } from '../components/ConfirmDialog'
import { CopyButton } from '../components/CopyButton'
import { TrafficChart } from '../components/TrafficChart'

interface Props {
  me: MeResponse
  onRefresh: () => Promise<void>
  onGoKeys: () => void
  onPreloadKeys?: () => void
  onNotice: (msg: string, tone?: 'ok' | 'warn' | 'err') => void
  onConfirm: ConfirmFn
}

export function Dashboard({ me, onRefresh, onGoKeys, onPreloadKeys, onNotice, onConfirm }: Props) {
  const [resettingUUID, setResettingUUID] = useState(false)
  const [resettingToken, setResettingToken] = useState(false)
  const computeDeadline = (m: MeResponse) => {
    if (m.uuid_reset_cooldown_remaining_sec <= 0) return 0
    return (m._fetchedAtMs ?? Date.now()) + m.uuid_reset_cooldown_remaining_sec * 1000
  }
  const cooldownDeadlineRef = useRef<number>(computeDeadline(me))
  const lastSyncedMeRef = useRef<MeResponse>(me)
  const [cooldownSec, setCooldownSec] = useState(() => {
    const dl = computeDeadline(me)
    return dl > 0 ? Math.max(0, Math.ceil((dl - Date.now()) / 1000)) : 0
  })

  // Anchor the wall-clock deadline to api.getMe()'s receipt timestamp (_fetchedAtMs)
  // so React 19 <Activity> deferred effects never shift or restart an expired cooldown.
  useEffect(() => {
    if (lastSyncedMeRef.current === me) return
    lastSyncedMeRef.current = me
    const dl = computeDeadline(me)
    cooldownDeadlineRef.current = dl
    setCooldownSec(dl > 0 ? Math.max(0, Math.ceil((dl - Date.now()) / 1000)) : 0)
  }, [me])

  const hasCooldown = cooldownSec > 0
  useEffect(() => {
    const syncRemaining = () => {
      const deadline = cooldownDeadlineRef.current
      if (deadline <= 0) {
        setCooldownSec(0)
        return 0
      }
      const next = Math.max(0, Math.ceil((deadline - Date.now()) / 1000))
      setCooldownSec(next)
      return next
    }
    if (syncRemaining() <= 0) return
    const timer = window.setInterval(() => {
      if (syncRemaining() <= 0) {
        window.clearInterval(timer)
      }
    }, 1000)
    return () => window.clearInterval(timer)
  }, [hasCooldown])

  const handleResetUUID = async () => {
    const ok = await onConfirm({
      title: '确认重置你的 Xray UUID？',
      description: '旧 UUID 将立即从服务端注销，请确认可以随时刷新客户端订阅。',
      details: [
        '通过 gRPC 立即同步至你已绑定的启用 Xray 入站',
        '旧 UUID 下的现有代理连接将立刻失效',
        'Mihomo 客户端需重新拉取加密订阅以获取新 UUID',
      ],
      confirmLabel: '确认重置 UUID',
      tone: 'danger',
    })
    if (!ok) return
    setResettingUUID(true)
    try {
      const res = await api.resetMyUUID()
      if (res.sync_warning) {
        onNotice(res.sync_warning, 'warn')
      } else {
        onNotice('UUID 已重置并实时同步到 Xray 服务端，请刷新 Mihomo 订阅', 'ok')
      }
      await onRefresh()
    } catch (e) {
      onNotice(e instanceof Error ? e.message : '重置失败', 'err')
    } finally {
      setResettingUUID(false)
    }
  }

  const handleResetSubToken = async () => {
    const ok = await onConfirm({
      title: '确认重置订阅链接 Token？',
      description: '将生成全新的 256-bit 随机订阅链接。',
      details: [
        '旧订阅链接将立即失效并返回 404',
        '需要同步更新各设备 Mihomo proxy-providers 中的 url 字段',
      ],
      confirmLabel: '确认重置链接',
      tone: 'warn',
    })
    if (!ok) return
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
  const tz = getBrowserTimezone()

  return (
    <div className="space-y-6">
      {!hasKeys && (
        <div
          className="flex flex-col gap-3 rounded-xl p-4 sm:flex-row sm:items-center sm:justify-between"
          style={{
            backgroundColor: 'var(--warn-soft)',
            border: '1px solid var(--warn-border)',
          }}
        >
          <div className="flex items-start gap-3">
            <AlertTriangle className="mt-0.5 h-5 w-5 shrink-0" style={{ color: 'var(--warn)' }} />
            <div className="text-sm">
              <p className="font-semibold" style={{ color: 'var(--warn)' }}>
                尚未绑定后量子 age 公钥，加密订阅暂未启用
              </p>
              <p className="mt-0.5 text-xs" style={{ color: 'var(--text-secondary)' }}>
                为杜绝明文泄露，订阅端点在绑定至少 1 把{' '}
                <code className="panel-subtle px-1.5 py-0.5 text-[11px]">age1pq1...</code> 公钥前将统一返回 404。
              </p>
            </div>
          </div>
          <button
            type="button"
            onMouseEnter={onPreloadKeys}
            onFocus={onPreloadKeys}
            onTouchStart={onPreloadKeys}
            onClick={onGoKeys}
            className="btn-primary inline-flex w-full shrink-0 items-center justify-center gap-1.5 px-3.5 py-2 text-xs sm:w-auto"
          >
            <KeyRound className="h-3.5 w-3.5 shrink-0" />
            前往绑定公钥
          </button>
        </div>
      )}

      {/* Traffic summary cards */}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 sm:gap-4">
        <div className="panel-card p-3.5 sm:p-4">
          <p className="text-xs font-medium" style={{ color: 'var(--text-muted)' }}>
            今日流量（{tz.offsetLabel}）
          </p>
          <p className="mt-1.5 text-lg font-bold sm:mt-2 sm:text-2xl">
            {formatBytes(t.today_uplink_bytes + t.today_downlink_bytes)}
          </p>
          <p className="mt-1 text-[11px] sm:text-xs" style={{ color: 'var(--text-muted)' }}>
            ↑ {formatBytes(t.today_uplink_bytes)} · ↓ {formatBytes(t.today_downlink_bytes)}
          </p>
        </div>
        <div className="panel-card p-3.5 sm:p-4">
          <p className="text-xs font-medium" style={{ color: 'var(--text-muted)' }}>
            本月流量
          </p>
          <p className="mt-1.5 text-lg font-bold sm:mt-2 sm:text-2xl" style={{ color: 'var(--accent-text)' }}>
            {formatBytes(t.month_uplink_bytes + t.month_downlink_bytes)}
          </p>
          <p className="mt-1 text-[11px] sm:text-xs" style={{ color: 'var(--text-muted)' }}>
            ↑ {formatBytes(t.month_uplink_bytes)} · ↓ {formatBytes(t.month_downlink_bytes)}
          </p>
        </div>
        <div className="panel-card col-span-2 p-3.5 sm:col-span-1 sm:p-4">
          <p className="text-xs font-medium" style={{ color: 'var(--text-muted)' }}>
            历史总计
          </p>
          <p className="mt-1.5 text-lg font-bold sm:mt-2 sm:text-2xl">
            {formatBytes(t.total_uplink_bytes + t.total_downlink_bytes)}
          </p>
          <p className="mt-1 text-[11px] sm:text-xs" style={{ color: 'var(--text-muted)' }}>
            已绑公钥 {me.public_keys.length} / {me.max_public_keys} · 可用节点 {me.enabled_nodes.length}
          </p>
        </div>
      </div>

      {/* Credentials & Encrypted Subscription */}
      <div className="grid gap-4 md:grid-cols-2">
        <div className="panel-card min-w-0 p-4 sm:p-5">
          <div className="flex flex-wrap items-start justify-between gap-2">
            <div className="min-w-0">
              <h3 className="text-sm font-semibold">Xray 专属 UUID</h3>
              <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                通过 gRPC 自动同步至你已绑定的启用入站，重置后旧 UUID 立刻失效
              </p>
            </div>
            <span
              className="inline-flex shrink-0 items-center gap-1 rounded-full px-2.5 py-0.5 text-xs font-medium"
              style={{ backgroundColor: 'var(--ok-soft)', border: '1px solid var(--ok-border)', color: 'var(--ok)' }}
            >
              <ShieldCheck className="h-3.5 w-3.5" />
              运行中
            </span>
          </div>

          <div className="panel-subtle mt-4 flex min-w-0 items-center justify-between gap-2 px-3 py-2">
            <code className="min-w-0 flex-1 truncate text-xs" style={{ color: 'var(--accent-text)' }}>
              {me.user.xray_uuid}
            </code>
            <CopyButton text={me.user.xray_uuid} className="shrink-0" />
          </div>

          <div className="mt-4 flex flex-wrap items-center justify-between gap-2">
            <span className="text-xs tabular-nums" style={{ color: 'var(--text-muted)' }}>
              {cooldownSec > 0
                ? `冷却中：${cooldownSec} 秒后可再次重置`
                : '怀疑泄露时可随时自助重置'}
            </span>
            <button
              type="button"
              disabled={resettingUUID || cooldownSec > 0}
              onClick={handleResetUUID}
              className="btn-danger inline-flex items-center gap-1.5 px-3 py-1.5 text-xs"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${resettingUUID ? 'animate-spin' : ''}`} />
              重置 UUID
            </button>
          </div>
        </div>

        <div className="panel-card min-w-0 p-4 sm:p-5">
          <div className="flex flex-wrap items-start justify-between gap-2">
            <div className="min-w-0">
              <h3 className="text-sm font-semibold">后量子加密节点订阅 URL</h3>
              <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                仅输出 age ASCII Armor 密文节点列表，无任何明文流量响应头
              </p>
            </div>
            <span
              className="shrink-0 rounded-full px-2.5 py-0.5 text-xs font-medium"
              style={
                hasKeys
                  ? { backgroundColor: 'var(--accent-soft)', border: '1px solid var(--accent-border)', color: 'var(--accent-text)' }
                  : { backgroundColor: 'var(--warn-soft)', border: '1px solid var(--warn-border)', color: 'var(--warn)' }
              }
            >
              {hasKeys ? `${me.public_keys.length} 台设备可解密` : '待绑定公钥'}
            </span>
          </div>

          <div className="panel-subtle mt-4 flex min-w-0 items-center justify-between gap-2 px-3 py-2">
            <code className="min-w-0 flex-1 truncate text-xs">{me.sub_url}</code>
            <CopyButton text={me.sub_url} className="shrink-0" />
          </div>

          <div className="mt-4 flex flex-wrap items-center justify-between gap-2">
            <span className="text-xs" style={{ color: 'var(--text-muted)' }}>
              {me.sub_cf_service_token_enabled
                ? '已启用 CF Access Service Token 边缘保护，下方 YAML 已自动填入请求头'
                : '由 256-bit 随机 Token 与后量子公钥保护，建议在 CF Access 配置 Service Token'}
            </span>
            <button
              type="button"
              disabled={resettingToken}
              onClick={handleResetSubToken}
              className="btn-secondary inline-flex items-center gap-1.5 px-3 py-1.5 text-xs"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${resettingToken ? 'animate-spin' : ''}`} />
              重置链接 Token
            </button>
          </div>
        </div>
      </div>

      {/* Mihomo proxy-providers snippet */}
      <div className="panel-card min-w-0 p-4 sm:p-5">
        <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
          <div className="min-w-0">
            <h3 className="text-sm font-semibold">Mihomo proxy-providers 配置片段</h3>
            <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
              复制到你的 Mihomo 配置中，并将 <code style={{ color: 'var(--accent-text)' }}>age-secret-key</code> 替换为你本机保存的{' '}
              <code style={{ color: 'var(--accent-text)' }}>AGE-SECRET-KEY-PQ-1...</code> 私钥（所有已绑定设备均可解密）
            </p>
          </div>
          <CopyButton text={me.provider_snippet} label="复制 YAML 片段" />
        </div>
        <CodeBlock
          code={me.provider_snippet}
          language="yaml"
          className="text-[11px] sm:text-xs"
        />
      </div>

      {/* Traffic trend & available nodes */}
      <div className="grid gap-4 lg:grid-cols-3">
        <div className="min-w-0 lg:col-span-2">
          <TrafficChart
            points={me.traffic_daily}
            title="近 30 天个人流量趋势"
            tzLabel={tz.displayLabel}
          />
        </div>

        <div className="panel-card min-w-0 p-4 sm:p-5">
          <div className="mb-3 flex items-center gap-2">
            <Server className="h-4 w-4" style={{ color: 'var(--accent-text)' }} />
            <h3 className="text-sm font-semibold">已启用节点清单（{me.enabled_nodes.length}）</h3>
          </div>
          {me.enabled_nodes.length === 0 ? (
            <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
              暂无可用节点（管理员尚未配置模板，或尚未为你绑定对应 Inbound）
            </p>
          ) : (
            <ul className="space-y-2">
              {me.enabled_nodes.map((n) => (
                <li
                  key={n.id}
                  className="panel-subtle flex items-center justify-between px-3 py-2 text-xs"
                >
                  <span className="font-medium">{n.name}</span>
                  {n.protocol && (
                    <span
                      className="rounded px-1.5 py-0.5 text-[10px] font-semibold uppercase"
                      style={{ backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }}
                    >
                      {n.protocol}
                    </span>
                  )}
                </li>
              ))}
            </ul>
          )}
        </div>
      </div>
    </div>
  )
}
