/** Something the person changed and hasn't saved: what it is now, and what it was when they began. */
export type Edit<V> = { value: V; from: V }

/** By field, or by Interface number. */
export type Edits<V> = Record<string, Edit<V>>

const kept = <V>(edits: Edits<V>, test: (key: string, edit: Edit<V>) => boolean): Edits<V> =>
  Object.fromEntries(Object.entries(edits).filter(([key, edit]) => test(key, edit)))

/** The edits that change something: not those put back to where they began, or to what is `stored` now. */
export const changed = <V>(edits: Edits<V>, stored: Record<string, V>): Edits<V> =>
  kept(edits, (key, { value, from }) => value !== from && value !== stored[key])

/** What each thing in `stored` shows: the person's edit, else what is stored. */
export function shown<V>(edits: Edits<V>, stored: Record<string, V>): Record<string, V> {
  const over = changed(edits, stored)
  return Object.fromEntries(Object.entries(stored).map(([key, v]) => [key, key in over ? over[key].value : v]))
}

/** After typing: the text the person began from is kept, so typing back to it changes nothing. */
export const typeText = (edits: Edits<string>, stored: Record<string, string>, key: string, value: string): Edits<string> => ({
  ...edits,
  [key]: { value, from: (changed(edits, stored)[key] ?? { from: stored[key] }).from },
})

/** After a choice (a role, a switch): it is meant as it reads, so only what is stored now counts as unchanged. */
export const choose = <V>(edits: Edits<V>, stored: Record<string, V>, key: string, value: V): Edits<V> => ({
  ...edits,
  [key]: { value, from: stored[key] },
})

export const without = <V>(edits: Edits<V>, keys: Iterable<string | number>): Edits<V> => {
  const gone = new Set([...keys].map(String))
  return kept(edits, (key) => !gone.has(key))
}

/** What is left once `sent` is saved and the server holds `stored`: what was changed since, also back to how it was. */
export function leftAfter<V>(edits: Edits<V>, sent: Edits<V>, stored: Record<string, V>): Edits<V> {
  const since = kept(edits, (key, { value }) => !(key in sent) || value !== sent[key].value)
  const rebased = Object.entries(since).map(([key, e]) => [key, key in sent ? { ...e, from: sent[key].value } : e])
  return changed(Object.fromEntries(rebased), stored)
}
