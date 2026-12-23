/** The Flow Explorer with these filters alone. `search` is a chart's window (`windowSearch`), where the link is about one. */
export function explorerFor(filters: Record<string, string>, search = "") {
  const params = new URLSearchParams(search)
  for (const [k, v] of Object.entries(filters)) params.set(k, v)
  return { pathname: "/flows", search: `?${params}` }
}
