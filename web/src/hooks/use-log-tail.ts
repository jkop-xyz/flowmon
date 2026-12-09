import { useEffect, useReducer, useState } from "react"

import { tailOff, tailReducer, type Tail } from "@/lib/log-tail"
import { logTailURL, type LogApi, type LogLine } from "@/lib/logs"

/**
 * Live tail of the lines matching `query`. While it isn't off, one EventSource streams them
 * into the state machine; a new query restarts it, and the browser reconnects on its own
 * from the last event ID. `connected` is false while it is trying again.
 */
export function useLogTail(api: LogApi, query: string) {
  const [tail, dispatch] = useReducer(tailReducer, tailOff)
  const [connected, setConnected] = useState(true)
  // Bumped when the Log Store switched engines, which makes the stream's position meaningless.
  const [epoch, setEpoch] = useState(0)
  const on = tail.mode !== "off"

  useEffect(() => {
    if (!on) return
    dispatch({ type: "restart" })
    const source = new EventSource(logTailURL(api, new URLSearchParams(query)))
    source.onopen = () => setConnected(true)
    source.onerror = () => setConnected(false)
    source.addEventListener("lines", (e) => {
      setConnected(true)
      dispatch({ type: "lines", lines: JSON.parse((e as MessageEvent<string>).data) as LogLine[] })
    })
    source.addEventListener("reset", () => {
      source.close()
      setEpoch((n) => n + 1)
    })
    return () => source.close()
  }, [api, on, query, epoch])

  return { tail: tail as Tail, connected, dispatch }
}
