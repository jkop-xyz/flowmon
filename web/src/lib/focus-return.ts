import type { RefObject } from "react"

/**
 * What to focus when a dialog or sheet closes. A menu item unmounts with its menu, so from a menu
 * that is the menu's trigger; otherwise it is whatever has focus now.
 */
export function returnTarget(): HTMLElement | null {
  const active = document.activeElement
  if (!(active instanceof HTMLElement) || active === document.body) return null
  const menu = active.closest('[role="menu"]')
  if (!menu) return active
  return document.querySelector<HTMLElement>(`[aria-controls="${CSS.escape(menu.id)}"]`) ?? active
}

const modal = '[role="dialog"],[role="alertdialog"]'

/**
 * The `onCloseAutoFocus` of a dialog or sheet: focus goes back to its opener. When the opener is
 * gone (its row was deleted) or there was none (a shortcut opened it), it goes to the page's
 * `main`, never to `<body>`. Focus someone already moved on purpose, such as to the heading of
 * the page a link in the sheet led to, stays where it is. Focus still inside a dialog or sheet
 * is on its way out, so it doesn't count: Discard, in the question that closes a sheet, must not
 * keep the sheet from giving focus back. `own` is the caller's handler, which may prevent this one.
 */
export function closeFocus(opener: RefObject<HTMLElement | null>, own?: (event: Event) => void) {
  return (event: Event) => {
    own?.(event)
    if (event.defaultPrevented) return
    const active = document.activeElement
    if (active instanceof HTMLElement && active !== document.body && active.isConnected && !active.closest(modal)) {
      event.preventDefault()
      return
    }
    if (opener.current?.isConnected) {
      event.preventDefault()
      opener.current.focus()
      return
    }
    // Radix may still give focus to a Trigger; if that leaves it nowhere, the page is the place.
    setTimeout(() => {
      if (document.activeElement === document.body) document.getElementById("main")?.focus()
    }, 0)
  }
}
