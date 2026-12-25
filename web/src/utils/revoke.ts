import type { AdminNode, ServerInbound } from '../api/admin'

export const REVOKE_DELAY_PRESETS = [
  { label: '15 分钟', minutes: 15 },
  { label: '30 分钟', minutes: 30 },
  { label: '1 小时', minutes: 60 },
  { label: '6 小时', minutes: 360 },
  { label: '24 小时', minutes: 1440 },
] as const

export const MIN_REVOKE_DELAY_MINUTES = 1
export const MAX_REVOKE_DELAY_MINUTES = 7 * 24 * 60 // 10080 minutes (7 days)

export function formatDelayMinutes(mins: number): string {
  if (mins >= 1440 && mins % 1440 === 0) {
    return `${mins / 1440} 天`
  }
  if (mins >= 60 && mins % 60 === 0) {
    return `${mins / 60} 小时`
  }
  if (mins > 60) {
    const h = Math.floor(mins / 60)
    const m = mins % 60
    return `${h} 小时 ${m} 分钟`
  }
  return `${mins} 分钟`
}

export function formatRemainingTime(expiresAtIso: string, nowMs = Date.now()): string {
  const ts = Date.parse(expiresAtIso)
  if (Number.isNaN(ts)) return '—'
  const diffSec = Math.floor((ts - nowMs) / 1000)
  if (diffSec <= 0) return '即将断开'
  if (diffSec < 60) return '< 1 分钟'
  const mins = Math.ceil(diffSec / 60)
  if (mins < 60) return `${mins} 分钟`
  const hours = Math.floor(mins / 60)
  const remMins = mins % 60
  if (hours >= 24) {
    const days = Math.floor(hours / 24)
    const remHours = hours % 24
    return remHours > 0 ? `${days} 天 ${remHours} 小时` : `${days} 天`
  }
  return remMins > 0 ? `${hours} 小时 ${remMins} 分` : `${hours} 小时`
}

export function isNodeUsable(
  node: AdminNode | undefined,
  inboundById: Map<number, ServerInbound>,
): boolean {
  if (!node || !node.enabled || !node.inbound_ids || node.inbound_ids.length === 0) {
    return false
  }
  return node.inbound_ids.every((id) => {
    const ib = inboundById.get(id)
    return Boolean(ib && ib.server_enabled && ib.enabled)
  })
}

export function computeActiveInboundSetForNodes(
  nodeIds: Iterable<number>,
  nodeById: Map<number, AdminNode>,
  inboundById: Map<number, ServerInbound>,
): Set<number> {
  const active = new Set<number>()
  for (const nid of nodeIds) {
    const node = nodeById.get(nid)
    if (!isNodeUsable(node, inboundById) || !node) continue
    for (const ibId of node.inbound_ids) {
      active.add(ibId)
    }
  }
  return active
}
