export interface AgePQKeyPair {
  publicKey: string
  secretKey: string
  createdAt: string
}

// Lazy-load FiloSottile/typage (age-encryption) into a dedicated async chunk (age-pq)
// so initial page load pays zero crypto bundle cost; preloadAgePQ() warms it on the
// existing hot HTTP/2/3 connection when idle or entering the Keys page.
let ageModulePromise: Promise<typeof import('age-encryption')> | null = null

const loadAge = () => {
  if (!ageModulePromise) {
    ageModulePromise = import('age-encryption').catch((err) => {
      ageModulePromise = null
      throw err
    })
  }
  return ageModulePromise
}

export function preloadAgePQ(): void {
  void loadAge().catch(() => {})
}

/**
 * Generates a fresh post-quantum age mlkem768-x25519 keypair entirely in browser memory
 * via official FiloSottile/typage (age-encryption). The secret key never leaves the device.
 */
export async function generateAgePQKeyPair(): Promise<AgePQKeyPair> {
  const { generateHybridIdentity, identityToRecipient } = await loadAge()
  const secretKey = await generateHybridIdentity()
  const publicKey = await identityToRecipient(secretKey)
  return {
    publicKey,
    secretKey,
    createdAt: new Date().toISOString(),
  }
}

/**
 * Encrypts UTF-8 plaintext into ASCII-armored age ciphertext for one or more PQ recipients.
 */
export async function encryptArmorPQ(plaintext: string, recipients: string[]): Promise<string> {
  const { Encrypter, armor } = await loadAge()
  const enc = new Encrypter()
  for (const r of recipients) {
    enc.addRecipient(r)
  }
  const raw = await enc.encrypt(plaintext)
  return armor.encode(raw)
}

/**
 * Decrypts ASCII-armored age ciphertext locally using a post-quantum secret key.
 */
export async function decryptArmorPQ(armored: string, secretKey: string): Promise<string> {
  const { Decrypter, armor } = await loadAge()
  const dec = new Decrypter()
  dec.addIdentity(secretKey)
  const raw = armor.decode(armored)
  return dec.decrypt(raw, 'text')
}

export function formatAgeKeyFile(kp: AgePQKeyPair, label?: string): string {
  const lines = [`# created: ${kp.createdAt}`]
  if (label && label.trim()) {
    lines.push(`# device: ${label.trim()}`)
  }
  lines.push(`# public key: ${kp.publicKey}`)
  lines.push(kp.secretKey)
  return lines.join('\n') + '\n'
}

export function guessDeviceLabel(): string {
  if (typeof navigator === 'undefined') return '我的设备'
  const ua = navigator.userAgent || ''
  if (/iPhone/i.test(ua)) return 'iPhone'
  if (/iPad/i.test(ua)) return 'iPad'
  if (/Android/i.test(ua)) return 'Android'
  if (/Macintosh|Mac OS X/i.test(ua)) return 'Mac'
  if (/Windows/i.test(ua)) return 'Windows'
  if (/Linux/i.test(ua)) return 'Linux'
  return '我的设备'
}
