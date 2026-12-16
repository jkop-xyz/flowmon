import { useEffect, useRef, useState } from "react"

import { Status } from "@/components/status"
import { useConnection, useNow } from "@/hooks/use-connection"
import { cn } from "@/lib/utils"

/** "6 s ago", "3 min ago": short enough for the header, ticking with `now`. */
export function shortAgo(ms: number, now: number): string {
  const seconds = Math.max(0, Math.round((now - ms) / 1000))
  if (seconds < 60) return `${seconds} s ago`
  if (seconds < 3600) return `${Math.floor(seconds / 60)} min ago`
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} h ago`
  return `${Math.floor(seconds / 86400)} d ago`
}

/** A time of day, as the browser writes it: "17:42". */
export const clockTime = (ms: number) => new Date(ms).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })

/**
 * Whether the data on screen is current: "Live · updated 6 s ago", or an amber "Reconnecting ·
 * data from 17:42" when Flowmon can't be reached. Below the wide layout the live pill is a dot
 * with the same words as its name; an outage keeps its words down to phone width, then it is a dot too.
 * A hidden status line says it once when the connection is lost and once when it is back.
 */
export function ConnectionPill() {
  const { lastOkAt, unreachable } = useConnection()
  const now = useNow()
  const announcement = useAnnouncement(unreachable, lastOkAt)
  if (lastOkAt === 0) return null

  const words = unreachable ? `Reconnecting · data from ${clockTime(lastOkAt)}` : `Live · updated ${shortAgo(lastOkAt, now)}`
  return (
    <>
      <span title={words} className="inline-flex">
        <Status
          tone={unreachable ? "warning" : "ok"}
          label={<span className={cn("sr-only", unreachable ? "sm:not-sr-only" : "xl:not-sr-only")}>{words}</span>}
          className="rounded-full border px-2 py-1 text-xs"
        />
      </span>
      <span role="status" className="sr-only">
        {announcement}
      </span>
    </>
  )
}

/** One sentence per change, empty until the first change: a ticking pill must not be read out every second. */
function useAnnouncement(unreachable: boolean, lastOkAt: number): string {
  const [said, setSaid] = useState("")
  const was = useRef(unreachable)
  useEffect(() => {
    if (was.current === unreachable) return
    was.current = unreachable
    setSaid(unreachable ? `Can't reach Flowmon. Showing data from ${clockTime(lastOkAt)}.` : "Flowmon is back. The data is live again.")
  }, [unreachable, lastOkAt])
  return said
}
