import type { LucideIcon } from "lucide-react"
import {
  Ban,
  Circle,
  CircleAlert,
  CircleCheck,
  CircleDashed,
  CircleDotDashed,
  CirclePause,
  CircleX,
  Undo2,
} from "lucide-react"
import type { OpState, TxState } from "@/lib/api"
import { cn } from "@/lib/utils"
import { opWords, txLabels, txWords } from "@/lib/words"

/*
 * One shape per meaning, the same for transactions and steps. Yellow is kept
 * for what needs a person, so it is the first thing seen in a long table.
 */
const quiet = "text-muted-foreground"
const person = "fill-repair text-on-repair"
const bad = "text-destructive"

const marks: Record<TxState | OpState, [LucideIcon, string]> = {
  CREATED: [CircleDashed, quiet],
  PENDING: [CircleDashed, quiet],
  RUNNING: [CircleDotDashed, "text-foreground"],
  RETRY_WAIT: [CircleDotDashed, "text-foreground"],
  COMPENSATING: [CircleDotDashed, "text-foreground"],
  WAITING: [CirclePause, person],
  AWAITING_APPROVAL: [CirclePause, person],
  REQUIRES_ATTENTION: [CircleAlert, person],
  UNKNOWN: [CircleAlert, person],
  COMPLETED: [CircleCheck, "text-foreground"],
  SUCCEEDED: [CircleCheck, "text-foreground"],
  COMPENSATED: [Undo2, quiet],
  FAILED: [CircleX, bad],
  PARTIALLY_FAILED: [CircleX, bad],
  COMPENSATION_FAILED: [CircleX, bad],
  CANCELLED: [Ban, quiet],
  SKIPPED: [Circle, quiet],
}

export function Mark({ state }: { state: TxState | OpState }) {
  const [Icon, color] = marks[state]
  return <Icon aria-hidden="true" className={cn("size-4 shrink-0", color)} />
}

export function TxStateLabel({ state }: { state: TxState }) {
  return (
    <span className="flex items-center gap-2" title={txWords[state]}>
      <Mark state={state} />
      {txLabels[state]}
    </span>
  )
}

export function OpStateLabel({ state }: { state: OpState }) {
  return (
    <span className="flex items-center gap-2">
      <Mark state={state} />
      {opWords[state]}
    </span>
  )
}
