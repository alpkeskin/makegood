import { expect, test } from "vitest"
import { ago, parseExact, show, visible, writeOutputs } from "./text"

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
