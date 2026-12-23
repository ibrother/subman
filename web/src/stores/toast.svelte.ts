export type ToastTone = 'ok' | 'warn' | 'err'

export interface ToastItem {
  id: number
  msg: string
  tone: ToastTone
  durationMs: number
  leaving?: boolean
}

class ToastStore {
  items = $state.raw<ToastItem[]>([])
  private nextId = 1
  private removeTimers = new Map<number, number>()

  show(msg: string, tone: ToastTone = 'ok') {
    const durationMs = tone === 'err' ? 5600 : tone === 'warn' ? 4600 : 3400
    const existing = this.items.find((t) => !t.leaving && t.msg === msg && t.tone === tone)
    if (existing) {
      return
    }
    const id = this.nextId++
    const active = this.items.filter((t) => !t.leaving)
    const evictedIds: number[] = []
    let next = this.items
    if (active.length >= 4) {
      const oldest = active[0]
      evictedIds.push(oldest.id)
      next = this.items.map((t) => (t.id === oldest.id ? { ...t, leaving: true } : t))
    }
    this.items = [...next, { id, msg, tone, durationMs }]
    for (const evId of evictedIds) {
      this.scheduleRemove(evId)
    }
  }

  dismiss(id: number) {
    let found = false
    this.items = this.items.map((t) => {
      if (t.id === id && !t.leaving) {
        found = true
        return { ...t, leaving: true }
      }
      return t
    })
    if (found) {
      this.scheduleRemove(id)
    }
  }

  private scheduleRemove(id: number) {
    if (this.removeTimers.has(id)) return
    const timer = window.setTimeout(() => {
      this.removeTimers.delete(id)
      this.items = this.items.filter((t) => t.id !== id)
    }, 180)
    this.removeTimers.set(id, timer)
  }

  cleanup() {
    for (const t of this.removeTimers.values()) {
      window.clearTimeout(t)
    }
    this.removeTimers.clear()
  }
}

export const toastStore = new ToastStore()
