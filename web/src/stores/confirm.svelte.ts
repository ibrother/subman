export type ConfirmTone = 'danger' | 'warn' | 'accent'

export interface ConfirmOptions {
  title: string
  description?: string
  details?: string[]
  confirmLabel?: string
  cancelLabel?: string
  tone?: ConfirmTone
}

class ConfirmStore {
  options = $state.raw<ConfirmOptions | null>(null)
  leaving = $state(false)
  private resolver: ((confirmed: boolean) => void) | null = null
  private exitTimer: number | null = null

  ask = (options: ConfirmOptions): Promise<boolean> => {
    if (this.exitTimer !== null) {
      window.clearTimeout(this.exitTimer)
      this.exitTimer = null
    }
    if (this.resolver) {
      this.resolver(false)
      this.resolver = null
    }
    return new Promise<boolean>((resolve) => {
      this.resolver = resolve
      this.options = options
      this.leaving = false
    })
  }

  resolve = (confirmed: boolean) => {
    const fn = this.resolver
    this.resolver = null
    if (fn) {
      fn(confirmed)
    }
    if (!this.options || this.leaving) return
    this.leaving = true
    if (this.exitTimer !== null) {
      window.clearTimeout(this.exitTimer)
    }
    this.exitTimer = window.setTimeout(() => {
      this.exitTimer = null
      this.options = null
      this.leaving = false
    }, 155)
  }

  forceClose = () => {
    const fn = this.resolver
    this.resolver = null
    if (fn) {
      fn(false)
    }
    if (this.exitTimer !== null) {
      window.clearTimeout(this.exitTimer)
      this.exitTimer = null
    }
    this.options = null
    this.leaving = false
  }

  cleanup() {
    if (this.exitTimer !== null) {
      window.clearTimeout(this.exitTimer)
      this.exitTimer = null
    }
    if (this.resolver) {
      this.resolver(false)
      this.resolver = null
    }
  }
}

export const confirmStore = new ConfirmStore()
