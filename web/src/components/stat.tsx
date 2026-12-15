import type { ReactNode } from "react"

import { cn } from "@/lib/utils"

/**
 * The one figure: its label over its value, the value at one size, no border of its own.
 * Lay several out in a StatGrid. The strip variant is the Overview's headline row, which
 * sits in a bordered strip with a larger value; detail is a quiet word after the value and
 * footer a line under it.
 */
export function Stat({
  label,
  value,
  detail,
  footer,
  title,
  bad,
  variant = "default",
}: {
  label: ReactNode
  value: ReactNode
  detail?: ReactNode
  footer?: ReactNode
  title?: string
  /** The value is something wrong, such as a count of dropped Flows. */
  bad?: boolean
  variant?: "default" | "strip"
}) {
  const strip = variant === "strip"
  return (
    <div className={cn("flex min-w-0 flex-col gap-1", strip && "bg-card px-5 py-4")} title={title}>
      <dt className="truncate text-xs text-muted-foreground">{label}</dt>
      <dd className={cn("min-w-0 font-semibold tabular-nums", strip ? "text-2xl tracking-tight" : "text-lg", bad && "text-destructive")}>
        {value}
        {detail && <span className="text-sm font-normal text-muted-foreground"> {detail}</span>}
      </dd>
      {footer && <dd className="text-xs">{footer}</dd>}
    </div>
  )
}

/** A meter warns above this share of its cap (a store, the WAN line) and fails at the cap. */
export const meterWarnAbove = 0.9

/**
 * How full something with a cap is, as the Stat's footer. `color` is the fill while it is
 * fine (a series colour, or the action colour); it turns to warning and then destructive.
 */
export function Meter({ share, color }: { share: number; color?: string }) {
  const alarm = share >= 1 ? "bg-destructive" : share > meterWarnAbove ? "bg-warning" : undefined
  const fill = alarm ?? (color ? "" : "bg-primary")
  return (
    <div className="mt-0.5 h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden>
      <div
        className={cn("h-full rounded-full", fill)}
        style={{ width: `${Math.min(1, share) * 100}%`, background: alarm ? undefined : color }}
      />
    </div>
  )
}

/** Stats side by side, wrapping to fewer columns on a narrow screen. */
export function StatGrid({ children, className }: { children: ReactNode; className?: string }) {
  return <dl className={cn("grid grid-cols-2 gap-x-6 gap-y-4 sm:grid-cols-4", className)}>{children}</dl>
}
