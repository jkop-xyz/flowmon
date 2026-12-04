import { ExternalLink, Router, ShieldAlert } from "lucide-react"
import { Link, useLocation } from "react-router"

import { AreaChip } from "@/components/area-chip"
import { QueryError } from "@/components/page"
import { Badge } from "@/components/ui/badge"
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import type { DeviceSoftware, RouterOSOverview, SecurityNotice } from "@/lib/api"
import { formatDate } from "@/lib/format"
import { cn } from "@/lib/utils"

/** A link out of Flowmon, to MikroTik. */
function External({ href, className, children }: { href: string; className?: string; children: React.ReactNode }) {
  return (
    <a href={href} target="_blank" rel="noreferrer" className={cn("underline-offset-4 hover:underline", className)}>
      {children}
    </a>
  )
}

/** Each MikroTik device's RouterOS, the newest on its update channel with its changelog, and its firmware. */
export function RouterOSCard({ devices }: { devices: DeviceSoftware[] }) {
  return (
    <Card className="min-w-0">
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <AreaChip area="exporters" icon={Router} />
          RouterOS
        </CardTitle>
        <CardDescription>What each MikroTik device runs, and the newest version on its update channel.</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-3 text-sm">
        {devices.map((d, i) => (
          <DeviceVersion key={d.source} d={d} className={cn(i > 0 && "border-t pt-3")} />
        ))}
      </CardContent>
    </Card>
  )
}

function DeviceVersion({ d, className }: { d: DeviceSoftware; className?: string }) {
  const { search } = useLocation()
  const firmwarePending = d.firmware && d.firmwareUpgrade && d.firmware !== d.firmwareUpgrade
  return (
    <div className={cn("flex flex-col gap-1.5", className)}>
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
        <span className="min-w-0">
          <Link
            to={{ pathname: `/snmp/${encodeURIComponent(d.source)}`, search }}
            className="underline-offset-4 hover:underline"
          >
            {d.name}
          </Link>
          {d.board && <span className="ml-2 text-xs text-muted-foreground">{d.board}</span>}
        </span>
        <span className="text-xs text-muted-foreground">
          Installed <span className="font-mono text-sm font-medium text-foreground">{d.version}</span>
          {d.released && ` · ${formatDate(d.released)}`}
        </span>
      </div>
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground">
        {d.latest ? (
          <>
            {d.updateAvailable ? (
              <Badge asChild>
                <External href={d.latest.changelog}>
                  RouterOS {d.latest.version} available
                  <ExternalLink aria-hidden />
                </External>
              </Badge>
            ) : (
              <span>
                Up to date: the newest is{" "}
                <External href={d.latest.changelog} className="font-mono text-foreground underline">
                  {d.latest.version}
                </External>
              </span>
            )}
            <span>
              on {d.channel}, released {formatDate(d.latest.released)}
            </span>
            {d.updateAvailable && (
              <External href={d.latest.changelog} className="text-foreground underline">
                Read the changelog
              </External>
            )}
          </>
        ) : (
          <span title={d.latestError}>Couldn't ask MikroTik for the newest version on {d.channel}.</span>
        )}
      </div>
      {firmwarePending && (
        <p className="text-xs text-muted-foreground">
          <Badge variant="warning" className="mr-2">
            Firmware {d.firmware}
          </Badge>
          Its RouterOS brings firmware <span className="font-mono">{d.firmwareUpgrade}</span>: run{" "}
          <span className="font-mono">/system routerboard upgrade</span>, then restart it.
        </p>
      )}
    </div>
  )
}

/** How many notices the card lists, beyond those published since the oldest installed version. */
const noticesShown = 5

/**
 * MikroTik's security notices, newest first. Those published since the oldest installed RouterOS came out are
 * marked: its release can't hold a fix announced later, though it may not be affected.
 */
export function SecurityNoticesCard({ data }: { data: RouterOSOverview }) {
  const released = data.devices
    .flatMap((d) => (d.released ? [{ at: d.released, version: d.version }] : []))
    .sort((a, b) => a.at.localeCompare(b.at))[0]
  const notices = data.notices
  const since = (n: SecurityNotice) => released !== undefined && n.published > released.at
  const newer = notices.filter(since).length
  const shown = notices.slice(0, Math.max(noticesShown, newer))
  return (
    <Card className="min-w-0">
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <AreaChip area="exporters" icon={ShieldAlert} />
          Security notices
        </CardTitle>
        <CardDescription>
          {released
            ? `MikroTik's newest. Those since RouterOS ${released.version} came out (${formatDate(released.at)}) are marked: read them to see whether they affect you.`
            : "MikroTik's newest security notices."}
        </CardDescription>
        <CardAction>
          <External href="https://mikrotik.com/supportsec" className="text-sm">
            All notices
          </External>
        </CardAction>
      </CardHeader>
      <CardContent>
        {data.noticesError ? (
          <QueryError title="Couldn't load MikroTik's security notices" error={new Error(data.noticesError)} />
        ) : notices.length === 0 ? (
          <p className="text-sm text-muted-foreground">MikroTik lists no security notices.</p>
        ) : (
          <ul className="flex flex-col divide-y text-sm">
            {shown.map((n) => (
              <li key={n.link} className="flex flex-col gap-0.5 py-2 first:pt-0">
                <span className="flex flex-wrap items-baseline justify-between gap-x-3">
                  <External href={n.link} className="font-medium">
                    {n.title}
                  </External>
                  <span className="flex items-center gap-2 text-xs text-muted-foreground">
                    {since(n) && <Badge variant="warning">Since your version</Badge>}
                    {formatDate(n.published)}
                  </span>
                </span>
                {n.summary && <span className="line-clamp-2 text-xs text-muted-foreground">{n.summary}</span>}
              </li>
            ))}
          </ul>
        )}
      </CardContent>
    </Card>
  )
}
