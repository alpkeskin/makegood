import { expect, test, vi } from "vitest"
import { api } from "./api"
import { bounds, isDay } from "./dates"
import {
  ago,
  csvLine,
  duration,
  parseExact,
  show,
  visible,
  writeOutputs,
} from "./text"
import { validateTo } from "./to"
import type { Operation, Transaction } from "./api"
import {
  NotRun,
  auditDetail,
  auditKinds,
  callsLeft,
  checkRan,
  eventWords,
  failedIn,
  findingKinds,
  isStopped,
  limitsUsed,
  opChoice,
  runsWhen,
  stopText,
  txChoice,
  waitingIn,
} from "./words"

test("hidden characters are spelled out", () => {
  expect(visible("pay \u202e005")).toBe("pay [U+202E]005")
  expect(visible("a\u200bb")).toBe("a[U+200B]b")
  expect(visible("çığ 東京\nline")).toBe("çığ 東京\nline")
})

test("numbers keep their digits", () => {
  const v = parseExact('{"a":9007199254740993,"b":20,"c":0.1,"d":"x"}')
  expect(v).toEqual({ a: "9007199254740993", b: 20, c: 0.1, d: "x" })
  expect(show(20)).toBe("20")
  expect(show(null)).toBe("none")
})

test("outputs are written as JSON", () => {
  expect(
    writeOutputs({
      id: { kind: "text", value: ' re_"1 ' },
      n: { kind: "number", value: "9007199254740993" },
      x: { kind: "none", value: "ignored" },
    }).json
  ).toBe('{"id":"re_\\"1","n":9007199254740993,"x":null}')
  for (const value of ["", "01", "1}", "abc"])
    expect(writeOutputs({ n: { kind: "number", value } }).wrong).toBe("n")
  expect(writeOutputs({ id: { kind: "text", value: " " } }).wrong).toBe("id")
})

test("times read naturally", () => {
  const t = "2026-01-01T00:00:00Z"
  const at = Date.parse(t)
  expect(ago(t, at - 5000)).toBe("just now")
  expect(ago(t, at + 119_000)).toBe("1 min ago")
  expect(ago(t, at + 86_400_000)).toBe("1 day ago")
})

test("a CSV cell cannot become a formula or break its row", () => {
  expect(csvLine(["=1+1", ' @x"y', -5, undefined, "a,b"])).toBe(
    '"\'=1+1","\' @x""y","-5","","a,b"\r\n'
  )
})

test("durations read well at every size", () => {
  expect([850, 59_949, 59_950, 3_599_999, 90_000_000].map(duration)).toEqual([
    "850 ms",
    "59.9 s",
    "1 min",
    "1 h 0 min",
    "1 d 1 h",
  ])
})

test("a day filter covers the whole last day", () => {
  const { since, until } = bounds({ from: "2026-12-31", to: "2026-12-31" })
  expect(since).toBe(new Date(2026, 11, 31).toISOString())
  expect(until).toBe(new Date(2027, 0, 1).toISOString())
  expect(isDay("2026-13-01")).toBe(false)
})

test("an approval says when it does not run anything yet", () => {
  const op = {
    id: "r",
    operation: "payment.refund",
    state: "AWAITING_APPROVAL",
    effect: "irreversible",
    approvals: 2,
  } as const
  expect(opChoice(op, "approve").consequence).toMatch(/another person/)
  expect(
    opChoice({ ...op, approved_by: ["ann"] }, "approve").consequence
  ).toMatch(/right away/)
})

test("audit details are readable and sign-in pages stay on this site", () => {
  const entry = { id: 1, time: "", by: "ann", type: "user.created" }
  const data = { user: "bob", role: "approver", operations: ["payment.*"] }
  expect(auditDetail({ ...entry, data })).toBe("bob: Approver, payment.*")
  expect(auditDetail({ ...entry, data: { user: "ann" } })).toBe("")
  const moved = { channel: "#ops", new_address: true }
  expect(auditDetail({ ...entry, data: moved })).toBe(
    "#ops: new address, every operation"
  )
  const all = { user: "bob", role: "approver" }
  expect(auditDetail({ ...entry, data: all })).toBe(
    "bob: Approver, every operation"
  )
  const gone = { ...entry, type: "channel.removed", data: { channel: "#ops" } }
  expect(auditDetail(gone)).toBe("#ops")
  expect(validateTo({ to: "/audit?q=1" })).toEqual({ to: "/audit?q=1" })
  for (const to of ["//evil.test", "/\\evil.test", "https://evil.test", 1])
    expect(validateTo({ to })).toStrictEqual({ to: undefined })
})

