import { ArrowDown, ArrowUp, ChevronRight } from "lucide-react"
import { Fragment, useId, useLayoutEffect, useRef, type ComponentProps, type ReactElement, type ReactNode } from "react"
import { Link } from "react-router"

import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { RowLinkContext } from "@/components/row-link"
import { SortableHead } from "@/components/sortable-head"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { SM, useMinWidth } from "@/hooks/use-min-width"
import type { Sort } from "@/lib/sort"
import { cn } from "@/lib/utils"

/** Where a phone's list row shows a column: line one's key fact, the value on the right, line two, or under line two. */
export type PhoneSlot = "title" | "value" | "detail" | "body"

/**
 * One column of a ResponsiveTable: its header and cell on a desktop, and where its cell goes
 * in a phone's row. The cell is called as a function, so it calls no hooks; a component in it may.
 */
export type Column<T, K extends string = never> = {
  id: string
  header: ReactNode
  /** Its header sorts by this key, and a phone's Sort menu lists it as `sortLabel`, else the header. */
  sort?: K
  sortLabel?: string
  /** Right-aligned, with tabular figures. */
  numeric?: boolean
  /** On every cell. */
  className?: string
  /** The header's attributes, such as its width or a title that explains it. */
  th?: Omit<ComponentProps<"th">, "children">
  cell: (row: T, index: number) => ReactNode
  /** A cell's own attributes, such as a warning tone or a title. */
  td?: (row: T, index: number) => Omit<ComponentProps<"td">, "children">
  /**
   * Where a phone shows the cell, or `{ slot, cell }` for a phone's own wording of the same
   * fact. Values stack, details join with " · ", bodies stack, titles run together.
   */
  phone: PhoneSlot | "hidden" | { slot: PhoneSlot; cell: (row: T, index: number) => ReactNode }
  /** false: only a phone shows it, as line two's summary of columns the phone hides. */
  desktop?: false
}

/**
 * What a tap anywhere on a phone's row does: follow `to`, call `onOpen` (`opensDialog` when that
 * opens a dialog or sheet), or, with `expanded`, open the row in place to show `panel` under it.
 * A row with none of them opens nothing and has no chevron; only such a row may hold `controls`
 * (form fields, buttons), which the row's stretched link or button would cover. A desktop links
 * the title column's name to the same `to`.
 */
export type ListRowOpens =
  | { to: string; onOpen?: never; expanded?: never; panel?: never; controls?: never }
  | { onOpen: () => void; pressed?: boolean; opensDialog?: true; to?: never; expanded?: never; panel?: never; controls?: never }
  | { onOpen: () => void; expanded: boolean; panel: ReactNode; to?: never; controls?: never }
  | { to?: never; onOpen?: never; expanded?: never; panel?: never; controls?: ReactNode }

/** The sorted column, and what a click on a header or a pick in the phone's Sort menu does. */
export type TableSort<K extends string> = { by: Sort<K>; onSort: (key: K) => void }

/** Where a phone shows a column, whether in its own wording or not. */
const slotOf = <T, K extends string>(c: Column<T, K>) => (typeof c.phone === "object" ? c.phone.slot : c.phone)

const hasContent = (node: ReactNode) => node != null && node !== false && node !== ""

/**
 * A data table that a phone shows as list rows. Both draw from `columns`: from `listBelow` up
 * it is a table, below it a list row per row. Only one of them is rendered, so a screen reader
 * and a test see one copy.
 */
