/** The Exporters section of the Sources page. */
export const exportersAnchor = "exporters"

/** The Exporter's page: its setup while it has any left, then its details. The colons of an IPv6 address stay as they are. */
export const exporterPath = (address: string) => `/sources/exporters/${encodeURIComponent(address).replaceAll("%3A", ":")}`

/** The anchor of one Exporter's classification history, on its page. */
export const classificationHistoryId = (address: string) => `classification-history-${address}`

/** The page of an Exporter's classification history. */
export const classificationHistoryPath = (address: string) => `${exporterPath(address)}#${classificationHistoryId(address)}`

/**
 * An Exporter's page for an old Sources anchor ("#exporter-192.0.2.1", "#classification-history-192.0.2.1",
 * from before each Exporter had a page), or undefined for any other hash.
 */
export function legacyExporterPath(hash: string): { pathname: string; hash: string } | undefined {
  let decoded = hash
  try {
    decoded = decodeURIComponent(hash)
  } catch {
    // A malformed escape is not one of ours.
  }
  const history = classificationHistoryId("")
  if (decoded.startsWith(`#${history}`)) {
    const address = decoded.slice(history.length + 1)
    return { pathname: exporterPath(address), hash: `#${classificationHistoryId(address)}` }
  }
  if (decoded.startsWith("#exporter-")) return { pathname: exporterPath(decoded.slice("#exporter-".length)), hash: "" }
  return undefined
}

/** The MikroTik guide section on traffic Traffic Flow can't see (hardware offload). */
export const offloadId = "offload"
