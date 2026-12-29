import { ChevronRight } from "lucide-react"
import { Repeats } from "@/components/repeats"
import { OpStateLabel } from "@/components/state"
import { Values } from "@/components/values"
import type { Attempt, Operation } from "@/lib/api"
import { brief, clock, visible } from "@/lib/text"
import { attemptWords, undoable } from "@/lib/words"

/** The steps as rows that open. Closed, a row still says what was asked for. */
export function Steps({ operations }: { operations: Operation[] }) {
  return (
    <div className="overflow-hidden rounded-lg border bg-background shadow-xs">
      {operations.map((op) => (
        <details key={op.id} className="group border-b last:border-b-0">
          <summary className="grid min-h-11 list-none grid-cols-[1rem_minmax(0,1fr)] items-center gap-x-3 gap-y-0.5 px-3 py-2 hover:bg-muted/50 focus-visible:-outline-offset-2 sm:grid-cols-[1rem_11rem_minmax(0,12rem)_minmax(0,1fr)] [&::-webkit-details-marker]:hidden">
            <ChevronRight
              aria-hidden="true"
              className="size-4 text-muted-foreground group-open:rotate-90"
            />
            <OpStateLabel state={op.state} />
            <span className="truncate font-mono text-xs font-semibold max-sm:col-start-2">
              {op.operation}
            </span>
            <span className="truncate text-muted-foreground max-sm:hidden">
              {brief(op.input)}
            </span>
          </summary>
          <div className="grid gap-4 border-t px-3 py-4 sm:pl-10">
            <div className="grid gap-5 lg:grid-cols-2">
              <Part title="Asked for" value={op.input} />
              <Part title="Got back" value={op.output} />
            </div>
            {op.error && <p className="wrap-anywhere">{visible(op.error)}</p>}
            <Repeats of={op.repeats} />
            <Attempts title="Calls" list={op.attempts} />
            <Attempts
              title="Calls to undo it"
              list={op.compensation_attempts}
            />
            <p className="text-muted-foreground">
              Step {op.id}
              {op.depends_on?.length
                ? `, after ${op.depends_on.join(", ")}`
                : ""}
              . {undoable(op) ? "Has" : "Has no"} automatic undo.
              {op.kept && " Its effect was left in place."}
            </p>
          </div>
        </details>
      ))}
    </div>
  )
}

function Part({ title, value }: { title: string; value: unknown }) {
  if (
    value === undefined ||
    value === null ||
    (typeof value === "object" && Object.keys(value).length === 0)
  )
    return null
  return (
    <div className="min-w-0">
      <h3 className="mb-1.5 font-medium">{title}</h3>
      <Values of={value} />
    </div>
  )
}

function Attempts({ title, list }: { title: string; list?: Attempt[] }) {
  if (!list?.length) return null
  return (
    <div>
      <h3 className="mb-1 font-medium">{title}</h3>
      <ol>
        {list.map((a) => (
          <li key={a.id} className="flex flex-wrap gap-x-4 py-0.5">
            <time
              dateTime={a.started_at}
              className="text-muted-foreground tabular-nums"
            >
              {clock(a.started_at)}
            </time>
            <span className="min-w-0 wrap-anywhere">
              {a.check ? "Looked" : "Sent"}, {visible(attemptWords(a))}
              {a.ended_at && ` (${a.duration_ms} ms)`}
            </span>
          </li>
        ))}
      </ol>
    </div>
  )
}
