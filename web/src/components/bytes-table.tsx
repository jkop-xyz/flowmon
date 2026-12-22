import type { Column } from "@/components/responsive-table"
import { formatBytes } from "@/lib/format"

/**
 * Byte columns keep one width, so the name column takes the spare room and the numbers
 * stay together instead of spreading to the card's edge (#72).
 */
export const numberColumn = "w-28"

export type BytesColumn = "received" | "sent" | "total"

type Bytes = { receivedBytes: number; sentBytes: number; totalBytes: number }

/**
 * Received, sent and total as sortable columns, of `bytes(row)`; a row without bytes leaves
 * them empty. A phone shows the total on the right, and received and sent in line two as
 * BytesInOut: `inOut` puts it among the other columns.
 */
export function bytesColumns<T>(bytes: (row: T) => Bytes | undefined) {
  const column = (id: BytesColumn, header: string, n: (b: Bytes) => number, phone: "value" | "hidden"): Column<T, BytesColumn> => ({
    id,
    header,
    sort: id,
    numeric: true,
    th: { className: numberColumn },
    className: numberColumn,
    cell: (row) => {
      const b = bytes(row)
      return b && formatBytes(n(b))
    },
    phone,
  })
  const inOut: Column<T, BytesColumn> = {
    id: "in-out",
    header: "Received and sent",
    desktop: false,
    cell: (row) => {
      const b = bytes(row)
      return b && <BytesInOut item={b} />
    },
    phone: "detail",
  }
  return {
    received: column("received", "Received", (b) => b.receivedBytes, "hidden"),
    sent: column("sent", "Sent", (b) => b.sentBytes, "hidden"),
    total: column("total", "Total", (b) => b.totalBytes, "value"),
    inOut,
  }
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
