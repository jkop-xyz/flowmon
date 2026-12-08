/**
 * A small QR Code encoder: byte mode, error correction level M, versions 1 to 10 (up to 213 bytes).
 * Enough for the otpauth:// address of an authenticator app. It follows ISO/IEC 18004.
 */

const MAX_VERSION = 10
// Per version 1..10, for level M.
const ECC_PER_BLOCK = [10, 16, 26, 18, 24, 16, 18, 22, 22, 26]
const BLOCKS = [1, 1, 1, 2, 2, 4, 4, 4, 5, 5]
const ALIGNMENT = [[], [6, 18], [6, 22], [6, 26], [6, 30], [6, 34], [6, 22, 38], [6, 24, 42], [6, 26, 46], [6, 28, 50]]
const FORMAT_LEVEL_M = 0

/** Modules left for data and error correction once the function patterns are drawn. */
function rawModules(version: number): number {
  let result = (16 * version + 128) * version + 64
  if (version >= 2) {
    const align = Math.floor(version / 7) + 2
    result -= (25 * align - 10) * align - 55
    if (version >= 7) result -= 36
  }
  return result
}

function rawCodewords(version: number): number {
  return Math.floor(rawModules(version) / 8)
}

/** Data bytes version v (1 to 10) holds, before error correction. */
function dataCodewords(version: number): number {
  return rawCodewords(version) - ECC_PER_BLOCK[version - 1]! * BLOCKS[version - 1]!
}

export type QrCode = { size: number; modules: boolean[][] }

/** Encodes text as a QR Code. Throws when it doesn't fit in version 10. */
export function encodeQr(text: string): QrCode {
  const bytes = new TextEncoder().encode(text)
  let version = 1
  while (version <= MAX_VERSION && bytes.length > capacity(version)) version++
  if (version > MAX_VERSION) throw new Error("QR code: text too long")

  const bits: number[] = []
  const push = (value: number, count: number) => {
    for (let i = count - 1; i >= 0; i--) bits.push((value >>> i) & 1)
  }
  push(0b0100, 4)
  push(bytes.length, version <= 9 ? 8 : 16)
  for (const b of bytes) push(b, 8)
  const total = dataCodewords(version) * 8
  push(0, Math.min(4, total - bits.length))
  push(0, (8 - (bits.length % 8)) % 8)
  for (let pad = 0xec; bits.length < total; pad ^= 0xec ^ 0x11) push(pad, 8)
  const data: number[] = []
  for (let i = 0; i < bits.length; i += 8) data.push(parseInt(bits.slice(i, i + 8).join(""), 2))

  return draw(version, interleave(version, data))
}

/** Bytes that fit in a version at level M in byte mode: the mode and count take their bits first. */
function capacity(version: number): number {
  return Math.floor((dataCodewords(version) * 8 - 4 - (version <= 9 ? 8 : 16)) / 8)
}

// --- Reed-Solomon over GF(256), polynomial 0x11D ---

function gfMultiply(x: number, y: number): number {
  let z = 0
  for (let i = 7; i >= 0; i--) {
    z = (z << 1) ^ ((z >>> 7) * 0x11d)
    z ^= ((y >>> i) & 1) * x
  }
  return z
}

function generator(degree: number): number[] {
  const result = new Array<number>(degree).fill(0)
  result[degree - 1] = 1
  let root = 1
  for (let i = 0; i < degree; i++) {
    for (let j = 0; j < degree; j++) {
      result[j] = gfMultiply(result[j]!, root)
      if (j + 1 < degree) result[j] = result[j]! ^ result[j + 1]!
    }
    root = gfMultiply(root, 0x02)
  }
  return result
}

function remainder(data: number[], gen: number[]): number[] {
  const result = new Array<number>(gen.length).fill(0)
  for (const b of data) {
    const factor = b ^ result.shift()!
    result.push(0)
    gen.forEach((coef, i) => {
      result[i] = result[i]! ^ gfMultiply(coef, factor)
    })
  }
  return result
}

