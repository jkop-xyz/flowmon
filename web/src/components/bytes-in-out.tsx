import { formatBytes } from "@/lib/format"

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