export function ResponsiveTable<T, K extends string = never>({
  label,
  rows,
  rowKey,
  columns,
  sort,
  open,
  listClassName,
  desktopRow,
  className,
  listBelow = SM,
}: {
  /** What the rows are, as an accessible name: "Flows", "Log lines". */
  label: string
  rows: readonly T[]
  rowKey: (row: T, index: number) => string
  /** A false entry is a column this table leaves out. */
  columns: readonly (Column<T, K> | false | null | undefined)[]
  sort?: TableSort<K>
  /** What the row opens; see ListRowOpens. */
  open?: (row: T, index: number) => ListRowOpens
  /** On a phone's row, such as a severity stripe. */
  listClassName?: (row: T, index: number) => string | undefined
  /**
   * The desktop row around `cells`, for a row that does more than hold them: one a click opens,
   * one with a detail row under it, a day's divider above it, or a form in its place.
   */
  desktopRow?: (row: T, cells: ReactElement[], index: number) => ReactNode
  /** On the table element. */
  className?: string
  /** The width below which it is list rows: `LG` for a table too wide for a narrow window (720 px is 200 % zoom). */
  listBelow?: number
}) {
  const wide = useMinWidth(listBelow)
  const cols = columns.filter((c): c is Column<T, K> => !!c)
  if (wide) {
    const shown = cols.filter((c) => c.desktop !== false)
    return (
      <Table label={label} aria-label={label} className={className}>
        <TableHeader>
          <TableRow>
            {shown.map((c) => {
              return c.sort !== undefined && sort ? (
                <SortableHead key={c.id} column={c.sort} sort={sort.by} onSort={sort.onSort} numeric={c.numeric} className={c.th?.className}>
                  {c.header}
                </SortableHead>
              ) : (
                <TableHead key={c.id} {...c.th} className={cn(c.numeric && "text-right", c.th?.className)}>
                  {c.header}
                </TableHead>
              )
            })}
          </TableRow>
        </TableHeader>
        <TableBody>
          {rows.map((row, i) => {
            const to = open?.(row, i).to
            const cells = shown.map((c) => {
              const td = c.td?.(row, i)
              const cell = c.cell(row, i)
              return (
                <TableCell key={c.id} {...td} className={cn(c.numeric && "text-right tabular-nums", c.className, td?.className)}>
                  {to !== undefined && slotOf(c) === "title" ? <RowLinkContext value={{ to }}>{cell}</RowLinkContext> : cell}
                </TableCell>
              )
            })
            return <Fragment key={rowKey(row, i)}>{desktopRow ? desktopRow(row, cells, i) : <TableRow>{cells}</TableRow>}</Fragment>
          })}
        </TableBody>
      </Table>
    )
  }
  const sortable = cols.filter((c): c is Column<T, K> & { sort: K } => c.sort !== undefined)
  return (
    <div className="flex flex-col gap-2">
      {sort && sortable.length > 0 && (
        <SortMenu
          sort={sort}
          columns={sortable.map((c) => ({ id: c.sort, label: c.sortLabel ?? (typeof c.header === "string" ? c.header : c.id) }))}
        />
      )}
      <ul aria-label={label} className="overflow-hidden rounded-lg border bg-card">
        {rows.map((row, i) => {
          const slots: Record<PhoneSlot, ReactNode[]> = { title: [], value: [], detail: [], body: [] }
          for (const c of cols) {
            const slot = slotOf(c)
            if (slot === "hidden") continue
            const node = (typeof c.phone === "object" ? c.phone.cell : c.cell)(row, i)
            if (hasContent(node)) slots[slot].push(<Fragment key={c.id}>{node}</Fragment>)
          }
          return <ListItem key={rowKey(row, i)} slots={slots} opens={open?.(row, i) ?? {}} className={listClassName?.(row, i)} />
        })}
      </ul>
    </div>
  )
}

/** A link or button stretched over the whole row, in the style of a CollapsibleRow. */
const stretched = "block w-full text-left outline-none after:absolute after:inset-0 after:content-['']"

