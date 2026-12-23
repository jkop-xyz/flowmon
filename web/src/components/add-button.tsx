import { Plus } from "lucide-react"
import { type To } from "react-router"

import { Link } from "@/components/link"
import { Button } from "@/components/ui/button"

/**
 * The one way to add something: a page's create button in Page's actions, a section's add
 * in Section's action. The verb is always "Add", so pass the thing: noun="user" reads
 * "Add user". A link when it goes to another page, a button when it opens a form here.
 */
export function AddButton({
  noun,
  short,
  onClick,
  to,
  disabled,
}: {
  noun: string
  /** Shows just "Add" where the row or section already names the thing; the name stays on the button for screen readers. */
  short?: boolean
  onClick?: () => void
  to?: To
  disabled?: boolean
}) {
  const content = (
    <>
      <Plus />
      {short ? "Add" : `Add ${noun}`}
    </>
  )
  const label = short ? `Add ${noun}` : undefined
  return to ? (
    <Button asChild size="sm" variant="outline">
      <Link to={to} aria-label={label}>
        {content}
      </Link>
    </Button>
  ) : (
    <Button size="sm" variant="outline" aria-label={label} onClick={onClick} disabled={disabled}>
      {content}
    </Button>
  )
}
