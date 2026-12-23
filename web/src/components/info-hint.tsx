import { Info } from "lucide-react"
import type { ReactNode } from "react"

import { Link } from "@/components/link"
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover"

/** Where the full text lives: a path inside Flowmon, or `external` for another site. */
export type DocsTarget = { href: string; external?: boolean }

/** The "Docs" link at the end of a hint or a row's help. */
export function DocsLink({ href, external }: DocsTarget) {
  const link = "shrink-0 text-sm underline underline-offset-4"
  return external ? (
    <a href={href} target="_blank" rel="noreferrer" className={link}>
      Docs
    </a>
  ) : (
    <Link to={href} className={link}>
      Docs
    </Link>
  )
}

/**
 * The one place for an explanation that a returning operator doesn't need on every visit: an
 * (i) next to a heading that opens it. A card or section keeps a single line of description and
 * puts the rest here (give it as the `hint` of a Section or CollapsibleRow). The explanation of
 * something that is still empty belongs in the empty state itself, in full, not here.
 * `title` names what it explains: the button reads "About <title>". Escape closes it and
 * puts focus back on the button.
 */
export function InfoHint({ title, docs, children }: { title: string; docs?: DocsTarget; children: ReactNode }) {
  return (
    <Popover>
      <PopoverTrigger asChild>
        <button
          type="button"
          aria-label={`About ${title}`}
          className="-m-1.5 inline-flex shrink-0 items-center justify-center rounded-full p-1.5 align-middle text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring data-[state=open]:text-foreground"
        >
          <Info aria-hidden className="size-4" />
        </button>
      </PopoverTrigger>
      <PopoverContent aria-label={`About ${title}`} className="flex flex-col items-start gap-2 text-sm font-normal">
        {children}
        {docs && <DocsLink {...docs} />}
      </PopoverContent>
    </Popover>
  )
}