function ListItem({ slots, opens: row, className }: { slots: Record<PhoneSlot, ReactNode[]>; opens: ListRowOpens; className?: string }) {
  const id = useId()
  const titleRef = useRef<HTMLSpanElement>(null)
  const opens = row.to !== undefined || row.onOpen !== undefined
  useLayoutEffect(() => {
    if (import.meta.env.DEV && opens) assertNoControls(titleRef.current)
  })
  const value = slots.value.length > 0 ? slots.value : null
  const detail = slots.detail.length > 0 ? slots.detail.flatMap((d, i) => (i === 0 ? [d] : [" · ", d])) : null
  const body = slots.body.length === 0 ? null : slots.body.length === 1 ? slots.body : slots.body.map((b, i) => <span key={i} className="block">{b}</span>)
  const describedBy = [value && `${id}-value`, detail && `${id}-detail`, body && `${id}-body`].filter(Boolean).join(" ") || undefined
  const title = (
    <span ref={titleRef} className="block truncate font-medium">
      {slots.title}
    </span>
  )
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
  return (
    <li className={cn("border-b last:border-b-0", className)}>
      {/* The row's stretched link or button covers its text, so a name in it is text, not a link. */}
      <RowLinkContext value={opens ? "plain" : undefined}>
        <div className="relative flex items-center gap-3 px-4 py-3 hover:bg-muted/60 has-[[data-row-trigger]:focus-visible]:ring-2 has-[[data-row-trigger]:focus-visible]:ring-ring has-[[data-row-trigger]:focus-visible]:ring-inset">
          <div className="flex min-w-0 flex-1 flex-col gap-0.5">
            {trigger}
            {detail && (
              <span id={`${id}-detail`} className="truncate text-sm text-muted-foreground">
                {detail}
              </span>
            )}
            {body && (
              // A closed row's text is cut to three lines; an open row's sits above the stretched
              // button, so it can be selected and copied.
              <p id={`${id}-body`} className={cn("text-sm break-words whitespace-pre-wrap", row.expanded ? "relative z-10" : "line-clamp-3")}>
                {body}
              </p>
            )}
          </div>
          {value && (
            <span id={`${id}-value`} className="flex shrink-0 flex-col items-end self-start text-sm tabular-nums">
              {value}
            </span>
          )}
          {opens && (
            <ChevronRight aria-hidden className={cn("size-4 shrink-0 text-muted-foreground transition-transform", row.expanded && "rotate-90")} />
          )}
        </div>
      </RowLinkContext>
      {row.expanded && <div className="px-4 pb-4">{row.panel}</div>}
      {row.controls != null && <div className="px-4 pb-4">{row.controls}</div>}
    </li>
  )
}

/**
 * A row that opens something names its link or button with its title, so the title holds no
 * link or button of its own: the stretched one would cover it, and a screen reader would hear
 * a control inside a control. Checked as the row renders, in development and tests.
 */
function assertNoControls(title: HTMLElement | null) {
  const control = title?.querySelector("a[href], button, input, select, textarea, [role=button], [role=link]")
  if (control) throw new Error(`A list row that opens something holds <${control.tagName.toLowerCase()}> in its title: "${title?.textContent}"`)
}

function SortMenu<K extends string>({ sort: { by, onSort }, columns }: { sort: TableSort<K>; columns: { id: K; label: string }[] }) {
  const current = columns.find((c) => c.id === by.key)
  const Arrow = by.asc ? ArrowUp : ArrowDown
  const desc = !by.asc
  return (
    <div className="flex justify-end">
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button size="sm" variant="outline" aria-label={`Sort: ${current?.label ?? by.key}, ${desc ? "descending" : "ascending"}`}>
            <span className="text-muted-foreground">Sort:</span>
            {current?.label ?? by.key}
            <Arrow aria-hidden />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          <DropdownMenuRadioGroup value={by.key}>
            {columns.map((c) => (
              // Picking the sorted column again flips it, as its header does.
              <DropdownMenuRadioItem key={c.id} value={c.id} onSelect={() => onSort(c.id)}>
                {c.label}
                {c.id === by.key && <Arrow aria-hidden className="ml-auto" />}
              </DropdownMenuRadioItem>
            ))}
          </DropdownMenuRadioGroup>
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  )
}
