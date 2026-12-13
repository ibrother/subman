import { x25519 } from '@noble/curves/ed25519.js'
import { shake256 } from '@noble/hashes/sha3.js'
import { ml_kem768 } from '@noble/post-quantum/ml-kem.js'

const BECH32_CHARSET = 'qpzry9x8gf2tvdw0s3jn54khce6mua7l'
const BECH32_GENERATOR = [0x3b6a57b2, 0x26508e6d, 0x1ea119fa, 0x3d4233dd, 0x2a1462b3]

function polymod(values: number[]): number {
  let chk = 1
  for (const v of values) {
    const top = chk >>> 25
    chk = ((chk & 0x1ffffff) << 5) ^ v
    for (let i = 0; i < 5; i++) {
      if ((top >>> i) & 1) {
        chk ^= BECH32_GENERATOR[i]
      }
    }
  }
  return chk >>> 0
}

function hrpExpand(hrp: string): number[] {
  const lower = hrp.toLowerCase()
  const out: number[] = []
  for (let i = 0; i < lower.length; i++) {
    out.push(lower.charCodeAt(i) >>> 5)
  }
  out.push(0)
  for (let i = 0; i < lower.length; i++) {
    out.push(lower.charCodeAt(i) & 31)
  }
  return out
}

function createChecksum(hrp: string, data: number[]): number[] {
  const values = [...hrpExpand(hrp), ...data, 0, 0, 0, 0, 0, 0]
  const mod = (polymod(values) ^ 1) >>> 0
  const ret: number[] = []
  for (let p = 0; p < 6; p++) {
    ret.push((mod >>> (5 * (5 - p))) & 31)
  }
  return ret
}

function convertBits8to5(data: Uint8Array): number[] {
  const out: number[] = []
  let acc = 0
  let bits = 0
  for (let i = 0; i < data.length; i++) {
    acc = (acc << 8) | data[i]
    bits += 8
    while (bits >= 5) {
      bits -= 5
      out.push((acc >>> bits) & 31)
    }
  }
  if (bits > 0) {
    out.push((acc << (5 - bits)) & 31)
  }
  return out
}

function bech32Encode(hrp: string, data: Uint8Array, uppercase = false): string {
  const words = convertBits8to5(data)
  const combined = [...words, ...createChecksum(hrp, words)]
  let encoded = hrp.toLowerCase() + '1'
  for (const w of combined) {
    encoded += BECH32_CHARSET[w]
  }
  return uppercase ? encoded.toUpperCase() : encoded
}

export interface AgePQKeyPair {
  publicKey: string
  secretKey: string
  createdAt: string
}

/**
 * Derives an age mlkem768-x25519 keypair from a 32-byte seed, byte-for-byte compatible
 * with filippo.io/age v1.3+/v1.4+ (HybridIdentity / HybridRecipient) and Mihomo.
 */
export function deriveAgePQKeyPairFromSeed(seed: Uint8Array): AgePQKeyPair {
  if (seed.length !== 32) {
    throw new Error('age PQ seed must be 32 bytes')
  }

  // Matches filippo.io/hpke MLKEM768X25519 NewPrivateKey (X-Wing):
  // SHAKE256(seed) -> 64-byte ML-KEM-768 seed || 32-byte X25519 private scalar
  const expanded = shake256(seed, { dkLen: 96 })
  const seedPQ = expanded.subarray(0, 64)
  const seedX = expanded.subarray(64, 96)

  try {
    const { publicKey: pkPQ } = ml_kem768.keygen(seedPQ)
    const pkX = x25519.getPublicKey(seedX)

    const pubBytes = new Uint8Array(pkPQ.length + pkX.length)
    pubBytes.set(pkPQ, 0)
    pubBytes.set(pkX, pkPQ.length)

    const publicKey = bech32Encode('age1pq', pubBytes, false)
    const secretKey = bech32Encode('age-secret-key-pq-', seed, true)

    return {
      publicKey,
      secretKey,
      createdAt: new Date().toISOString(),
    }
  } finally {
    expanded.fill(0)
  }
}

/**
 * Generates a fresh post-quantum age mlkem768-x25519 keypair entirely in browser memory
 * using Web Crypto CSPRNG (window.crypto.getRandomValues). The secret key never leaves the device.
 */
export function generateAgePQKeyPair(): AgePQKeyPair {
  const seed = new Uint8Array(32)
  globalThis.crypto.getRandomValues(seed)
  try {
    return deriveAgePQKeyPairFromSeed(seed)
  } finally {
    seed.fill(0)
  }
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
