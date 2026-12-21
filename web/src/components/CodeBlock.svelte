<script lang="ts">
  import Prism from './prismInit'
  import 'prismjs/components/prism-yaml'
  import 'prismjs/components/prism-bash'

  interface Props {
    code: string
    language: 'yaml' | 'bash'
    class?: string
    framed?: boolean
  }

  let { code, language, class: className = '', framed = true }: Props = $props()

  interface FlatPart {
    text: string
    cls?: string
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
      }
    }
    return undefined
  }

  function pushTextWithExtras(out: FlatPart[], text: string, lang: 'yaml' | 'bash', inheritedCls?: string) {
    if (lang === 'yaml' && text.includes('{{')) {
      const parts = text.split(/(\{\{[A-Z0-9_]+\}\})/g)
      if (parts.length > 1) {
        for (const p of parts) {
          if (!p) continue
          if (p.startsWith('{{') && p.endsWith('}}')) {
            out.push({ text: p, cls: 'tok-keyword' })
          } else {
            out.push({ text: p, cls: inheritedCls })
          }
        }
        return
      }
    }
    if (lang === 'bash' && /\b(?:mihomo|age-keygen)\b/.test(text)) {
      const parts = text.split(/\b(mihomo|age-keygen)\b/g)
      if (parts.length > 1) {
        for (const p of parts) {
          if (!p) continue
          if (p === 'mihomo' || p === 'age-keygen') {
            out.push({ text: p, cls: 'tok-builtin' })
          } else {
            out.push({ text: p, cls: inheritedCls })
          }
        }
        return
      }
    }
    out.push({ text, cls: inheritedCls })
  }

  function flattenStream(out: FlatPart[], stream: PrismStream, lang: 'yaml' | 'bash', inheritedCls?: string) {
    if (typeof stream === 'string') {
      pushTextWithExtras(out, stream, lang, inheritedCls)
      return
    }
    if (Array.isArray(stream)) {
      for (const item of stream) {
        flattenStream(out, item, lang, inheritedCls)
      }
      return
    }
    const cls = mapPrismType(stream.type, stream.alias) ?? inheritedCls
    flattenStream(out, stream.content as PrismStream, lang, cls)
  }

  // Pure text spans only (no raw HTML injection) for strict CSP & XSS safety.
  const parts = $derived.by(() => {
    const grammar = Prism.languages[language]
    if (!grammar) return [{ text: code }]
    try {
      const tokens = Prism.tokenize(code, grammar)
      const out: FlatPart[] = []
      flattenStream(out, tokens, language)
      return out
    } catch {
      return [{ text: code }]
    }
  })
</script>

<pre
  class="{framed ? 'panel-subtle p-3 sm:p-4 ' : ''}max-w-full overflow-x-auto leading-relaxed {className}"
><code class="code-tokens language-{language}">{#each parts as part}{#if part.cls}<span class={part.cls}>{part.text}</span>{:else}{part.text}{/if}{/each}</code></pre>
