<script lang="ts">
  import { adminApi, type ServerInfo } from '../api/admin'
  import { formatBytes, formatDateYMD } from '../api/client'
  import { adminStore } from '../stores/admin.svelte'
  import { sessionStore } from '../stores/session.svelte'
  import { toastStore } from '../stores/toast.svelte'

  interface Props {
    server: ServerInfo
    mode: 'quota' | 'calibrate'
    onClose: () => void
  }

  let { server, mode, onClose }: Props = $props()

  const DECIMAL_GB = 1_000_000_000
  const MAX_QUOTA_GB = 1_000_000
  const QUOTA_TIMEZONE_OPTIONS = [
    { value: 'UTC', label: 'UTC（默认）' },
    { value: 'Asia/Shanghai', label: 'Asia/Shanghai (UTC+8)' },
    { value: 'America/Los_Angeles', label: 'America/Los_Angeles (美西 PST/PDT)' },
    { value: 'America/New_York', label: 'America/New_York (美东 EST/EDT)' },
    { value: 'Asia/Tokyo', label: 'Asia/Tokyo (UTC+9)' },
    { value: 'Europe/London', label: 'Europe/London (UTC+0/+1)' },
  ] as const

  function bytesToGBInput(bytes: number, allowZero = false): string {
    if (!bytes || bytes <= 0) return allowZero ? '0' : ''
    const gb = bytes / DECIMAL_GB
    return Number(gb.toFixed(6)).toString()
  }

  // Component is mounted conditionally (and keyed by server.id + mode), so initial snapshot is intentional.
  const initQuota = () => ({
    monthlyQuotaGB: bytesToGBInput(server.monthly_quota_bytes),
    trafficMultiplier: server.traffic_multiplier === 1 ? 1 : 2,
    resetCycleType: (server.reset_cycle_type === 'rolling_30d' ? 'rolling_30d' : 'monthly_day') as
      | 'monthly_day'
      | 'rolling_30d',
    resetDay: server.reset_day >= 1 && server.reset_day <= 31 ? server.reset_day : 1,
    resetAnchorDate:
      server.reset_anchor_date || formatDateYMD(server.created_at, server.reset_timezone || 'UTC'),
    resetTimezone: server.reset_timezone || 'UTC',
  })

  const initCalibrate = () => ({
    mode: 'remaining' as 'remaining' | 'used',
    valueGB: bytesToGBInput(
      Math.min(
        server.quota_status?.raw_remaining_bytes ?? server.monthly_quota_bytes,
        server.monthly_quota_bytes,
      ),
      true,
    ),
  })

  let quotaForm = $state(initQuota())
  let savingQuota = $state(false)

  let calibrateForm = $state(initCalibrate())
  let savingCalibrate = $state(false)

  async function handleSaveQuota(e: SubmitEvent) {
    e.preventDefault()
    if (savingQuota) return
    const rawStr = String(quotaForm.monthlyQuotaGB ?? '').trim()
    const gb = rawStr === '' ? 0 : Number(rawStr)
    if (!Number.isFinite(gb) || gb < 0 || gb > MAX_QUOTA_GB) {
      toastStore.show(`请输入有效的月度流量配额（0 ~ ${MAX_QUOTA_GB} GB，0 或留空表示不限）`, 'err')
      return
    }
    const day = Number(quotaForm.resetDay)
    if (quotaForm.resetCycleType === 'monthly_day' && (!Number.isInteger(day) || day < 1 || day > 31)) {
      toastStore.show('账单重置日必须是 1 到 31 之间的整数', 'err')
      return
    }
    if (
      quotaForm.resetCycleType === 'rolling_30d' &&
      !/^\d{4}-\d{2}-\d{2}$/.test(quotaForm.resetAnchorDate.trim())
    ) {
      toastStore.show('固定 30 天周期请填写有效的起始参考日期（YYYY-MM-DD）', 'err')
      return
    }
    savingQuota = true
    try {
      const updated = await adminApi.updateServerQuota(server.id, {
        monthly_quota_bytes: Math.round(gb * DECIMAL_GB),
        traffic_multiplier: quotaForm.trafficMultiplier,
        reset_cycle_type: quotaForm.resetCycleType,
        reset_day: quotaForm.resetCycleType === 'monthly_day' ? day : 1,
        reset_anchor_date:
          quotaForm.resetCycleType === 'rolling_30d' ? quotaForm.resetAnchorDate.trim() : '',
        reset_timezone: quotaForm.resetTimezone,
      })
      adminStore.upsertServer(updated)
      sessionStore.scheduleMeRefresh(false)
      onClose()
      toastStore.show(
        updated.monthly_quota_bytes > 0
          ? `已保存「${server.name}」的月度流量配额（${formatBytes(updated.monthly_quota_bytes)}）`
          : `已清除「${server.name}」的月度流量配额限制`,
        'ok',
      )
    } catch (err) {
      sessionStore.handleMutationError(err, '保存流量配额失败', { checkForbidden: true })
    } finally {
      savingQuota = false
    }
  }

  async function handleSaveCalibration(e: SubmitEvent) {
    e.preventDefault()
    if (savingCalibrate) return
    const rawStr = String(calibrateForm.valueGB ?? '').trim()
    if (rawStr === '') {
      toastStore.show('请输入有效的校准流量（GB，非负数）', 'err')
      return
    }
    const gb = Number(rawStr)
    if (!Number.isFinite(gb) || gb < 0 || gb > MAX_QUOTA_GB) {
      toastStore.show(`请输入有效的校准流量（0 ~ ${MAX_QUOTA_GB} GB）`, 'err')
      return
    }
    const valueBytes = Math.round(gb * DECIMAL_GB)
    if (calibrateForm.mode === 'remaining' && valueBytes > server.monthly_quota_bytes) {
      toastStore.show(
        `剩余流量不能大于月度总配额（${formatBytes(server.monthly_quota_bytes)}）`,
        'err',
      )
      return
    }
    savingCalibrate = true
    try {
      const updated = await adminApi.calibrateServerQuota(server.id, {
        mode: calibrateForm.mode,
        value_bytes: valueBytes,
      })
      adminStore.upsertServer(updated)
      sessionStore.scheduleMeRefresh(false)
      onClose()
      toastStore.show(
        `已完成「${server.name}」本周期流量校准，当前 DMIT 剩余 ${formatBytes(updated.quota_status?.raw_remaining_bytes ?? 0)}`,
        'ok',
      )
    } catch (err) {
      sessionStore.handleMutationError(err, '校准流量失败', { checkForbidden: true })
    } finally {
      savingCalibrate = false
    }
  }
