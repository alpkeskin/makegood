import { CircleAlert, CirclePause, CircleX, ShieldCheck } from "lucide-react"
import { Avatar } from "@/components/avatar"
import { OpButton, TxButton } from "@/components/decide"
import { Repeats } from "@/components/repeats"
import { Values } from "@/components/values"
import type { Operation } from "@/lib/api"
import { visible } from "@/lib/text"
import { cn } from "@/lib/utils"
import type { Waiting } from "@/lib/words"

const icons = {
  approval: ShieldCheck,
  outcome: CircleAlert,
  failure: CircleX,
  hold: CirclePause,
}

/** One question to a person, with everything needed to answer it. */
export function WaitingItem({
  item: { kind, tx, op, question, decisions },
}: {
  item: Waiting
}) {
  const Icon = icons[kind]
  const answers = (op?.decisions?.length ?? 0) + decisions.length
  return (
    <article className="overflow-hidden rounded-lg border bg-background shadow-xs">
      <div className="flex gap-4 p-5">
        <span
          className={cn(
            "grid size-9 shrink-0 place-items-center rounded-md",
            kind === "failure"
              ? "bg-destructive/10 text-destructive"
              : "bg-repair text-on-repair"
          )}
        >
          <Icon aria-hidden="true" className="size-5" />
        </span>
        <div className="min-w-0">
          <h2 className="text-lg leading-6 font-semibold wrap-anywhere">
            {question.title}
          </h2>
          <p className="mt-1 max-w-prose wrap-anywhere text-muted-foreground">
            {question.body}
          </p>
        </div>
      </div>
      {op && (
        <div className="border-t empty:hidden">
          <Values of={op.input} large />
        </div>
      )}
      {op?.repeats && (
        <div className="border-t px-5 py-3">
          <Repeats of={op.repeats} />
        </div>
      )}
      {op?.error && (
        <p className="border-t px-5 py-3 wrap-anywhere">
          <span className="text-muted-foreground">Last reply:</span>{" "}
          {visible(op.error)}
        </p>
      )}
      {op?.approvals && <Approvals op={op} of={op.approvals} />}
      {answers > 0 && (
        <div className="flex flex-wrap gap-2 border-t bg-sidebar px-5 py-3.5">
          {op?.decisions?.map((d) => (
            <OpButton key={d} tx={tx} op={op} decision={d} />
          ))}
          {decisions.map((d) => (
            <TxButton key={d} tx={tx} decision={d} />
          ))}
        </div>
      )}
    </article>
  )
}

/** A place for everyone who has to approve, filled or still open. */
function Approvals({
  op: { approved_by: by = [] },
  of,
}: {
  op: Operation
  of: number
}) {
  return (
    <div className="border-t px-5 py-4">
      <h3 className="font-medium">
        {by.length} of {of} approvals
      </h3>
      <ul className="mt-2.5 flex flex-wrap gap-x-6 gap-y-2">
        {Array.from({ length: of }, (_, i) => (
          <li key={i} className="flex items-center gap-2">
            {i < by.length ? (
              <>
                <Avatar name={by[i]} />
                {visible(by[i])} approved
              </>
            ) : (
              <>
                <span
                  aria-hidden="true"
                  className="size-6 rounded-sm border border-dashed border-mortar"
                />
                <span className="text-muted-foreground">
                  {by.length > 0 ? "Another person" : "Open"}
                </span>
              </>
            )}
          </li>
        ))}
      </ul>
    </div>
  )
}
