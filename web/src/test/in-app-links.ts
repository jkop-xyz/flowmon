import { expect } from "vitest"

/** What another page picked, on the end of an address: what every page shares, then what only the Flow Explorer and Logs read. */
export const sharedQuery = "range=7d&exporter=198.51.100.1"
export const strayQuery = "port=4433&page=3&flow=stray&q=stray&sort=bytes"

/**
 * Checks every link into Flowmon under `root`: it keeps the time range and Exporter of `sharedQuery`
 * and leaves the keys of `strayQuery` behind. Returns their addresses, so a test can also name the
 * ones it is about. A link with a window of its own is only checked for the stray keys.
 */
export function expectLinksCarryOnlyShared(root: ParentNode = document): string[] {
  const hrefs = [...root.querySelectorAll('a[href^="/"]:not([download])')].map((a) => a.getAttribute("href")!)
  const wrong = hrefs.filter((href) => {
    const query = new URL(href, "http://flowmon.example").searchParams
    const kept = query.has("from") || (query.get("range") === "7d" && query.get("exporter") === "198.51.100.1")
    const stray = [...new URLSearchParams(strayQuery)].some(([k, v]) => query.get(k) === v)
    return !kept || stray
  })
  expect(wrong).toEqual([])
  return hrefs
}
