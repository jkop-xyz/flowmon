/** The Flow Explorer with a filter, keeping the page's time range and Exporter. */
export function explorerFor(search: string, filters: Record<string, string>) {
  const params = new URLSearchParams(search)
  for (const [k, v] of Object.entries(filters)) params.set(k, v)
  return { pathname: "/flows", search: `?${params}` }
}
