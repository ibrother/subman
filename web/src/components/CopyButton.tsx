import { useEffect, useState } from 'react'
import { AlertTriangle, Check, Copy } from 'lucide-react'

interface Props {
  text: string
  label?: string
  className?: string
  onCopied?: () => void
}

export function CopyButton({ text, label = '复制', className = '', onCopied }: Props) {
  const [status, setStatus] = useState<'idle' | 'copied' | 'failed'>('idle')
  const [copySeq, setCopySeq] = useState(0)

  // Reset status if React 19 <Activity> hides or unmounts the button mid-confirmation.
  useEffect(() => {
    return () => {
      setStatus('idle')
    }
  }, [])

  // Extend the reset timer cleanly on repeated clicks without clearing status.
  useEffect(() => {
    if (status === 'idle') return
    const delayMs = status === 'copied' ? 1800 : 2200
    const timer = window.setTimeout(() => {
      setStatus('idle')
    }, delayMs)
    return () => {
      window.clearTimeout(timer)
    }
  }, [status, copySeq])

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(text)
      setStatus('copied')
      setCopySeq((n) => n + 1)
      onCopied?.()
    } catch {
      setStatus('failed')
      setCopySeq((n) => n + 1)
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
