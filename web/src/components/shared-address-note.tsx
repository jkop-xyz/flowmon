import { Link } from "@/components/link"
import type { SharedAddress } from "@/lib/api"
import { useDeviceLabels } from "@/lib/devices"

/** How many addresses the note names before "and n more". */
const SHOWN = 3

/**
 * Says that `what` on a Device's page is counted by address, so it may hold another Device's too:
 * each address it shared in the time range, with the other Devices that had it.
 */
export function SharedAddressNote({ what, addresses }: { what: string; addresses?: SharedAddress[] }) {
  const labels = useDeviceLabels()
  if (!addresses?.length) return null
  const more = addresses.length - SHOWN
  return (
    <p className="text-xs text-muted-foreground">
      {what} are counted by address, so some may be another Device's that had the same address in this time range:{" "}
      {addresses.slice(0, SHOWN).map((a, i) => (
        <span key={a.address}>
          {i > 0 && "; "}
          <span className="font-mono">{a.address}</span>, also used by{" "}
          {a.devices.map((mac, j) => (
            <span key={mac}>
              {j > 0 && ", "}
              <Link to={`/devices/${mac}`} className={labels[mac] ? "underline underline-offset-4" : "font-mono underline underline-offset-4"}>
                {labels[mac] ?? mac}
              </Link>
            </span>
          ))}
        </span>
      ))}
      {more > 0 && ` and ${more} more`}.
    </p>
  )
}
