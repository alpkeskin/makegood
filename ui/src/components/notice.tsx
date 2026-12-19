import type { ReactNode } from "react"
import { Button } from "@/components/ui/button"

/** Says what went wrong and what to do about it. */
export function Problem({ error, retry }: { error: Error; retry: () => void }) {
  return (
    <div role="alert" className="border border-destructive p-5">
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
    <p role="status" className="mb-6 border border-dashed border-mortar p-4">
      makegood does not answer. This page shows what it last said and keeps
      trying.
    </p>
  )
}

export function Loading({ children }: { children: ReactNode }) {
  return (
    <p role="status" className="py-10 text-muted-foreground">
      {children}
    </p>
  )
}
