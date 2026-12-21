import { ListFilter } from "lucide-react"
import type { ReactNode } from "react"

import { Button } from "@/components/ui/button"
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet"

/**
 * A page's filters on a phone: a "Filters · 2 set" button that opens them in a sheet from the
 * bottom, so the first rows of data aren't pushed below the fold.
 */
export function FilterSheet({
  set,
  description,
  open,
  onOpenChange,
  children,
}: {
  /** How many filters are set. */
  set: number
  description: string
  open: boolean
  onOpenChange: (open: boolean) => void
  children: ReactNode
}) {
  return (
    <>
      <Button variant="outline" onClick={() => onOpenChange(true)}>
        <ListFilter />
        Filters{" "}
        {set > 0 && <span className="font-normal text-muted-foreground">· {set} set</span>}
      </Button>
      <Sheet open={open} onOpenChange={onOpenChange}>
        <SheetContent side="bottom" className="max-h-[85dvh] overflow-y-auto">
          <SheetHeader>
            <SheetTitle>Filters</SheetTitle>
            <SheetDescription>{description}</SheetDescription>
          </SheetHeader>
          <div className="px-4 pb-6">{children}</div>
        </SheetContent>
      </Sheet>
    </>
  )
}
