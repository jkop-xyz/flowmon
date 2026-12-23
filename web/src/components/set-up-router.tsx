import { Router } from "lucide-react"

import { Link } from "@/components/link"
import { CopyButton } from "@/components/source-receive"
import { Button } from "@/components/ui/button"
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover"
import type { ListenerStatus } from "@/lib/api"
import { guidesPath } from "@/lib/navigation"
import { sendTarget } from "@/lib/receive-address"

/** The Exporters row's action: what to point a router at, to copy, and the guide that says how. */
export function SetUpRouter({ listeners }: { listeners: ListenerStatus[] }) {
  const target = sendTarget(listeners)
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button size="sm" variant="outline">
          <Router />
          Set up a router
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="flex w-96 max-w-[calc(100vw-2rem)] flex-col gap-3 text-sm">
        <p>Point the router's flow export (IPFIX, NetFlow v9 or v5) at this address. It appears here as soon as its first packet arrives.</p>
        {target?.address ? (
          <div className="flex flex-wrap items-center gap-2">
            <code className="min-w-0 rounded-md border bg-muted px-2 py-1 font-mono break-all select-all">{target.address}</code>
            <CopyButton text={target.address} />
          </div>
        ) : target ? (
          <>
            <p>
              Send it to this machine's address on your network, on port{" "}
              <code className="rounded-md border bg-muted px-1.5 py-0.5 font-mono">{target.port}</code> (UDP).
            </p>
            {target.pageHost && (
              <p className="text-muted-foreground">
                This page was opened at <span className="font-mono">{target.pageHost.slice(0, target.pageHost.lastIndexOf(":"))}</span>. If
                that is this machine's own address, the router can use <span className="font-mono">{target.pageHost}</span>.
              </p>
            )}
          </>
        ) : (
          <p className="text-muted-foreground">Flowmon isn't listening: no collector address is configured.</p>
        )}
        {target && (
          <p className="text-muted-foreground">
            Behind a reverse proxy, the router needs the collector machine's own address, not the web address.
          </p>
        )}
        <Link to={guidesPath} className="w-fit underline underline-offset-4">
          Open the MikroTik setup guide
        </Link>
      </PopoverContent>
    </Popover>
  )
}
