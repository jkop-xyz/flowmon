import * as React from "react"
import { cn } from "cn"

/**
 * The table scrolls sideways when it is wider than its column. A phone has no visible
 * scrollbar, so the right edge fades out while more is waiting off screen. While it scrolls,
 * its box takes focus so the keyboard can scroll it, and `label` names it.
 */
function Table({ className, label, ...props }: React.ComponentProps<"table"> & { label?: string }) {
  const container = React.useRef<HTMLDivElement>(null)
  const [scroll, setScroll] = React.useState({ scrolls: false, more: false })
  React.useEffect(() => {
    const el = container.current
    if (!el) return
    const update = () => {
      const scrolls = el.scrollWidth > el.clientWidth + 1
      const more = el.scrollLeft + el.clientWidth < el.scrollWidth - 1
      setScroll((s) => (s.scrolls === scrolls && s.more === more ? s : { scrolls, more }))
    }
    update()
    el.addEventListener("scroll", update, { passive: true })
    const observer = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(update)
    observer?.observe(el)
    if (el.firstElementChild) observer?.observe(el.firstElementChild)
    return () => {
      el.removeEventListener("scroll", update)
      observer?.disconnect()
    }
  }, [])
  return (
    <div
      ref={container}
      data-slot="table-container"
      data-more={scroll.more || undefined}
      tabIndex={scroll.scrolls ? 0 : undefined}
      role={scroll.scrolls ? "region" : undefined}
      aria-label={scroll.scrolls ? label : undefined}
      className="relative w-full overflow-x-auto outline-none focus-visible:ring-2 focus-visible:ring-ring data-[more]:[mask-image:linear-gradient(to_right,black_calc(100%-3rem),transparent)]"
    >
      <table
        data-slot="table"
        className={cn("w-full caption-bottom text-sm", className)}
        {...props}
      />
    </div>
  )
}

function TableHeader({ className, ...props }: React.ComponentProps<"thead">) {
  return (
    <thead
      data-slot="table-header"
      className={cn("[&_tr]:border-b", className)}
      {...props}
    />
  )
}

function TableBody({ className, ...props }: React.ComponentProps<"tbody">) {
  return (
    <tbody
      data-slot="table-body"
      className={cn("[&_tr:last-child]:border-0", className)}
      {...props}
    />
  )
}

function TableFooter({ className, ...props }: React.ComponentProps<"tfoot">) {
  return (
    <tfoot
      data-slot="table-footer"
      className={cn(
        "border-t bg-muted/50 font-medium [&>tr]:last:border-b-0",
        className
      )}
      {...props}
    />
  )
}

function TableRow({ className, ...props }: React.ComponentProps<"tr">) {
  return (
    <tr
      data-slot="table-row"
      className={cn(
        "border-b transition-colors hover:bg-muted/50 has-aria-expanded:bg-muted/50 data-[state=selected]:bg-muted",
        className
      )}
      {...props}
    />
  )
}

function TableHead({ className, ...props }: React.ComponentProps<"th">) {
  return (
    <th
      data-slot="table-head"
      className={cn(
        "h-10 px-2 text-left align-middle font-medium whitespace-nowrap text-foreground first:pl-3 last:pr-3 [&:has([role=checkbox])]:pr-0",
        className
      )}
      {...props}
    />
  )
}

function TableCell({ className, ...props }: React.ComponentProps<"td">) {
  return (
    <td
      data-slot="table-cell"
      className={cn(
        "p-2 align-middle whitespace-nowrap first:pl-3 last:pr-3 [&:has([role=checkbox])]:pr-0",
        className
      )}
      {...props}
    />
  )
}

function TableCaption({
  className,
  ...props
}: React.ComponentProps<"caption">) {
  return (
    <caption
      data-slot="table-caption"
      className={cn("mt-4 text-sm text-muted-foreground", className)}
      {...props}
    />
  )
}

export {
  Table,
  TableHeader,
  TableBody,
  TableFooter,
  TableHead,
  TableRow,
  TableCell,
  TableCaption,
}
