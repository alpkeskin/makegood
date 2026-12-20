import type { ReactNode } from "react"
import { Button } from "@/components/ui/button"
import { Brick } from "@/components/wall"

/** Says what went wrong and what to do about it. */
export function Problem({ error, retry }: { error: Error; retry: () => void }) {
  return (
    <div role="alert" className="m-auto max-w-sm p-8 text-center">
      <p className="font-semibold">This could not be loaded</p>
      <p className="mt-1 text-muted-foreground">{error.message}</p>
      <Button variant="outline" className="mt-4" onClick={retry}>
        Load again
      </Button>
    </div>
  )
}

export function Stale() {
  return (
    <p
      role="status"
      className="shrink-0 border-b bg-repair/20 px-4 py-2 lg:px-6"
    >
      makegood does not answer. This page shows what it last said and keeps
      trying.
    </p>
  )
}

/** Rows where the content will be, so nothing jumps when it arrives. */
export function Loading({ children }: { children: ReactNode }) {
  return (
    <div role="status" className="w-full flex-1 overflow-hidden">
      <span className="sr-only">{children}</span>
      {Array.from({ length: 12 }, (_, i) => (
        <div
          key={i}
          className="flex h-11 animate-pulse items-center gap-6 border-b px-4 lg:px-6"
        >
          <span className="h-2.5 w-1/4 rounded-sm bg-muted" />
          <span className="h-2.5 w-16 rounded-sm bg-muted" />
          <span className="h-2.5 w-1/3 rounded-sm bg-muted" />
        </div>
      ))}
    </div>
  )
}

export function Empty({
  title,
  children,
}: {
  title: string
  children?: ReactNode
}) {
  return (
    <div className="m-auto max-w-sm p-8 text-center">
      {/* A course with a gap: there is room here, nothing is broken. */}
      <span className="mb-4 flex justify-center gap-1">
        <Brick state="PENDING" className="h-4 w-7" />
        <Brick state="UNKNOWN" className="h-4 w-11 border-mortar" />
        <Brick state="PENDING" className="h-4 w-7" />
      </span>
      <p className="text-base font-semibold">{title}</p>
      <div className="mt-1 text-muted-foreground">{children}</div>
    </div>
  )
}
