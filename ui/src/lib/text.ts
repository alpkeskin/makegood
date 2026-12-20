/** Characters that are invisible or change how the text around them reads. */
const hidden = /[\p{C}\p{Zl}\p{Zp}]/gu

/**
 * Agents write the text that people decide on. Hidden characters are spelled
 * out, so an amount cannot look different from what it is.
 */
export function visible(text: string): string {
  return text.replace(hidden, (c) =>
    c === "\n" || c === "\t"
      ? c
      : `[U+${c.codePointAt(0)!.toString(16).toUpperCase().padStart(4, "0")}]`
  )
}

/**
 * Parses JSON without rounding. A number JavaScript cannot hold exactly becomes
 * text with the digits that were sent.
 */
export function parseExact(json: string): unknown {
  const reviver = (
    _: string,
    value: unknown,
    context?: { source?: string }
  ) => {
    if (typeof value !== "number" || String(value) === context?.source)
      return value
    if (context?.source !== undefined) return context.source
    // Older browsers do not show the digits. Say so instead of guessing.
    return Number.isSafeInteger(value) || Math.abs(value) < 2 ** 53
      ? value
      : `about ${value}`
  }
  return JSON.parse(json, reviver as Parameters<typeof JSON.parse>[1])
}

export function show(value: unknown): string {
  if (value === null || value === undefined) return "none"
  return visible(
    typeof value === "object" ? JSON.stringify(value, null, 2) : String(value)
  )
}

export function ago(time: string, now = Date.now()): string {
  const seconds = Math.max(0, Math.round((now - Date.parse(time)) / 1000))
  if (seconds < 60) return "just now"
  if (seconds < 3600) return `${Math.floor(seconds / 60)} min ago`
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} h ago`
  const days = Math.floor(seconds / 86400)
  return days === 1 ? "1 day ago" : `${days} days ago`
}

/** For tables: the year only when it is another one. */
export function when(time: string, now = new Date()): string {
  const date = new Date(time)
  return date.toLocaleString("en-GB", {
    day: "numeric",
    month: "short",
    hour: "2-digit",
    minute: "2-digit",
    ...(date.getFullYear() === now.getFullYear() ? {} : { year: "numeric" }),
  })
}

export function duration(ms: number): string {
  if (ms < 1000) return `${ms} ms`
  if (ms < 59_950) return `${(ms / 1000).toFixed(1)} s`
  const minutes = Math.round(ms / 60_000)
  if (minutes < 60) return `${minutes} min`
  if (minutes < 1440) return `${Math.floor(minutes / 60)} h ${minutes % 60} min`
  return `${Math.floor(minutes / 1440)} d ${Math.floor((minutes % 1440) / 60)} h`
}

/** An input on one line, for lists. The full one is always a click away. */
export function brief(value: unknown): string {
  if (value === null || value === undefined) return ""
  const short = (v: unknown) =>
    visible(typeof v === "string" ? v : JSON.stringify(v)).replace(/\s+/g, " ")
  if (typeof value !== "object" || Array.isArray(value)) return short(value)
  return Object.entries(value)
    .map(([name, v]) => `${visible(name)}: ${short(v)}`)
    .join(", ")
}

/**
 * One line of a CSV file. Agents write some of the text, so nothing in it may
 * run as a formula in the spreadsheet of whoever opens the file.
 */
export function csvLine(cells: (string | number | undefined)[]): string {
  const quoted = cells.map((cell) => {
    let text = visible(String(cell ?? ""))
    if (typeof cell !== "number" && /^\s*[=+\-@\t]/.test(text))
      text = `'${text}`
    return `"${text.replaceAll('"', '""')}"`
  })
  return quoted.join(",") + "\r\n"
}

export function clock(time: string): string {
  return new Date(time).toLocaleString("en-GB", {
    dateStyle: "medium",
    timeStyle: "medium",
  })
}

export type Entry = { kind: "text" | "number" | "none"; value: string }

/** Writes what a person typed as JSON, or says which field is not right. */
export function writeOutputs(fields: Record<string, Entry>): {
  json?: string
  wrong?: string
} {
  const parts: string[] = []
  for (const [name, { kind, value }] of Object.entries(fields)) {
    const text = value.trim()
    if (kind === "none") parts.push(`${JSON.stringify(name)}:null`)
    else if (kind === "text" && text)
      parts.push(`${JSON.stringify(name)}:${JSON.stringify(text)}`)
    else if (
      kind === "number" &&
      /^-?(0|[1-9]\d*)(\.\d+)?([eE][+-]?\d+)?$/.test(text)
    )
      parts.push(`${JSON.stringify(name)}:${text}`) // digits stay as typed
    else return { wrong: name }
  }
  return { json: `{${parts.join(",")}}` }
}
