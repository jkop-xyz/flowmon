import { MutationCache, QueryCache, QueryClient, useMutation, type UseMutationOptions } from "@tanstack/react-query"

import { ApiError, dropRequestsUnderWay, UserGone } from "@/lib/api"
import type { User } from "@/lib/auth"
import { isUnreachable } from "@/lib/connection"
import { healthQuery, roots } from "@/lib/queries"
import { toast } from "@/lib/toast"

/**
 * What a mutation tells the person, set as its `meta`. A mutation that carries it gets a toast
 * on success and on failure with no code at the call site. Build it with `useSaveMutation`.
 */
export type SaveMeta = {
  /** null: the form says "Saved" itself, so no toast. */
  success: (variables: unknown, data: unknown) => string | null
  /** What went wrong although the server answered; told as a failure, in place of `success`. */
  problem?: (variables: unknown, data: unknown) => string | undefined
  /** Puts it back; shows an Undo button on the success toast. */
  undo?: (variables: unknown, data: unknown) => Promise<unknown>
  /** What Undo says once it worked. */
  undone?: (variables: unknown, data: unknown) => string
  /** What failed, as a start to "Couldn't …: reason". */
  failed: (variables: unknown) => string
  /** The id of the control or card the failure belongs to; the error toast's Show goes there. */
  show?: (variables: unknown) => string
}

declare module "@tanstack/react-query" {
  interface Register {
    mutationMeta: SaveMeta
  }
}

/** What a save says, typed against the mutation's own variables `V` and result `D`. */
export type Feedback<V, D> = {
  /** null when the form beside the control already says "Saved", so a toast would say it twice. */
  success: string | null | ((variables: V, data: D) => string)
  /** For an answer that can say it didn't work: a whole sentence for the error toast, or undefined when it did. */
  problem?: (variables: V, data: D) => string | undefined
  undo?: (variables: V, data: D) => Promise<unknown>
  /** What the toast says after Undo worked, when "Undone." is too little. */
  undone?: string | ((variables: V, data: D) => string)
  failed?: string | ((variables: V) => string)
  show?: string | ((variables: V) => string)
}

function saveMeta<V, D>(m: Feedback<V, D>): SaveMeta {
  const text = m.success
  return {
    success: (v, d) => (typeof text === "function" ? text(v as V, d as D) : text),
    problem: m.problem && ((v, d) => m.problem!(v as V, d as D)),
    undo: m.undo && ((v, d) => m.undo!(v as V, d as D)),
    undone: m.undone === undefined ? undefined : (v, d) => (typeof m.undone === "function" ? m.undone(v as V, d as D) : m.undone!),
    failed: (v) => (typeof m.failed === "function" ? m.failed(v as V) : (m.failed ?? "Couldn't save that")),
    show: m.show === undefined ? undefined : (v) => (typeof m.show === "string" ? m.show : m.show!(v as V)),
  }
}

/**
 * `useMutation` that tells the person how it went: a toast on success (with Undo if `undo` is
 * given) and on failure (with Show if `show` is given). V and D come from `mutationFn`, so the
 * feedback is checked against what the mutation really takes and returns.
 */
export function useSaveMutation<V = void, D = unknown>(
  options: Omit<UseMutationOptions<D, Error, V>, "meta">,
  feedback: Feedback<V, D>,
) {
  return useMutation({ ...options, meta: saveMeta(feedback) })
}

function endSession(client: QueryClient, error: unknown) {
  if (error instanceof ApiError && error.status === 401) {
    void client.invalidateQueries({ queryKey: roots.session })
    void client.invalidateQueries({ queryKey: roots.setup })
    return true
  }
  return false
}

/**
 * Drops all the page holds of the user who left: what was read, the saves that wait, the messages with
 * their Undo, and the answers still to come. The gate's own queries stay.
 */
export function forgetUserData(client: QueryClient) {
  dropRequestsUnderWay()
  client.getMutationCache().clear()
  toast.clear()
  client.removeQueries({ predicate: (q) => q.queryKey[0] !== roots.session[0] && q.queryKey[0] !== roots.setup[0] })
}

export function createQueryClient(): QueryClient {
  // Who is signed in, as the last session check said.
  let username: string | undefined
  const client: QueryClient = new QueryClient({
    defaultOptions: { queries: { staleTime: 10_000, retry: 1 } },
    // A 401 from any query means the session ended: re-check it, which shows the login page.
    queryCache: new QueryCache({
      // However a session ends, and whoever is next, the session check says so before the page does.
      onSuccess: (data, query) => {
        if (query.queryKey[0] !== roots.session[0]) return
        const now = (data as User | null)?.username
        if (username && username !== now) forgetUserData(client)
        username = now
      },
      onError: (error, query) => {
        void endSession(client, error)
        // Whether Flowmon is out of reach is the health check's call, not this query's: ask it now.
        if (isUnreachable(error) && query.queryKey[0] !== healthQuery().queryKey[0]) {
          void client.refetchQueries({ queryKey: healthQuery().queryKey, type: "active" }, { cancelRefetch: false })
        }
      },
    }),
    mutationCache: new MutationCache({
      // Feedback must never turn a save that worked into a failure, so a throw in it stays here.
      onSuccess: (data, variables, _result, mutation) => {
        const meta = mutation.meta
        if (!meta) return
        try {
          const problem = meta.problem?.(variables, data)
          if (problem) {
            toast.error(problem, { show: meta.show?.(variables) })
            return
          }
          const undo = meta.undo
          const said = meta.success(variables, data)
          if (said !== null) toast.success(said, { undo: undo && (() => undo(variables, data)), undone: meta.undone?.(variables, data) })
        } catch (e) {
          console.error("feedback for a save failed", e)
        }
      },
      onError: (error, variables, _result, mutation) => {
        const meta = mutation.meta
        if (!meta || error instanceof UserGone || endSession(client, error)) return
        try {
          toast.error(`${meta.failed(variables)}: ${error.message}`, { show: meta.show?.(variables) })
        } catch (e) {
          console.error("feedback for a failure failed", e)
        }
      },
    }),
  })
  return client
}
