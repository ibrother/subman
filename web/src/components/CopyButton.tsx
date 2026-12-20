import { useEffect, useRef, useState } from 'react'
import { AlertTriangle, Check, Copy } from 'lucide-react'

interface Props {
  text: string
  label?: string
  className?: string
}

export function CopyButton({ text, label = '复制', className = '' }: Props) {
  const [status, setStatus] = useState<'idle' | 'copied' | 'failed'>('idle')
  const timerRef = useRef<number | null>(null)

  useEffect(() => {
    return () => {
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current)
      }
    }
  }, [])

  const scheduleReset = (delayMs: number) => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current)
    }
    timerRef.current = window.setTimeout(() => {
      timerRef.current = null
      setStatus('idle')
    }, delayMs)
  }

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(text)
      setStatus('copied')
      scheduleReset(1800)
    } catch {
      setStatus('failed')
      scheduleReset(2200)
    }
  }

  return (
    <button
      type="button"
      onClick={handleCopy}
      className={`btn-secondary inline-flex items-center gap-1.5 px-3 py-1.5 text-xs ${className}`}
      style={status === 'failed' ? { color: 'var(--danger)', borderColor: 'var(--danger-border)' } : undefined}
    >
      {status === 'copied' ? (
        <Check className="h-3.5 w-3.5" style={{ color: 'var(--ok)' }} />
      ) : status === 'failed' ? (
        <AlertTriangle className="h-3.5 w-3.5" style={{ color: 'var(--danger)' }} />
      ) : (
        <Copy className="h-3.5 w-3.5" />
      )}
      {status === 'copied' ? '已复制' : status === 'failed' ? '复制失败' : label}
    </button>
  )
}
