import type { StorageEngine } from "@/lib/api"

/** A new connection's form values: each field's default, empty for the rest. */
export function initialValues(engine: StorageEngine): Record<string, string> {
  return Object.fromEntries(engine.fields.map((f) => [f.key, f.default ?? ""]))
}
