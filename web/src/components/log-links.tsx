import { ChevronDown } from "lucide-react"
import { Link } from "react-router"

import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { addressPath, aroundSearch, flowsAround } from "@/lib/log-links"
import type { DeviceRef } from "@/lib/api"
import { deviceTitle, type LogIP } from "@/lib/logs"

/**
 * An address in a log line as a link with a small menu: its page, the Flows around the
 * line's time, and the lines that mention it. `onMention` narrows the Logs page in place.
 */
export function IPMenu({ ip, time, onMention }: { ip: LogIP; time: string; onMention: (address: string) => void }) {
  const flows = flowsAround(ip, time)
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button size="xs" variant="ghost" className="h-auto gap-1 px-1 py-0 font-mono text-xs underline decoration-dotted underline-offset-4" aria-label={`Open the menu for ${ip.address}`}>
          {ip.address}
          <ChevronDown className="size-3" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start">
        <DropdownMenuLabel className="font-mono text-xs font-normal">{ip.address}</DropdownMenuLabel>
        <DropdownMenuSeparator />
        <DropdownMenuItem asChild>
          <Link to={{ pathname: addressPath(ip), search: aroundSearch(time) }}>{ip.local ? "Local Host page" : "Remote IP page"}</Link>
        </DropdownMenuItem>
        <DropdownMenuItem asChild>
          <Link to={flows}>Flows around this time</Link>
        </DropdownMenuItem>
        <DropdownMenuItem onSelect={() => onMention(ip.address)}>Lines mentioning this IP</DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}


/** A line's Device as a link to its page: its name, or its vendor, or its MAC. */
export function DeviceLink({ device }: { device: DeviceRef }) {
  return (
    <Link to={`/devices/${device.mac}`} className="underline-offset-4 hover:underline" title={`${deviceTitle(device)} · ${device.mac}`}>
      {deviceTitle(device)}
    </Link>
  )
}
