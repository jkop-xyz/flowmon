import * as React from "react"
import { cn } from "cn"
import { SearchIcon } from "lucide-react"

import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog"

/**
 * A command palette: a dialog with a search field over a list of options. The caller owns
 * the state (the text, the active option); these parts give the layout and the ARIA
 * combobox pattern: the field holds focus and names the active option, so arrow keys and
 * Enter work while the user types.
 */
function CommandDialog({
  title,
  description,
  onCloseAutoFocus,
  children,
  ...props
}: React.ComponentProps<typeof Dialog> & {
  title: string
  description: string
  /** Where focus goes when the dialog closes; Radix returns it to a trigger, and this dialog has none. */
  onCloseAutoFocus?: (event: Event) => void
}) {
  return (
    <Dialog {...props}>
      <DialogContent
        aria-describedby="command-description"
        onCloseAutoFocus={onCloseAutoFocus}
        // Full screen on phones, a panel near the top from sm up.
        className="inset-0 h-dvh w-full sm:inset-auto sm:top-[12vh] sm:left-1/2 sm:h-auto sm:max-h-[70vh] sm:w-[36rem] sm:max-w-[calc(100vw-2rem)] sm:-translate-x-1/2 sm:rounded-xl sm:border"
      >
        <DialogTitle className="sr-only">{title}</DialogTitle>
        <DialogDescription id="command-description" className="sr-only">
          {description}
        </DialogDescription>
        {children}
      </DialogContent>
    </Dialog>
  )
}

function CommandInput({ className, ...props }: React.ComponentProps<"input">) {
  return (
    <div className="flex items-center gap-2 border-b px-3 max-sm:pr-12">
      <SearchIcon className="size-4 shrink-0 text-muted-foreground" aria-hidden />
      <input
        data-slot="command-input"
        type="text"
        role="combobox"
        aria-autocomplete="list"
        autoComplete="off"
        autoCorrect="off"
        autoCapitalize="off"
        spellCheck={false}
        className={cn("h-12 w-full min-w-0 bg-transparent text-base outline-none placeholder:text-muted-foreground md:text-sm", className)}
        {...props}
      />
    </div>
  )
}

function CommandList({ className, ...props }: React.ComponentProps<"div">) {
  return <div data-slot="command-list" role="listbox" className={cn("min-h-0 flex-1 overflow-y-auto p-2", className)} {...props} />
}

function CommandGroup({ heading, id, children }: { heading: string; id: string; children: React.ReactNode }) {
  return (
    <div role="group" aria-labelledby={id} className="py-1">
      <div id={id} className="px-2 py-1.5 text-xs font-medium text-muted-foreground">
        {heading}
      </div>
      {children}
    </div>
  )
}

function CommandItem({
  active,
  className,
  children,
  ...props
}: React.ComponentProps<"div"> & { active: boolean }) {
  return (
    <div
      data-slot="command-item"
      role="option"
      aria-selected={active}
      data-active={active}
      className={cn(
        "flex cursor-default items-center gap-3 rounded-lg px-2 py-2 text-sm select-none data-[active=true]:bg-muted [&_svg]:shrink-0",
        className
      )}
      {...props}
    >
      {children}
    </div>
  )
}

/** A message in place of the list. It sits beside the listbox, never inside it. */
function CommandEmpty({ children }: { children: React.ReactNode }) {
  return <p role="status" className="px-3 py-6 text-center text-sm text-muted-foreground">{children}</p>
}

function CommandFooter({ children }: { children: React.ReactNode }) {
  return (
    <div className="hidden items-center gap-4 border-t px-3 py-2 text-xs text-muted-foreground sm:flex" aria-hidden>
      {children}
    </div>
  )
}

function Kbd({ className, ...props }: React.ComponentProps<"kbd">) {
  return <kbd className={cn("rounded border bg-muted px-1.5 py-0.5 font-mono text-[0.7rem] text-muted-foreground", className)} {...props} />
}

export { CommandDialog, CommandEmpty, CommandFooter, CommandGroup, CommandInput, CommandItem, CommandList, Kbd }
