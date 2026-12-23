<script module lang="ts">
  type ShikiModule = typeof import('./shikiHighlighter')
  let sharedShikiMod: ShikiModule | null = null
</script>

<script lang="ts">
  import type { CodeLanguage, HighlightSpan } from './shikiHighlighter'

  interface Props {
    code: string
    language: CodeLanguage
    class?: string
    framed?: boolean
  }

  let { code, language, class: className = '', framed = true }: Props = $props()

  let shikiMod = $state.raw<ShikiModule | null>(sharedShikiMod)
  let readyVersion = $state(0)

  $effect(() => {
    const lang = language
    let cancelled = false

    if (sharedShikiMod?.isLanguageReady(lang)) {
      if (shikiMod !== sharedShikiMod) {
        shikiMod = sharedShikiMod
      }
      return
    }

    const load = async () => {
      try {
        const mod = sharedShikiMod ?? (await import('./shikiHighlighter'))
        sharedShikiMod = mod
        if (!mod.isLanguageReady(lang)) {
          await mod.ensureLanguageLoaded(lang)
        }
        if (cancelled) return
        shikiMod = mod
        readyVersion += 1
      } catch {
        // Gracefully keep plain-text fallback on chunk/network error
      }
    }

    void load()
    return () => {
      cancelled = true
    }
  })

  // Pure text spans only (no raw HTML injection) for strict CSP & XSS safety.
  const parts = $derived.by<HighlightSpan[]>(() => {
    void readyVersion
    if (!shikiMod) return [{ text: code }]
    try {
      return shikiMod.tokenizeSync(code, language) ?? [{ text: code }]
    } catch {
      return [{ text: code }]
    }
  })
</script>

<pre
  class="{framed ? 'panel-subtle p-3 sm:p-4 ' : ''}max-w-full overflow-x-auto leading-relaxed {className}"
><code class="code-tokens" data-lang={language}>{#each parts as part}{#if part.cls}<span class={part.cls}>{part.text}</span>{:else}{part.text}{/if}{/each}</code></pre>
