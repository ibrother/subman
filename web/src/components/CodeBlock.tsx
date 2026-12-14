import { useMemo } from 'react'
import hljs from 'highlight.js/lib/core'
import bash from 'highlight.js/lib/languages/bash'
import yaml from 'highlight.js/lib/languages/yaml'

hljs.registerLanguage('yaml', yaml)
hljs.registerLanguage('bash', bash)

interface Props {
  code: string
  language: 'yaml' | 'bash'
  className?: string
  framed?: boolean
}

function enhanceBashTokens(html: string): string {
  // Split into HTML tags / already-highlighted spans vs raw text chunks so we never corrupt markup.
  const parts = html.split(/(<span[^>]*>.*?<\/span>)/gs)
  return parts
    .map((part, idx) => {
      if (idx % 2 === 1) return part
      return part
        // Highlight pipes and trailing line continuations
        .replace(/(\s)(\|)(\s)/g, '$1<span class="hljs-keyword">$2</span>$3')
        .replace(/(\\)(\n|$)/g, '<span class="hljs-keyword">$1</span>$2')
        // Highlight command names at start of line or after a pipe
        .replace(
          /(^|\n|<span class="hljs-keyword">\|<\/span>\s+)(curl|mihomo|age-keygen|sudo|bash)\b/g,
          '$1<span class="hljs-built_in">$2</span>',
        )
        // Highlight CLI flags (-fsSL, -H, -pq, -o, --method)
        .replace(/(^|\s)(--?[a-zA-Z][a-zA-Z0-9-]*)\b/g, '$1<span class="hljs-literal">$2</span>')
    })
    .join('')
}

export function CodeBlock({ code, language, className = '', framed = true }: Props) {
  const html = useMemo(() => {
    try {
      const highlighted = hljs.highlight(code, { language }).value
      if (language === 'yaml') {
        return highlighted.replace(
          /\{\{(?:<span[^>]*>)?([A-Z0-9_]+)(?:<\/span>)?\}\}/g,
          '<span class="hljs-template-variable">{{$1}}</span>',
        )
      }
      return enhanceBashTokens(highlighted)
    } catch {
      return code
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
    }
  }, [code, language])

  return (
    <pre
      className={`${framed ? 'panel-subtle p-3 sm:p-4 ' : ''}max-w-full overflow-x-auto leading-relaxed ${className}`}
    >
      <code
        className={`hljs language-${language}`}
        dangerouslySetInnerHTML={{ __html: html }}
      />
    </pre>
  )
}
