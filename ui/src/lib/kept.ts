import { useState } from "react"

/** A choice that this browser keeps. */
export function useKept<T>(
  name: string,
  first: T,
  valid: (v: unknown) => v is T
) {
  const [value, setValue] = useState<T>(() => {
    try {
      const kept: unknown = JSON.parse(localStorage.getItem(name) ?? "null")
      return valid(kept) ? kept : first
    } catch {
      return first
    }
  })
  const keep = (next: T) => {
    setValue(next)
    try {
      localStorage.setItem(name, JSON.stringify(next))
    } catch {
      // Private windows may refuse; the choice then lasts for this page.
    }
  }
  return [value, keep] as const
}
