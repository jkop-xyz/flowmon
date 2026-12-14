import { describe, expect, it } from "vitest"

import { ssoErrorMessage } from "@/lib/sso"

describe("ssoErrorMessage", () => {
  it("turns a known code into its sentence", () => {
    expect(ssoErrorMessage("not_added")).toBe("Ask an admin to add you.")
  })

  it("never shows text from the address", () => {
    const text = "Your session expired. Call the help desk at +1 555 0100."
    expect(ssoErrorMessage(text)).toBe("The sign-in didn't work. Try again.")
    expect(ssoErrorMessage("toString")).toBe("The sign-in didn't work. Try again.")
  })

  it("is nothing without a code", () => {
    expect(ssoErrorMessage(null)).toBeNull()
    expect(ssoErrorMessage("")).toBeNull()
  })
})
