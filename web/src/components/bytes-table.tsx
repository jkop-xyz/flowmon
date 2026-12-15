import type { ReactNode } from "react"

import { SortableHead } from "@/components/sortable-head"
import { Table, TableBody, TableCell, TableHeader, TableRow } from "@/components/ui/table"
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

export function DataTable({ head, children }: { head: ReactNode; children: ReactNode }) {
  return (
    <div className="overflow-x-auto">
      <Table>
        <TableHeader>
          <TableRow>{head}</TableRow>
        </TableHeader>
        <TableBody>{children}</TableBody>
      </Table>
    </div>
  )
}