</script>

{#if mode === 'quota'}
  <form
    onsubmit={(e) => void handleSaveQuota(e)}
    class="space-y-3 border-b p-3.5 text-xs"
    style="border-color: var(--border); background-color: var(--surface)"
  >
    <div class="flex flex-wrap items-center justify-between gap-2">
      <span class="font-semibold">配置「{server.name}」月度套餐流量与重置周期（原始 VPS 视角）</span>
      <span class="text-[11px]" style="color: var(--text-muted)">
        十进制 GB（1000 GB = 1 TB），填 0 或留空表示不设配额
      </span>
    </div>
    <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
      <div>
        <label for={`quota-gb-${server.id}`} class="mb-1 block text-[11px]" style="color: var(--text-muted)">
          月度总配额（GB）
        </label>
        <input
          id={`quota-gb-${server.id}`}
          type="text"
          inputmode="decimal"
          bind:value={quotaForm.monthlyQuotaGB}
          placeholder="如 1000（0=不限）"
          autocomplete="off"
          class="panel-input w-full px-2.5 py-1.5 text-base sm:text-xs"
        />
      </div>
      <div>
        <label for={`quota-mult-${server.id}`} class="mb-1 block text-[11px]" style="color: var(--text-muted)">
          VPS 计费方式
        </label>
        <select
          id={`quota-mult-${server.id}`}
          bind:value={quotaForm.trafficMultiplier}
          class="panel-input w-full py-1.5 pl-2.5 pr-7 text-base sm:text-xs"
        >
          <option value={2}>双向计费（默认，用户可用 ÷2）</option>
          <option value={1}>单向计费（用户可用 ÷1）</option>
        </select>
      </div>
      <div>
        <label for={`quota-cycle-${server.id}`} class="mb-1 block text-[11px]" style="color: var(--text-muted)">
          重置周期类型
        </label>
        <select
          id={`quota-cycle-${server.id}`}
          bind:value={quotaForm.resetCycleType}
          class="panel-input w-full py-1.5 pl-2.5 pr-7 text-base sm:text-xs"
        >
          <option value="monthly_day">按月账单日（DMIT，月末自动截断）</option>
          <option value="rolling_30d">固定 30 天滚动</option>
        </select>
      </div>
      {#if quotaForm.resetCycleType === 'monthly_day'}
        <div>
          <label for={`quota-day-${server.id}`} class="mb-1 block text-[11px]" style="color: var(--text-muted)">
            每月重置日（1-31）
          </label>
          <input
            id={`quota-day-${server.id}`}
            type="number"
            min="1"
            max="31"
            bind:value={quotaForm.resetDay}
            class="panel-input w-full px-2.5 py-1.5 text-base sm:text-xs"
          />
        </div>
      {:else}
        <div>
          <label for={`quota-anchor-${server.id}`} class="mb-1 block text-[11px]" style="color: var(--text-muted)">
            起始参考日期
          </label>
          <input
            id={`quota-anchor-${server.id}`}
            type="date"
            bind:value={quotaForm.resetAnchorDate}
            class="panel-input w-full px-2.5 py-1.5 text-base sm:text-xs"
          />
        </div>
      {/if}
    </div>
    <div class="flex flex-wrap items-end justify-between gap-3">
      <div class="w-full sm:w-64">
        <label for={`quota-tz-${server.id}`} class="mb-1 block text-[11px]" style="color: var(--text-muted)">
          周期基准时区（00:00 重置）
        </label>
        <select
          id={`quota-tz-${server.id}`}
          bind:value={quotaForm.resetTimezone}
          class="panel-input w-full py-1.5 pl-2.5 pr-7 text-base sm:text-xs"
        >
          {#each QUOTA_TIMEZONE_OPTIONS as opt (opt.value)}
            <option value={opt.value}>{opt.label}</option>
          {/each}
          {#if !QUOTA_TIMEZONE_OPTIONS.some((opt) => opt.value === quotaForm.resetTimezone)}
            <option value={quotaForm.resetTimezone}>{quotaForm.resetTimezone}</option>
          {/if}
        </select>
      </div>
      <div class="flex items-center gap-2">
        <button type="submit" disabled={savingQuota} class="btn-primary px-3 py-1.5 text-xs">
          {savingQuota ? '保存中…' : '保存配额'}
        </button>
        <button type="button" onclick={onClose} class="btn-secondary px-3 py-1.5 text-xs">
          取消
        </button>
      </div>
    </div>
  </form>
{:else if server.monthly_quota_bytes > 0}
  <form
    onsubmit={(e) => void handleSaveCalibration(e)}
    class="space-y-3 border-b p-3.5 text-xs"
    style="border-color: var(--border); background-color: var(--surface)"
  >
    <div class="flex flex-wrap items-center justify-between gap-2">
      <span class="font-semibold">校准「{server.name}」本周期流量（DMIT 后台原始数值）</span>
      <span class="text-[11px]" style="color: var(--text-muted)">
        月度总额 {formatBytes(server.monthly_quota_bytes)} · 自动对齐并跨周期清零
      </span>
    </div>
    <div class="flex flex-wrap items-end gap-3">
      <div>
        <label for={`cal-mode-${server.id}`} class="mb-1 block text-[11px]" style="color: var(--text-muted)">
          录入口径
        </label>
        <select
          id={`cal-mode-${server.id}`}
          bind:value={calibrateForm.mode}
          onchange={() => {
            const qs = server.quota_status
            if (!qs) return
            calibrateForm.valueGB = bytesToGBInput(
              calibrateForm.mode === 'remaining'
                ? Math.min(qs.raw_remaining_bytes, server.monthly_quota_bytes)
                : qs.raw_used_bytes,
              true,
            )
          }}
          class="panel-input py-1.5 pl-2.5 pr-7 text-base sm:text-xs"
        >
          <option value="remaining">DMIT 当前剩余流量</option>
          <option value="used">DMIT 当前已用流量</option>
        </select>
      </div>
      <div class="min-w-[160px] flex-1 sm:max-w-xs">
        <label for={`cal-val-${server.id}`} class="mb-1 block text-[11px]" style="color: var(--text-muted)">
          数值（GB，十进制）
        </label>
        <input
          id={`cal-val-${server.id}`}
          type="text"
          inputmode="decimal"
          required
          bind:value={calibrateForm.valueGB}
          placeholder="如 620.5"
          autocomplete="off"
          class="panel-input w-full px-2.5 py-1.5 text-base sm:text-xs"
        />
      </div>
      <div class="flex items-center gap-2">
        <button type="submit" disabled={savingCalibrate} class="btn-primary px-3 py-1.5 text-xs">
          {savingCalibrate ? '校准中…' : '应用校准'}
        </button>
        <button type="button" onclick={onClose} class="btn-secondary px-3 py-1.5 text-xs">
          取消
        </button>
      </div>
    </div>
  </form>
{/if}
