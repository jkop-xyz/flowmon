import { describe, expect, it } from "vitest"

import { receiveAddress } from "./receive-address"

describe("receiveAddress", () => {
  it("leaves a header-authenticated address alone", () => {
    expect(receiveAddress("https://flowmon.example.test/", "/otlp", false)).toBe("https://flowmon.example.test/otlp")
  })
  it("adds the scheme's port when the key is in the path", () => {
    expect(receiveAddress("https://flowmon.example.test", "/journal", true)).toBe(
      "https://flowmon.example.test:443/journal",
    )
    expect(receiveAddress("http://192.0.2.10", "/journal", true)).toBe("http://192.0.2.10:80/journal")
  })
  it("keeps a port that is there, and drops trailing slashes", () => {
    expect(receiveAddress("http://192.0.2.10:8080//", "/journal", true)).toBe("http://192.0.2.10:8080/journal")
  })
  it("keeps a path prefix", () => {
    expect(receiveAddress("https://example.test/flowmon/", "/journal", true)).toBe(
      "https://example.test:443/flowmon/journal",
    )
  })
})
