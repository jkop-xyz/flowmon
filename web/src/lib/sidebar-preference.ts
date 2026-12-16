/** Below this width the sidebar starts as the icon rail; from it up, it starts open. */
export const railBelow = 1280

export const wideQuery = `(min-width: ${railBelow}px)`

const storageKey = "flowmon-sidebar-open"

/** What the person chose by toggling the sidebar, or null if they never did. */
export function storedSidebarChoice(storage: Pick<Storage, "getItem"> = localStorage): boolean | null {
  try {
    const value = storage.getItem(storageKey)
    return value === "true" ? true : value === "false" ? false : null
  } catch {
    return null
  }
}

export function storeSidebarChoice(open: boolean, storage: Pick<Storage, "setItem"> = localStorage) {
  try {
    storage.setItem(storageKey, String(open))
  } catch {
    // Private mode or a full disk: the choice lasts until the page closes.
  }
}

/** Whether the sidebar is open: the person's own choice, else open on a wide window and the rail on a narrow one. */
export function sidebarOpen(choice: boolean | null, wide: boolean) {
  return choice ?? wide
}
