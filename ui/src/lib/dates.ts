import type { Filter } from "./api"

export const ranges = {
  "24h": { name: "Last 24 hours", hours: 24 },
  "7d": { name: "Last 7 days", hours: 7 * 24 },
  "30d": { name: "Last 30 days", hours: 30 * 24 },
}
export type Range = keyof typeof ranges

/** Days are whole days where the reader is. The last one is included. */
export type Dates = { range?: Range; from?: string; to?: string }

export const isDay = (v: unknown): v is string =>
  typeof v === "string" &&
  /^\d{4}-\d\d-\d\d$/.test(v) &&
  !Number.isNaN(Date.parse(v))

export function bounds(
  { range, from, to }: Dates,
  now = Date.now()
): Pick<Filter, "since" | "until"> {
  if (range)
    return {
      since: new Date(now - ranges[range].hours * 3_600_000).toISOString(),
    }
  const midnight = (day: string, later = 0) => {
    const [y, m, d] = day.split("-").map(Number)
    return new Date(y, m - 1, d + later).toISOString()
  }
  return {
    ...(from ? { since: midnight(from) } : {}),
    ...(to ? { until: midnight(to, 1) } : {}),
  }
}
