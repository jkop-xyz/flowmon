import { useQueryClient } from "@tanstack/react-query"
import { useEffect, useReducer, useState } from "react"

import { apiError, request } from "@/lib/api"
import { reopenDelay, tailOff, tailReducer, type Tail } from "@/lib/log-tail"
import { useLogDeletes } from "@/lib/log-deletes"
import { logTailURL, type LogApi, type LogLine } from "@/lib/logs"
import { roots } from "@/lib/queries"

/**
 * How the stream is doing: `open`, `dropped` while it is tried again, or `refused` for good
 * with the reason.
 */
export type Stream = { state: "open" } | { state: "dropped" } | { state: "refused"; why: string }

const open: Stream = { state: "open" }

/** Why asking again won't help, or undefined when it may. */
async function refusal(path: string, answer: Response) {
  switch (answer.status) {
    case 400:
      return (await apiError(path, answer)).message
    case 401:
      return "you are signed out"
    case 403:
      return "you may no longer read these logs"
  }
}

/**
 * Live tail of the lines matching `query`. While it isn't off, one EventSource streams them
 * into the state machine; a new query restarts it, and so does a delete of log lines, since the
 * lines it holds may be among them.
 *
 * The browser reconnects on its own after a stream that ended, but gives up when the answer is
 * an error, as from a proxy while Flowmon restarts. The stream is then opened again from the
 * last position it gave, with a pause that grows, until the server says it won't have it.
 */
export function useLogTail(api: LogApi, query: string) {
  const queryClient = useQueryClient()
  const [tail, dispatch] = useReducer(tailReducer, tailOff)
  const [stream, setStream] = useState<Stream>(open)
  // Bumped when the Log Store switched engines, which makes the stream's position meaningless.
  const [epoch, setEpoch] = useState(0)
  const deletes = useLogDeletes()
  const on = tail.mode !== "off"

  useEffect(() => {
    if (!on) return
    dispatch({ type: "restart" })
    let stopped = false
    let probe: AbortController | undefined
    let source: EventSource | undefined
    let timer: ReturnType<typeof setTimeout> | undefined
    let tries = 0
    let last = ""

    const url = (more: Record<string, string>) => {
      const p = new URLSearchParams(query)
      if (last) p.set("after", last)
      for (const [k, v] of Object.entries(more)) p.set(k, v)
      return logTailURL(api, p)
    }
    const connect = () => {
      source = new EventSource(url({}))
      source.onopen = () => {
        tries = 0
        setStream(open)
      }
      source.onerror = () => {
        setStream({ state: "dropped" })
        if (source?.readyState === EventSource.CLOSED) reopenLater()
      }
      source.addEventListener("lines", (e) => {
        const event = e as MessageEvent<string>
        last = event.lastEventId
        setStream(open)
        dispatch({ type: "lines", lines: JSON.parse(event.data) as LogLine[] })
      })
      source.addEventListener("position", (e) => {
        last = (e as MessageEvent<string>).lastEventId
      })
      source.addEventListener("reset", () => {
        source?.close()
        setEpoch((n) => n + 1)
      })
    }
    const reopenLater = () => {
      timer = setTimeout(() => void reopen(), reopenDelay(tries++))
    }
    // An EventSource doesn't say why it was refused, so the same address is asked first.
    const reopen = async () => {
      const asking = (probe = new AbortController())
      const path = url({ backlog: "0" })
      try {
        const answer = await request(path, { signal: asking.signal })
        const why = answer.ok ? undefined : await refusal(path, answer)
        if (stopped) return
        if (answer.ok) {
          connect()
        } else if (why) {
          setStream({ state: "refused", why })
          // Signed out, or fewer permissions: the rest of the page finds out now too.
          if (answer.status !== 400) void queryClient.invalidateQueries({ queryKey: roots.session })
        } else {
          reopenLater()
        }
      } catch {
        if (!stopped) reopenLater()
      } finally {
        asking.abort() // an answer that is a stream never ends by itself
      }
    }
    connect()
    return () => {
      stopped = true
      probe?.abort()
      clearTimeout(timer)
      source?.close()
      setStream(open)
    }
  }, [api, on, query, epoch, deletes, queryClient])

  return { tail: tail as Tail, stream, dispatch }
}
