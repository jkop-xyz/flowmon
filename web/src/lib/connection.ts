import { healthQuery } from "@/lib/queries"
import type { QueryCache } from "@tanstack/react-query"

import { onlineManager } from "@tanstack/react-query"

import { ApiError, NetworkError } from "@/lib/api"

/**
 * Whether an error means the browser could not talk to Flowmon at all: the request never got an
 * answer (a network error), or a proxy in front answered for it (502, 504, or a 503 that is not
 * Flowmon's own JSON). A refusal Flowmon itself wrote, such as "the App Store isn't available",
 * is not: Flowmon is up.
 */
export function isUnreachable(error: unknown): boolean {
  if (error instanceof ApiError) return error.status === 502 || error.status === 504 || (error.status === 503 && !error.reported)
  // A cancelled request is not an outage, and neither is a bug in a query function: only a request that got no answer.
  return error instanceof NetworkError
}

/** Whether Flowmon's own App Store failure caused the error: Flowmon answered, with a 503 of its own. */
export function isAppStoreDown(error: unknown): boolean {
  return error instanceof ApiError && error.status === 503 && error.reported
}

/** What the app knows about reaching Flowmon. */
export type Connection = {
  /** When any request last succeeded, in ms; 0 before the first one. */
  lastOkAt: number
  /** The health check's newest answer was "unreachable", or the browser is offline. */
  unreachable: boolean
}

/**
 * Derived from the TanStack Query state, so no request is added for it. The health check is the
 * judge: one endpoint failing (a 502 on a single route) is that endpoint's problem, not Flowmon's.
 * Any query that fails as unreachable only asks for the health check at once (see the query
 * client), and the health check's newest outcome decides. A browser that is offline pauses
 * queries instead of failing them, so it counts as unreachable by itself.
 */
export function connectionOf(cache: QueryCache): Connection {
  let lastOkAt = 0
  for (const query of cache.getAll()) lastOkAt = Math.max(lastOkAt, query.state.dataUpdatedAt)
  const health = cache.find({ queryKey: healthQuery().queryKey, exact: true })?.state
  const healthDown = health?.status === "error" && isUnreachable(health.error)
  return { lastOkAt, unreachable: healthDown || !onlineManager.isOnline() }
}
