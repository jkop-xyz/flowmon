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

export function sendTarget(listeners: ListenerStatus[], host = window.location.hostname): SendTarget | undefined {
  // The collector reports a listener as "host:port/udp".
  const listen = listeners[0]?.address.replace(/\/\w+$/, "")
  if (!listen) return undefined
  const at = listen.lastIndexOf(":")
  const port = listen.slice(at + 1)
  if (!port) return undefined
  const listenHost = listen.slice(0, at).replace(/^\[|\]$/g, "")
  if (!["", "0.0.0.0", "::"].includes(listenHost)) return { port, address: `${bracketed(listenHost)}:${port}` }
  return { port, pageHost: host && !isLoopback(host) ? `${bracketed(host)}:${port}` : undefined }
}
