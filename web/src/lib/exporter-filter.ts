import { useSearchParams } from "react-router"

import { withShared } from "@/lib/shared-search"

/**
 * The global Exporter filter, kept in the URL (?exporter=192.168.88.1) like the time
 * range. Empty means all Exporters.
 */
export function useExporterFilter() {
  const [params, setParams] = useSearchParams()
  const exporter = params.get("exporter") ?? ""
  const setExporter = (next: string) => {
    setParams((prev) => withShared(prev, { exporter: next || undefined }), { replace: true })
  }
  return { exporter, setExporter }
}
