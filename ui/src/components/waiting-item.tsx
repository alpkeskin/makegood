import { OpButton, TxButton } from "@/components/decide"
import { Values } from "@/components/values"
import { visible } from "@/lib/text"
import type { Waiting } from "@/lib/words"

/** One question to a person, with everything needed to answer it. */
export function WaitingItem({
  item: { tx, op, question, decisions },
}: {
  item: Waiting
}) {
  return (
    <article>
      <h2 className="text-base font-semibold wrap-anywhere">
        {question.title}
      </h2>
      <p className="mt-1 max-w-prose text-muted-foreground">{question.body}</p>
      {op && (
        <div className="mt-4">
          <Values of={op.input} large />
        </div>
      )}
      {op?.approvals && (
        <p className="mt-3">
          Needs {op.approvals} people.{" "}
          {op.approved_by?.length
            ? `Approved so far by ${op.approved_by.map(visible).join(", ")}.`
            : "Nobody has approved it yet."}
        </p>
      )}
      {op?.error && (
        <p className="mt-3 wrap-anywhere text-muted-foreground">
          Last reply: {visible(op.error)}
        </p>
      )}
      <div className="mt-5 flex flex-wrap gap-2">
        {op?.decisions?.map((d) => (
          <OpButton key={d} tx={tx} op={op} decision={d} />
        ))}
        {decisions.map((d) => (
          <TxButton key={d} tx={tx} decision={d} />
        ))}
      </div>
    </article>
  )
}
