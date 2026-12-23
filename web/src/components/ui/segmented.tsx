import { cn } from "@/lib/utils"

/**
 * A choice between a few views of the same thing, such as Speed and Data used: one is always picked. The picked one
 * is filled in the strongest colour, so it shows on a card in both themes.
 */
export function Segmented<T extends string>({
  label,
  options,
  value,
  onChange,
  className,
}: {
  /** What is chosen, for a screen reader. */
  label: string
  options: readonly { value: T; label: string }[]
  value: T
  onChange: (value: T) => void
  className?: string
}) {
  return (
    <div role="group" aria-label={label} className={cn("inline-flex w-fit gap-0.5 rounded-lg border border-input bg-muted p-0.5", className)}>
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          aria-pressed={o.value === value}
          onClick={() => onChange(o.value)}
          className={cn(
            "h-7 rounded-md px-2.5 text-[0.8rem] font-medium whitespace-nowrap transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-1 focus-visible:ring-offset-background",
            o.value === value ? "bg-primary text-primary-foreground" : "text-muted-foreground hover:bg-foreground/10 hover:text-foreground",
          )}
        >
          {o.label}
        </button>
      ))}
    </div>
  )
}
