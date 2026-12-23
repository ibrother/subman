import { createHighlighterCore, type HighlighterCore, type ThemeRegistration } from '@shikijs/core'
import { createJavaScriptRegexEngine } from '@shikijs/engine-javascript'

export type CodeLanguage = 'yaml' | 'bash'

export interface HighlightSpan {
  text: string
  cls?: string
}

const MAX_HIGHLIGHT_CHARS = 50_000

const SUBMAN_THEME_NAME = 'subman-gh'

// Map TextMate scopes directly to our existing .tok-* semantic slots (zero inline styles,
// zero theme JSON payload, and instant dark/light CSS variable switching without re-tokenizing).
const COLOR_TO_CLASS: Record<string, string> = {
  '#111111': 'tok-comment',
  '#222222': 'tok-keyword',
  '#333333': 'tok-entity',
  '#444444': 'tok-attr',
  '#555555': 'tok-const',
  '#666666': 'tok-string',
  '#777777': 'tok-builtin',
}

const submanTheme: ThemeRegistration = {
  name: SUBMAN_THEME_NAME,
  type: 'dark',
  fg: '#000000',
  bg: '#000000',
  tokenColors: [
    { scope: ['comment', 'punctuation.definition.comment'], settings: { foreground: '#111111' } },
    {
      scope: [
        'keyword',
        'storage',
        'punctuation.separator.statement',
        'punctuation.definition.block.sequence.item.yaml',
        'entity.other.document.begin.yaml',
        'entity.other.document.end.yaml',
      ],
      settings: { foreground: '#222222' },
    },
    {
      scope: [
        'entity.name.type',
        'entity.name.class',
        'entity.name.type.anchor.yaml',
        'variable.other.alias.yaml',
      ],
      settings: { foreground: '#333333' },
    },
    {
      scope: ['entity.name.tag', 'support.type.property-name', 'entity.other.attribute-name'],
      settings: { foreground: '#444444' },
    },
    {
      scope: [
        'constant',
        'variable.other',
        'variable.parameter',
        'punctuation.definition.variable',
      ],
      settings: { foreground: '#555555' },
    },
    { scope: ['string', 'punctuation.definition.string'], settings: { foreground: '#666666' } },
    {
      scope: [
        'entity.name.function',
        'entity.name.command',
        'support.function',
        'support.function.builtin',
      ],
      settings: { foreground: '#777777' },
    },
  ],
}

let highlighterPromise: Promise<HighlighterCore> | null = null
let cachedHighlighter: HighlighterCore | null = null
const loadedLangs = new Set<CodeLanguage>()
const loadingLangs = new Map<CodeLanguage, Promise<void>>()

async function getCore(): Promise<HighlighterCore> {
  if (cachedHighlighter) return cachedHighlighter
  if (!highlighterPromise) {
    highlighterPromise = createHighlighterCore({
      themes: [submanTheme],
      langs: [],
      engine: createJavaScriptRegexEngine(),
    })
      .then((h) => {
        cachedHighlighter = h
        return h
      })
      .catch((err) => {
        highlighterPromise = null
        throw err
      })
  }
  return highlighterPromise
}

export async function ensureLanguageLoaded(lang: CodeLanguage): Promise<void> {
  const h = await getCore()
  if (loadedLangs.has(lang)) return
  let pending = loadingLangs.get(lang)
  if (!pending) {
    pending = (async () => {
      const mod =
        lang === 'yaml'
          ? await import('@shikijs/langs/yaml')
          : await import('@shikijs/langs/bash')
      await h.loadLanguage(mod.default)
      loadedLangs.add(lang)
    })().finally(() => {
      loadingLangs.delete(lang)
    })
    loadingLangs.set(lang, pending)
  }
  await pending
}

function pushSpan(out: HighlightSpan[], text: string, cls?: string) {
  if (!text) return
  const prev = out[out.length - 1]
  if (prev && prev.cls === cls) {
    prev.text += text
  } else {
    out.push(cls ? { text, cls } : { text })
  }
}

function isUpperIdent(ch: string): boolean {
  const c = ch.charCodeAt(0)
  return (c >= 65 && c <= 90) || (c >= 48 && c <= 57) || ch === '_'
}

function findPlaceholderRanges(lineText: string): Array<[number, number]> {
  const ranges: Array<[number, number]> = []
  let i = 0
  const len = lineText.length
  while (i < len) {
    const open = lineText.indexOf('{{', i)
    if (open === -1) break
    let j = open + 2
    while (j < len && isUpperIdent(lineText[j])) j++
    if (j > open + 2 && j + 1 < len && lineText[j] === '}' && lineText[j + 1] === '}') {
      ranges.push([open, j + 2])
      i = j + 2
    } else {
      i = open + 1
    }
  }
  return ranges
}

export function isLanguageReady(lang: CodeLanguage): boolean {
  return cachedHighlighter !== null && loadedLangs.has(lang)
}

/**
 * Synchronously tokenizes `code` once `ensureLanguageLoaded(lang)` has resolved.
 * Returns pure text spans only (never raw HTML).
 */
export function tokenizeSync(code: string, lang: CodeLanguage): HighlightSpan[] | null {
  if (!code || code.length > MAX_HIGHLIGHT_CHARS) {
    return [{ text: code }]
  }
  if (!cachedHighlighter || !loadedLangs.has(lang)) {
    return null
  }
  const { tokens } = cachedHighlighter.codeToTokens(code, {
    lang,
    theme: SUBMAN_THEME_NAME,
  })
  const out: HighlightSpan[] = []
  for (let lineIdx = 0; lineIdx < tokens.length; lineIdx++) {
    const line = tokens[lineIdx]
    const ranges =
      lang === 'yaml'
        ? findPlaceholderRanges(line.map((t) => t.content).join(''))
        : []
    if (ranges.length === 0) {
      for (const tok of line) {
        const cls = tok.color ? COLOR_TO_CLASS[tok.color.toLowerCase()] : undefined
        pushSpan(out, tok.content, cls)
      }
    } else {
      // Overlay cross-token {{PLACEHOLDER}} ranges onto Shiki spans in a single O(n) pass.
      let offset = 0
      let rIdx = 0
      for (const tok of line) {
        const cls = tok.color ? COLOR_TO_CLASS[tok.color.toLowerCase()] : undefined
        const tokEnd = offset + tok.content.length
        let pos = offset
        while (pos < tokEnd) {
          while (rIdx < ranges.length && ranges[rIdx][1] <= pos) rIdx++
          if (rIdx >= ranges.length || ranges[rIdx][0] >= tokEnd) {
            pushSpan(out, tok.content.slice(pos - offset), cls)
            pos = tokEnd
            break
          }
          const [rStart, rEnd] = ranges[rIdx]
          if (pos < rStart) {
            pushSpan(out, tok.content.slice(pos - offset, rStart - offset), cls)
            pos = rStart
          }
          const hiEnd = Math.min(tokEnd, rEnd)
          pushSpan(out, tok.content.slice(pos - offset, hiEnd - offset), 'tok-keyword')
          pos = hiEnd
        }
        offset = tokEnd
      }
    }
    if (lineIdx < tokens.length - 1) {
      pushSpan(out, '\n')
    }
  }
  return out
}