test("everything that waits for a person becomes a question", () => {
  const ask = (tx: Partial<Transaction>, op?: Partial<Operation>) =>
    waitingIn({
      id: "t",
      client: "bot",
      state: "WAITING",
      created_at: "",
      operations: op && [
        {
          id: "r",
          operation: "pay",
          state: "PENDING",
          effect: "compensatable",
          ...op,
        },
      ],
      ...tx,
    }).map((w) => [w.id, w.kind, w.question.title, w.decisions])

  const steps: [Partial<Operation>, string, string][] = [
    [
      { state: "AWAITING_APPROVAL", decisions: ["approve", "reject"] },
      "approval",
      "Run pay?",
    ],
    [
      { state: "UNKNOWN", decisions: ["applied", "not_applied"] },
      "outcome",
      "Did pay happen?",
    ],
    [
      { state: "COMPENSATING", decisions: ["applied", "not_applied", "kept"] },
      "outcome",
      "Was pay undone?",
    ],
    [
      { state: "SUCCEEDED", decisions: ["applied"] },
      "outcome",
      "What did pay return?",
    ],
    [
      { state: "SUCCEEDED", decisions: ["compensated", "kept"] },
      "failure",
      "pay has no automatic undo",
    ],
    [
      {
        state: "COMPENSATION_FAILED",
        decisions: ["retry", "compensated", "kept"],
      },
      "failure",
      "pay could not be undone",
    ],
  ]
  for (const [op, kind, title] of steps)
    expect(ask({}, op)).toEqual([["t/r", kind, title, []]])

  // A failed step can be answered by undoing the rest.
  expect(
    ask(
      { decisions: ["compensate"] },
      { state: "FAILED", decisions: ["retry"] }
    )
  ).toEqual([["t/r", "failure", "pay failed", ["compensate"]]])
  expect(ask({ decisions: ["commit", "compensate"] })).toEqual([
    ["t/", "hold", "Keep what was done?", ["commit", "compensate"]],
  ])
  expect(ask({ decisions: ["resume", "compensate"] })).toEqual([
    ["t/", "hold", "Resume this transaction?", ["resume", "compensate"]],
  ])
  // Pausing and undoing are always possible, so they are no question.
  expect(ask({ decisions: ["pause", "compensate"] }, {})).toEqual([])
})

test("keeping the rest names the steps that failed", () => {
  const step = (id: string, operation: string, state: Operation["state"]) => ({
    id,
    operation,
    state,
    effect: "irreversible",
  })
  const tx = (...operations: Operation[]): Transaction => ({
    id: "t",
    client: "bot",
    state: "REQUIRES_ATTENTION",
    created_at: "",
    decisions: ["commit", "compensate"],
    operations,
  })
  const body = (of: Transaction) => waitingIn(of)[0].question.body
  const paid = step("op1", "pay", "SUCCEEDED")

  const clean = tx(paid)
  expect(failedIn(clean)).toEqual([])
  expect(body(clean)).toBe(
    "A person approved a step and it succeeded, but the agent did not continue."
  )
  expect(txChoice("commit", clean).label).toBe("Keep everything")
  expect(txChoice("commit", clean).consequence).toBe(
    "All steps stay as they are, and the transaction is completed."
  )

  const one = tx(paid, step("op2", "mail.send", "FAILED"))
  expect(failedIn(one).map((op) => op.id)).toEqual(["op2"])
  expect(body(one)).toMatch(/This step failed: mail\.send \(op2\)\.$/)
  expect(txChoice("commit", one).label).toBe("Keep the rest")
  expect(txChoice("commit", one).consequence).toBe(
    "The transaction is completed without the step that failed: mail.send (op2). The other steps stay as they are."
  )

  // The same operation can fail twice, so the ID is there too.
  const two = tx(
    step("a", "mail.send", "FAILED"),
    paid,
    step("b", "mail.send", "FAILED")
  )
  expect(body(two)).toMatch(
    /These steps failed: mail\.send \(a\), mail\.send \(b\)\.$/
  )
  expect(txChoice("commit", two).consequence).toMatch(/without the steps that/)
})