function interleave(version: number, data: number[]): number[] {
  const blocks = BLOCKS[version - 1]!
  const eccLen = ECC_PER_BLOCK[version - 1]!
  const raw = rawCodewords(version)
  const shortBlocks = blocks - (raw % blocks)
  const shortLen = Math.floor(raw / blocks) - eccLen
  const gen = generator(eccLen)
  const dataBlocks: number[][] = []
  const eccBlocks: number[][] = []
  for (let i = 0, k = 0; i < blocks; i++) {
    const len = shortLen + (i < shortBlocks ? 0 : 1)
    const block = data.slice(k, k + len)
    k += len
    dataBlocks.push(block)
    eccBlocks.push(remainder(block, gen))
  }
  const out: number[] = []
  for (let i = 0; i <= shortLen; i++) {
    for (const block of dataBlocks) if (i < block.length) out.push(block[i]!)
  }
  for (let i = 0; i < eccLen; i++) for (const block of eccBlocks) out.push(block[i]!)
  return out
}

// --- Drawing ---

function bit(value: number, i: number): boolean {
  return ((value >>> i) & 1) !== 0
}

function draw(version: number, codewords: number[]): QrCode {
  const size = 17 + 4 * version
  const modules = Array.from({ length: size }, () => new Array<boolean>(size).fill(false))
  const reserved = Array.from({ length: size }, () => new Array<boolean>(size).fill(false))
  const set = (x: number, y: number, dark: boolean) => {
    modules[y]![x] = dark
    reserved[y]![x] = true
  }

  for (let i = 0; i < size; i++) {
    set(6, i, i % 2 === 0)
    set(i, 6, i % 2 === 0)
  }
  const finder = (cx: number, cy: number) => {
    for (let dy = -4; dy <= 4; dy++) {
      for (let dx = -4; dx <= 4; dx++) {
        const dist = Math.max(Math.abs(dx), Math.abs(dy))
        const x = cx + dx
        const y = cy + dy
        if (x >= 0 && x < size && y >= 0 && y < size) set(x, y, dist !== 2 && dist !== 4)
      }
    }
  }
  finder(3, 3)
  finder(size - 4, 3)
  finder(3, size - 4)
  const positions = ALIGNMENT[version - 1]!
  positions.forEach((py, i) =>
    positions.forEach((px, j) => {
      const atFinder = (i === 0 && j === 0) || (i === 0 && j === positions.length - 1) || (i === positions.length - 1 && j === 0)
      if (atFinder) return
      for (let dy = -2; dy <= 2; dy++) for (let dx = -2; dx <= 2; dx++) set(px + dx, py + dy, Math.max(Math.abs(dx), Math.abs(dy)) !== 1)
    }),
  )
  drawFormat(0, size, set) // reserves the areas; drawn again with the chosen mask
  if (version >= 7) {
    let rem = version
    for (let i = 0; i < 12; i++) rem = (rem << 1) ^ ((rem >>> 11) * 0x1f25)
    const bits = (version << 12) | rem
    for (let i = 0; i < 18; i++) {
      const a = size - 11 + (i % 3)
      const b = Math.floor(i / 3)
      set(a, b, bit(bits, i))
      set(b, a, bit(bits, i))
    }
  }

  // Place the codewords in the zigzag the standard describes.
  let k = 0
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5
    for (let vert = 0; vert < size; vert++) {
      for (let j = 0; j < 2; j++) {
        const x = right - j
        const upward = ((right + 1) & 2) === 0
        const y = upward ? size - 1 - vert : vert
        if (!reserved[y]![x] && k < codewords.length * 8) {
          modules[y]![x] = bit(codewords[k >>> 3]!, 7 - (k & 7))
          k++
        }
      }
    }
  }

  let best = 0
  let bestPenalty = Infinity
  for (let mask = 0; mask < 8; mask++) {
    applyMask(modules, reserved, mask)
    drawFormat(mask, size, (x, y, d) => (modules[y]![x] = d))
    const p = penalty(modules)
    if (p < bestPenalty) {
      best = mask
      bestPenalty = p
    }
    applyMask(modules, reserved, mask) // undo
  }
  applyMask(modules, reserved, best)
  drawFormat(best, size, (x, y, d) => (modules[y]![x] = d))
  return { size, modules }
}

