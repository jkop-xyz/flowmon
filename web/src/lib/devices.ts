import { useQuery } from "@tanstack/react-query"

import { fetchDeviceLabels } from "@/lib/api"

export const deviceLabelsKey = ["device-labels"]

/** The names given to Devices, by MAC, and whether they have loaded. */
export function useDeviceLabelState(): { labels: Record<string, string>; loaded: boolean } {
  const query = useQuery({
    queryKey: deviceLabelsKey,
    queryFn: ({ signal }) => fetchDeviceLabels(signal),
    staleTime: 60_000,
  })
  return { labels: query.data?.labels ?? {}, loaded: query.isSuccess }
}

/** The names given to Devices, by MAC; empty until loaded. */
export function useDeviceLabels(): Record<string, string> {
  return useDeviceLabelState().labels
}

/** Whether a MAC contains what was typed, in any notation: "5e-00", "5e:00" and "5e00" find 02:00:5e:00:00:01. needle is lower case. */
export function macMatches(mac: string | undefined, needle: string): boolean {
  if (!mac || !needle) return false
  if (mac.includes(needle)) return true
  const bare = needle.replace(/[:.-]/g, "")
  return bare.length >= 3 && /^[0-9a-f]+$/.test(bare) && mac.replace(/:/g, "").includes(bare)
}
