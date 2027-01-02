<script lang="ts">
  import AlertTriangle from '@lucide/svelte/icons/alert-triangle'
  import KeyRound from '@lucide/svelte/icons/key-round'
  import RefreshCw from '@lucide/svelte/icons/refresh-cw'
  import Server from '@lucide/svelte/icons/server'
  import ShieldCheck from '@lucide/svelte/icons/shield-check'
  import {
    api,
    formatBytes,
    formatDateYMD,
    getBrowserTimezone,
    type MeResponse,
  } from '../api/client'
  import CodeBlock from '../components/CodeBlock.svelte'
  import CopyButton from '../components/CopyButton.svelte'
  import TrafficChart from '../components/TrafficChart.svelte'
  import { confirmStore } from '../stores/confirm.svelte'
  import { routerStore } from '../stores/router.svelte'
  import { sessionStore } from '../stores/session.svelte'
  import { toastStore } from '../stores/toast.svelte'

  interface Props {
    me: MeResponse
    onPreloadKeys?: () => void
  }

  let { me, onPreloadKeys }: Props = $props()

  let resettingUUID = $state(false)
  let resettingToken = $state(false)

  // Anchor wall-clock deadline to api.getMe()'s receipt timestamp (_fetchedAtMs)
  // so tab unmounts/remounts never shift or restart an expired cooldown.
  const cooldownDeadline = $derived(
    me.uuid_reset_cooldown_remaining_sec > 0
      ? (me._fetchedAtMs ?? Date.now()) + me.uuid_reset_cooldown_remaining_sec * 1000
      : 0,
  )
  let nowMs = $state(Date.now())
  const cooldownSec = $derived(
    cooldownDeadline > 0 ? Math.max(0, Math.ceil((cooldownDeadline - nowMs) / 1000)) : 0,
  )

  $effect(() => {
    const deadline = cooldownDeadline
    if (deadline <= 0) return
    const now = Date.now()
    nowMs = now
    if (deadline <= now) return
    const timer = window.setInterval(() => {
      const tick = Date.now()
      nowMs = tick
      if (deadline <= tick) {
        window.clearInterval(timer)
      }
    }, 1000)
    return () => window.clearInterval(timer)
  })

  async function handleResetUUID() {
    const ok = await confirmStore.ask({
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
    resettingUUID = true
    try {
      const res = await api.resetMyUUID()
      sessionStore.patchMe((m) => {
        m.user.xray_uuid = res.xray_uuid
        m.user.uuid_reset_at = res.uuid_reset_at
        if (typeof res.uuid_reset_cooldown_remaining_sec === 'number') {
          m.uuid_reset_cooldown_remaining_sec = res.uuid_reset_cooldown_remaining_sec
          m._fetchedAtMs = Date.now()
        }
      })
      if (res.sync_warning) {
        toastStore.show(res.sync_warning, 'warn')
      } else {
        toastStore.show('UUID 已重置并实时同步到 Xray 服务端，请刷新 Mihomo 订阅', 'ok')
      }
    } catch (e) {
      sessionStore.handleMutationError(e, '重置失败')
    } finally {
      resettingUUID = false
    }
  }

  async function handleResetSubToken() {
    const ok = await confirmStore.ask({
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
    resettingToken = true
    try {
      const res = await api.resetMySubToken()
      sessionStore.patchMe((m) => {
        m.sub_url = res.sub_url
        m.provider_snippet = res.provider_snippet
      })
      toastStore.show('订阅链接已重置，旧链接已失效', 'ok')
    } catch (e) {
      sessionStore.handleMutationError(e, '重置失败')
    } finally {
      resettingToken = false
    }
  }

  const hasKeys = $derived(me.public_keys.length > 0)
  const t = $derived(me.traffic_totals)
  const avail = $derived(me.available_traffic ?? null)
  const tz = getBrowserTimezone()
</script>

<div class="space-y-6">
  {#if !hasKeys}
    <div
      class="flex flex-col gap-3 rounded-xl p-4 sm:flex-row sm:items-center sm:justify-between"
      style="background-color: var(--warn-soft); border: 1px solid var(--warn-border)"
    >
      <div class="flex items-start gap-3 text-sm">
        <span class="inline-flex h-[1lh] shrink-0 items-center" aria-hidden="true">
          <AlertTriangle class="h-5 w-5" style="color: var(--warn)" />
        </span>
        <div class="min-w-0">
          <p class="font-semibold" style="color: var(--warn)">
            尚未绑定后量子 age 公钥，加密订阅暂未启用
          </p>
          <p class="mt-0.5 text-xs" style="color: var(--text-secondary)">
            为杜绝明文泄露，订阅端点在绑定至少 1 把
            <code class="panel-subtle px-1.5 py-0.5 text-[11px]">age1pq1...</code>
            公钥前将统一返回 404。
          </p>
        </div>
      </div>
      <button
        type="button"
        onmouseenter={onPreloadKeys}
        onfocus={onPreloadKeys}
        ontouchstart={onPreloadKeys}
        onclick={() => void routerStore.navigate('keys')}
        class="btn-primary inline-flex w-full shrink-0 items-center justify-center gap-1.5 px-3.5 py-2 text-xs sm:w-auto"
      >
        <KeyRound class="h-3.5 w-3.5 shrink-0" />
        前往绑定公钥
      </button>
    </div>
  {/if}

  <!-- Traffic summary cards -->
  <div class="grid grid-cols-2 gap-3 tabular-nums {avail ? 'lg:grid-cols-4' : 'sm:grid-cols-3'} sm:gap-4">
    <div class="panel-card p-3.5 sm:p-4">
      <p class="text-xs font-medium" style="color: var(--text-muted)">
        今日流量（{tz.offsetLabel}）
      </p>
      <p class="mt-1.5 text-lg font-bold tracking-tight sm:mt-2 sm:text-2xl">
        {formatBytes(t.today_uplink_bytes + t.today_downlink_bytes)}
      </p>
      <p class="mt-1 text-[11px] sm:text-xs" style="color: var(--text-muted)">
        ↑ {formatBytes(t.today_uplink_bytes)} · ↓ {formatBytes(t.today_downlink_bytes)}
      </p>
    </div>
    <div class="panel-card p-3.5 sm:p-4">
      <p class="text-xs font-medium" style="color: var(--text-muted)">本月已用</p>
      <p class="mt-1.5 text-lg font-bold tracking-tight sm:mt-2 sm:text-2xl" style="color: var(--accent-text)">
        {formatBytes(t.month_uplink_bytes + t.month_downlink_bytes)}
      </p>
      <p class="mt-1 text-[11px] sm:text-xs" style="color: var(--text-muted)">
        ↑ {formatBytes(t.month_uplink_bytes)} · ↓ {formatBytes(t.month_downlink_bytes)}
      </p>
    </div>
    {#if avail}
      <div class="panel-card p-3.5 sm:p-4">
        <p class="text-xs font-medium" style="color: var(--text-muted)">剩余可用</p>
        <p
          class="mt-1.5 text-lg font-bold tracking-tight sm:mt-2 sm:text-2xl"
          style="color: {avail.remaining_bytes <= 0 ? 'var(--danger)' : 'var(--ok)'}"
        >
          {formatBytes(avail.remaining_bytes)}
        </p>
        <p class="mt-1 text-[11px] sm:text-xs" style="color: var(--text-muted)">
          下次重置：{formatDateYMD(avail.next_reset_at)}
        </p>
      </div>
    {/if}
    <div class="panel-card {avail ? '' : 'col-span-2 sm:col-span-1'} p-3.5 sm:p-4">
      <p class="text-xs font-medium" style="color: var(--text-muted)">历史总计</p>
      <p class="mt-1.5 text-lg font-bold tracking-tight sm:mt-2 sm:text-2xl">
        {formatBytes(t.total_uplink_bytes + t.total_downlink_bytes)}
      </p>
      <p class="mt-1 text-[11px] sm:text-xs" style="color: var(--text-muted)">
        已绑公钥 {me.public_keys.length} / {me.max_public_keys} · 可用节点 {me.enabled_nodes.length}
      </p>
    </div>
  </div>

  <!-- Credentials & Encrypted Subscription -->
  <div class="grid gap-4 md:grid-cols-2">
    <div class="panel-card min-w-0 p-4 sm:p-5">
      <div class="flex items-center justify-between gap-2">
        <h3 class="min-w-0 text-sm font-semibold">Xray 专属 UUID</h3>
        <span
          class="inline-flex shrink-0 items-center gap-1 rounded-full px-2.5 py-1 text-xs font-medium leading-[1.15]"
          style="background-color: var(--ok-soft); border: 1px solid var(--ok-border); color: var(--ok)"
        >
          <ShieldCheck class="h-3.5 w-3.5 shrink-0" />
          运行中
        </span>
      </div>
      <p class="mt-1 text-xs leading-relaxed" style="color: var(--text-muted)">
        通过 gRPC 自动同步至你已绑定的启用入站，重置后旧 UUID 立刻失效
      </p>

      <div class="panel-subtle mt-4 flex min-w-0 items-center justify-between gap-2 px-3 py-2">
        <code class="min-w-0 flex-1 truncate text-xs" style="color: var(--accent-text)">
          {me.user.xray_uuid}
        </code>
        <CopyButton text={me.user.xray_uuid} class="shrink-0" />
      </div>

      <div class="mt-4 flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
        <span class="min-w-0 flex-1 text-xs leading-relaxed tabular-nums" style="color: var(--text-muted)">
          {cooldownSec > 0 ? `冷却中：${cooldownSec} 秒后可再次重置` : '怀疑泄露时可随时自助重置'}
        </span>
        <button
          type="button"
          disabled={resettingUUID || cooldownSec > 0}
          onclick={() => void handleResetUUID()}
          class="btn-danger inline-flex shrink-0 items-center gap-1.5 self-start px-3 py-1.5 text-xs sm:self-auto"
        >
          <RefreshCw class="h-3.5 w-3.5 {resettingUUID ? 'motion-safe:animate-spin' : ''}" />
          重置 UUID
        </button>
      </div>
    </div>

    <div class="panel-card min-w-0 p-4 sm:p-5">
      <div class="flex items-center justify-between gap-2">
        <h3 class="min-w-0 text-sm font-semibold">后量子加密节点订阅 URL</h3>
        <span
          class="inline-flex shrink-0 items-center rounded-full px-2.5 py-1 text-xs font-medium leading-[1.15] tabular-nums"
          style={hasKeys
            ? 'background-color: var(--accent-soft); border: 1px solid var(--accent-border); color: var(--accent-text)'
            : 'background-color: var(--warn-soft); border: 1px solid var(--warn-border); color: var(--warn)'}
        >
          {hasKeys ? `${me.public_keys.length} 台设备可解密` : '待绑定公钥'}
        </span>
      </div>
      <p class="mt-1 text-xs leading-relaxed" style="color: var(--text-muted)">
        仅输出 age ASCII Armor 密文节点列表，无任何明文流量响应头
      </p>

      <div class="panel-subtle mt-4 flex min-w-0 items-center justify-between gap-2 px-3 py-2">
        <code class="min-w-0 flex-1 truncate text-xs">{me.sub_url}</code>
        <CopyButton text={me.sub_url} class="shrink-0" />
      </div>

      <div class="mt-4 flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
        <span class="min-w-0 flex-1 text-xs leading-relaxed" style="color: var(--text-muted)">
          {me.sub_cf_service_token_enabled
            ? '已启用 CF Access Service Token 边缘保护，下方 YAML 已自动填入请求头'
            : '由 256-bit 随机 Token 与后量子公钥保护，建议在 CF Access 配置 Service Token'}
        </span>
        <button
          type="button"
          disabled={resettingToken}
          onclick={() => void handleResetSubToken()}
          class="btn-secondary inline-flex shrink-0 items-center gap-1.5 self-start px-3 py-1.5 text-xs sm:self-auto"
        >
          <RefreshCw class="h-3.5 w-3.5 {resettingToken ? 'motion-safe:animate-spin' : ''}" />
          重置链接 Token
        </button>
      </div>
    </div>
  </div>

  <!-- Mihomo proxy-providers snippet -->
  <div class="panel-card min-w-0 p-4 sm:p-5">
    <div class="mb-3 flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
      <div class="min-w-0 flex-1">
        <h3 class="text-sm font-semibold">Mihomo proxy-providers 配置片段</h3>
        <p class="mt-0.5 text-xs leading-relaxed" style="color: var(--text-muted)">
          复制到你的 Mihomo 配置中，并将
          <code style="color: var(--accent-text)">age-secret-key</code>
          替换为你本机保存的
          <code class="wrap-anywhere" style="color: var(--accent-text)">AGE-SECRET-KEY-PQ-1...</code>
          私钥（所有已绑定设备均可解密）
        </p>
      </div>
      <CopyButton text={me.provider_snippet} label="复制 YAML 片段" class="shrink-0 self-start sm:self-auto" />
    </div>
    <CodeBlock code={me.provider_snippet} language="yaml" class="text-[11px] sm:text-xs" />
  </div>

  <!-- Traffic trend & available nodes -->
  <div class="grid gap-4 lg:grid-cols-3">
    <div class="min-w-0 lg:col-span-2">
      <TrafficChart
        points={me.traffic_daily}
        title="近 30 天个人流量趋势"
        tzLabel={tz.displayLabel}
        bind:windowDays={sessionStore.dashboardChartDays}
      />
    </div>

    <div class="panel-card min-w-0 p-4 sm:p-5">
      <div class="mb-3 flex items-center gap-2">
        <Server class="h-4 w-4" style="color: var(--accent-text)" />
        <h3 class="text-sm font-semibold">已启用节点清单（{me.enabled_nodes.length}）</h3>
      </div>
      {#if me.enabled_nodes.length === 0}
        <p class="text-xs" style="color: var(--text-muted)">
          暂无可用节点（管理员尚未配置模板，或尚未为你绑定对应 Inbound）
        </p>
      {:else}
        <ul class="space-y-2">
          {#each me.enabled_nodes as n (n.id)}
            <li class="panel-subtle flex items-center justify-between gap-2 px-3 py-2 text-xs">
              <span class="min-w-0 truncate font-medium">{n.name}</span>
              {#if n.protocol}
                <span
                  class="inline-flex shrink-0 items-center rounded px-1.5 py-1 text-[10px] font-semibold uppercase leading-[1.15] tracking-wide"
                  style="background-color: var(--accent-soft); color: var(--accent-text)"
                >
                  {n.protocol}
                </span>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
    </div>
  </div>
</div>