function drawFormat(mask: number, size: number, set: (x: number, y: number, dark: boolean) => void) {
  const data = (FORMAT_LEVEL_M << 3) | mask
  let rem = data
  for (let i = 0; i < 10; i++) rem = (rem << 1) ^ ((rem >>> 9) * 0x537)
  const bits = ((data << 10) | rem) ^ 0x5412
  for (let i = 0; i <= 5; i++) set(8, i, bit(bits, i))
  set(8, 7, bit(bits, 6))
  set(8, 8, bit(bits, 7))
  set(7, 8, bit(bits, 8))
  for (let i = 9; i < 15; i++) set(14 - i, 8, bit(bits, i))
  for (let i = 0; i < 8; i++) set(size - 1 - i, 8, bit(bits, i))
  for (let i = 8; i < 15; i++) set(8, size - 15 + i, bit(bits, i))
  set(8, size - 8, true)
}

function applyMask(modules: boolean[][], reserved: boolean[][], mask: number) {
  modules.forEach((row, y) =>
    row.forEach((_, x) => {
      if (reserved[y]![x]) return
      const invert = [
        (x + y) % 2 === 0,
        y % 2 === 0,
        x % 3 === 0,
        (x + y) % 3 === 0,
        (Math.floor(x / 3) + Math.floor(y / 2)) % 2 === 0,
        ((x * y) % 2) + ((x * y) % 3) === 0,
        (((x * y) % 2) + ((x * y) % 3)) % 2 === 0,
        (((x + y) % 2) + ((x * y) % 3)) % 2 === 0,
      ][mask]!
      if (invert) row[x] = !row[x]
    }),
  )
}

/** How badly a pattern would confuse a scanner, per the standard's four rules. */
function penalty(m: boolean[][]): number {
  const size = m.length
  let result = 0
  const lines: boolean[][] = [...m, ...m.map((_, x) => m.map((row) => row[x]!))]
  for (const line of lines) {
    let run = 1
    for (let i = 1; i <= size; i++) {
      if (i < size && line[i] === line[i - 1]) run++
      else {
        if (run >= 5) result += run - 2
        run = 1
      }
    }
    const text = line.map((d) => (d ? "1" : "0")).join("")
    for (const pattern of ["10111010000", "00001011101"]) {
      for (let at = text.indexOf(pattern); at >= 0; at = text.indexOf(pattern, at + 1)) result += 40
    }
  }
  for (let y = 0; y < size - 1; y++) {
    for (let x = 0; x < size - 1; x++) {
      const c = m[y]![x]
      if (c === m[y]![x + 1] && c === m[y + 1]![x] && c === m[y + 1]![x + 1]) result += 3
    }
  }
  const dark = m.flat().filter(Boolean).length
  result += Math.floor(Math.abs(dark * 20 - size * size * 10) / (size * size)) * 10
  return result
}

/** The code as an SVG path of unit squares, with a four-module quiet zone around it. */
export function qrPath(code: QrCode): { path: string; viewBox: string } {
  const border = 4
  const parts: string[] = []
  code.modules.forEach((row, y) =>
    row.forEach((dark, x) => {
      if (dark) parts.push(`M${x + border},${y + border}h1v1h-1z`)
    }),
  )
  const n = code.size + 2 * border
  return { path: parts.join(""), viewBox: `0 0 ${n} ${n}` }
}
