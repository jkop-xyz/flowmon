import { Router } from "lucide-react"
import { Link } from "react-router"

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
        {target ? (
          <div className="flex flex-wrap items-center gap-2">
            <code className="min-w-0 rounded-md border bg-muted px-2 py-1 font-mono break-all select-all">{target}</code>
            <CopyButton text={target} />
          </div>
        ) : (
          <p className="text-muted-foreground">Flowmon isn't listening: no collector address is configured.</p>
        )}
        <Link to={guidesPath} className="w-fit underline underline-offset-4">
          Open the MikroTik setup guide
        </Link>
      </PopoverContent>
    </Popover>
  )
}
