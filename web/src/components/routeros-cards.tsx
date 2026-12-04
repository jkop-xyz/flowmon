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
    <Card className="min-w-0 gap-4">
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <AreaChip area="exporters" icon={Router} />
          RouterOS
        </CardTitle>
        <CardDescription>Installed, and the newest on each device's update channel.</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-2 text-sm">
        {devices.map((d, i) => (
          <DeviceVersion key={d.source} d={d} className={cn(i > 0 && "border-t pt-2")} />
        ))}
      </CardContent>
    </Card>
  )
}

function DeviceVersion({ d, className }: { d: DeviceSoftware; className?: string }) {
  const { search } = useLocation()
  const firmwarePending = d.firmware && d.firmwareUpgrade && d.firmware !== d.firmwareUpgrade
  return (
    <div className={cn("flex flex-col gap-1", className)}>
      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
        <span className="min-w-0 truncate">
          <Link
            to={{ pathname: `/snmp/${encodeURIComponent(d.source)}`, search }}
            className="underline-offset-4 hover:underline"
          >
            {d.name}
          </Link>
          {d.board && <span className="ml-2 text-xs text-muted-foreground">{d.board}</span>}
        </span>
        <span className="flex items-center gap-2 text-xs text-muted-foreground">
          <span className="font-mono text-sm font-medium text-foreground">{d.version}</span>
          {d.latest &&
            (d.updateAvailable ? (
              <Badge asChild>
                <External href={d.latest.changelog}>
                  {d.latest.version} available
                  <ExternalLink aria-hidden />
                </External>
              </Badge>
            ) : (
              "up to date"
            ))}
        </span>
      </div>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
        {d.released && <span>Installed version from {formatDate(d.released)}</span>}
        {d.latest ? (
          <span>
            Newest on {d.channel}:{" "}
            <External href={d.latest.changelog} className="font-mono text-foreground underline">
              {d.latest.version}
            </External>{" "}
            from {formatDate(d.latest.released)}
          </span>
        ) : (
          <span title={d.latestError}>
            Couldn't ask MikroTik for the newest on {d.channel}
          </span>
        )}
        {firmwarePending && (
          <Badge variant="warning" title="Run /system routerboard upgrade, then restart the device.">
            Firmware {d.firmware} → {d.firmwareUpgrade}
          </Badge>
        )}
      </div>
    </div>
  )
}

/**
 * MikroTik's security notices, newest first, in a scrolling list. Those published since the oldest installed
 * RouterOS came out are marked: its release can't hold a fix announced later, though it may not be affected.
 */
export function SecurityNoticesCard({ data }: { data: RouterOSOverview }) {
  const released = data.devices
    .flatMap((d) => (d.released ? [{ at: d.released, version: d.version }] : []))
    .sort((a, b) => a.at.localeCompare(b.at))[0]
  const notices = data.notices
  const since = (n: SecurityNotice) => released !== undefined && n.published > released.at
  const newer = notices.filter(since).length
  return (
    <Card className="min-w-0 gap-4">
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <AreaChip area="exporters" icon={ShieldAlert} />
          Security notices
        </CardTitle>
        <CardDescription>
          {released
            ? `${newer} since RouterOS ${released.version} came out (${formatDate(released.at)}): read them to see whether they affect you.`
            : "MikroTik's newest first."}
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
          <ul
            className="-mr-2 flex max-h-56 flex-col divide-y overflow-y-auto pr-2 text-sm"
            tabIndex={0}
            aria-label="Security notices"
          >
            {notices.map((n) => (
              <li key={n.link} className="flex flex-col py-1.5 first:pt-0">
                <span className="flex items-baseline justify-between gap-3">
                  <External href={n.link} className="truncate font-medium">
                    {n.title}
                  </External>
                  <span className="flex shrink-0 items-center gap-2 text-xs text-muted-foreground">
                    {since(n) && <Badge variant="warning">New to you</Badge>}
                    {formatDate(n.published)}
                  </span>
                </span>
                {n.summary && (
                  <span className="truncate text-xs text-muted-foreground" title={n.summary}>
                    {n.summary}
                  </span>
                )}
              </li>
            ))}
          </ul>
        )}
      </CardContent>
    </Card>
  )
}
