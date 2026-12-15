import { ChevronRight } from "lucide-react"
import { useId, useState, type ReactNode } from "react"
import { Link, useLocation } from "react-router"

import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible"
import { hashTargets, rowOpen, type RowChoice } from "@/lib/rows"
import type { Tone } from "@/lib/sources"
import { cn } from "@/lib/utils"

const toneDot: Record<Tone, string> = {
  ok: "bg-emerald-600",
  warning: "bg-amber-500",
  failing: "bg-destructive",
  idle: "bg-muted-foreground/50",
}

/** A state in a row's summary slot: a dot and a few words, in the failing colour while failing. */
export function RowStatus({ tone, dot = true, children }: { tone: Tone; dot?: boolean; children: ReactNode }) {
  return (
    <span
      className={cn(
        "flex items-center gap-1.5 text-sm sm:whitespace-nowrap",
        tone === "failing" ? "text-destructive" : "text-muted-foreground",
      )}
    >
      {dot && <span aria-hidden className={cn("size-2 shrink-0 rounded-full", toneDot[tone])} />}
      {children}
    </span>
  )
}

/** The text at the top of an open row, cut to two lines, with a link to the docs (a path inside Flowmon, or `external`). */
export function RowHelp({ children, href, external }: { children: ReactNode; href: string; external?: boolean }) {
  const link = "shrink-0 text-sm underline underline-offset-4"
  return (
    <p className="flex flex-wrap items-baseline gap-x-2 text-sm text-muted-foreground">
      <span className="line-clamp-2 max-w-3xl">{children}</span>
      {external ? (
        <a href={href} target="_blank" rel="noreferrer" className={link}>
          Docs
        </a>
      ) : (
        <Link to={href} className={link}>
          Docs
        </Link>
      )}
    </p>
  )
}

/** The frame that stacks rows with a line between them. Rows go inside it, or inside another row. */
export function RowList({ className, children }: { className?: string; children: ReactNode }) {
  return <div className={cn("overflow-hidden rounded-lg border bg-card", className)}>{children}</div>
}

/**
 * One thing on a page as a row: icon, title, a line below it, a summary and an action on the
 * right, and a chevron. Closed until it is opened, except that it opens by itself while it
 * `attention`s something or a link or `targeted` pick points at it. Nothing is remembered.
 *
 * The whole row opens and closes it, except the action. `id` is the row's anchor: a link to
 * `#id` opens the row (and `holds` claims the links to things inside it).
 */
export function CollapsibleRow({
  id,
  icon,
  title,
  subtitle,
  summary,
  action,
  attention = false,
  targeted = false,
  holds,
  size = "default",
  children,
}: {
  id?: string
  icon?: ReactNode
  title: ReactNode
  subtitle?: ReactNode
  /** On the right: the state or a count, such as a RowStatus. */
  summary?: ReactNode
  /** On the right of the summary, such as "+ Add". Clicking it doesn't open or close the row. */
  action?: ReactNode
  /** The row needs a look (something fails, waits for approval): it opens by itself. */
  attention?: boolean
  /** Something else points at the row, such as an item picked in the URL. */
  targeted?: boolean
  /** Claims the URL hashes of things inside the row, so a link to one of them opens it. */
  holds?: (hash: string) => boolean
  /** "sm" for a row inside another row. */
  size?: "default" | "sm"
  children?: ReactNode
}) {
  const { hash, key } = useLocation()
  const hashed = hashTargets(hash, id, holds)
  const [choice, setChoice] = useState<RowChoice>(null)
  // A navigation to the row's hash opens it, also after it was closed by hand and also
  // when the hash is the same. A pick (`targeted`) opens it only as it starts pointing at the row.
  const [seen, setSeen] = useState({ hashKey: "", targeted: false })
  const hashKey = hashed ? key : ""
  if (hashKey !== seen.hashKey || targeted !== seen.targeted) {
    setSeen({ hashKey, targeted })
    if ((hashKey && hashKey !== seen.hashKey) || (targeted && !seen.targeted)) setChoice(true)
  }
  const open = rowOpen(choice, attention, hashed || targeted)
  // Once opened, the content stays mounted while closed, so typed input survives closing.
  const [opened, setOpened] = useState(false)
  if (open && !opened) setOpened(true)
  const names = useId()
  const describedBy = [subtitle && `${names}-subtitle`, summary && `${names}-summary`].filter(Boolean).join(" ")
  const small = size === "sm"
  return (
    <Collapsible
      id={id}
      open={open}
      onOpenChange={setChoice}
      className="scroll-mt-4 border-b last:border-b-0"
    >
      {/* The trigger stretches over the whole row; the action sits above it. */}
      <div
        data-open={open}
        className={cn(
          "group/row relative flex items-center gap-3 hover:bg-muted/60 has-[[data-slot=collapsible-trigger]:focus-visible]:ring-2 has-[[data-slot=collapsible-trigger]:focus-visible]:ring-ring has-[[data-slot=collapsible-trigger]:focus-visible]:ring-inset",
          small ? "px-3 py-2" : "px-4 py-3",
        )}
      >
        <CollapsibleTrigger
          aria-labelledby={`${names}-title`}
          aria-describedby={describedBy || undefined}
          className="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1 text-left outline-none after:absolute after:inset-0 after:content-['']">
          {icon && (
            <span
              aria-hidden
              className={cn(
                "flex shrink-0 items-center justify-center rounded-lg bg-muted text-muted-foreground [&_svg]:size-4",
                small ? "size-6" : "size-8",
              )}
            >
              {icon}
            </span>
          )}
          <span className="min-w-32 flex-1">
            <span id={`${names}-title`} className={cn("block truncate font-medium", small && "text-sm")}>{title}</span>
            {subtitle && <span id={`${names}-subtitle`} className="block truncate text-sm text-muted-foreground">{subtitle}</span>}
          </span>
          {summary && (
            // On a phone the summary drops under the name, in line with it.
            <span id={`${names}-summary`} className={cn("shrink-0 max-sm:w-full", icon && !small && "max-sm:pl-11")}>{summary}</span>
          )}
        </CollapsibleTrigger>
        {action && <div className="relative z-10 shrink-0">{action}</div>}
        <ChevronRight
          aria-hidden
          className="pointer-events-none size-4 shrink-0 text-muted-foreground transition-transform group-data-[open=true]/row:rotate-90"
        />
      </div>
      <CollapsibleContent
        forceMount={opened || undefined}
        className={cn("flex flex-col gap-3 pb-4 data-[state=closed]:hidden", small ? "px-3 pt-1" : icon ? "pr-4 pl-15" : "px-4", "max-sm:pl-4")}
      >
        {children}
      </CollapsibleContent>
    </Collapsible>
  )
}
