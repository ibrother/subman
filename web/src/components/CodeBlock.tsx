import { Fragment, ReactNode, useMemo } from 'react'
import Prism from './prismInit'
import 'prismjs/components/prism-yaml'
import 'prismjs/components/prism-bash'

interface Props {
  code: string
  language: 'yaml' | 'bash'
  className?: string
  framed?: boolean
}

type PrismStream = string | Prism.Token | Array<string | Prism.Token>

function mapPrismType(type: string, alias?: string | string[]): string | undefined {
  const candidates = [type, ...(Array.isArray(alias) ? alias : alias ? [alias] : [])]
  for (const cls of candidates) {
    switch (cls) {
      case 'comment':
      case 'prolog':
      case 'doctype':
      case 'cdata':
        return 'tok-comment'
      case 'key':
      case 'atrule':
      case 'property':
      case 'attr-name':
        return 'tok-attr'
      case 'string':
      case 'char':
      case 'regex':
      case 'attr-value':
        return 'tok-string'
      case 'number':
      case 'boolean':
      case 'null':
      case 'constant':
      case 'parameter':
      case 'variable':
      case 'environment':
        return 'tok-const'
      case 'builtin':
      case 'function':
      case 'shebang':
      case 'symbol':
        return 'tok-builtin'
      case 'keyword':
      case 'operator':
      case 'important':
        return 'tok-keyword'
      case 'anchor':
      case 'alias':
      case 'tag':
      case 'class-name':
        return 'tok-entity'
      default:
        break
    }
  }
  return undefined
}

function renderTextWithExtras(text: string, language: 'yaml' | 'bash', keyPrefix: string): ReactNode {
  if (language === 'yaml' && text.includes('{{')) {
    const parts = text.split(/(\{\{[A-Z0-9_]+\}\})/g)
    if (parts.length > 1) {
      return parts.map((part, idx) =>
        part.startsWith('{{') && part.endsWith('}}') ? (
          <span key={`${keyPrefix}-tpl-${idx}`} className="tok-keyword">
            {part}
          </span>
        ) : (
          <Fragment key={`${keyPrefix}-t-${idx}`}>{part}</Fragment>
        ),
      )
    }
  }
  if (language === 'bash' && /\b(?:mihomo|age-keygen)\b/.test(text)) {
    const parts = text.split(/\b(mihomo|age-keygen)\b/g)
    if (parts.length > 1) {
      return parts.map((part, idx) =>
        part === 'mihomo' || part === 'age-keygen' ? (
          <span key={`${keyPrefix}-cmd-${idx}`} className="tok-builtin">
            {part}
          </span>
        ) : (
          <Fragment key={`${keyPrefix}-b-${idx}`}>{part}</Fragment>
        ),
      )
    }
  }
  return text
}

function renderPrismStream(stream: PrismStream, language: 'yaml' | 'bash', keyPrefix: string): ReactNode {
  if (typeof stream === 'string') {
    return renderTextWithExtras(stream, language, keyPrefix)
  }
  if (Array.isArray(stream)) {
    return stream.map((item, idx) => (
      <Fragment key={`${keyPrefix}-${idx}`}>{renderPrismStream(item, language, `${keyPrefix}-${idx}`)}</Fragment>
    ))
  }
  const mapped = mapPrismType(stream.type, stream.alias)
  const children = renderPrismStream(stream.content as PrismStream, language, `${keyPrefix}-c`)
  if (!mapped) {
    return children
  }
  return <span className={mapped}>{children}</span>
}

export function CodeBlock({ code, language, className = '', framed = true }: Props) {
  const rendered = useMemo(() => {
    const grammar = Prism.languages[language]
    if (!grammar) return code
    try {
      const tokens = Prism.tokenize(code, grammar)
      return renderPrismStream(tokens, language, 'p')
    } catch {
      return code
    }
  }, [code, language])

  return (
    <pre
      className={`${framed ? 'panel-subtle p-3 sm:p-4 ' : ''}max-w-full overflow-x-auto leading-relaxed ${className}`}
    >
      <code className={`code-tokens language-${language}`}>{rendered}</code>
    </pre>
  )
}
