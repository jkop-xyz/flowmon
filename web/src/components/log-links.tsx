import { ChevronDown } from "lucide-react"
import { Fragment } from "react"
import { useLocation } from "react-router"

import { Link } from "@/components/link"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { addressPath, aroundSearch, flowsAround, hostAround, lineAddresses } from "@/lib/log-links"
import type { DeviceRef } from "@/lib/api"
import { deviceTitle, type LogIP, type LogLine } from "@/lib/logs"
import { useLocalName } from "@/lib/names"

const contextLink = "underline decoration-muted-foreground/50 underline-offset-4 hover:decoration-foreground"

/**
 * Where to go from an expanded line: every line of its host in the minutes around it (on the page that shows
 * it), and for each address it names the Flows around its time and the address's page, then its Device's page.
 */
export function LineContext({ line }: { line: LogLine }) {
  const { pathname } = useLocation()
  const around = aroundSearch(line.time)
  return (
    <nav aria-label="Around this line" className="flex flex-wrap items-baseline gap-x-4 gap-y-1 text-xs">
      <Link to={hostAround(line, pathname)} className={contextLink}>
        ± 2 min from this host
      </Link>
      {lineAddresses(line).map((ip) => (
        <Fragment key={ip.address}>
          <Link to={flowsAround(ip, line.time)} className={contextLink}>
            Flows of <span className="font-mono">{ip.address}</span> around this time
          </Link>
          <Link to={{ pathname: addressPath(ip), search: around }} className={contextLink}>
            {ip.local ? "Local Host" : "Remote IP"} page of <span className="font-mono">{ip.address}</span>
          </Link>
        </Fragment>
      ))}
      {line.device && (
        <Link to={{ pathname: `/devices/${line.device.mac}`, search: around }} className={contextLink}>
          Device page of <DeviceName device={line.device} sender={line.sender} />
        </Link>
      )}
    </nav>
  )
}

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


/** What the pages call the Device a line came from: its name, else its sender address's, else its vendor or MAC. */
function DeviceName({ device, sender }: { device: DeviceRef; sender: string }) {
  return <>{useLocalName(sender, { device }).name ?? deviceTitle(device)}</>
}

/** A line's Device as a link to its page. */
export function DeviceLink({ device, sender }: { device: DeviceRef; sender: string }) {
  return (
    <Link to={`/devices/${device.mac}`} className="underline-offset-4 hover:underline" title={device.mac}>
      <DeviceName device={device} sender={sender} />
    </Link>
  )
}
