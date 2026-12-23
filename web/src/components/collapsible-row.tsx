import { ChevronRight } from "lucide-react"
import { useId, useState, type ReactNode } from "react"
import { useLocation } from "react-router"

import { DocsLink, InfoHint, type DocsTarget } from "@/components/info-hint"
import { Link } from "@/components/link"
import { useArrival } from "@/hooks/use-arrival"
import { useNavigate } from "@/hooks/use-navigate"
import { RowTitleContext } from "@/hooks/use-row-title"
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible"
import { decodeHash, hashTargets, rowOpen, type RowChoice } from "@/lib/rows"
import { cn } from "@/lib/utils"

/**
 * The text at the top of an open row, cut to two lines, with a link to the docs (a path inside Flowmon,
 * or `external`). `full` shows all of it, for a row with nothing in it yet.
 */
export function RowHelp({
  children,
  href,
  external,
  full,
}: {
  children: ReactNode
  href: string
  external?: boolean
  full?: boolean
}) {
  return (
    <p className="flex flex-wrap items-baseline gap-x-2 text-sm text-muted-foreground">
      <span className={cn("max-w-3xl", !full && "line-clamp-2")}>{children}</span>
      <DocsLink href={href} external={external} />
    </p>
  )
}

/** The frame that stacks rows with a line between them. Rows go inside it, or inside another row. */
export function RowList({ className, children }: { className?: string; children: ReactNode }) {
  return <div className={cn("overflow-hidden rounded-lg border bg-card", className)}>{children}</div>
}

/**
 * A row that goes to a page of its own: its title, a summary and a chevron, the whole row a link.
 * It sits among collapsible rows, with its title in a heading of the same level.
 */
export function LinkRow({ to, title, summary, heading: Heading = "h3" }: { to: string; title: string; summary?: ReactNode; heading?: "h2" | "h3" }) {
  const names = useId()
  return (
    <div className="relative flex items-center gap-3 border-b px-4 py-3 last:border-b-0 hover:bg-muted/60 has-[a:focus-visible]:ring-2 has-[a:focus-visible]:ring-ring has-[a:focus-visible]:ring-inset">
      <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1">
        <Heading className="min-w-32 flex-1 truncate font-medium">
          <Link
            to={to}
            aria-describedby={summary ? `${names}-summary` : undefined}
            className="outline-none after:absolute after:inset-0 after:content-['']"
          >
            {title}
          </Link>
        </Heading>
        {summary && (
          <span id={`${names}-summary`} className="shrink-0 max-sm:w-full">
            {summary}
          </span>
        )}
      </div>
      <ChevronRight aria-hidden className="pointer-events-none size-4 shrink-0 text-muted-foreground" />
    </div>
  )
}

/** `hint` is more about the row, in an (i) before the action; a `title` that isn't a string needs a `hintLabel` ("About <hintLabel>"). */
type RowHinted =
  | { title: ReactNode; hint?: undefined; hintDocs?: undefined; hintLabel?: undefined }
  | { title: string; hint: ReactNode; hintDocs?: DocsTarget; hintLabel?: string }
  | { title: ReactNode; hint: ReactNode; hintDocs?: DocsTarget; hintLabel: string }

/**
 * One thing on a page as a row: icon, title, a line below it, a summary and an action on the
 * right, and a chevron. Closed until it is opened, except that it opens by itself when it starts
 * to need `attention` (until it is closed by hand) or a link or `targeted` pick points at it.
 * Nothing is remembered past the visit.
 *
 * The whole row opens and closes it, except the action. `id` is the row's anchor: a link to
 * `#id` opens the row, brings it into view and focuses it (and `holds` claims the links to things
 * inside it). Opening it by hand writes `#id` in the address, so a reload or a shared link opens it
 * again; closing it clears that.
 */
