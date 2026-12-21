import Prism from 'prismjs/components/prism-core'

// Disable Prism's automatic DOM highlightAll() scanner so it never mutates Svelte-managed nodes,
// and expose globalThis.Prism synchronously before prism-yaml / prism-bash IIFEs evaluate.
Prism.manual = true
;(globalThis as { Prism?: typeof Prism }).Prism = Prism

export default Prism
