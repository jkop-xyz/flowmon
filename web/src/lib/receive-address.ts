import type { ListenerStatus } from "@/lib/api"

/**
 * The address a sender is given. systemd-journal-upload adds ":19532" when the part of its URL after
 * the scheme has no ":", which would land in the middle of the path and make the key wrong, so a kind
 * that carries its key in the path always gets an explicit port: 443 or 80 from the scheme.
 */
export function receiveAddress(base: string, receivePath: string, keyInPath: boolean): string {
  const trimmed = base.replace(/\/+$/, "")
  if (!keyInPath) return `${trimmed}${receivePath}`
  try {
    const u = new URL(trimmed)
    const port = u.port || (u.protocol === "https:" ? "443" : "80")
    return `${u.protocol}//${u.hostname}:${port}${u.pathname.replace(/\/+$/, "")}${receivePath}`
  } catch {
    return `${trimmed}${receivePath}`
  }
}

const bracketed = (host: string) => (host.includes(":") && !host.startsWith("[") ? `[${host}]` : host)
const isLoopback = (host: string) => host === "localhost" || host === "::1" || host === "[::1]" || /^127\./.test(host)

/**
 * Where a router sends its Flows. `address` is the collector's own listener address when it names one.
 * A listener on every address (":2055", "0.0.0.0", "::") doesn't say which address the router can reach,
 * so only the port is certain; `pageHost` is then the address this page was opened at, a guess that holds
 * only when that is the collector machine itself (not a reverse proxy, and not localhost).
 */
export type SendTarget = { port: string; address?: string; pageHost?: string }

/** A listener as the collector reports it, "host:port/udp": its host without brackets ("" or a wildcard on every address) and port. */
function listenerParts(address: string) {
  const listen = address.replace(/\/\w+$/, "")
  const at = listen.lastIndexOf(":")
  return { host: listen.slice(0, at).replace(/^\[|\]$/g, ""), port: listen.slice(at + 1) }
}

const everyAddress = (host: string) => ["", "0.0.0.0", "::"].includes(host)

export function sendTarget(listeners: ListenerStatus[], host = window.location.hostname): SendTarget | undefined {
  if (!listeners[0]) return undefined
  const { host: listenHost, port } = listenerParts(listeners[0].address)
  if (!port) return undefined
  if (!everyAddress(listenHost)) return { port, address: `${bracketed(listenHost)}:${port}` }
  return { port, pageHost: host && !isLoopback(host) ? `${bracketed(host)}:${port}` : undefined }
}

/** What a collector port is by convention, for a router's export settings; Flowmon reads either on any port. */
const portProtocol: Record<string, string> = { "2055": "NetFlow", "4739": "IPFIX" }

/**
 * Where to point a router's flow export, in words: "this server's address, UDP port 2055 (NetFlow)
 * or 4739 (IPFIX)". Listeners on one address name it; listeners on every address leave the host to
 * the Public URL when one is set. Undefined when nothing listens.
 */
export function flowDestination(listeners: ListenerStatus[], publicUrl = ""): string | undefined {
  const parts = listeners.map((l) => listenerParts(l.address)).filter((p) => p.port)
  if (parts.length === 0) return undefined
  const ports = [...new Set(parts.map((p) => p.port))].map((p) => (portProtocol[p] ? `${p} (${portProtocol[p]})` : p))
  const hosts = [...new Set(parts.map((p) => p.host))]
  const host = hosts.length === 1 && !everyAddress(hosts[0]) ? bracketed(hosts[0]) : publicHost(publicUrl) || "this server's address"
  return `${host}, UDP port ${ports.join(" or ")}`
}

/** The host of the Public URL, "" when it isn't set or isn't a URL. */
function publicHost(publicUrl: string) {
  try {
    return publicUrl ? new URL(publicUrl).hostname : ""
  } catch {
    return ""
  }
}
