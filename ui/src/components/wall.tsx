import type { OpState, Operation } from "@/lib/api"
import { cn } from "@/lib/utils"
import { opWords } from "@/lib/words"

/*
 * The brand in use: a solid brick is a step that is done, a dashed gap is one
 * whose outcome is unknown, yellow is what was repaired. Every brick also says
 * its state in words, so color is never the only sign.
 */
const bricks: Record<OpState, string> = {
  PENDING: "border-border text-muted-foreground",
  SKIPPED: "border-border text-muted-foreground line-through",
  AWAITING_APPROVAL: "border-foreground border-2",
  RUNNING: "border-mortar bg-muted",
  RETRY_WAIT: "border-mortar bg-muted",
  UNKNOWN: "border-mortar border-2 border-dashed",
  SUCCEEDED: "border-foreground bg-foreground text-background",
  FAILED: "border-destructive text-destructive",
  COMPENSATING: "border-repair border-2 border-dashed",
  COMPENSATED: "border-repair bg-repair text-on-repair",
  COMPENSATION_FAILED: "border-destructive border-2 text-destructive",
}

/** One small brick per step, for lists. */
export function Course({ operations }: { operations: Operation[] }) {
  const counts = new Map<string, number>()
  for (const op of operations)
    counts.set(opWords[op.state], (counts.get(opWords[op.state]) ?? 0) + 1)
  const label = [...counts].map(([state, n]) => `${n} ${state}`).join(", ")
  return (
    <span
      role="img"
      aria-label={label || "No steps"}
      title={label || "No steps"}
      className="flex max-w-40 flex-wrap gap-0.5"
    >
      {operations.map((op) => (
        <span
          key={op.id}
          className={cn("h-3.5 w-6 border", bricks[op.state])}
        />
      ))}
    </span>
  )
}

/** The steps of one transaction as a wall. Each brick leads to its step. */
export function Wall({ operations }: { operations: Operation[] }) {
  return (
    <ol className="flex flex-wrap gap-1.5" aria-label="Steps">
      {operations.map((op) => (
        <li key={op.id} className="min-w-44 flex-auto sm:max-w-80">
          <a
            href={`#step-${op.id}`}
            className={cn(
              "flex h-full min-h-14 flex-col justify-center border px-3 py-2 hover:opacity-85",
              bricks[op.state]
            )}
          >
            <span className="font-mono text-sm break-all">{op.operation}</span>
            <span className="text-sm">{opWords[op.state]}</span>
          </a>
        </li>
      ))}
    </ol>
  )
}