export function CollapsibleRow({
  id,
  icon,
  title,
  subtitle,
  summary,
  action,
  hint,
  hintDocs,
  hintLabel,
  attention = false,
  targeted = false,
  highlight = false,
  holds,
  size = "default",
  heading,
  children,
}: {
  id?: string
  icon?: ReactNode
  subtitle?: ReactNode
  /** On the right: the state or a count, such as a RowStatus. */
  summary?: ReactNode
  /** On the right of the summary, such as "+ Add". Clicking it doesn't open or close the row. */
  action?: ReactNode
  /** The row needs a look (something fails, waits for approval): it opens by itself. */
  attention?: boolean
  /** Something else points at the row, such as an item picked in the URL. */
  targeted?: boolean
  /** Marks the row for a moment, such as one just added. */
  highlight?: boolean
  /** Claims the URL hashes of things inside the row, so a link to one of them opens it. */
  holds?: (hash: string) => boolean
  /** "sm" for a row inside another row. */
  size?: "default" | "sm"
  /** The level of the row's heading, for rows that are the parts of a page (an accordion): its trigger sits in it. */
  heading?: "h2" | "h3"
  children?: ReactNode
} & RowHinted) {
  const { hash, key, state } = useLocation()
  const navigate = useNavigate()
  const hashed = hashTargets(hash, id, holds)
  // A navigation this row made as it was opened by hand carries its token: the row is in view and
  // focused already. A new token per visit, so a reload of that address still brings the row in.
  const [token] = useState(() => Math.random().toString(36).slice(2))
  const own = id !== undefined && decodeHash(hash) === `#${id}`
  useArrival(id, own && (state as { row?: string } | null)?.row !== token, key)
  const writeAnchor = (next: boolean) => {
    if (id === undefined || (next ? own : !hashed)) return
    navigate({ hash: next ? `#${id}` : "" }, { replace: true, state: { row: token }, preventScrollReset: true })
  }
  const [choice, setChoice] = useState<RowChoice>(null)
  // A navigation to the row's hash opens it, also after it was closed by hand and also
  // when the hash is the same. A pick (`targeted`) opens it only as it starts pointing at the row,
  // and `attention` as it starts: the row then stays open until closed by hand, so fixing what
  // opened it doesn't close it under the person's hands. Once closed by hand, attention no longer
  // opens it, so a state that flaps doesn't reopen it each time.
  const [seen, setSeen] = useState({ hashKey: "", targeted: false, attention: false })
  const [closedByHand, setClosedByHand] = useState(false)
  const hashKey = hashed ? key : ""
  if (hashKey !== seen.hashKey || targeted !== seen.targeted || attention !== seen.attention) {
    setSeen({ hashKey, targeted, attention })
    if ((hashKey && hashKey !== seen.hashKey) || (targeted && !seen.targeted) || (attention && !seen.attention && !closedByHand)) setChoice(true)
  }
  const open = rowOpen(choice, attention, hashed || targeted)
  // Once opened, the content stays mounted while closed, so typed input survives closing.
  const [opened, setOpened] = useState(false)
  if (open && !opened) setOpened(true)
  const names = useId()
  const describedBy = [subtitle && `${names}-subtitle`, summary && `${names}-summary`].filter(Boolean).join(" ")
  const small = size === "sm"
  const Heading = heading
  const trigger = (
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
        {/* A title cut to one line shows in full while the row is focused or open. */}
        <span
          id={`${names}-title`}
          className={cn("block truncate font-medium in-focus-visible:whitespace-normal group-data-[open=true]/row:whitespace-normal", small && "text-sm")}
        >
          {title}
        </span>
        {subtitle && <span id={`${names}-subtitle`} className="block truncate text-sm text-muted-foreground">{subtitle}</span>}
      </span>
      {summary && (
        // On a phone the summary drops under the name, in line with it.
        <span id={`${names}-summary`} className={cn("shrink-0 max-sm:w-full", icon && !small && "max-sm:pl-11")}>{summary}</span>
      )}
    </CollapsibleTrigger>
  )
  return (
    <Collapsible
      id={id}
      open={open}
      onOpenChange={(next) => {
        setChoice(next)
        if (!next) setClosedByHand(true)
        writeAnchor(next)
      }}
      className={cn("scroll-mt-4 border-b transition-colors duration-700 last:border-b-0", highlight && "bg-info/10")}
    >
      {/* The trigger stretches over the whole row; the action sits above it. */}
      <div
        data-open={open}
        className={cn(
          "group/row relative flex items-center gap-3 hover:bg-muted/60 has-[[data-slot=collapsible-trigger]:focus-visible]:ring-2 has-[[data-slot=collapsible-trigger]:focus-visible]:ring-ring has-[[data-slot=collapsible-trigger]:focus-visible]:ring-inset",
          small ? "px-3 py-2" : "px-4 py-3",
        )}
      >
        {Heading ? (
          <Heading aria-labelledby={`${names}-title`} className="flex min-w-0 flex-1">
            {trigger}
          </Heading>
        ) : (
          trigger
        )}
        {hint && (
          <div className="relative z-10 shrink-0">
            <InfoHint title={hintLabel ?? (title as string)} docs={hintDocs}>
              {hint}
            </InfoHint>
          </div>
        )}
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
        <RowTitleContext value={`${names}-title`}>{children}</RowTitleContext>
      </CollapsibleContent>
    </Collapsible>
  )
}
