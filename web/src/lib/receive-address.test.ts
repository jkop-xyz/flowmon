import { describe, expect, it } from "vitest"

import type { ListenerStatus } from "@/lib/api"
import { flowDestination, receiveAddress, sendTarget } from "./receive-address"

const listening = (address: string) => [{ address }] as ListenerStatus[]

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

describe("sendTarget", () => {
  it("gives the listener's own address when it names one", () => {
    expect(sendTarget(listening("192.0.2.5:2055/udp"), "flowmon.example.test")).toEqual({ port: "2055", address: "192.0.2.5:2055" })
  })
  it("brackets an IPv6 listener address", () => {
    expect(sendTarget(listening("[2001:db8::1]:2055/udp"), "localhost")).toEqual({ port: "2055", address: "[2001:db8::1]:2055" })
  })
  it.each([":2055/udp", "0.0.0.0:2055/udp", "[::]:2055/udp"])("offers only the port for a listener on every address (%s) opened at localhost", (listen) => {
    expect(sendTarget(listening(listen), "localhost")).toEqual({ port: "2055", pageHost: undefined })
    expect(sendTarget(listening(listen), "127.0.0.1")).toEqual({ port: "2055", pageHost: undefined })
    expect(sendTarget(listening(listen), "::1")).toEqual({ port: "2055", pageHost: undefined })
  })
  it("offers the page's host only as a guess, behind a proxy or not", () => {
    expect(sendTarget(listening("[::]:2055/udp"), "flowmon.example.test")).toEqual({ port: "2055", pageHost: "flowmon.example.test:2055" })
    expect(sendTarget(listening(":2055/udp"), "2001:db8::7")).toEqual({ port: "2055", pageHost: "[2001:db8::7]:2055" })
  })
  it("has nothing without a listener", () => {
    expect(sendTarget([], "localhost")).toBeUndefined()
  })
})

describe("flowDestination", () => {
  const defaults = [{ address: "[::]:2055/udp" }, { address: "[::]:4739/udp" }] as ListenerStatus[]

  it("names this server's address and each port with what it is by convention, not a socket", () => {
    expect(flowDestination(defaults)).toBe("this server's address, UDP port 2055 (NetFlow) or 4739 (IPFIX)")
    expect(flowDestination(listening("0.0.0.0:9995/udp"))).toBe("this server's address, UDP port 9995")
  })

  it("uses the Public URL's host when one is set", () => {
    expect(flowDestination(defaults, "https://flowmon.example.test/flowmon")).toBe(
      "flowmon.example.test, UDP port 2055 (NetFlow) or 4739 (IPFIX)",
    )
    expect(flowDestination(defaults, "http://[2001:db8::5]:8080")).toBe("[2001:db8::5], UDP port 2055 (NetFlow) or 4739 (IPFIX)")
  })

  it("names the address the listeners are on when they share one", () => {
    expect(flowDestination([{ address: "192.0.2.5:2055/udp" }, { address: "192.0.2.5:4739/udp" }] as ListenerStatus[], "https://flowmon.example.test")).toBe(
      "192.0.2.5, UDP port 2055 (NetFlow) or 4739 (IPFIX)",
    )
  })

  it("says nothing when nothing listens", () => {
    expect(flowDestination([])).toBeUndefined()
  })
})
