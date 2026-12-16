import { emptyView, logQuery, parseLogView, type LogView } from "@/lib/logs"

/** The filter of a log Rule as the Logs page's view: the Rule stores it as the log search API's query string. */
export function ruleFilterView(value: string): LogView {
  return value ? parseLogView(new URLSearchParams(value)) : emptyView
}

/** The query string a Rule stores for a view; grouping, trace and Session don't belong to a Rule. */
export function ruleFilterValue(view: LogView): string {
  return logQuery({ ...view, trace: "", group: "", session: "" }).toString()
}
