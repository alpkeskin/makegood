import type { ReactNode } from "react"
import { Refused } from "@/components/decide"

/** The frame of every screen: one bar on top, the content scrolls below it. */
export function Page({
  title,
  actions,
  children,
}: {
  title: ReactNode
  actions?: ReactNode
  children: ReactNode
}) {
  return (
    <>
      <header className="flex min-h-12 shrink-0 flex-wrap items-center gap-x-3 gap-y-1 border-b px-4 py-1.5 lg:px-6">
        <h1 className="flex min-w-48 flex-1 items-center gap-1.5 font-semibold">
          {title}
        </h1>
        {actions}
      </header>
      <Refused />
      {children}
    </>
  )
}

/** Up and down move between the rows of a list, as in a mail program. */
export function moveBetweenRows(event: React.KeyboardEvent<HTMLElement>) {
  const step = { ArrowDown: 1, ArrowUp: -1 }[event.key]
  const row = (event.target as HTMLElement).closest("[data-row]")
  if (!step || !row) return
  const rows = [...event.currentTarget.querySelectorAll("[data-row]")]
  const next = rows[rows.indexOf(row) + step] as Element | undefined
  event.preventDefault()
  next?.querySelector("a")?.focus()
}