test("a commit accepts the failed steps, and other requests stay as they were", async () => {
  const sent: unknown[] = []
  vi.stubGlobal("fetch", (path: string, init: RequestInit) => {
    sent.push([path, init.body])
    return Promise.resolve(new Response("{}"))
  })
  await api.decide("t", "commit", ["op2", "op3"])
  await api.decide("t", "commit", [])
  await api.decide("t", "pause")
  vi.unstubAllGlobals()
  expect(sent).toEqual([
    ["/v1/transactions/t/commit", '{"accept_failed":["op2","op3"]}'],
    ["/v1/transactions/t/commit", "{}"],
    ["/v1/transactions/t/pause", "{}"],
  ])
})

test("decisions about sweep findings read as words", () => {
  const entry = {
    id: 1,
    time: "2026-12-21T10:00:00Z",
    by: "ops",
    type: "sweep.undo",
    data: { finding: 3, kind: "duplicate", resource: "srv_2" },
  }
  expect(eventWords("sweep.undo")).toBe("Undo of a sweep finding requested")
  expect(auditDetail(entry)).toBe("Duplicate: srv_2")
  expect(auditKinds.sweep.types).toEqual([
    "sweep.undo",
    "sweep.ignore",
    "sweep.acknowledge",
  ])
  expect(findingKinds.missing.name).toBe("Missing")
})

test("a stop says who, by whom and why", () => {
  const stop = { client: "team/bot", by: "ann", at: "" }
  expect(stopText({ ...stop, reason: "too many refunds" })).toBe(
    "team/bot is stopped by ann: too many refunds"
  )
  expect(stopText(stop)).toBe("team/bot is stopped by ann")
  expect(stopText({ ...stop, client: "*" })).toBe(
    "All agents are stopped by ann"
  )
})

test("an unknown number of calls is never shown as none", () => {
  expect(callsLeft(undefined)).toMatch(/not known/)
  expect(callsLeft(0)).toBe("No call is in progress.")
  expect(callsLeft(1)).toMatch(/^1 call is /)
  expect(callsLeft(2)).toMatch(/^2 calls are /)
})

test("each limit shows what is used, and when it is full", () => {
  expect(
    limitsUsed({
      operations: ["payment.*"],
      runs: 5,
      runs_used: 5,
      sum: { "input.amount": 500, "input.fee": 0.3 },
      sum_used: { "input.amount": 120.5 },
    })
  ).toEqual([
    { text: "5 of 5 runs", full: true },
    { text: "120.5 of 500 for input.amount", full: false },
    { text: "0 of 0.3 for input.fee", full: false },
  ])
  // Runs are always counted, but only shown where they are limited.
  expect(
    limitsUsed({
      operations: ["*"],
      runs_used: 9,
      sum: { "input.fee": 0.3 },
      sum_used: { "input.fee": 0.3 },
    })
  ).toEqual([{ text: "0.3 of 0.3 for input.fee", full: true }])
})

test("the audit log names the agent and the reason of its stop", () => {
  const entry = { id: 1, time: "", by: "ann", type: "client.stopped" }
  const data = { client: "bot", reason: "runaway" }
  expect(eventWords("client.stopped")).toBe("Agent stopped")
  expect(eventWords("client.started")).toBe("Agent started")
  expect(auditDetail({ ...entry, data })).toBe("bot: runaway")
  expect(auditDetail({ ...entry, data: { client: "*", reason: "" } })).toBe(
    "All agents"
  )
  expect(auditDetail({ ...entry, type: "client.started", data })).toBe(
    "bot, stopped for: runaway"
  )
  expect(auditKinds.agents.types).toEqual(["client.stopped", "client.started"])
})

test("an agent's name is escaped in the address", async () => {
  const sent: unknown[] = []
  vi.stubGlobal("fetch", (path: string, init: RequestInit) => {
    sent.push([path, init.body])
    return Promise.resolve(new Response("{}"))
  })
  await api.stopClient("team/my bot", "why")
  await api.startClient("*")
  vi.unstubAllGlobals()
  expect(sent).toEqual([
    ["/v1/clients/team%2Fmy%20bot/stop", '{"reason":"why"}'],
    ["/v1/clients/*/start", "{}"],
  ])
})

