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

/** How full a capped store is: the Stat's footer. Warns above 90 % and fails at the cap. */
export function Meter({ share }: { share: number }) {
  return (
    <div className="mt-0.5 h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden>
      <div
        className={cn("h-full rounded-full", share >= 1 ? "bg-destructive" : share > 0.9 ? "bg-warning" : "bg-primary")}
        style={{ width: `${share * 100}%` }}
      />
    </div>
  )
}

/** Stats side by side, wrapping to fewer columns on a narrow screen. */
export function StatGrid({ children, className }: { children: ReactNode; className?: string }) {
  return <dl className={cn("grid grid-cols-2 gap-x-6 gap-y-4 sm:grid-cols-4", className)}>{children}</dl>
}
