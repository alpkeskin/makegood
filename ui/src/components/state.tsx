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
 * for what needs a person, so it is the first thing seen in a long table. The
 * words are always there too: color alone says nothing to some people.
 */
const quiet = "text-muted-foreground"
const person = "fill-repair text-on-repair"
const bad = "text-destructive"
const good = "text-success"

const chips: Record<string, string> = {
  [person]: "bg-repair/20 text-foreground",
  [bad]: "bg-destructive/10 text-destructive",
  [good]: "bg-success/10 text-success",
}
const chip = (state: TxState | OpState) =>
  cn(
    "inline-flex min-h-6 items-center gap-1.5 rounded-sm py-0.5 pr-2 pl-1.5 text-xs font-medium",
    chips[marks[state][1]] ?? "bg-muted text-foreground"
  )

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
  COMPLETED: [CircleCheck, good],
  SUCCEEDED: [CircleCheck, good],
  COMPENSATED: [Undo2, quiet],
  FAILED: [CircleX, bad],
  PARTIALLY_FAILED: [CircleX, bad],
  COMPENSATION_FAILED: [CircleX, bad],
  CANCELLED: [Ban, quiet],
  SKIPPED: [Circle, quiet],
}

export function Mark({ state }: { state: TxState | OpState }) {
  const [Icon, color] = marks[state]
  return <Icon aria-hidden="true" className={cn("size-3.5 shrink-0", color)} />
}

export function TxStateLabel({ state }: { state: TxState }) {
  return (
    <span className={chip(state)} title={txWords[state]}>
      <Mark state={state} />
      {txLabels[state]}
    </span>
  )
}

export function OpStateLabel({ state }: { state: OpState }) {
  return (
    <span className={cn(chip(state), "justify-self-start")}>
      <Mark state={state} />
      {opWords[state]}
    </span>
  )
}
