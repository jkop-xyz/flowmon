/** The days typed in a DaysField, or undefined when that is no whole number from 1 to `max`. */
export function wholeDays(typed: string, max = 730): number | undefined {
  const n = Number(typed)
  return typed.trim() !== "" && Number.isInteger(n) && n >= 1 && n <= max ? n : undefined
}

export const daysText = (n: number) => `${n} ${n === 1 ? "day" : "days"}`
