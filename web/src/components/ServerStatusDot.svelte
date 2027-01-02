<script lang="ts">
  import type { ServerInfo, ServerRuntimeInfo } from '../api/admin'

  interface Props {
    server: ServerInfo
    runtime?: ServerRuntimeInfo
  }

  let { server, runtime }: Props = $props()

  type DotStatus = 'disabled' | 'pending' | 'ok' | 'error'

  const hasLastError = $derived(Boolean(server.last_error?.trim()))

  const status = $derived.by<DotStatus>(() => {
    if (server.mode === 'agent' && server.agent_state === 'pending') return 'pending'
    if (!server.enabled) return 'disabled'
    if (server.mode === 'agent') {
      if (
        server.agent_state !== 'active' ||
        !server.agent_online ||
        hasLastError ||
        Boolean(runtime?.runtime_error)
      ) {
        return 'error'
      }
      return 'ok'
    }
    if (hasLastError || Boolean(runtime?.runtime_error)) {
      return 'error'
    }
    if (!server.last_seen_at) return 'pending'
    return 'ok'
  })

  const dotColor = $derived(
    status === 'ok'
      ? 'var(--ok)'
      : status === 'pending'
        ? 'var(--warn)'
        : status === 'error'
          ? 'var(--danger)'
          : 'var(--text-muted)',
  )

  const tip = $derived.by(() => {
    if (status === 'disabled') return '未启用'
    if (status === 'pending') {
      if (server.mode === 'direct') return '待探测'
      return server.enabled ? '待配对' : '待配对 · 未启用'
    }
    if (status === 'ok') return '正常'
    if (server.mode === 'agent') {
      if (server.agent_state === 'revoked') return '异常 · Agent 凭证已吊销'
      if (!server.agent_online) return '异常 · Agent 离线'
    }
    const detail = runtime?.runtime_error ? runtime.version_note : ''
    return detail ? `异常 · ${detail}` : '异常'
  })
</script>

<span
  role="img"
  aria-label={tip}
  data-tip={tip}
  data-tip-align="left"
  class="inline-flex h-2.5 w-2.5 shrink-0 rounded-full transition-colors duration-200"
  style:background-color={dotColor}
></span>
