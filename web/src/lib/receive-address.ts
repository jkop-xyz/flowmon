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

/** Where a router sends its Flows: the host this page was opened at, on the port the collector listens on. */
export function sendTarget(listeners: ListenerStatus[], host = window.location.hostname): string | undefined {
  const port = listeners[0]?.address.split(":").at(-1)
  if (!port) return undefined
  return `${host.includes(":") ? `[${host}]` : host}:${port}`
}
