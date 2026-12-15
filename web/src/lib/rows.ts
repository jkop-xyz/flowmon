/** What a person did to a row: opened it (true), closed it (false), or nothing yet (null). */
export type RowChoice = boolean | null

/**
 * Whether a collapsible row is open. A choice made by hand wins; without one a row
 * opens by itself while it needs attention or something (a link, a picked item) points at it.
 */
export function rowOpen(choice: RowChoice, attention: boolean, targeted: boolean) {
  return choice ?? (attention || targeted)
}

/** A URL hash as text: "#exporter-2001%3Adb8%3A%3A1" is "#exporter-2001:db8::1". */
export function decodeHash(hash: string) {
  try {
    return decodeURIComponent(hash)
  } catch {
    return hash
  }
}

/**
 * Does the URL hash point at a row? Its own `id` does; `holds` also claims the hashes of
 * things inside it, so a link to an item opens the row that holds it.
 */
export function hashTargets(hash: string, id?: string, holds?: (hash: string) => boolean) {
  const decoded = decodeHash(hash)
  return (id !== undefined && decoded === `#${id}`) || !!holds?.(decoded)
}
