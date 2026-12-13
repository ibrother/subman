import { useState } from 'react'
import { Check, Copy } from 'lucide-react'

interface Props {
  text: string
  label?: string
  className?: string
}

export function CopyButton({ text, label = '复制', className = '' }: Props) {
  const [copied, setCopied] = useState(false)

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(text)
      setCopied(true)
      setTimeout(() => setCopied(false), 1800)
    } catch {
      // ignore clipboard errors in restricted contexts
    }
  }

  return (
    <button
      type="button"
      onClick={handleCopy}
      className={`btn-secondary inline-flex items-center gap-1.5 px-3 py-1.5 text-xs ${className}`}
    >
      {copied ? (
        <Check className="h-3.5 w-3.5" style={{ color: 'var(--ok)' }} />
      ) : (
        <Copy className="h-3.5 w-3.5" />
      )}
      {copied ? '已复制' : label}
    </button>
  )
}
