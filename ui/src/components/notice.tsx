import type { ReactNode } from "react"
import { Button } from "@/components/ui/button"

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
    <p role="status" className="shrink-0 border-b bg-muted px-4 py-2 lg:px-6">
      makegood does not answer. This page shows what it last said and keeps
      trying.
    </p>
  )
}

export function Loading({ children }: { children: ReactNode }) {
  return (
    <p role="status" className="m-auto p-8 text-muted-foreground">
      {children}
    </p>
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
      <p className="font-semibold">{title}</p>
      <div className="mt-1 text-muted-foreground">{children}</div>
    </div>
  )
}
