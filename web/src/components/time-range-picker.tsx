import { Check, ChevronDown, Clock, ZoomOut } from "lucide-react"
import { useState, type FormEvent } from "react"

import { Field } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover"
import { invalid, useFieldErrors } from "@/lib/field-errors"
import {
  liveLike,
  parseCustomWindow,
  resolveRange,
  timeRangePresets,
  toLocalInput,
  useTimeRange,
} from "@/lib/time-range"

const item = "w-full justify-start"

/**
 * The time range: a preset, or an exact window. Besides the presets the popover has Custom (a from and to
 * in local time), Zoom out (the next preset, or double the window around its middle) and, for a window,
 * Back to live. Each part is its own section so another can join them.
 */
export function TimeRangePicker() {
  const { range, setRange, setWindow, zoomOut, canZoomOut } = useTimeRange()
  const [open, setOpen] = useState(false)
  const [custom, setCustom] = useState(false)
  const done = (then: () => void) => () => {
    then()
    setOpen(false)
  }
  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next)
        if (!next) setCustom(false)
      }}
    >
      <PopoverTrigger asChild>
        <Button
          variant="outline"
          size="sm"
          className="min-w-0 flex-1 justify-start font-normal sm:max-w-72 sm:min-w-44 sm:flex-none"
          aria-label={`Time range: ${range.label}`}
        >
          <Clock className="text-muted-foreground" />
          <span className="min-w-0 flex-1 truncate text-left">{range.label}</span>
          <ChevronDown className="text-muted-foreground" />
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="flex w-72 flex-col gap-1 p-1.5">
        <div role="group" aria-label="Presets" className="flex flex-col">
          {range.window && (
            <Button variant="secondary" size="sm" className={item} aria-pressed disabled>
              <Check />
              {range.label}
            </Button>
          )}
          {timeRangePresets.map((p) => (
            <Button
              key={p.value}
              variant="ghost"
              size="sm"
              className={item}
              aria-pressed={!range.window && p.value === range.value}
              onClick={done(() => setRange(p.value))}
            >
              {!range.window && p.value === range.value ? <Check /> : <span className="size-3.5" />}
              {p.label}
            </Button>
          ))}
        </div>
        <div role="group" aria-label="More" className="flex flex-col border-t pt-1">
          <Button variant="ghost" size="sm" className={item} aria-expanded={custom} onClick={() => setCustom(!custom)}>
            Custom…
          </Button>
          {custom && (
            <CustomForm
              initial={resolveRange(range)}
              onApply={(from, to) => {
                setWindow(from, to)
                setOpen(false)
                setCustom(false)
              }}
            />
          )}
          <Button variant="ghost" size="sm" className={item} disabled={!canZoomOut} onClick={done(zoomOut)}>
            <ZoomOut />
            Zoom out
          </Button>
          {range.window && (
            <Button variant="ghost" size="sm" className={item} onClick={done(() => setRange(liveLike(range).value, { replace: false }))}>
              Back to live
              <span className="ml-auto text-xs font-normal text-muted-foreground">{liveLike(range).label}</span>
            </Button>
          )}
        </div>
      </PopoverContent>
    </Popover>
  )
}

/** From and to in local time, checked before they are applied: the start before the end, the end not in the future. */
function CustomForm({
  initial,
  onApply,
}: {
  initial: { from: Date; to: Date }
  onApply: (from: Date, to: Date) => void
}) {
  const [from, setFrom] = useState(() => toLocalInput(initial.from))
  const [to, setTo] = useState(() => toLocalInput(initial.to))
  const [latest] = useState(() => toLocalInput(new Date()))
  const { errors, check, clear } = useFieldErrors({ from: "range-from", to: "range-to" })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const parsed = parseCustomWindow(from, to, Date.now())
    if (check(parsed.errors) && parsed.window) onApply(parsed.window.from, parsed.window.to)
  }
  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-3 px-2 py-2">
      <Field id="range-from" label="From" error={errors.from}>
        <Input
          id="range-from"
          type="datetime-local"
          value={from}
          max={latest}
          onChange={(e) => {
            setFrom(e.target.value)
            clear("from")
          }}
          {...invalid("range-from", errors.from)}
        />
      </Field>
      <Field id="range-to" label="To" error={errors.to}>
        <Input
          id="range-to"
          type="datetime-local"
          value={to}
          max={latest}
          onChange={(e) => {
            setTo(e.target.value)
            clear("to")
          }}
          {...invalid("range-to", errors.to)}
        />
      </Field>
      <Button type="submit" size="sm">
        Show this window
      </Button>
    </form>
  )
}
