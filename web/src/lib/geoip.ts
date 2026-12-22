import { useQuery } from "@tanstack/react-query"

import { type GeoInfo, type GeoIPSource, type GeoIPStatus } from "@/lib/api"
import { countryName } from "@/lib/countries"
import { geoIPQuery } from "@/lib/queries"

export function useGeoIP() {
  return useQuery(geoIPQuery())
}

export const sourceLabels: Record<GeoIPSource, string> = {
  file: "Your file",
  maxmind: "MaxMind GeoLite2",
  dbip: "DB-IP Lite",
}

/** True when any database in use is DB-IP Lite, whose licence (CC BY 4.0) requires attribution. */
export function usesDBIP(status: GeoIPStatus | undefined) {
  return status?.databases.some((d) => d.source === "dbip") ?? false
}

export function countryLabel(code?: string) {
  return code ? `${countryName(code)} (${code})` : "Unknown"
}

export function asnLabel(g: GeoInfo) {
  return g.asn ? `AS${g.asn}${g.asnOrg ? ` ${g.asnOrg}` : ""}` : "Unknown"
}
