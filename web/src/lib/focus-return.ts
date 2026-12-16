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

/**
 * The `onCloseAutoFocus` of a dialog or sheet: focus goes back to its opener. When the opener is
 * gone (its row was deleted) or there was none (a shortcut opened it), it goes to the page's
 * `main`, never to `<body>`. Focus someone already moved on purpose, such as to the heading of
 * the page a link in the sheet led to, stays where it is.
 */
export function closeAutoFocus(opener: HTMLElement | null) {
  return (event: Event) => {
    const active = document.activeElement
    if (active && active !== document.body) {
      event.preventDefault()
      return
    }
    if (opener?.isConnected) {
      event.preventDefault()
      opener.focus()
      return
    }
    // Radix may still give focus to a Trigger; if that leaves it nowhere, the page is the place.
    setTimeout(() => {
      if (document.activeElement === document.body) document.getElementById("main")?.focus()
    }, 0)
  }
}
