import type {
  Attempt,
  AuditEntry,
  ClientPage,
  Finding,
  FindingDecision,
  FindingKind,
  LimitUse,
  OpDecision,
  OpState,
  Operation,
  Role,
  Stop,
  Transaction,
  TxDecision,
  TxState,
} from "./api"
import { everyone } from "./api"
import { show, visible } from "./text"

export const txWords: Record<TxState, string> = {
  CREATED: "Open, nothing run yet",
  RUNNING: "In progress",
  WAITING: "Waiting for a person",
  COMPENSATING: "Being undone",
  REQUIRES_ATTENTION: "Needs a decision",
  COMPLETED: "Completed",
  COMPENSATED: "Undone",
  FAILED: "Failed, nothing left behind",
  PARTIALLY_FAILED: "Failed, some effects kept",
  CANCELLED: "Cancelled before any effect",
}

/** The same in a word or two, for tables. */
export const txLabels: Record<TxState, string> = {
  REQUIRES_ATTENTION: "Needs decision",
  WAITING: "Waiting",
  CREATED: "Open",
  RUNNING: "In progress",
  COMPENSATING: "Undoing",
  COMPLETED: "Completed",
  COMPENSATED: "Undone",
  FAILED: "Failed",
  PARTIALLY_FAILED: "Partly failed",
  CANCELLED: "Cancelled",
}

export const txStates = Object.keys(txLabels) as TxState[]

/** Ready-made answers to what people look for most. */
export const views: { name: string; states: TxState[] }[] = [
  { name: "All", states: [] },
  { name: "Needs a person", states: ["REQUIRES_ATTENTION", "WAITING"] },
  { name: "Active", states: ["CREATED", "RUNNING", "COMPENSATING"] },
  { name: "Completed", states: ["COMPLETED"] },
  { name: "Undone", states: ["COMPENSATED", "CANCELLED"] },
  { name: "Failed", states: ["FAILED", "PARTIALLY_FAILED"] },
]

export const opWords: Record<OpState, string> = {
  PENDING: "Not started",
  AWAITING_APPROVAL: "Waiting for approval",
  RUNNING: "Running",
  RETRY_WAIT: "Will be tried again",
  UNKNOWN: "Outcome unknown",
  SUCCEEDED: "Done",
  FAILED: "Failed, no effect",
  SKIPPED: "Never run",
  COMPENSATING: "Being undone",
  COMPENSATED: "Undone",
  COMPENSATION_FAILED: "Could not be undone",
}

export type Choice = {
  label: string
  /** What happens next, in the words of someone who has to answer for it. */
  consequence: string
  /** The normal way forward. Left out where a push would be a nudge. */
  main?: boolean
}

export type Question = { title: string; body: string }

export function ask(op: Operation): Question {
  const name = op.operation
  if (op.state === "AWAITING_APPROVAL")
    return {
      title: `Run ${name}?`,
      body: op.description ?? "An agent asks for permission to run this.",
    }
  if (op.state === "COMPENSATING")
    return {
      title: `Was ${name} undone?`,
      body: "makegood asked for it to be undone, but no usable reply came back. Look in the other system, then say what you found.",
    }
  if (op.state === "COMPENSATION_FAILED")
    return {
      title: `${name} could not be undone`,
      body: "Its effect is still there. Try again, or undo it by hand in the other system.",
    }
  if (op.state === "FAILED")
    return {
      title: `${name} failed`,
      body: "It had no effect. The transaction is on hold until you try it again or undo the other steps.",
    }
  if (op.state === "SUCCEEDED" && op.decisions?.includes("applied"))
    return {
      title: `What did ${name} return?`,
      body: "It was done, but the reply lacked a value that later steps need. Look it up in the other system.",
    }
  if (op.state === "SUCCEEDED")
    return {
      title: `${name} has no automatic undo`,
      body: "The rest was undone, but this effect is still there. Undo it by hand in the other system, or leave it.",
    }
  return {
    title: `Did ${name} happen?`,
    body: "The request went out, but no usable reply came back. Look in the other system, then say what you found.",
  }
}

