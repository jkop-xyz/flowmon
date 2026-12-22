import { ArrowDownLeft, ArrowLeftRight, ArrowUpRight, CopyX, Shuffle, type LucideIcon } from "lucide-react"

import type { Direction, FlowGroupBy } from "@/lib/api"

/** How each Direction is labelled and drawn. */
export const directionInfo: Record<Direction, { label: string; icon: LucideIcon; className: string }> = {
  inbound: { label: "Inbound", icon: ArrowDownLeft, className: "text-chart-1" },
  outbound: { label: "Outbound", icon: ArrowUpRight, className: "text-chart-2" },
  internal: { label: "Internal", icon: ArrowLeftRight, className: "text-muted-foreground" },
  transit: { label: "Transit", icon: Shuffle, className: "text-muted-foreground" },
  uncounted: { label: "Not counted (an Edge Exporter counts it)", icon: CopyX, className: "text-muted-foreground" },
}

/** What the Flow Explorer can group Flows by, as its Group by control names them. */
export const groupLabels: Record<FlowGroupBy, string> = {
  host: "Local Host",
  peer: "Peer",
  service: "Service",
  exporter: "Exporter",
}
