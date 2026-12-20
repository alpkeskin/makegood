import { expect, test } from "vitest"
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
import { auditDetail, opChoice } from "./words"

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