export const undoable = (op: Operation) =>
  op.effect === "compensatable" || op.effect === "reversible"

/** One more approval is not enough to run it. */
export const needsAnother = (op: Operation) =>
  (op.approved_by?.length ?? 0) + 1 < (op.approvals ?? 1)

/** Whether new work of a client waits for a start. What sweep undoes never does. */
export const isStopped = (page: ClientPage | undefined, client: string) =>
  client !== "sweep" &&
  page !== undefined &&
  (page.everyone !== undefined ||
    page.clients.some((c) => c.name === client && c.stopped !== undefined))

/** When several approved steps run, if the agents of some are stopped. */
export function runsWhen(stopped: number, all: number): string {
  const later = "right away, or once a transaction on hold is resumed."
  if (stopped === 0) return `makegood runs these ${later}`
  if (stopped === all)
    return "makegood runs each of these only once its agent, which is stopped, is started again."
  return `${stopped} of them ${stopped === 1 ? "runs only once its" : "run only once their"} agent, which is stopped, is started again. makegood runs the others ${later}`
}

export function opChoice(
  op: Operation,
  decision: OpDecision,
  stopped = false
): Choice {
  const undoing = op.state === "COMPENSATING"
  const runs = stopped
    ? "The agent is stopped, so makegood runs it only once the agent is started again."
    : "makegood runs it right away."
  switch (decision) {
    case "approve":
      return {
        label: "Approve",
        main: true,
        consequence: needsAnother(op)
          ? "It runs only after another person has approved it too."
          : undoable(op)
            ? `${runs} If the transaction is undone later, this step is undone too.`
            : `${runs} It has no automatic undo.`,
      }
    case "reject":
      return {
        label: "Reject",
        consequence:
          "It will not run. The agent, or the rule the transaction was started with, decides what happens to the other steps.",
      }
    case "retry":
      return {
        label: "Try again",
        main: true,
        consequence:
          op.state === "COMPENSATION_FAILED"
            ? "makegood tries to undo it again."
            : stopped
              ? "The agent is stopped, so makegood sends it again only once the agent is started again, with a fresh set of attempts."
              : "makegood sends it again, with a fresh set of attempts.",
      }
    case "applied":
      if (op.state === "SUCCEEDED")
        return {
          label: "Enter the value",
          main: true,
          consequence: stopped
            ? "makegood stores what you enter, and continues once the agent is started again."
            : "makegood stores what you enter and continues.",
        }
      return undoing
        ? {
            label: "Yes, it was undone",
            consequence:
              "makegood records it as undone and does not ask again.",
          }
        : {
            label: "Yes, it happened",
            consequence:
              "makegood records it as done and does not send it again.",
          }
    case "not_applied":
      return undoing
        ? {
            label: "No, it was not",
            consequence: "makegood may try to undo it again.",
          }
        : {
            label: "No, it did not",
            consequence:
              "makegood may send it again. If it did happen after all, it will happen twice.",
          }
    case "compensated":
      return {
        label: "I undid it by hand",
        consequence:
          "makegood records the effect as gone. It does not check this.",
      }
    case "kept":
      return {
        label: "Leave it as it is",
        consequence:
          "The effect stays, and the transaction ends as failed with some effects kept.",
      }
  }
}

/** An approval that counted, of a step that then could not start. */
export class NotRun extends Error {}

/**
 * The server records an approval even when a limit refuses the step at its
 * start. That is no refusal, but whoever approved has to learn it.
 */
export function checkRan(
  tx: Transaction,
  opID: string,
  decision: OpDecision
): Transaction {
  const op = tx.operations?.find(({ id }) => id === opID)
  if (decision === "approve" && op?.state === "FAILED")
    throw new NotRun(
      `It was approved, but it did not run${op.error ? `: ${visible(op.error)}` : "."}`
    )
  return tx
}

