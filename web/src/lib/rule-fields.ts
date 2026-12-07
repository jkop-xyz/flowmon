import type { RuleField } from "@/lib/api"

/** Whether a field with a `when` condition ("subject=device,host") is shown for the values. */
export function fieldShown(f: RuleField, fields: RuleField[], values: Record<string, string>) {
  if (!f.when) return true
  const [key, list = ""] = f.when.split("=")
  const have = values[key] || fields.find((o) => o.key === key)?.default || ""
  return list.split(",").includes(have)
}

export const cooldowns = [
  { seconds: 0, label: "No cooldown" },
  { seconds: 600, label: "10 minutes" },
  { seconds: 3600, label: "1 hour" },
  { seconds: 6 * 3600, label: "6 hours" },
  { seconds: 24 * 3600, label: "1 day" },
]

export function cooldownLabel(seconds: number) {
  return cooldowns.find((c) => c.seconds === seconds)?.label ?? `${Math.round(seconds / 60)} minutes`
}

/** The override to store for an edited message: a part equal to the built-in text is stored as empty, so the Rule keeps following it. */
export function overrideOf(builtin: { title: string; body: string }, edited: { title: string; body: string }) {
  return {
    title: edited.title.trim() === builtin.title.trim() ? "" : edited.title.trim(),
    body: edited.body.trim() === builtin.body.trim() ? "" : edited.body.trim(),
  }
}
