import { useEffect, useRef, useState } from "react"
import { useLocation } from "react-router"

import { Status } from "@/components/status"
import { useConnection, useNow } from "@/hooks/use-connection"
import { clockTime, shortAgo } from "@/lib/format"
import { routeMeta } from "@/lib/navigation"
import { isPastWindow, useTimeRange } from "@/lib/time-range"
import { cn } from "@/lib/utils"

/**
 * Whether the data on screen is current: "Live · updated 6 s ago", or an amber "Reconnecting ·
 * data from 17:42" when Flowmon can't be reached. On a page showing a window that ended in the
 * past it says "Fixed window": the window's data stays put, so it must not claim to be live, though a card about the
 * present, such as an SNMP device's details, still updates. Below the wide layout the live pill is a dot
 * with the same words as its name, with no frame; an outage keeps its words down to phone width, then it is a dot too.
 * A hidden status line says it once when the connection is lost and once when it is back.
 */
export function ConnectionPill() {
  const { lastOkAt, unreachable } = useConnection()
  const now = useNow()
  const { range } = useTimeRange()
  const { pathname } = useLocation()
  const fixed = routeMeta(pathname).filters.timeRange && isPastWindow(range, now)
  const announcement = useAnnouncement(unreachable, lastOkAt)
  if (lastOkAt === 0) return null

  const words = unreachable
    ? `Reconnecting · data from ${clockTime(lastOkAt)}`
    : fixed
      ? "Fixed window"
      : `Live · updated ${shortAgo(lastOkAt, now)}`
  const width = unreachable ? wordsFrom.sm : wordsFrom.xl
  return (
    <>
      <span title={words} className="inline-flex">
        <Status
          tone={unreachable ? "warning" : fixed ? "idle" : "ok"}
          label={<span className={cn("sr-only", width.words)}>{words}</span>}
          className={cn("text-xs", width.frame)}
        />
      </span>
      <span role="status" className="sr-only">
        {announcement}
      </span>
    </>
  )
}

/** The words show from this width up, and the frame around them with them: a frame around a lone dot reads as a switch. */
const wordsFrom = {
  sm: { words: "sm:not-sr-only", frame: "sm:rounded-full sm:border sm:px-2 sm:py-1" },
  xl: { words: "xl:not-sr-only", frame: "xl:rounded-full xl:border xl:px-2 xl:py-1" },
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