/** The server commits past a failed step only when it is named. */
export const failedIn = (tx: Transaction) =>
  (tx.operations ?? []).filter((op) => op.state === "FAILED")

const named = (ops: Operation[]) =>
  ops.map((op) => `${op.operation} (${op.id})`).join(", ")

export function txChoice(
  decision: TxDecision,
  tx: Transaction,
  stopped = false
): Choice {
  const failed = failedIn(tx)
  switch (decision) {
    case "commit":
      if (failed.length > 0)
        return {
          label: "Keep the rest",
          main: true,
          consequence: `The transaction is completed without the ${failed.length === 1 ? "step" : "steps"} that failed: ${named(failed)}. The other steps stay as they are.`,
        }
      return {
        label: "Keep everything",
        main: true,
        consequence:
          "All steps stay as they are, and the transaction is completed.",
      }
    case "compensate":
      return {
        label: "Undo everything",
        consequence:
          "makegood undoes the completed steps, the latest first. A step without an automatic undo comes back to you.",
      }
    case "pause":
      return {
        label: "Pause",
        consequence:
          "makegood starts nothing new in this transaction until someone resumes it. Calls already on their way still finish.",
      }
    case "resume":
      return {
        label: "Resume",
        main: true,
        consequence: stopped
          ? "The agent is stopped, so makegood continues only once the agent is started again."
          : "makegood continues where it stopped.",
      }
  }
}

export const kinds = {
  approval: "Approvals",
  outcome: "Unknown",
  failure: "Failures",
  hold: "On hold",
}
export type Kind = keyof typeof kinds

function kindOf(op: Operation): Kind {
  if (op.state === "AWAITING_APPROVAL") return "approval"
  if (op.state === "FAILED" || op.state === "COMPENSATION_FAILED")
    return "failure"
  return op.state === "SUCCEEDED" && !op.decisions?.includes("applied")
    ? "failure" // an effect that stayed behind
    : "outcome"
}

/** Everything in a transaction that waits for an answer. */
export type Waiting = {
  id: string
  kind: Kind
  tx: Transaction
  op?: Operation
  question: Question
  decisions: TxDecision[]
}

export function waitingIn(tx: Transaction): Waiting[] {
  const has = (d: TxDecision) => tx.decisions?.includes(d) ?? false
  const items = (tx.operations ?? [])
    .filter((op) => op.decisions?.length)
    .map<Waiting>((op) => ({
      id: `${tx.id}/${op.id}`,
      kind: kindOf(op),
      tx,
      op,
      question: ask(op),
      decisions:
        op.state === "FAILED" && has("compensate") ? ["compensate"] : [],
    }))
  const failed = failedIn(tx)
  if (has("commit"))
    items.push({
      id: `${tx.id}/`,
      kind: "hold",
      tx,
      question: {
        title: "Keep what was done?",
        body:
          "A person approved a step and it succeeded, but the agent did not continue." +
          (failed.length > 0
            ? ` ${failed.length === 1 ? "This step" : "These steps"} failed: ${named(failed)}.`
            : ""),
      },
      decisions: ["commit", "compensate"],
    })
  if (has("resume"))
    items.push({
      id: `${tx.id}/`,
      kind: "hold",
      tx,
      question: {
        title: "Resume this transaction?",
        body: "Someone put it on hold. Nothing new starts until it is resumed.",
      },
      decisions: ["resume", "compensate"],
    })
  return items
}

export function attemptWords(a: Attempt): string {
  if (!a.outcome) return a.check ? "looking" : "waiting for a reply"
  if (a.check && a.outcome === "applied")
    return a.found ? "found it" : "not there"
  const result = {
    applied: "succeeded",
    not_applied: "had no effect",
    rejected: "refused",
    unknown: "no usable reply",
  }[a.outcome]
  return a.error ? `${result}: ${a.error}` : result
}

