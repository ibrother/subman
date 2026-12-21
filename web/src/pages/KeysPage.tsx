import { FormEvent, useEffect, useState } from 'react'
import {
  AlertOctagon,
  BookOpen,
  CheckCircle2,
  Download,
  Eye,
  EyeOff,
  Fingerprint,
  KeyRound,
  LogOut,
  Plus,
  ShieldAlert,
  Sparkles,
  Trash2,
  X,
} from 'lucide-react'
import { api, formatDateTime, MeResponse } from '../api/client'
import { CodeBlock } from '../components/CodeBlock'
import { ConfirmFn } from '../components/ConfirmDialog'
import { CopyButton } from '../components/CopyButton'
import {
  AgePQKeyPair,
  formatAgeKeyFile,
  generateAgePQKeyPair,
  guessDeviceLabel,
  preloadAgePQ,
} from '../crypto/agePq'

interface Props {
  me: MeResponse
  onRefresh: () => Promise<void>
  onNotice: (msg: string, tone?: 'ok' | 'warn' | 'err') => void
  onConfirm: ConfirmFn
  onLogoutForPasskey: () => void
  onUnsavedSecretChange?: (unsaved: boolean) => void
}

export function KeysPage({
  me,
  onRefresh,
  onNotice,
  onConfirm,
  onLogoutForPasskey,
  onUnsavedSecretChange,
}: Props) {
  // Manual public key binding form
  const [label, setLabel] = useState('')
  const [pubKey, setPubKey] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [deletingKeyIds, setDeletingKeyIds] = useState<Set<number>>(() => new Set())

  // Local in-browser PQ keygen state (secretKey never leaves browser memory)
  const [generated, setGenerated] = useState<AgePQKeyPair | null>(null)
  const [generating, setGenerating] = useState(false)
  const [genLabel, setGenLabel] = useState('')
  const [showSecret, setShowSecret] = useState(false)
  const [bindingGen, setBindingGen] = useState(false)
  const [boundGen, setBoundGen] = useState(false)
  const [secretSaved, setSecretSaved] = useState(false)

  const hasUnsavedSecret = Boolean(generated && !secretSaved)

  useEffect(() => {
    onUnsavedSecretChange?.(hasUnsavedSecret)
    return () => {
      onUnsavedSecretChange?.(false)
    }
  }, [hasUnsavedSecret, onUnsavedSecretChange])

  useEffect(() => {
    if (!hasUnsavedSecret) return
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      e.preventDefault()
      e.returnValue = ''
    }
    window.addEventListener('beforeunload', onBeforeUnload)
    return () => window.removeEventListener('beforeunload', onBeforeUnload)
  }, [hasUnsavedSecret])

  // Warm the post-quantum age-encryption chunk as soon as the user enters KeysPage
  // (reusing the existing HTTP/2/3 connection) so clicking "Generate" has 0 network wait.
  useEffect(() => {
    const conn = (navigator as Navigator & { connection?: { saveData?: boolean; effectiveType?: string } }).connection
    if (conn?.saveData || conn?.effectiveType === 'slow-2g' || conn?.effectiveType === '2g') {
      return
    }
    preloadAgePQ()
  }, [])

  const trimmed = pubKey.trim()
  const looksLikeSecret = /AGE-SECRET-KEY-/i.test(trimmed)
  const looksLikeClassical = !looksLikeSecret && trimmed.startsWith('age1') && !trimmed.startsWith('age1pq1')
  const formatMismatch = trimmed.length > 0 && !looksLikeSecret && !looksLikeClassical && !trimmed.startsWith('age1pq1')

  const canSubmit = !submitting && trimmed.length > 0 && !looksLikeSecret && !looksLikeClassical && !formatMismatch
  const keyLimitReached = me.public_keys.length >= me.max_public_keys

  const handleGenerateLocal = async () => {
    if (generating) return
    if (hasUnsavedSecret) {
      const ok = await onConfirm({
        title: '当前生成的私钥尚未复制或下载，确认覆盖重新生成？',
        description: '重新生成将立即覆盖页面内存中的旧私钥且无法找回。',
        details: boundGen
          ? ['该旧密钥对的公钥已绑定到服务端；若未备份旧私钥，请先保存或在下方删除对应公钥']
          : ['请先点击“复制私钥”或“下载 .key.txt”保存后再覆盖'],
        confirmLabel: '确认覆盖生成',
        tone: 'warn',
      })
      if (!ok) return
    }
    setGenerating(true)
    try {
      const kp = await generateAgePQKeyPair()
      setGenerated(kp)
      setGenLabel(guessDeviceLabel())
      setShowSecret(false)
      setBoundGen(false)
      setSecretSaved(false)
      onNotice('已在浏览器本地生成后量子密钥对，请妥善保存私钥（私钥不会上传服务端）', 'ok')
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '浏览器本地生成密钥失败', 'err')
    } finally {
      setGenerating(false)
    }
  }

  const handleDownloadKeyFile = () => {
    if (!generated) return
    const content = formatAgeKeyFile(generated, genLabel)
    const blob = new Blob([content], { type: 'text/plain;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    const sanitized = genLabel
      .trim()
      .replace(/[^a-zA-Z0-9_-]+/g, '-')
      .replace(/^-+|-+$/g, '')
      .toLowerCase()
    const safeName = sanitized || 'subman-pq'
    a.href = url
    a.download = `${safeName}-age-pq.key.txt`
    document.body.appendChild(a)
    a.click()
    a.remove()
    setSecretSaved(true)
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
  }

  const handleBindGeneratedPublicKey = async () => {
    if (!generated || bindingGen || boundGen) return
    setBindingGen(true)
    try {
      // ONLY the public key (age1pq1...) is sent to the server.
      await api.addMyKey(genLabel.trim() || guessDeviceLabel(), generated.publicKey)
      setBoundGen(true)
      onNotice('公钥已绑定！请确认你已复制或下载私钥后再清除本页私钥显示', 'ok')
      await onRefresh()
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '绑定公钥失败', 'err')
    } finally {
      setBindingGen(false)
    }
  }

  const handleClearGenerated = async () => {
    if (hasUnsavedSecret) {
      const ok = await onConfirm({
        title: '尚未复制或下载私钥，确认清除？',
        description: '清除后页面内存中的本机私钥将被永久销毁，服务端不保存私钥副本。',
        details: boundGen
          ? ['你已将该密钥对的公钥绑定到账号，丢失私钥将导致无法解密后续订阅']
          : undefined,
        confirmLabel: '确认销毁私钥',
        tone: 'danger',
      })
      if (!ok) return
    }
    setGenerated(null)
    setShowSecret(false)
    setBoundGen(false)
    setSecretSaved(false)
  }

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
    if (deletingKeyIds.has(id)) return
    const ok = await onConfirm({
      title: `确认删除设备公钥「${keyLabel}」？`,
      description: '移除后，服务端将不再为该设备公钥加密订阅内容。',
      details: [
        '该设备将无法解密后续拉取的新订阅密文',
        '若这是你的最后一把公钥，订阅链接将自动返回 404 直到绑定新公钥',
      ],
      confirmLabel: '确认删除公钥',
      tone: 'danger',
    })
    if (!ok) return
    setDeletingKeyIds((prev) => new Set(prev).add(id))
    try {
      await api.deleteMyKey(id)
      onNotice('已移除设备公钥', 'ok')
      await onRefresh()
    } catch (err) {
      onNotice(err instanceof Error ? err.message : '删除失败', 'err')
    } finally {
      setDeletingKeyIds((prev) => {
        const next = new Set(prev)
        next.delete(id)
        return next
      })
    }
  }

  const filledProviderSnippet = generated
    ? me.provider_snippet.replace('AGE-SECRET-KEY-PQ-1<在此替换为本机私钥>', generated.secretKey)
    : ''

  const keygenCmd = `mihomo age keygen-pq\n# 或使用官方 age v1.3+ / v1.4+ CLI：\nage-keygen -pq -o my-device-pq.key`
  const verifyCmd = me.sub_cf_service_token_enabled
    ? `curl -fsSL \\\n  -H "CF-Access-Client-Id: ${me.sub_cf_client_id}" \\\n  -H "CF-Access-Client-Secret: ${me.sub_cf_client_secret}" \\\n  "${me.sub_url}" | mihomo age decrypt "AGE-SECRET-KEY-PQ-1..." - -`
    : `curl -fsSL "${me.sub_url}" | mihomo age decrypt "AGE-SECRET-KEY-PQ-1..." - -`

  return (
    <div className="grid gap-4 sm:gap-6 lg:grid-cols-5">
      {/* Left: Key Generation & Management */}
      <div className="min-w-0 space-y-4 sm:space-y-6 lg:col-span-3">
        {/* In-Browser Local PQ Key Generator */}
        <div className="panel-card p-4 sm:p-5">
          <div className="flex flex-wrap items-start justify-between gap-2">
            <div>
              <div className="flex flex-wrap items-center gap-2">
                <Sparkles className="h-4 w-4 shrink-0" style={{ color: 'var(--accent-text)' }} />
                <h2 className="text-sm font-semibold sm:text-base">浏览器本地一键生成后量子密钥</h2>
              </div>
              <p className="mt-1 text-xs" style={{ color: 'var(--text-muted)' }}>
                基于官方 <code>age-encryption (typage)</code> 在本机浏览器内存生成 ML-KEM-768 + X25519 密钥对，<strong>私钥绝不发往服务端</strong>；适合手机端或无 CLI 环境。
              </p>
            </div>
            <button
              type="button"
              onMouseEnter={preloadAgePQ}
              onFocus={preloadAgePQ}
              onTouchStart={preloadAgePQ}
              onClick={handleGenerateLocal}
              disabled={generating}
              className="btn-primary inline-flex w-full items-center justify-center gap-1.5 px-3.5 py-2 text-xs disabled:opacity-50 sm:w-auto"
            >
              <Sparkles className="h-3.5 w-3.5" />
              {generating ? '生成中...' : generated ? '重新生成密钥对' : '本地生成密钥对'}
            </button>
          </div>

          {generated && (
            <div
              className="panel-subtle mt-4 space-y-3.5 p-3.5 sm:p-4"
              style={{ borderColor: 'var(--accent-border)' }}
            >
              {/* Secret key box */}
              <div
                className="rounded-lg p-3"
                style={{ backgroundColor: 'var(--warn-soft)', border: '1px solid var(--warn-border)' }}
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-xs font-semibold" style={{ color: 'var(--warn)' }}>
                      本机私钥（仅此一次显示，切勿泄露，服务端不保存）
                    </span>
                    <span
                      className="rounded-full px-2 py-0.5 text-[10px] font-semibold"
                      style={
                        secretSaved
                          ? { backgroundColor: 'var(--ok-soft)', color: 'var(--ok)', border: '1px solid var(--ok-border)' }
                          : { backgroundColor: 'var(--surface)', color: 'var(--warn)', border: '1px solid var(--warn-border)' }
                      }
                    >
                      {secretSaved ? '已复制/下载' : '尚未备份'}
                    </span>
                  </div>
                  <button
                    type="button"
                    onClick={() => setShowSecret((v) => !v)}
                    className="btn-secondary inline-flex items-center gap-1 px-2 py-1 text-[11px]"
                  >
                    {showSecret ? <EyeOff className="h-3 w-3" /> : <Eye className="h-3 w-3" />}
                    {showSecret ? '隐藏' : '显示明文'}
                  </button>
                </div>

                <div className="panel-subtle mt-2 px-2.5 py-2">
                  <code className="block break-all text-[11px]" style={{ color: 'var(--text)' }}>
                    {showSecret
                      ? generated.secretKey
                      : `${generated.secretKey.slice(0, 19)}${'•'.repeat(36)}`}
                  </code>
                </div>

                <div className="mt-2.5 flex flex-wrap gap-2">
                  <CopyButton
                    text={generated.secretKey}
                    label="复制私钥"
                    onCopied={() => setSecretSaved(true)}
                    className="flex-1 justify-center sm:flex-none"
                  />
                  <button
                    type="button"
                    onClick={handleDownloadKeyFile}
                    className="btn-secondary inline-flex flex-1 items-center justify-center gap-1.5 px-3 py-1.5 text-xs sm:flex-none"
                  >
                    <Download className="h-3.5 w-3.5" />
                    下载 .key.txt
                  </button>
                  <CopyButton
                    text={filledProviderSnippet}
                    label="复制已填私钥的 Mihomo 片段"
                    onCopied={() => setSecretSaved(true)}
                    className="w-full justify-center sm:w-auto"
                  />
                </div>
              </div>

              {/* Public key preview + 1-click bind */}
              <div className="space-y-2.5">
                <div>
                  <label className="mb-1 block text-[11px] font-medium" style={{ color: 'var(--text-muted)' }}>
                    生成的后量子公钥（仅此公钥会提交给服务端）
                  </label>
                  <div className="panel-subtle flex items-center justify-between gap-2 px-2.5 py-2">
                    <code className="min-w-0 flex-1 truncate text-[11px]" style={{ color: 'var(--accent-text)' }}>
                      {generated.publicKey}
                    </code>
                    <CopyButton text={generated.publicKey} label="复制公钥" className="shrink-0" />
                  </div>
                </div>

                <div className="flex flex-col gap-2 sm:flex-row sm:items-end">
                  <div className="min-w-0 flex-1">
                    <label className="mb-1 block text-[11px] font-medium" style={{ color: 'var(--text-muted)' }}>
                      设备备注
                    </label>
                    <input
                      type="text"
                      value={genLabel}
                      onChange={(e) => setGenLabel(e.target.value)}
                      maxLength={48}
                      placeholder="例如：iPhone / MacBook"
                      className="panel-input w-full px-3 py-2 text-base sm:text-xs"
                    />
                  </div>
                  <div className="flex gap-2">
                    <button
                      type="button"
                      disabled={bindingGen || boundGen || keyLimitReached}
                      onClick={handleBindGeneratedPublicKey}
                      className="btn-primary inline-flex flex-1 items-center justify-center gap-1.5 px-3.5 py-2 text-xs sm:flex-none"
                    >
                      {boundGen ? (
                        <>
                          <CheckCircle2 className="h-3.5 w-3.5" />
                          公钥已绑定
                        </>
                      ) : (
                        <>
                          <Plus className="h-3.5 w-3.5" />
                          {bindingGen ? '绑定中...' : '仅提交公钥并绑定'}
                        </>
                      )}
                    </button>
                    <button
                      type="button"
                      onClick={() => void handleClearGenerated()}
                      title="清除页面内存中的私钥"
                      className="btn-secondary inline-flex items-center justify-center gap-1 px-2.5 py-2 text-xs"
                    >
                      <X className="h-3.5 w-3.5" />
                      清除
                    </button>
                  </div>
                </div>
                {keyLimitReached && !boundGen && (
                  <p className="text-[11px]" style={{ color: 'var(--warn)' }}>
                    已达设备公钥上限（{me.max_public_keys} 把），请先删除旧设备公钥后再绑定新密钥。
                  </p>
                )}
              </div>
            </div>
          )}
        </div>

        {/* Manual Public Key Paste Form */}
        <div className="panel-card p-4 sm:p-5">
          <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <KeyRound className="h-4 w-4 shrink-0" style={{ color: 'var(--accent-text)' }} />
              <h2 className="text-sm font-semibold sm:text-base">
                手动粘贴公钥（{me.public_keys.length} / {me.max_public_keys}）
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
                autoComplete="off"
                autoCorrect="off"
                autoCapitalize="off"
                spellCheck={false}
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
                    这是经典 X25519 公钥（<code>age1...</code>）。本面板强制要求后量子混合公钥（<code>age1pq1...</code>），请使用上方一键生成或 <code>mihomo age keygen-pq</code>。
                  </span>
                </div>
              )}

              {formatMismatch && (
                <p className="mt-1.5 text-xs" style={{ color: 'var(--warn)' }}>
                  公钥必须以 <code>age1pq1</code> 开头，不能包含注释或多余文字。
                </p>
              )}
            </div>

            <div className="flex flex-col items-end gap-1.5">
              {keyLimitReached && (
                <p className="text-xs" style={{ color: 'var(--warn)' }}>
                  已达设备公钥上限（{me.max_public_keys} 把），请先删除下方旧设备公钥后再添加。
                </p>
              )}
              <button
                type="submit"
                disabled={!canSubmit || keyLimitReached}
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
              className="rounded-lg border border-dashed px-4 py-8 text-center text-xs leading-relaxed"
              style={{ borderColor: 'var(--border)', color: 'var(--text-muted)' }}
            >
              还没有绑定任何设备公钥。可直接点击上方「本地生成密钥对」或使用 CLI 生成后粘贴公钥。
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
                      disabled={deletingKeyIds.has(k.id)}
                      onClick={() => void handleDelete(k.id, k.label)}
                      className="btn-danger inline-flex flex-1 items-center justify-center gap-1 px-2.5 py-1.5 text-xs sm:flex-none"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                      {deletingKeyIds.has(k.id) ? '删除中...' : '删除'}
                    </button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>

      {/* Right: CLI Guide */}
      <div className="min-w-0 space-y-4 lg:col-span-2">
        <div className="panel-card p-4 sm:p-5">
          <div className="mb-3 flex items-center gap-2">
            <BookOpen className="h-4 w-4" style={{ color: 'var(--accent-text)' }} />
            <h3 className="text-sm font-semibold">CLI 生成与 Mihomo 使用引导</h3>
          </div>

          <ol className="space-y-4 text-xs leading-relaxed" style={{ color: 'var(--text-secondary)' }}>
            <li>
              <p className="font-semibold" style={{ color: 'var(--text)' }}>
                1. 方式 A：直接用左侧「浏览器本地生成」（推荐手机端）
              </p>
              <p className="mt-1" style={{ color: 'var(--text-muted)' }}>
                点击「本地生成密钥对」后，先复制/下载私钥（或直接复制已填入私钥的 Mihomo 片段），再点「仅提交公钥并绑定」，最后点击「清除」即可。
              </p>
            </li>

            <li>
              <p className="font-semibold" style={{ color: 'var(--text)' }}>
                2. 方式 B：命令行本地生成（最高隔离度）
              </p>
              <p className="mt-1" style={{ color: 'var(--text-muted)' }}>
                私钥完全脱离浏览器，在每台设备本地生成后将公钥 <code>age1pq1...</code> 粘贴绑定：
              </p>
              <div className="panel-subtle mt-2 p-3">
                <div className="mb-1.5 flex justify-end">
                  <CopyButton text="mihomo age keygen-pq" label="复制命令" />
                </div>
                <CodeBlock code={keygenCmd} language="bash" framed={false} className="text-[11px]" />
              </div>
            </li>

            <li>
              <p className="font-semibold" style={{ color: 'var(--text)' }}>
                3. 在 Mihomo 客户端配置 proxy-providers
              </p>
              <p className="mt-1" style={{ color: 'var(--text-muted)' }}>
                将配置片段加入你的 Mihomo 配置，填入本机私钥 <code>age-secret-key</code>，然后在代理组中用{' '}
                <code>use: [my-nodes]</code> 引用即可。也可通过环境变量 <code>CLASH_AGE_SECRET_KEY</code> 全局提供私钥。
              </p>
            </li>

            <li>
              <p className="font-semibold" style={{ color: 'var(--text)' }}>
                4. 本地命令行快速验真（可选）
              </p>
              <div className="panel-subtle mt-2 p-3">
                <div className="mb-1.5 flex justify-end">
                  <CopyButton text={verifyCmd} label="复制命令" />
                </div>
                <CodeBlock code={verifyCmd} language="bash" framed={false} className="text-[11px]" />
              </div>
            </li>
          </ol>
        </div>

        {/* Cloudflare Access Passkey enrollment guide (visible only post-auth) */}
        <div className="panel-card p-4 sm:p-5">
          <div className="mb-2 flex items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <Fingerprint className="h-4 w-4 shrink-0" style={{ color: 'var(--accent-text)' }} />
              <h3 className="text-sm font-semibold">Passkey 无密码快捷登录</h3>
            </div>
            <span
              className="shrink-0 rounded-full px-2 py-0.5 text-[10px] font-medium"
              style={{
                backgroundColor: 'var(--accent-soft)',
                border: '1px solid var(--accent-border)',
                color: 'var(--accent-text)',
              }}
            >
              Cloudflare 边缘托管
            </span>
          </div>

          <p className="text-xs leading-relaxed" style={{ color: 'var(--text-muted)' }}>
            绑定后可用 Face ID / Touch ID / Windows Hello 或硬件密钥免邮件验证码直接登录，凭证由 Cloudflare Access 原生校验，不暴露站点源站。
          </p>

          <ol className="mt-3 space-y-2 text-xs leading-relaxed" style={{ color: 'var(--text-secondary)' }}>
            <li>
              <span className="font-semibold" style={{ color: 'var(--text)' }}>1.</span>{' '}
              点击下方按钮退出当前会话，返回 Cloudflare Access 登录页；
            </li>
            <li>
              <span className="font-semibold" style={{ color: 'var(--text)' }}>2.</span>{' '}
              选择 <code className="panel-subtle px-1 py-0.5 text-[11px]">Sign in with a passkey</code> →{' '}
              <code className="panel-subtle px-1 py-0.5 text-[11px]">Don&apos;t have a passkey?</code>；
            </li>
            <li>
              <span className="font-semibold" style={{ color: 'var(--text)' }}>3.</span>{' '}
              输入当前邮箱完成一次 6 位邮件验证码（OTP）验证；
            </li>
            <li>
              <span className="font-semibold" style={{ color: 'var(--text)' }}>4.</span>{' '}
              命名并点击 <code className="panel-subtle px-1 py-0.5 text-[11px]">Add passkey</code>，后续访问将自动弹出系统 Passkey 认证。
            </li>
          </ol>

          <button
            type="button"
            onClick={onLogoutForPasskey}
            className="btn-secondary mt-4 inline-flex w-full items-center justify-center gap-1.5 px-3.5 py-2 text-xs"
          >
            <LogOut className="h-3.5 w-3.5 shrink-0" />
            退出当前会话并前往绑定 Passkey
          </button>
        </div>
      </div>
    </div>
  )
}
