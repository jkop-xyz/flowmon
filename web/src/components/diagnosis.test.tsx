// @vitest-environment jsdom
import { cleanup, render, screen, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { Diagnosis, TestOutcome } from "@/components/diagnosis"
import { testStorage, type Diagnosis as DiagnosisData, type DiagnosisCode } from "@/lib/api"
import type { DiagnosisFixes } from "@/lib/diagnosis"

afterEach(cleanup)

const show = (d: DiagnosisData, fixes?: DiagnosisFixes, cause?: string) =>
  render(
    <MemoryRouter>
      <ConfirmProvider>
        <Diagnosis diagnosis={d} fixes={fixes} cause={cause} />
      </ConfirmProvider>
    </MemoryRouter>,
  )

const clash: DiagnosisData = {
  code: "port_in_use",
  params: {
    port: "5514",
    proto: "udp",
    owner_source_id: "a1",
    owner_source_name: "Network devices",
    owner_source_kind: "syslog",
    owner_source_kind_title: "Syslog",
  },
  raw: "UDP :5514: listen udp :5514: bind: address already in use",
}

const headlines: [DiagnosisCode, Record<string, string>, RegExp][] = [
  ["port_in_use", clash.params!, /UDP port 5514 is already used by your Syslog source Network devices/],
  ["port_in_use", { port: "514", proto: "tcp" }, /TCP port 514 is already in use/],
  ["port_denied", { port: "514", proto: "tcp" }, /Flowmon isn't allowed to listen on TCP port 514/],
  ["connection_refused", { host: "127.0.0.1", port: "8080" }, /Nothing answers at 127\.0\.0\.1:8080/],
  ["timeout", { host: "192.0.2.1" }, /192\.0\.2\.1 didn't answer in time/],
  ["credentials_rejected", {}, /The login was refused/],
  ["dns_failed", { host: "ntfy.invalid" }, /Couldn't find ntfy\.invalid/],
  ["tls", { host: "ntfy.example", reason: "unknown_authority" }, /ntfy\.example's certificate isn't trusted/],
  ["tls", { host: "ntfy.example", reason: "expired" }, /ntfy\.example's certificate has expired/],
  ["tls", { host: "ntfy.example", reason: "hostname_mismatch" }, /certificate is for another name/],
  ["unreachable", { host: "198.51.100.9" }, /Can't reach 198\.51\.100\.9/],
  ["no_lines", { minutes: "1" }, /No lines for 1 minute$/],
  ["no_lines", { minutes: "9" }, /No lines for 9 minutes/],
]

describe("Diagnosis", () => {
  it.each(headlines)("words %s in Flowmon's own words", (code, params, headline) => {
    show({ code, params, raw: "the raw error" })
    expect(screen.getByRole("group", { name: headline })).toBeTruthy()
    // The raw text is there, but behind Technical details.
    expect(screen.getByText("Technical details")).toBeTruthy()
    expect(screen.getByText("the raw error").closest("details")).toBeTruthy()
  })

  it("shows an unknown error's raw text, so nothing is hidden", () => {
    show({ code: "unknown", raw: "snmp: walking 1.3.6: something odd" })
    expect(screen.getByText("Something went wrong")).toBeTruthy()
    const raw = screen.getByText("snmp: walking 1.3.6: something odd")
    expect(raw.closest("details")).toBeNull()
  })

  it("reads a code it doesn't know as unknown", () => {
    show({ code: "from_a_newer_server" as DiagnosisCode, raw: "a new kind of failure" })
    expect(screen.getByText("Something went wrong")).toBeTruthy()
    expect(screen.getByText("a new kind of failure")).toBeTruthy()
  })

  it("opens Technical details to show the raw error", async () => {
    show(clash)
    const details = screen.getByText("Technical details").closest("details")!
    expect(details.open).toBe(false)
    await userEvent.click(screen.getByText("Technical details"))
    expect(details.open).toBe(true)
    expect(within(details).getByText(clash.raw)).toBeTruthy()
  })

  it("gives a viewer the diagnosis without the edit actions", () => {
    show(clash)
    expect(screen.queryByRole("button", { name: "Change the port" })).toBeNull()
    expect(screen.queryByRole("button", { name: "Turn off" })).toBeNull()
    // Going to the Source that holds the port is no edit.
    expect(screen.getByRole("link", { name: "Open Network devices" }).getAttribute("href")).toBe("/sources?syslog=a1#kind-syslog")
  })

  it("offers the fixes the page can act on", async () => {
    const focus = vi.fn()
    const run = vi.fn()
    show(clash, { focus, turnOff: { name: "Old access point", run } })
    await userEvent.click(screen.getByRole("button", { name: "Change the port" }))
    expect(focus).toHaveBeenCalledWith("port")

    await userEvent.click(screen.getByRole("button", { name: "Turn off" }))
    // It asks first.
    expect(run).not.toHaveBeenCalled()
    const dialog = await screen.findByRole("alertdialog")
    expect(within(dialog).getByText("Turn off Old access point?")).toBeTruthy()
    await userEvent.click(within(dialog).getByRole("button", { name: "Turn off" }))
    expect(run).toHaveBeenCalledOnce()
  })

  it("points each code at its setting", async () => {
    const focus = vi.fn()
    for (const [code, label, setting] of [
      ["connection_refused", "Check the address", "address"],
      ["credentials_rejected", "Edit credentials", "credentials"],
    ] as const) {
      const { unmount } = show({ code, params: { host: "127.0.0.1", port: "1" }, raw: "x" }, { focus })
      await userEvent.click(screen.getByRole("button", { name: label }))
      expect(focus).toHaveBeenLastCalledWith(setting)
      unmount()
    }
  })

  it("keeps a producer's own cause, with the raw error behind Technical details", () => {
    show(
      { code: "connection_refused", params: { host: "127.0.0.1", port: "9000" }, raw: "dial tcp 127.0.0.1:9000: connect: connection refused" },
      undefined,
      "Couldn't reach 127.0.0.1:9000. Check the host and port.",
    )
    expect(screen.getByText("Couldn't reach 127.0.0.1:9000. Check the host and port.")).toBeTruthy()
    expect(screen.getByText(/connect: connection refused/).closest("details")).toBeTruthy()
  })

  it.each([
    ["too-old", "ClickHouse 22.3.1 is too old. Flowmon needs 23.8 or newer.", "The server is too old"],
    ["missing-right", 'The user "flowmon" can sign in but isn\'t allowed to create a table. Grant it CREATE TABLE.', "The user is missing a right"],
    ["failed", "The saved password can't be decrypted (secret.key changed). Add the connection again.", "The test failed"],
  ])("says a %s storage test with no diagnosis once, under a headline of its own", async (outcome, message, headline) => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ outcome, message }), { status: 200 })))
    try {
      const answer = await testStorage({ engine: "clickhouse", values: {} })
      render(
        <MemoryRouter>
          <ConfirmProvider>
            <TestOutcome answer={answer} />
          </ConfirmProvider>
        </MemoryRouter>,
      )
    } finally {
      vi.unstubAllGlobals()
    }
    expect(screen.getByRole("group", { name: headline })).toBeTruthy()
    expect(screen.getAllByText(message)).toHaveLength(1)
    expect(screen.queryByText("Technical details")).toBeNull()
    expect(screen.queryByText("Something went wrong")).toBeNull()
  })

  it("keeps Technical details for a diagnosis the producer worded itself", () => {
    show({ code: "unknown", raw: "code: 497, user lacks SELECT" }, undefined, "The user can't read the table.")
    expect(screen.getByText("Technical details")).toBeTruthy()
  })
})