const eventNames: Record<string, string> = {
  "transaction.created": "Transaction created",
  "transaction.started": "Started",
  "transaction.resumed": "Continued",
  "transaction.waiting": "Waiting for a person",
  "transaction.compensating": "Undoing completed steps",
  "transaction.requires_attention": "A person has to decide",
  "transaction.completed": "Completed",
  "transaction.compensated": "Everything was undone",
  "transaction.failed": "Failed, nothing left behind",
  "transaction.partially_failed": "Failed, some effects kept",
  "transaction.cancelled": "Cancelled before any effect",
  "transaction.committed": "Committed",
  "transaction.stop_requested": "Undo requested",
  "transaction.paused": "Paused",
  "transaction.resume_requested": "Resumed",
  "operation.added": "Added",
  "operation.approval_required": "Asked for approval",
  "operation.approval_added": "Approved, one more person has to",
  "operation.approved": "Approved",
  "operation.rejected": "Rejected",
  "operation.started": "Sent",
  "operation.check_started": "Looking whether it happened",
  "operation.check_inconclusive": "Could not tell yet",
  "operation.completed": "Done",
  "operation.failed": "Failed",
  "operation.skipped": "Never run",
  "operation.outcome_unknown": "No usable reply, outcome unknown",
  "operation.retry_scheduled": "Will be tried again",
  "operation.retry_requested": "Retry requested",
  "operation.resolved": "Outcome settled by a person",
  "compensation.started": "Undo sent",
  "compensation.check_started": "Looking whether the undo happened",
  "compensation.check_inconclusive": "Could not tell yet",
  "compensation.completed": "Undone",
  "compensation.failed": "Could not be undone",
  "compensation.outcome_unknown": "No usable reply to the undo",
  "compensation.retry_scheduled": "Undo will be tried again",
}

const personEvents: Record<string, string> = {
  "user.created": "Person added",
  "user.changed": "Rights changed",
  "user.disabled": "Account disabled",
  "user.enabled": "Account enabled",
  "user.password_reset": "Password reset",
  "user.password_changed": "Own password changed",
}
const channelEvents: Record<string, string> = {
  "channel.added": "Slack channel added",
  "channel.changed": "Slack channel changed",
  "channel.removed": "Slack channel removed",
}
const clientEvents: Record<string, string> = {
  "client.stopped": "Agent stopped",
  "client.started": "Agent started",
}
const sweepEvents: Record<string, string> = {
  "sweep.undo": "Undo of a sweep finding requested",
  "sweep.ignore": "Sweep finding ignored",
  "sweep.acknowledge": "Sweep finding acknowledged",
}
Object.assign(
  eventNames,
  personEvents,
  channelEvents,
  clientEvents,
  sweepEvents
)

export const stopText = ({ client, by, reason }: Stop) =>
  `${client === everyone ? "All agents are" : `${show(client)} is`} stopped by ${show(by)}` +
  (reason ? `: ${show(reason)}` : "")

/** What a stop could not hold back. Undefined means that it is not known. */
export function callsLeft(n?: number): string {
  if (n === undefined)
    return "The number of calls still in progress is not known."
  if (n === 0) return "No call is in progress."
  return `${n} ${n === 1 ? "call is" : "calls are"} still in progress and cannot be taken back.`
}

/** What is used of a limit. The server adds up exactly, so nothing is rounded. */
export function limitsUsed(l: LimitUse): { text: string; full: boolean }[] {
  const line = (used: number, most: number, of: string) => ({
    text: `${used} of ${most} ${of}`,
    full: used >= most,
  })
  return [
    ...(l.runs ? [line(l.runs_used, l.runs, "runs")] : []),
    ...Object.entries(l.sum ?? {}).map(([field, most]) =>
      line(l.sum_used?.[field] ?? 0, most, `for ${field}`)
    ),
  ]
}

/** What sweep can find when it compares makegood's records with a service. */
export const findingKinds: Record<
  FindingKind,
  { name: string; about: (f: Finding) => string }
