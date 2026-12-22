/**
 * Gathers the keys asked for within a few milliseconds into one call of `fetchMany`, `max`
 * keys at a time. A key the answer lacks, or a failed call, gives `missing`: a name is
 * never worth an error, the address shows instead.
 */
export function batcher<V>(fetchMany: (keys: string[]) => Promise<Record<string, V>>, missing: V, max = 200) {
  let waiting = new Map<string, ((v: V) => void)[]>()
  let timer: ReturnType<typeof setTimeout> | undefined
  const flush = () => {
    const batch = waiting
    waiting = new Map()
    timer = undefined
    const keys = [...batch.keys()]
    for (let i = 0; i < keys.length; i += max) {
      const chunk = keys.slice(i, i + max)
      fetchMany(chunk).then(
        (found) => chunk.forEach((k) => batch.get(k)!.forEach((resolve) => resolve(found[k] ?? missing))),
        () => chunk.forEach((k) => batch.get(k)!.forEach((resolve) => resolve(missing))),
      )
    }
  }
  return (key: string) =>
    new Promise<V>((resolve) => {
      waiting.set(key, [...(waiting.get(key) ?? []), resolve])
      timer ??= setTimeout(flush, 10)
    })
}
