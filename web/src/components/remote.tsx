import { DBIPAttribution } from "@/components/geoip"
import type { Coverage } from "@/lib/api"
import { countedNote, formatDateTime } from "@/lib/format"
import { useGeoIP, usesDBIP } from "@/lib/geoip"

/**
 * Says plainly what an answer about Remote IPs counts: whole hours or days from lists instead of raw
 * Flows, what those leave out, and a time range that starts before any data was kept.
 */
export function CoverageNote({ coverage, rangeFrom }: { coverage: Coverage; rangeFrom: Date }) {
  const notes: string[] = []
  if (coverage.approximate) {
    const unit = coverage.source === "day" ? "day" : "hour"
    notes.push(
      `Approximate: from the busiest ${50} Remote IPs per Local Host and ${unit}. A Remote IP outside a host's busiest in some ${unit} counts as other traffic there.`,
    )
    notes.push(countedNote(coverage))
    const start = coverage.listsFrom ?? coverage.rawFrom
    if (start && new Date(start) > rangeFrom) {
      notes.push(`There is no Remote IP data before ${formatDateTime(start)}.`)
    } else if (!start) {
      notes.push("There is no Remote IP data for this time range yet.")
    }
  }
  if (notes.length === 0) return null
  return <p className="text-xs text-muted-foreground">{notes.join(" ")}</p>
}

export function DBIPNote() {
  const geoip = useGeoIP()
  if (!usesDBIP(geoip.data)) return null
  return (
    <p className="text-xs text-muted-foreground">
      <DBIPAttribution />
    </p>
  )
}

