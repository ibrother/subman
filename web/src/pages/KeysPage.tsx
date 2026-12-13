import { FormEvent, useState } from 'react'
import { AlertOctagon, BookOpen, KeyRound, Plus, ShieldAlert, Trash2 } from 'lucide-react'
import { api, formatDateTime, MeResponse } from '../api/client'
import { CopyButton } from '../components/CopyButton'

interface Props {
  me: MeResponse
  onRefresh: () => Promise<void>
  onNotice: (msg: string, tone?: 'ok' | 'warn' | 'err') => void
}

export function KeysPage({ me, onRefresh, onNotice }: Props) {
  const [label, setLabel] = useState('')
  const [pubKey, setPubKey] = useState('')
  const [submitting, setSubmitting] = useState(false)

  const trimmed = pubKey.trim()
  const looksLikeSecret = /AGE-SECRET-KEY-/i.test(trimmed)
  const looksLikeClassical = !looksLikeSecret && trimmed.startsWith('age1') && !trimmed.startsWith('age1pq1')
  const formatMismatch = trimmed.length > 0 && !looksLikeSecret && !looksLikeClassical && !trimmed.startsWith('age1pq1')

  const canSubmit = !submitting && trimmed.length > 0 && !looksLikeSecret && !looksLikeClassical && !formatMismatch

  const handleAdd = async (e: FormEvent) => {
    e.preventDefault()
    if (!canSubmit) return
    setSubmitting(true)
    try {
      await api.addMyKey(label.trim() || '我的设备', trimmed)
      setLabel('')
      setPubKey('')
      onNotice('后量子公钥已绑定，订阅将自动加密给该设备', 'ok')
      await onRefresh()
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '添加公钥失败', 'err')
    } finally {
      setSubmitting(false)
    }
  }

  const handleDelete = async (id: number, keyLabel: string) => {
    if (!window.confirm(`确认删除设备公钥「${keyLabel}」？删除后该设备将无法解密后续拉取的新订阅。`)) {
      return
    }
    try {
      await api.deleteMyKey(id)
      onNotice('已移除设备公钥', 'ok')
      await onRefresh()
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '删除失败', 'err')
    }
  }

  const keygenCmd = `mihomo age keygen-pq\n# 或使用官方 age v1.3+ / v1.4+ CLI：\nage-keygen -pq -o my-device-pq.key`
  const verifyCmd = `curl -fsSL "${me.sub_url}" | mihomo age decrypt "AGE-SECRET-KEY-PQ-1..." - -`

  return (
    <div className="grid gap-4 sm:gap-6 lg:grid-cols-5">
      {/* Left: Key Management */}
      <div className="min-w-0 space-y-4 sm:space-y-6 lg:col-span-3">
        <div className="panel-card p-4 sm:p-5">
          <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <KeyRound className="h-4 w-4 shrink-0" style={{ color: 'var(--accent-text)' }} />
              <h2 className="text-sm font-semibold sm:text-base">
                绑定后量子设备公钥（{me.public_keys.length} / {me.max_public_keys}）
              </h2>
            </div>
            <span
              className="rounded-full px-2.5 py-0.5 text-[11px] font-medium"
              style={{ backgroundColor: 'var(--accent-soft)', border: '1px solid var(--accent-border)', color: 'var(--accent-text)' }}
            >
              强制 mlkem768-x25519
            </span>
          </div>

          <form onSubmit={handleAdd} className="space-y-3">
            <div>
              <label className="mb-1 block text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                设备备注
              </label>
              <input
                type="text"
                value={label}
                onChange={(e) => setLabel(e.target.value)}
                maxLength={48}
                placeholder="例如：MacBook Pro / iPhone / OpenWrt 软路由"
                className="panel-input w-full px-3 py-2 text-base sm:text-sm"
              />
            </div>

            <div>
              <label className="mb-1 block text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                age 后量子公钥（必须以 <code style={{ color: 'var(--accent-text)' }}>age1pq1</code> 开头）
              </label>
              <textarea
                rows={3}
                value={pubKey}
                onChange={(e) => setPubKey(e.target.value)}
                placeholder="age1pq1..."
                className="panel-input w-full px-3 py-2 font-mono text-base sm:text-xs"
                style={
                  looksLikeSecret
                    ? { borderColor: 'var(--danger)' }
                    : looksLikeClassical || formatMismatch
                      ? { borderColor: 'var(--warn)' }
                      : undefined
                }
              />

              {looksLikeSecret && (
                <div
                  className="mt-2 flex items-start gap-2 rounded-lg p-3 text-xs"
                  style={{ backgroundColor: 'var(--danger-soft)', border: '1px solid var(--danger-border)', color: 'var(--danger)' }}
                >
                  <AlertOctagon className="mt-0.5 h-4 w-4 shrink-0" />
                  <div>
                    <p className="font-semibold">已拦截：检测到你粘贴的是私钥（AGE-SECRET-KEY-...）！</p>
                    <p className="mt-0.5">
                      浏览器已在本地阻断提交，该私钥未发往服务端。请清空输入框，改贴以 <code>age1pq1</code> 开头的<strong>公钥</strong>。
                    </p>
                  </div>
                </div>
              )}

              {looksLikeClassical && (
                <div
                  className="mt-2 flex items-start gap-2 rounded-lg p-3 text-xs"
                  style={{ backgroundColor: 'var(--warn-soft)', border: '1px solid var(--warn-border)', color: 'var(--warn)' }}
                >
                  <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0" />
                  <span>
                    这是经典 X25519 公钥（<code>age1...</code>）。本面板强制要求后量子混合公钥（<code>age1pq1...</code>），请使用 <code>mihomo age keygen-pq</code> 或 <code>age-keygen -pq</code> 生成。
                  </span>
                </div>
              )}

              {formatMismatch && (
                <p className="mt-1.5 text-xs" style={{ color: 'var(--warn)' }}>
                  公钥必须以 <code>age1pq1</code> 开头，不能包含注释或多余文字。
                </p>
              )}
            </div>

            <div className="flex justify-end">
              <button
                type="submit"
                disabled={!canSubmit || me.public_keys.length >= me.max_public_keys}
                className="btn-primary inline-flex w-full items-center justify-center gap-1.5 px-4 py-2.5 text-xs sm:w-auto sm:py-2"
              >
                <Plus className="h-4 w-4" />
                {submitting ? '校验并绑定中...' : '添加设备公钥'}
              </button>
            </div>
          </form>
        </div>

        {/* Key list */}
        <div className="panel-card p-4 sm:p-5">
          <h3 className="mb-3 text-sm font-semibold">已绑定的设备公钥</h3>
          {me.public_keys.length === 0 ? (
            <p
              className="rounded-lg border border-dashed py-8 text-center text-xs"
              style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}
            >
              还没有绑定任何设备公钥。请按引导在本地生成密钥后粘贴公钥。
            </p>
          ) : (
            <div className="space-y-3">
              {me.public_keys.map((k) => (
                <div
                  key={k.id}
                  className="panel-subtle flex flex-col gap-2.5 p-3.5 sm:flex-row sm:items-center sm:justify-between"
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                      <span className="text-sm font-medium">{k.label}</span>
                      <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        绑定于 {formatDateTime(k.created_at)}
                      </span>
                    </div>
                    <code className="mt-1 block truncate text-xs" style={{ color: 'var(--accent-text)' }}>
                      {k.public_key}
                    </code>
                  </div>
                  <div className="flex shrink-0 items-center gap-2">
                    <CopyButton text={k.public_key} className="flex-1 justify-center sm:flex-none" />
                    <button
                      type="button"
                      onClick={() => handleDelete(k.id, k.label)}
                      className="btn-danger inline-flex flex-1 items-center justify-center gap-1 px-2.5 py-1.5 text-xs sm:flex-none"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                      删除
                    </button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>

      {/* Right: Guide */}
      <div className="min-w-0 space-y-4 lg:col-span-2">
        <div className="panel-card p-4 sm:p-5">
          <div className="mb-3 flex items-center gap-2">
            <BookOpen className="h-4 w-4" style={{ color: 'var(--accent-text)' }} />
            <h3 className="text-sm font-semibold">后量子密钥生成与 Mihomo 使用引导</h3>
          </div>

          <ol className="space-y-4 text-xs leading-relaxed" style={{ color: 'var(--text-secondary)' }}>
            <li>
              <p className="font-semibold" style={{ color: 'var(--text)' }}>
                1. 在每台设备本地生成独立密钥对
              </p>
              <p className="mt-1" style={{ color: 'var(--text-muted)' }}>
                私钥永不离开本机，也不要跨设备拷贝私钥；每台设备独立生成后把各自的公钥都绑到左侧即可（age 原生支持多接收者同时加密）。
              </p>
              <div className="panel-subtle mt-2 p-3">
                <div className="mb-1.5 flex justify-end">
                  <CopyButton text="mihomo age keygen-pq" label="复制命令" />
                </div>
                <pre className="overflow-x-auto text-[11px]" style={{ color: 'var(--accent-text)' }}>
                  {keygenCmd}
                </pre>
              </div>
              <p className="mt-1.5" style={{ color: 'var(--text-muted)' }}>
                输出包含两行：以 <code style={{ color: 'var(--ok)' }}>age1pq1...</code> 开头的是<strong>公钥</strong>（贴到左侧），以{' '}
                <code style={{ color: 'var(--danger)' }}>AGE-SECRET-KEY-PQ-1...</code> 开头的是<strong>私钥</strong>（留在客户端）。
              </p>
            </li>

            <li>
              <p className="font-semibold" style={{ color: 'var(--text)' }}>
                2. 在 Mihomo 客户端配置 proxy-providers
              </p>
              <p className="mt-1" style={{ color: 'var(--text-muted)' }}>
                将「我的面板」里的 <code>proxy-providers</code> 片段加入你的 Mihomo 配置，填入本机私钥 <code>age-secret-key</code>，然后在代理组中用{' '}
                <code>use: [my-nodes]</code> 引用即可。也可通过环境变量 <code>CLASH_AGE_SECRET_KEY</code> 全局提供私钥。
              </p>
            </li>

            <li>
              <p className="font-semibold" style={{ color: 'var(--text)' }}>
                3. 本地命令行快速验真（可选）
              </p>
              <p className="mt-1" style={{ color: 'var(--text-muted)' }}>
                拉取密文并用本机私钥解密到终端，确认能看到完整的 <code>proxies:</code> 节点列表：
              </p>
              <div className="panel-subtle mt-2 p-3">
                <pre className="overflow-x-auto text-[11px]">{verifyCmd}</pre>
              </div>
            </li>
          </ol>
        </div>
      </div>
    </div>
  )
}
