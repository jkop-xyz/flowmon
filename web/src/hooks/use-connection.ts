import { onlineManager, useQueryClient } from "@tanstack/react-query"
import { useEffect, useRef, useState, useSyncExternalStore } from "react"

import { connectionOf, type Connection } from "@/lib/connection"

/** Whether Flowmon can be reached, and when data last arrived. One answer for the whole app. */
export function useConnection(): Connection {
  const cache = useQueryClient().getQueryCache()
  const last = useRef<Connection>({ lastOkAt: 0, unreachable: false })
  const snapshot = () => {
    const next = connectionOf(cache)
    // useSyncExternalStore needs the same object back until something changed.
    if (next.lastOkAt !== last.current.lastOkAt || next.unreachable !== last.current.unreachable) last.current = next
    return last.current
  }
  return useSyncExternalStore((notify) => {
    const stopCache = cache.subscribe(notify)
    const stopOnline = onlineManager.subscribe(notify)
    return () => {
      stopCache()
      stopOnline()
    }
  }, snapshot)
}

/** The current time in ms, renewed every `everyMs`, so "6 s ago" ticks. */
export function useNow(everyMs = 1000): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), everyMs)
    return () => clearInterval(id)
  }, [everyMs])
  return now
}