test("a client is stopped by its own stop or by that of everyone", () => {
  const stop = { client: "bot", by: "ann", at: "" }
  const clients = [{ name: "bot", stopped: stop }, { name: "other" }]
  expect(isStopped({ clients }, "bot")).toBe(true)
  expect(isStopped({ clients }, "other")).toBe(false)
  const everyone = { ...stop, client: "*" }
  expect(isStopped({ clients, everyone }, "other")).toBe(true)
  // A person asked for the undo of what sweep found, so no stop holds it.
  expect(isStopped({ clients, everyone }, "sweep")).toBe(false)
  expect(isStopped(undefined, "bot")).toBe(false)
})

test("no answer promises work that a stop holds back", () => {
  const op = {
    id: "r",
    operation: "pay",
    state: "AWAITING_APPROVAL",
    effect: "compensatable",
  } as const
  const failed = { ...op, state: "FAILED" } as const
  const stuck = { ...op, state: "COMPENSATION_FAILED" } as const
  const short = { ...op, state: "SUCCEEDED" } as const
  const tx = {
    id: "t",
    client: "bot",
    state: "WAITING",
    created_at: "",
  } as const

  expect(opChoice(op, "approve", true).consequence).toBe(
    "The agent is stopped, so makegood runs it only once the agent is started again. If the transaction is undone later, this step is undone too."
  )
  expect(opChoice(failed, "retry", true).consequence).toBe(
    "The agent is stopped, so makegood sends it again only once the agent is started again, with a fresh set of attempts."
  )
  expect(opChoice(short, "applied", true).consequence).toBe(
    "makegood stores what you enter, and continues once the agent is started again."
  )
  expect(txChoice("resume", tx, true).consequence).toBe(
    "The agent is stopped, so makegood continues only once the agent is started again."
  )
  // Undoing goes on during a stop.
  expect(opChoice(stuck, "retry", true).consequence).toBe(
    "makegood tries to undo it again."
  )

  expect(opChoice(op, "approve").consequence).toBe(
    "makegood runs it right away. If the transaction is undone later, this step is undone too."
  )
  expect(opChoice(failed, "retry").consequence).toBe(
    "makegood sends it again, with a fresh set of attempts."
  )
  expect(opChoice(short, "applied").consequence).toBe(
    "makegood stores what you enter and continues."
  )
  expect(txChoice("resume", tx).consequence).toBe(
    "makegood continues where it stopped."
  )
})

test("approving several says how many a stop holds back", () => {
  expect(runsWhen(0, 3)).toBe(
    "makegood runs these right away, or once a transaction on hold is resumed."
  )
  expect(runsWhen(1, 3)).toBe(
    "1 of them runs only once its agent, which is stopped, is started again. makegood runs the others right away, or once a transaction on hold is resumed."
  )
  expect(runsWhen(2, 3)).toMatch(/^2 of them run only once their agent, /)
  expect(runsWhen(3, 3)).toBe(
    "makegood runs each of these only once its agent, which is stopped, is started again."
  )
})

test("an approved step that a limit refuses is no success", () => {
  const after = (state: string, error?: string) =>
    ({
      operations: [
        { id: "op1", state: "FAILED", error: "another step" },
        { id: "op2", state, error },
      ],
    }) as Transaction
  const reached = after("FAILED", "the daily limit of 2 runs is reached")
  expect(() => checkRan(reached, "op2", "approve")).toThrow(
    new NotRun(
      "It was approved, but it did not run: the daily limit of 2 runs is reached"
    )
  )
  expect(() => checkRan(after("FAILED"), "op2", "approve")).toThrow(NotRun)

  // It runs, waits for another person, or was never meant to run.
  for (const state of ["RUNNING", "PENDING", "AWAITING_APPROVAL"]) {
    const tx = after(state)
    expect(checkRan(tx, "op2", "approve")).toBe(tx)
  }
  expect(checkRan(reached, "op2", "reject")).toBe(reached)
})
