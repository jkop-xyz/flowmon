import type { QueryCache } from "@tanstack/react-query"

import { ApiError } from "@/lib/api"

/**
 * Whether an error means the browser could not talk to Flowmon at all: the request never got an
 * answer (a network error), or a proxy in front answered for it (502, 504, or a 503 that is not
 * Flowmon's own JSON). A refusal Flowmon itself wrote, such as "the App Store isn't available",
 * is not: Flowmon is up.
 */
export function isUnreachable(error: unknown): boolean {
  if (error instanceof ApiError) return error.status === 502 || error.status === 504 || (error.status === 503 && !error.reported)
  // fetch() rejects with a TypeError when there is no connection; a cancelled request is not an outage.
  return error instanceof TypeError
}

/** Whether Flowmon's own App Store failure caused the error: Flowmon answered, with a 503 of its own. */
export function isAppStoreDown(error: unknown): boolean {
  return error instanceof ApiError && error.status === 503 && error.reported
}

/** What the queries in the cache say about reaching Flowmon. */
export type Connection = {
  /** When any request last succeeded, in ms; 0 before the first one. */
  lastOkAt: number
  /** The newest request failed, after its retries, and nothing has succeeded since. */
  unreachable: boolean
}

/**
 * Derived from the TanStack Query state, so no request is added for it: the newest success of
 * any query, against the newest failure that means "can't reach Flowmon". The failure wins only
 * while it is newer, so one request that gets through ends the outage.
 */
export function connectionOf(cache: QueryCache): Connection {
  let lastOkAt = 0
  let lastFailAt = 0
  for (const query of cache.getAll()) {
    const { dataUpdatedAt, errorUpdatedAt, error, status } = query.state
    lastOkAt = Math.max(lastOkAt, dataUpdatedAt)
    if (status === "error" && isUnreachable(error)) lastFailAt = Math.max(lastFailAt, errorUpdatedAt)
  }
  return { lastOkAt, unreachable: lastFailAt > lastOkAt }
}
