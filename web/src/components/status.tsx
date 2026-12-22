import type { ReactNode } from "react"

import { statusWords, type StatusName, type Tone } from "@/lib/status"
import { cn } from "@/lib/utils"

const dot: Record<Tone, string> = {
  ok: "bg-success",
  warning: "bg-warning",
  failing: "bg-destructive",
  // Hollow, so "nothing to report" doesn't rely on grey alone.
  idle: "border border-muted-foreground",
}

const words: Record<Tone, string> = {
  ok: "text-muted-foreground",
  warning: "text-warning-foreground",
  failing: "text-destructive",
  idle: "text-muted-foreground",
}

/**
 * How something is doing, as a dot and a word. The one drawing of health in rows, tables and
 * cards. `label` is the word (see `statusWords`, or a count such as "2 healthy"); `detail`
 * follows it, quieter.
 */
export function Status({
  tone,
  label,
  detail,
  className,
}: {
  tone: Tone
  label: ReactNode
  detail?: ReactNode
  className?: string
}) {
  return (
    <span className={cn("inline-flex items-center gap-1.5 text-sm sm:whitespace-nowrap", words[tone], className)}>
      <span aria-hidden className={cn("size-2 shrink-0 rounded-full", dot[tone])} />
      <span>
        {label}
        {detail && (
          <span className={tone === "failing" ? "text-destructive/80" : "text-muted-foreground"}>
            <span aria-hidden> · </span>
            {detail}
          </span>
        )}
      </span>
    </span>
  )
}

/** Several things' states in one line: a dot for each, then one word for all of them, such as what became of an Event's message on each Channel. */
export function StatusDots({ tones, tone, label, className }: { tones: Tone[]; tone: Tone; label: ReactNode; className?: string }) {
  return (
    <span className={cn("inline-flex items-center gap-1.5 text-sm sm:whitespace-nowrap", words[tone], className)}>
      <span aria-hidden className="flex gap-0.5">
        {tones.map((t, i) => (
          <span key={i} className={cn("size-2 shrink-0 rounded-full", dot[t])} />
        ))}
      </span>
      <span>{label}</span>
    </span>
  )
}

/** The dot and word for one of the shared names, such as "healthy". */
export function NamedStatus({ status, detail, className }: { status: StatusName; detail?: ReactNode; className?: string }) {
  const { tone, word } = statusWords[status]
  return <Status tone={tone} label={word} detail={detail} className={className} />
}
