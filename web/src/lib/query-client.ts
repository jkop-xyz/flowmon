import { MutationCache, QueryCache, QueryClient } from "@tanstack/react-query"

import { ApiError } from "@/lib/api"
import { toast } from "@/lib/toast"

/**
 * What a mutation tells the person, set as its `meta`. A mutation that carries it gets a toast
 * on success and on failure with no code at the call site. Build it with `saved`.
 */
export type SaveMeta = {
  success: (variables: unknown, data: unknown) => string
  /** Puts it back; shows an Undo button on the success toast. */
  undo?: (variables: unknown, data: unknown) => Promise<unknown>
  /** What failed, as a start to "Couldn't …: reason". */
  failed: string
  /** The id of the control or card the failure belongs to; the error toast's Show goes there. */
  show?: (variables: unknown) => string
}

declare module "@tanstack/react-query" {
  interface Register {
    mutationMeta: SaveMeta
  }
}

/** `meta` for a mutation: what it says when it saved, how to undo it, and what to call a failure. */
export function saved<V = void, D = unknown>(m: {
  success: string | ((variables: V, data: D) => string)
  undo?: (variables: V, data: D) => Promise<unknown>
  failed?: string
  show?: string | ((variables: V) => string)
}): SaveMeta {
  const text = m.success
  return {
    success: (v, d) => (typeof text === "string" ? text : text(v as V, d as D)),
    undo: m.undo && ((v, d) => m.undo!(v as V, d as D)),
    failed: m.failed ?? "Couldn't save that",
    show: m.show === undefined ? undefined : (v) => (typeof m.show === "string" ? m.show : m.show!(v as V)),
  }
}

function endSession(client: QueryClient, error: unknown) {
  if (error instanceof ApiError && error.status === 401) {
    void client.invalidateQueries({ queryKey: ["session"] })
    void client.invalidateQueries({ queryKey: ["setup"] })
    return true
  }
  return false
}

export function createQueryClient(): QueryClient {
  const client: QueryClient = new QueryClient({
    defaultOptions: { queries: { staleTime: 10_000, retry: 1 } },
    // A 401 from any query means the session ended: re-check it, which shows the login page.
    queryCache: new QueryCache({ onError: (error) => void endSession(client, error) }),
    mutationCache: new MutationCache({
      onSuccess: (data, variables, _result, mutation) => {
        const meta = mutation.meta
        if (!meta) return
        const undo = meta.undo
        toast.success(meta.success(variables, data), { undo: undo && (() => undo(variables, data)) })
      },
      onError: (error, variables, _result, mutation) => {
        const meta = mutation.meta
        if (!meta || endSession(client, error)) return
        toast.error(`${meta.failed}: ${error.message}`, { show: meta.show?.(variables) })
      },
    }),
  })
  return client
}
