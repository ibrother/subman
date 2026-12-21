import crypto from 'node:crypto'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { defineConfig, type Plugin } from 'vite'
import { svelte } from '@sveltejs/vite-plugin-svelte'
import tailwindcss from '@tailwindcss/vite'

const __dirname = path.dirname(fileURLToPath(import.meta.url))

/**
 * 生产构建时将 public/theme-init.js 移入 /assets/theme-init-<hash>.js，
 * 自动复用 Go 后端对 /assets/* 的 1 年 immutable 缓存，消除高延迟 CDN 回访时的同步阻塞 304 RTT，
 * 同时保持严格 CSP `script-src 'self'`（不使用 inline script）。
 * 开发模式（vite dev）仍直接从 public/ 提供 /theme-init.js。
 */
function hashThemeInitPlugin(): Plugin {
  const srcPath = path.resolve(__dirname, 'public/theme-init.js')
  let outDir = path.resolve(__dirname, 'dist')
  let hashedFile = ''
  let content = ''

  return {
    name: 'hash-theme-init',
    apply: 'build',
    configResolved(config) {
      outDir = path.resolve(config.root, config.build.outDir)
    },
    buildStart() {
      const raw = fs.readFileSync(srcPath, 'utf8')
      // Strip full-line comments and leading/trailing whitespace to keep the render-blocking <head> script tiny.
      content = raw
        .split('\n')
        .map((line) => line.trim())
        .filter((line) => line.length > 0 && !line.startsWith('//'))
        .join('\n')
      const hash = crypto.createHash('sha256').update(content).digest('hex').slice(0, 8)
      hashedFile = `assets/theme-init-${hash}.js`
    },
    transformIndexHtml(html) {
      if (!hashedFile) return html
      return html.replace('src="/theme-init.js"', `src="/${hashedFile}"`)
    },
    generateBundle() {
      if (!hashedFile) return
      this.emitFile({
        type: 'asset',
        fileName: hashedFile,
        source: content,
      })
    },
    closeBundle() {
      const legacyCopy = path.join(outDir, 'theme-init.js')
      if (fs.existsSync(legacyCopy)) {
        fs.rmSync(legacyCopy)
      }
    },
  }
}

export default defineConfig({
  plugins: [svelte(), tailwindcss(), hashThemeInitPlugin()],
  build: {
    rolldownOptions: {
      output: {
        codeSplitting: {
          minSize: 15000,
          groups: [
            // 首屏渲染共享的 Svelte 5 运行时 + 图标库 + 轻量 Prism 语法内核（含显式初始化模块），合并为单个强缓存 vendor 包，
            // 彻底消除跨懒加载路由共享图标产生的碎包与额外高延迟请求
            { name: 'svelte-vendor', test: /(?:node_modules\/(svelte|@lucide\/svelte|prismjs)\/|src\/components\/prismInit\.ts$)/ },
            // 仅在“密钥页 / 本地生成密钥”按需加载的 ML-KEM-768 + age 后量子密码学依赖
            { name: 'age-pq', test: /node_modules\/(age-encryption|@noble\/|@scure\/)/ },
          ],
        },
      },
    },
  },
  server: {
    proxy: {
      '/api': 'http://127.0.0.1:8080',
      '/sub': 'http://127.0.0.1:8080',
    },
  },
})
