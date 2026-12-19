import { Link } from "@tanstack/react-router"
import { OpButton, TxButton } from "@/components/decide"
import { Values } from "@/components/values"
import { Course } from "@/components/wall"
import { ago, clock, visible } from "@/lib/text"
import type { Waiting } from "@/lib/words"

/** One question to a person, with everything needed to answer it. */
export function WaitingItem({
  item: { tx, op, question, decisions },
  alone,
}: {
  item: Waiting
  alone?: boolean // on the transaction's own page
}) {
  return (
    <article className="grid gap-x-10 gap-y-6 border-t-4 border-foreground py-7 md:grid-cols-[1fr_15rem]">
      <div className="min-w-0">
        <h2 className="text-2xl leading-tight font-bold wrap-anywhere">
          {question.title}
        </h2>
        <p className="mt-2 max-w-prose text-muted-foreground">
          {question.body}
        </p>
        {op && (
          <div className="mt-5">
            <Values of={op.input} large />
          </div>
        )}
        {op?.error && (
          <p className="mt-4 text-sm wrap-anywhere text-muted-foreground">
            Last reply: {visible(op.error)}
          </p>
        )}
        <div className="mt-6 flex flex-wrap gap-2">
          {op?.decisions?.map((d) => (
            <OpButton key={d} tx={tx} op={op} decision={d} />
          ))}
          {decisions.map((d) => (
            <TxButton key={d} tx={tx} decision={d} />
          ))}
        </div>
      </div>
      {!alone && (
        <div className="grid content-start gap-2 text-sm md:pt-1.5">
          <Course operations={tx.operations ?? []} />
          <Link
            to="/transactions/$id"
            params={{ id: tx.id }}
            className="text-base font-semibold break-all underline underline-offset-4"
          >
            <bdi>{visible(tx.key ?? tx.id)}</bdi>
          </Link>
          <p className="text-muted-foreground">
            by {visible(tx.client)}, started{" "}
            <time dateTime={tx.created_at} title={clock(tx.created_at)}>
              {ago(tx.created_at)}
            </time>
          </p>
        </div>
      )}
    </article>
  )
}
