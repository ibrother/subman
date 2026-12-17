import { Component, ErrorInfo, ReactNode } from 'react'
import { AlertTriangle, RefreshCw } from 'lucide-react'

interface Props {
  children: ReactNode
  resetKey?: string
  compact?: boolean
}

interface State {
  error: Error | null
}

function isChunkLoadError(err: Error | null): boolean {
  if (!err) return false
  const msg = `${err.name} ${err.message}`
  return /ChunkLoadError|Loading chunk|Failed to fetch dynamically imported module|Importing a module script failed/i.test(
    msg,
  )
}

export class ErrorBoundary extends Component<Props, State> {
  state: State = { error: null }

  static getDerivedStateFromError(error: Error): State {
    return { error }
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    if (import.meta.env.DEV) {
      console.error('[ErrorBoundary]', error, info.componentStack)
    }
  }

  componentDidUpdate(prevProps: Props) {
    if (this.state.error && prevProps.resetKey !== this.props.resetKey) {
      this.setState({ error: null })
    }
  }

  private handleRetry = () => {
    this.setState({ error: null })
  }

  private handleReload = () => {
    window.location.reload()
  }

  render() {
    const { error } = this.state
    if (!error) {
      return this.props.children
    }

    const chunkErr = isChunkLoadError(error)
    const content = (
      <div className="panel-card mx-auto w-full max-w-md p-6 text-center">
        <div
          className="mx-auto flex h-11 w-11 items-center justify-center rounded-xl"
          style={{
            backgroundColor: chunkErr ? 'var(--warn-soft)' : 'var(--danger-soft)',
            border: `1px solid ${chunkErr ? 'var(--warn-border)' : 'var(--danger-border)'}`,
            color: chunkErr ? 'var(--warn)' : 'var(--danger)',
          }}
        >
          <AlertTriangle className="h-5 w-5" />
        </div>
        <h2 className="mt-3 text-base font-semibold">
          {chunkErr ? '页面资源已更新或网络中断' : '页面渲染遇到异常'}
        </h2>
        <p className="mt-2 text-xs leading-relaxed" style={{ color: 'var(--text-muted)' }}>
          {chunkErr
            ? '可能是服务端刚发布新版本或 CDN 连接短暂中断导致模块加载失败，刷新页面即可恢复。'
            : import.meta.env.DEV && error.message
              ? error.message
              : '发生了未预期的界面错误，请尝试重试或刷新页面。'}
        </p>
        <div className="mt-5 flex flex-col gap-2 sm:flex-row sm:justify-center">
          <button
            type="button"
            onClick={this.handleReload}
            className="btn-primary inline-flex w-full items-center justify-center gap-1.5 px-4 py-2 text-xs sm:w-auto"
          >
            <RefreshCw className="h-3.5 w-3.5" />
            刷新页面
          </button>
          {!chunkErr && (
            <button
              type="button"
              onClick={this.handleRetry}
              className="btn-secondary inline-flex w-full items-center justify-center gap-1.5 px-4 py-2 text-xs sm:w-auto"
            >
              重试渲染
            </button>
          )}
        </div>
      </div>
    )

    if (this.props.compact) {
      return <div className="py-10 sm:py-16">{content}</div>
    }
    return <div className="flex min-h-screen items-center justify-center p-4">{content}</div>
  }
}
