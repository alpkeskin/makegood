import type { OpState, Operation } from "@/lib/api"
import { cn } from "@/lib/utils"
import { opWords } from "@/lib/words"

/*
 * The brand in use: a solid brick is a step that is done, a dashed gap is one
 * whose outcome is unknown, yellow is what was repaired.
 */
const bricks: Record<OpState, string> = {
  PENDING: "border-mortar/60",
  SKIPPED: "border-mortar/60",
  AWAITING_APPROVAL: "border-foreground border-2",
  RUNNING: "border-mortar bg-muted",
  RETRY_WAIT: "border-mortar bg-muted",
  UNKNOWN: "border-foreground border-dashed",
  SUCCEEDED: "border-foreground bg-foreground",
  FAILED: "border-destructive",
  COMPENSATING: "border-repair border-dashed",
  COMPENSATED: "border-repair bg-repair",
  COMPENSATION_FAILED: "border-destructive bg-destructive",
}

const most = 8

/** One small brick per step. The numbers per state are in its label. */
export function Course({ operations }: { operations: Operation[] }) {
  const counts = new Map<string, number>()
  for (const op of operations)
    counts.set(opWords[op.state], (counts.get(opWords[op.state]) ?? 0) + 1)
  const label =
    [...counts].map(([state, n]) => `${n} ${state}`).join(", ") || "No steps"
  return (
    <span
      role="img"
      aria-label={label}
      title={label}
      className="flex items-center gap-0.5 text-xs text-muted-foreground"
    >
      {operations.slice(0, most).map((op) => (
        <span
          key={op.id}
          className={cn("h-2.5 w-4 rounded-[1px] border", bricks[op.state])}
        />
      ))}
      {operations.length > most && (
        <span className="ml-1">+{operations.length - most}</span>
      )}
      {operations.length === 0 && "None yet"}
    </span>
  )
}
