import { Clock } from "lucide-react"

import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { timeRangePresets, useTimeRange } from "@/lib/time-range"

export function TimeRangePicker() {
  const { range, setRange } = useTimeRange()

  return (
    <Select value={range.value} onValueChange={(next) => next !== range.value && setRange(next)}>
      <SelectTrigger size="sm" className="min-w-0 flex-1 *:data-[slot=select-value]:flex-1 *:data-[slot=select-value]:text-left sm:w-44 sm:flex-none" aria-label="Time range">
        <Clock className="size-4 text-muted-foreground" />
        <SelectValue />
      </SelectTrigger>
      <SelectContent align="end">
        {range.window && <SelectItem value={range.value}>{range.label}</SelectItem>}
        {timeRangePresets.map((p) => (
          <SelectItem key={p.value} value={p.value}>
            {p.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}
