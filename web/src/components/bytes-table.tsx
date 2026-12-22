import { SortableHead } from "@/components/sortable-head"
import { TableCell } from "@/components/ui/table"
import { formatBytes } from "@/lib/format"
import type { Sort } from "@/lib/sort"

/**
 * Byte columns keep one width, so the name column takes the spare room and the numbers
 * stay together instead of spreading to the card's edge (#72).
 */
export const numberColumn = "w-28"

export function BytesCells({ item }: { item: { receivedBytes: number; sentBytes: number; totalBytes: number } }) {
  return (
    <>
      <TableCell className={`${numberColumn} text-right tabular-nums`}>{formatBytes(item.receivedBytes)}</TableCell>
      <TableCell className={`${numberColumn} text-right tabular-nums`}>{formatBytes(item.sentBytes)}</TableCell>
      <TableCell className={`${numberColumn} text-right tabular-nums`}>{formatBytes(item.totalBytes)}</TableCell>
    </>
  )
}

export type BytesColumn = "received" | "sent" | "total"

export function BytesHeads<K extends string>({ sort, onSort }: { sort: Sort<K | BytesColumn>; onSort: (k: K | BytesColumn) => void }) {
  return (
    <>
      <SortableHead column="received" sort={sort} onSort={onSort} numeric className={numberColumn}>
        Received
      </SortableHead>
      <SortableHead column="sent" sort={sort} onSort={onSort} numeric className={numberColumn}>
        Sent
      </SortableHead>
      <SortableHead column="total" sort={sort} onSort={onSort} numeric className={numberColumn}>
        Total
      </SortableHead>
    </>
  )
}

/** Received and sent for a list row's line two: "↓ 1.2 MB ↑ 30 kB". */
export function BytesInOut({ item }: { item: { receivedBytes: number; sentBytes: number } }) {
  return (
    <span className="tabular-nums">
      <span aria-hidden>↓ </span>
      <span className="sr-only">received </span>
      {formatBytes(item.receivedBytes)}
      <span aria-hidden> ↑ </span>
      <span className="sr-only">, sent </span>
      {formatBytes(item.sentBytes)}
    </span>
  )
}
