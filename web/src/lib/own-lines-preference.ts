const storageKey = "flowmon-logs-own-lines"

/** Whether the person last chose to see Flowmon's own lines in Logs. */
export function storedOwnLines(): boolean {
  try {
    return localStorage.getItem(storageKey) === "true"
  } catch {
    return false
  }
}

export function storeOwnLines(shown: boolean) {
  try {
    localStorage.setItem(storageKey, String(shown))
  } catch {
    // Private mode or a full disk: the choice lasts as long as the URL carries it.
  }
}
