import type { QueryClient } from "@tanstack/react-query"
import { useSyncExternalStore } from "react"

import { ApiError, type DeletedLines, UserGone } from "@/lib/api"
import type { User } from "@/lib/auth"
import { deletedWords, fetchLogDelete, logsApi } from "@/lib/logs"
import { reopenDelay } from "@/lib/log-tail"
import { logsRoot, roots } from "@/lib/queries"
import { toast } from "@/lib/toast"

let deletes = 0
const listeners = new Set<() => void>()
const subscribe = (listener: () => void) => {
  listeners.add(listener)
  return () => void listeners.delete(listener)
}

/** Changes whenever log lines were deleted, for what keeps lines outside the query cache: Live tail. */
export const useLogDeletes = () => useSyncExternalStore(subscribe, () => deletes)

function readAgain(client: QueryClient) {
  for (const queryKey of [logsRoot(logsApi), roots.logCount, roots.logStore]) void client.invalidateQueries({ queryKey })
  deletes++
  listeners.forEach((listener) => listener())
}

/**
 * Has every page read its log lines again once those of a delete are gone. A delete can go on
 * after its answer: the server is then asked until it is done, and a toast says so. That stops
 * when the user who deleted them leaves.
 */
export async function afterLogDelete(client: QueryClient, asked: DeletedLines): Promise<void> {
  readAgain(client)
  if (asked.done || !asked.id) return
  const user = () => client.getQueryData<User | null>(roots.session)?.username
  const who = user()
  for (let tries = 0; ; tries++) {
    await new Promise((resolve) => setTimeout(resolve, reopenDelay(tries)))
    if (user() !== who) return
    try {
      const now = await fetchLogDelete(asked.id)
      if (!now.done) continue
      readAgain(client)
      toast.success(deletedWords(now))
      return
    } catch (e) {
      if (e instanceof UserGone) return
      // Refused, or the server no longer knows it. Without an answer, or with an error of the server's, it is asked again.
      if (e instanceof ApiError && e.status < 500) return readAgain(client)
    }
  }
}