> = {
  still_there: {
    name: "Still there",
    about: () => "makegood undid it, but the service still has it.",
  },
  missing: {
    name: "Missing",
    about: () =>
      "makegood's records say it exists, but the service does not have it.",
  },
  unknown: {
    name: "Unknown",
    about: () => "The service has it, but makegood has no record of it.",
  },
  duplicate: {
    name: "Duplicate",
    about: (f) =>
      `Made for the same request as ${f.other_id ?? "another one"}, which makegood recorded.` +
      (f.matched_by === "check"
        ? " The check for that request returned this one."
        : f.matched_by === "inventory"
          ? " It has the same values in the service's list."
          : ""),
  },
}

export const findingDecisions: Record<
  FindingDecision,
  { label: string; done: string }
> = {
  undo: { label: "Undo", done: "Undo requested" },
  ignore: { label: "Ignore", done: "Ignored" },
  acknowledge: { label: "Acknowledge", done: "Acknowledged" },
}

/** What people look for in the audit log, and the events behind it. */
export const auditKinds = {
  approved: {
    name: "Approved",
    types: ["operation.approved", "operation.approval_added"],
  },
  rejected: { name: "Rejected", types: ["operation.rejected"] },
  settled: { name: "Outcome settled", types: ["operation.resolved"] },
  retried: { name: "Tried again", types: ["operation.retry_requested"] },
  undone: { name: "Undo requested", types: ["transaction.stop_requested"] },
  kept: { name: "Committed", types: ["transaction.committed"] },
  held: {
    name: "Paused or resumed",
    types: ["transaction.paused", "transaction.resume_requested"],
  },
  accounts: { name: "Accounts", types: Object.keys(personEvents) },
  channels: { name: "Notifications", types: Object.keys(channelEvents) },
  agents: { name: "Stops and starts", types: Object.keys(clientEvents) },
  sweep: { name: "Sweep", types: Object.keys(sweepEvents) },
}
export type AuditKind = keyof typeof auditKinds

const foundWords: Partial<Record<string, string>> = {
  applied: "It happened",
  not_applied: "It did not happen",
  compensated: "Undone by hand",
  kept: "Left as it is",
}

export const roles: Record<Role, { name: string; about: string }> = {
  viewer: { name: "Viewer", about: "Sees everything and decides nothing." },
  approver: {
    name: "Approver",
    about: "Sees everything and decides about the operations you choose.",
  },
  admin: {
    name: "Admin",
    about: "Decides about everything and manages people.",
  },
}

export const eventWords = (type: string) => eventNames[type] ?? type

export const finding = (found: string) => foundWords[found] ?? found

/** The reason, the finding or the rights, in one line. */
export function auditDetail({ by, type, data = {} }: AuditEntry): string {
  if (typeof data.found === "string") return finding(data.found)
  if (typeof data.resource === "string") {
    const kind = (findingKinds as Partial<typeof findingKinds>)[
      data.kind as FindingKind
    ]
    return (kind ? `${kind.name}: ` : "") + show(data.resource)
  }
  if (typeof data.client === "string") {
    const of = data.client === everyone ? "All agents" : show(data.client)
    if (!data.reason) return of
    // The reason is that of the stop, also when it is lifted.
    const link = type === "client.started" ? ", stopped for: " : ": "
    return of + link + show(data.reason)
  }
  const name = data.user ?? data.channel
  if (name === undefined) return data.reason ? show(data.reason) : ""
  if (data.user === by) return "" // said already
  const role = (roles as Partial<typeof roles>)[data.role as Role]?.name
  const rights = [
    role,
    data.new_address ? "new address" : "",
    Array.isArray(data.operations)
      ? data.operations.map(show).join(", ")
      : // No limit is worth saying: it may have been taken away.
        data.role === "approver" ||
          (data.channel !== undefined && type !== "channel.removed")
        ? "every operation"
        : "",
  ]
    .filter(Boolean)
    .join(", ")
  return show(name) + (rights && `: ${rights}`)
}
