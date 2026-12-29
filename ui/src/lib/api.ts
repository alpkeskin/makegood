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
  /** Earlier work of the same client that did the same. */
  repeats?: {
    transaction_id: string
    key?: string
    operation_id: string
    state: OpState
  }
  attempts?: Attempt[]
  compensation_attempts?: Attempt[]
  decisions?: OpDecision[]
  outputs?: string[]
  /** How many people have to approve, if more than one. */
  approvals?: number
  approved_by?: string[]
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
  waiting_since?: string
  /** When its details were removed, because they were old. */
  erased_at?: string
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

export type Role = "viewer" | "approver" | "admin"

export type Session = {
  name: string
  role: Role | "operator"
  operations?: string[] | null
  must_change: boolean
  clients: string[]
}

export type Person = {
  name: string
  role: Role
  /** What an approver decides about. Nothing here means everything. */
  operations?: string[]
  disabled?: boolean
  must_change?: boolean
  created_at: string
  last_sign_in?: string
}
export type PersonChange = {
  role?: Role
  operations?: string[]
  disabled?: boolean
}

export type AuditEntry = {
  id: number
  time: string
  by: string
  type: string
  transaction_id?: string
  task?: string
  operation_id?: string
  operation?: string
  data?: Record<string, unknown>
}
export type AuditFilter = Pick<Filter, "q" | "since" | "until"> & {
  by?: string
  type?: string // one or more, with commas
}

export type Channel = {
  name: string
  /** Slack is managed here, webhooks in the configuration file. */
  type: "slack" | "webhook"
  operations?: string[]
  remind_after?: string
  link: string
  address_end?: string
  delivered_at?: string
  failures: number
  error?: string
  next_at?: string
}
export type SlackChange = {
  url?: string
  link?: string
  operations?: string[]
  remind_after?: string
}

export type FindingKind = "still_there" | "missing" | "unknown" | "duplicate"
export type FindingDecision = "undo" | "ignore" | "acknowledge"

/** A difference that sweep found between makegood's records and a service. */
export type Finding = {
  id: number
  kind: FindingKind
  operation: string
  resource_id: string
  /** For a duplicate: the one makegood recorded. */
  other_id?: string
  /** For a duplicate: how sweep knew. Not there for old findings. */
  matched_by?: "check" | "inventory"
  transaction_id?: string
  operation_id?: string
  state: "pending" | "open" | "resolved" | "gone"
  first_seen: string
  last_seen: string
  decision?: FindingDecision
  decided_by?: string
  decided_at?: string
  undo_transaction?: string
  can_undo: boolean
  /** What may be decided now; empty once decided. */
  decisions: FindingDecision[]
}
export type SweepReport = {
  at?: string
  checked: number
  listed: number
  opened: number
  errors?: string[]
}

/** The client of a stop that holds for all of them. */
export const everyone = "*"

export type Stop = { client: string; by: string; reason?: string; at: string }

/** A daily limit, and what counts towards it today. */
export type LimitUse = {
  operations: string[]
  runs?: number
  runs_used: number
  /** Input field, such as input.amount, to the most it may add up to. */
  sum?: Record<string, number>
  sum_used?: Record<string, number>
}

export type Client = {
  name: string
  /** Nothing here means that it is stopped but no longer configured. */
  role?: "agent" | "operator" | "viewer"
  /** What it may run. Nothing here means everything. */
  operations?: string[]
  stopped?: Stop
  limits?: LimitUse[]
}

export type ClientPage = { clients: Client[]; everyone?: Stop }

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

function query(ask: Record<string, string | number | boolean | undefined>) {
  const params = new URLSearchParams()
  for (const [name, value] of Object.entries(ask))
    if (value) params.set(name, String(value))
  return params
}

const channel = (name: string) => `/v1/channels/${encodeURIComponent(name)}`
const client = (name: string) => `/v1/clients/${encodeURIComponent(name)}`
const user = (name: string) => `/v1/users/${encodeURIComponent(name)}`
const tx = (id: string) => `/v1/transactions/${encodeURIComponent(id)}`

export const api = {
  session: () => request<Session>("GET", "/session"),
  signIn: (who: { name: string; password: string }) =>
    request<void>("POST", "/session", JSON.stringify(who)),
  changePassword: (passwords: { current: string; new: string }) =>
    request<void>("POST", "/session/password", JSON.stringify(passwords)),
  signOut: () => request<void>("DELETE", "/session"),

  list: (
    ask: Filter & {
      /** Only those with a question that this person can answer. */
      for_me?: boolean
      before?: string
      sort?: string
      offset?: number
      limit: number
      counts?: boolean
    }
  ) =>
    request<Page>(
      "GET",
      `/v1/transactions?${query({ ...ask, operations: true })}`
    ),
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

  sweep: (ask: { state?: string; limit: number; offset?: number }) =>
    request<{ last: SweepReport; findings: Finding[]; total: number }>(
      "GET",
      `/v1/sweep?${query(ask)}`
    ),
  sweepNow: () => request<SweepReport>("POST", "/v1/sweep/run"),
  decideFinding: (id: number, decision: FindingDecision) =>
    request<Finding>("POST", `/v1/sweep/findings/${id}/${decision}`),

  audit: (ask: AuditFilter & { limit: number; offset?: number }) =>
    request<{ entries: AuditEntry[]; total: number; people: string[] }>(
      "GET",
      `/v1/audit?${query(ask)}`
    ),

  clients: () => request<ClientPage>("GET", "/v1/clients"),
  stopClient: (name: string, reason: string) =>
    request<{ in_progress?: number }>(
      "POST",
      `${client(name)}/stop`,
      JSON.stringify({ reason })
    ),
  startClient: (name: string) =>
    request<unknown>("POST", `${client(name)}/start`, "{}"),

  people: () =>
    request<{ users: Person[]; operations: string[] }>("GET", "/v1/users"),
  addPerson: (person: PersonChange & { name: string }) =>
    request<{ user: Person; password: string }>(
      "POST",
      "/v1/users",
      JSON.stringify(person)
    ),
  changePerson: (name: string, change: PersonChange) =>
    request<Person>("PATCH", user(name), JSON.stringify(change)),
  resetPassword: (name: string) =>
    request<{ password: string }>("POST", `${user(name)}/password`, "{}"),

  channels: () =>
    request<{ channels: Channel[]; operations: string[] }>(
      "GET",
      "/v1/channels"
    ),
  addSlack: (made: SlackChange & { name: string }) =>
    request<Channel>("POST", "/v1/channels", JSON.stringify(made)),
  changeSlack: (name: string, change: SlackChange) =>
    request<Channel>("PATCH", channel(name), JSON.stringify(change)),
  removeSlack: (name: string) => request<unknown>("DELETE", channel(name)),
  testChannel: (name: string) =>
    request<unknown>("POST", `${channel(name)}/test`, "{}"),

  decide: (id: string, decision: TxDecision, acceptFailed: string[] = []) =>
    request<Transaction>(
      "POST",
      `${tx(id)}/${decision}`,
      JSON.stringify(
        acceptFailed.length > 0 ? { accept_failed: acceptFailed } : {}
      )
    ),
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
