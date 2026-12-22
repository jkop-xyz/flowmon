import { ArrowDown, ArrowUp, ChevronRight } from "lucide-react"
import { useId, type ReactNode } from "react"
import { Link } from "react-router"

import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Table, TableBody, TableHeader } from "@/components/ui/table"
import { SM, useMinWidth } from "@/hooks/use-min-width"
import { cn } from "@/lib/utils"

/**
 * One row of a table as a phone shows it. Line one is the key fact with the main value on
 * the right, line two the rest, muted. The title names the row's link or button, so it holds
 * no link or button of its own.
 */
export type ListRow = {
  title: ReactNode
  /** On the right: the main value, with at most one quieter line under it. */
  value?: ReactNode
  /** Line two, cut to one line. */
  detail?: ReactNode
  /** Under line two, such as a log line's message: cut to three lines until the row is open. */
  body?: ReactNode
  /** On the row itself, such as a severity stripe. */
  className?: string
} & ListRowOpens

/**
 * What a tap anywhere on the row does: follow `to`, call `onOpen` (`opensDialog` when that opens
 * a dialog or sheet), or, with `expanded`, open the row in place to show `panel` under it. A row
 * with none of them opens nothing and has no chevron; only such a row may hold `controls` (form
 * fields, buttons), which the row's stretched link or button would cover.
 */
export type ListRowOpens =
  | { to: string; onOpen?: never; expanded?: never; panel?: never; controls?: never }
  | { onOpen: () => void; pressed?: boolean; opensDialog?: true; to?: never; expanded?: never; panel?: never; controls?: never }
  | { onOpen: () => void; expanded: boolean; panel: ReactNode; to?: never; controls?: never }
  | { to?: never; onOpen?: never; expanded?: never; panel?: never; controls?: ReactNode }

/** The phone's sort control: it does what a click on the column's header does. */
export type ListSort<K extends string> = {
  columns: { id: K; label: string }[]
  active: K
  desc: boolean
  onSort: (id: K) => void
}

/**
 * A data table that a phone shows as list rows. From `sm` up it draws the table, `head` and
 * `children` (the body's rows); below `sm` it draws `listRow` of each of `rows` instead. Only
 * one of them is rendered, so a screen reader and a test see one copy.
 */
export function ResponsiveTable<T, K extends string = string>({
  label,
  rows,
  rowKey,
  listRow,
  sort,
  head,
  className,
  listBelow = SM,
  children,
}: {
  /** What the rows are, as an accessible name: "Flows", "Log lines". */
  label: string
  rows: readonly T[]
  rowKey: (row: T, index: number) => string
  listRow: (row: T, index: number) => ListRow
  sort?: ListSort<K>
  /** The header's rows. */
  head: ReactNode
  /** On the table element. */
  className?: string
  /** The width below which it is list rows: `LG` for a table too wide for a narrow window (720 px is 200 % zoom). */
  listBelow?: number
  children: ReactNode
}) {
  const wide = useMinWidth(listBelow)
  if (wide) {
    return (
      <Table label={label} className={className}>
        <TableHeader>{head}</TableHeader>
        <TableBody>{children}</TableBody>
      </Table>
    )
  }
  return (
    <div className="flex flex-col gap-2">
      {sort && <SortMenu sort={sort} />}
      <ul aria-label={label} className="overflow-hidden rounded-lg border bg-card">
        {rows.map((row, i) => (
          <ListItem key={rowKey(row, i)} row={listRow(row, i)} />
        ))}
      </ul>
    </div>
  )
}

/** A link or button stretched over the whole row, in the style of a CollapsibleRow. */
const stretched = "block w-full text-left outline-none after:absolute after:inset-0 after:content-['']"

function ListItem({ row }: { row: ListRow }) {
  const id = useId()
  const describedBy = [row.value != null && `${id}-value`, row.detail != null && `${id}-detail`, row.body != null && `${id}-body`].filter(Boolean).join(" ") || undefined
  const title = <span className="block truncate font-medium">{row.title}</span>
  const trigger =
    row.to !== undefined ? (
      <Link to={row.to} data-row-trigger aria-describedby={describedBy} className={stretched}>
        {title}
      </Link>
    ) : row.onOpen ? (
      <button
        type="button"
        data-row-trigger
        aria-expanded={row.expanded}
        aria-pressed={"pressed" in row ? row.pressed : undefined}
        aria-haspopup={"opensDialog" in row && row.opensDialog ? "dialog" : undefined}
        aria-describedby={describedBy}
        onClick={row.onOpen}
        className={stretched}
      >
        {title}
      </button>
    ) : (
      title
    )
  const opens = row.to !== undefined || row.onOpen !== undefined
  return (
    <li className={cn("border-b last:border-b-0", row.className)}>
      <div className="relative flex items-center gap-3 px-4 py-3 hover:bg-muted/60 has-[[data-row-trigger]:focus-visible]:ring-2 has-[[data-row-trigger]:focus-visible]:ring-ring has-[[data-row-trigger]:focus-visible]:ring-inset">
        <div className="flex min-w-0 flex-1 flex-col gap-0.5">
          {trigger}
          {row.detail != null && (
            <span id={`${id}-detail`} className="truncate text-sm text-muted-foreground">
              {row.detail}
            </span>
          )}
          {row.body != null && (
            // A closed row's text is cut to three lines; an open row's sits above the stretched
            // button, so it can be selected and copied.
            <p id={`${id}-body`} className={cn("text-sm break-words whitespace-pre-wrap", row.expanded ? "relative z-10" : "line-clamp-3")}>
              {row.body}
            </p>
          )}
        </div>
        {row.value != null && (
          <span id={`${id}-value`} className="flex shrink-0 flex-col items-end self-start text-sm tabular-nums">
            {row.value}
          </span>
        )}
        {opens && (
          <ChevronRight aria-hidden className={cn("size-4 shrink-0 text-muted-foreground transition-transform", row.expanded && "rotate-90")} />
        )}
      </div>
      {row.expanded && <div className="px-4 pb-4">{row.panel}</div>}
      {row.controls != null && <div className="px-4 pb-4">{row.controls}</div>}
    </li>
  )
}

function SortMenu<K extends string>({ sort }: { sort: ListSort<K> }) {
  const current = sort.columns.find((c) => c.id === sort.active)
  const Arrow = sort.desc ? ArrowDown : ArrowUp
  return (
    <div className="flex justify-end">
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button size="sm" variant="outline" aria-label={`Sort: ${current?.label ?? sort.active}, ${sort.desc ? "descending" : "ascending"}`}>
            <span className="text-muted-foreground">Sort:</span>
            {current?.label ?? sort.active}
            <Arrow aria-hidden />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          <DropdownMenuRadioGroup value={sort.active}>
            {sort.columns.map((c) => (
              // Picking the sorted column again flips it, as its header does.
              <DropdownMenuRadioItem key={c.id} value={c.id} onSelect={() => sort.onSort(c.id)}>
                {c.label}
                {c.id === sort.active && <Arrow aria-hidden className="ml-auto" />}
              </DropdownMenuRadioItem>
            ))}
          </DropdownMenuRadioGroup>
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  )
}
