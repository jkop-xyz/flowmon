import { describe, expect, it } from "vitest"

import { encodeQr, qrPath } from "@/lib/qr"

const uri = "otpauth://totp/Flowmon:ann?secret=JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP&issuer=Flowmon&algorithm=SHA1&digits=6&period=30"

/** The 15 format bits next to the top-left finder, read the way a scanner does. */
function formatBits(modules: boolean[][]): number {
  let bits = 0
  for (let i = 0; i <= 5; i++) bits |= Number(modules[i]![8]) << i
  bits |= Number(modules[7]![8]) << 6
  bits |= Number(modules[8]![8]) << 7
  bits |= Number(modules[8]![7]) << 8
  for (let i = 9; i < 15; i++) bits |= Number(modules[8]![14 - i]) << i
  return bits
}

describe("encodeQr", () => {
  it("picks the smallest version that fits", () => {
    expect(encodeQr("hi").size).toBe(21)
    expect(encodeQr("x".repeat(15)).size).toBe(25) // version 2: 14 bytes fit in version 1 at level M
    expect(encodeQr(uri).size).toBe(45) // version 7
    expect(encodeQr("y".repeat(213)).size).toBe(57) // the largest this encoder makes
    expect(() => encodeQr("y".repeat(214))).toThrow()
  })

  it("draws the three finder patterns and the fixed dark module", () => {
    const { size, modules } = encodeQr(uri)
    for (const [x, y] of [
      [0, 0],
      [size - 7, 0],
      [0, size - 7],
    ] as const) {
      expect(modules[y]![x]).toBe(true)
      expect(modules[y + 3]![x + 3]).toBe(true)
      expect(modules[y + 1]![x + 1]).toBe(false)
      expect(modules[y + 6]![x + 6]).toBe(true)
    }
    expect(modules[size - 8]![8]).toBe(true)
  })

  it("writes format information a scanner can correct to a real mask", () => {
    const bits = formatBits(encodeQr(uri).modules) ^ 0x5412
    // The top five bits are level M (00) and the mask number; the rest is its BCH check.
    const data = bits >>> 10
    let rem = data
    for (let i = 0; i < 10; i++) rem = (rem << 1) ^ ((rem >>> 9) * 0x537)
    expect(bits & 0x3ff).toBe(rem & 0x3ff)
    expect(data >>> 3).toBe(0)
  })

  it("is the same every time and carries UTF-8", () => {
    expect(encodeQr(uri).modules).toEqual(encodeQr(uri).modules)
    expect(encodeQr("grüße ✓").size).toBeGreaterThan(0)
  })
})

describe("qrPath", () => {
  it("adds a four-module quiet zone", () => {
    const code = encodeQr("hi")
    expect(qrPath(code).viewBox).toBe(`0 0 ${code.size + 8} ${code.size + 8}`)
    expect(qrPath(code).path.startsWith("M")).toBe(true)
  })
})
