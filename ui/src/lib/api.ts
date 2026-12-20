import { parseExact } from "./text"

export type TxState =
  | "CREATED"
  | "RUNNING"
  | "WAITING"
  | "COMPENSATING"
  | "REQUIRES_ATTENTION"
  | "COMPLETED"
  | "COMPENSATED"
  | "FAILED"
  | "PARTIALLY_FAILED"
  | "CANCELLED"

export type OpState =
  | "PENDING"
  | "AWAITING_APPROVAL"
  | "RUNNING"
  | "RETRY_WAIT"
  | "UNKNOWN"
  | "SUCCEEDED"
  | "FAILED"
  | "SKIPPED"
  | "COMPENSATING"
  | "COMPENSATED"
  | "COMPENSATION_FAILED"

export type OpDecision =
  | "approve"
  | "reject"
  | "retry"
  | "applied"
  | "not_applied"
  | "compensated"
  | "kept"
export type TxDecision = "commit" | "compensate" | "pause" | "resume"

export type Attempt = {
  id: string
  check?: boolean
  started_at: string
  ended_at?: string
  outcome?: "applied" | "not_applied" | "rejected" | "unknown"
  found?: boolean
  error?: string
  duration_ms: number
}

export type Operation = {
  id: string
  operation: string
  description?: string
  state: OpState
  effect: string
  depends_on?: string[]
  input?: unknown
  output?: unknown
  error?: string
  kept?: boolean
  attempts?: Attempt[]
  compensation_attempts?: Attempt[]
  decisions?: OpDecision[]
  outputs?: string[]
}

export type Transaction = {
  id: string
  key?: string
  parent_id?: string
  client: string
  state: TxState
  reason?: string
  metadata?: Record<string, string>
  created_at: string
  completed_at?: string
  duration_ms?: number
  operations?: Operation[]
  decisions?: TxDecision[]
}

export type HistoryEvent = {
  id: number
  operation_id?: string
  type: string
  time: string
  data?: Record<string, unknown>
}

export type Page = {
  transactions: Transaction[]
  /** How many there are per state, whatever states were asked for. */
  counts?: Partial<Record<TxState, number>>
}

export type Filter = {
  state?: string // one or more, with commas
  client?: string
  q?: string
  since?: string
  until?: string
}

export type Session = { name: string; clients: string[] }

/** A refusal by makegood, or status 0 when it cannot be reached. */
export class ApiError extends Error {
  status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

async function request<T>(method: string, path: string, body?: string) {
  let response: Response
  let text: string
  try {
    response = await fetch(path, {
      method,
      body,
      headers: body ? { "Content-Type": "application/json" } : undefined,
    })
    text = await response.text()
  } catch {
    throw new ApiError(0, "makegood does not answer.")
  }
  if (!response.ok) {
    let message = `makegood answered ${response.status}.`
    try {
      const refusal = JSON.parse(text) as { error: { message: string } }
      message = refusal.error.message
    } catch {
      // Not from makegood itself, such as a proxy's error page.
    }
    throw new ApiError(response.status, message)
  }
  return (text ? parseExact(text) : undefined) as T
}

const tx = (id: string) => `/v1/transactions/${encodeURIComponent(id)}`

export const api = {
  session: () => request<Session>("GET", "/session"),
  signIn: (token: string) =>
    request<void>("POST", "/session", JSON.stringify({ token })),
  signOut: () => request<void>("DELETE", "/session"),

  list: (
    ask: Filter & {
      before?: string
      sort?: string
      offset?: number
      limit: number
      counts?: boolean
    }
  ) => {
    const query = new URLSearchParams({ operations: "true" })
    for (const [name, value] of Object.entries(ask))
      if (value) query.set(name, String(value))
    return request<Page>("GET", `/v1/transactions?${query}`)
  },
  get: (id: string) => request<Transaction>("GET", tx(id)),
  history: async (id: string) => {
    const events: HistoryEvent[] = []
    for (let after = 0; ;) {
      const page = await request<{
        events: HistoryEvent[]
        next: number
        intact: boolean
      }>("GET", `${tx(id)}/events?limit=500&after=${after}`)
      events.push(...page.events)
      if (page.events.length < 500 || !page.intact)
        return { events, intact: page.intact }
      after = page.next
    }
  },

  decide: (id: string, decision: TxDecision) =>
    request<Transaction>("POST", `${tx(id)}/${decision}`, "{}"),
  decideOperation: (
    id: string,
    operation: string,
    decision: OpDecision,
    extra: { reason?: string; outputs?: string }
  ) => {
    const path = `${tx(id)}/operations/${encodeURIComponent(operation)}`
    switch (decision) {
      case "approve":
      case "retry":
        return request<Transaction>("POST", `${path}/${decision}`, "{}")
      case "reject":
        return request<Transaction>(
          "POST",
          `${path}/reject`,
          JSON.stringify({ reason: extra.reason ?? "" })
        )
    }
    const output = extra.outputs ? `,"output":${extra.outputs}` : ""
    return request<Transaction>(
      "POST",
      `${path}/resolve`,
      `{"outcome":"${decision}"${output}}`
    )
  },
}
