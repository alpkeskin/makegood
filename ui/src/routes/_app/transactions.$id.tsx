import { useQuery } from "@tanstack/react-query"
import { Link, createFileRoute } from "@tanstack/react-router"
import { TxButton } from "@/components/decide"
import { Loading, Problem, Stale } from "@/components/notice"
import { Values } from "@/components/values"
import { WaitingItem } from "@/components/waiting-item"
import { Wall } from "@/components/wall"
import type { Attempt, HistoryEvent, Operation } from "@/lib/api"
import { ApiError } from "@/lib/api"
import { transactionQuery } from "@/lib/queries"
import { ago, clock, show, visible } from "@/lib/text"
import {
  attemptWords,
  eventWords,
  opWords,
  txWords,
  waitingIn,
} from "@/lib/words"

export const Route = createFileRoute("/_app/transactions/$id")({
  head: () => ({ meta: [{ title: "Transaction · makegood" }] }),
  component: TransactionPage,
})

function TransactionPage() {
  const { id } = Route.useParams()
  const { data, error, refetch } = useQuery(transactionQuery(id))
  if (!data) {
    if (error instanceof ApiError && error.status === 404)
      return (
        <>
          <h1 className="text-3xl font-bold">There is no such transaction</h1>
          <Link to="/transactions" className="mt-4 inline-block underline">
            See all transactions
          </Link>
        </>
      )
    return error ? (
      <Problem error={error} retry={() => void refetch()} />
    ) : (
      <Loading>Loading the transaction</Loading>
    )
  }
  const { tx, events, intact } = data
  const operations = tx.operations ?? []
  const questions = waitingIn(tx)
  // What a question already offers is not repeated below.
  const more = (tx.decisions ?? []).filter(
    (d) => !questions.some((q) => q.decisions.includes(d))
  )
  return (
    <>
      {error && <Stale />}
      <h1 className="text-3xl font-extrabold break-all sm:text-4xl">
        <bdi>{visible(tx.key ?? tx.id)}</bdi>
      </h1>
      <p className="mt-2 text-lg font-semibold">{txWords[tx.state]}</p>
      <p className="mt-1 text-muted-foreground">
        {tx.reason && <>Because {visible(tx.reason)}. </>}
        Started by {visible(tx.client)}{" "}
        <time dateTime={tx.created_at} title={clock(tx.created_at)}>
          {ago(tx.created_at)}
        </time>
        {tx.completed_at && (
          <>
            , finished{" "}
            <time dateTime={tx.completed_at} title={clock(tx.completed_at)}>
              {ago(tx.completed_at)}
            </time>
          </>
        )}
        .
      </p>
      <div className="mt-8 mb-12">
        {operations.length > 0 ? (
          <Wall operations={operations} />
        ) : (
          <p className="border border-dashed border-mortar p-5">
            The agent has not run anything in it yet.
          </p>
        )}
      </div>

      {questions.map((item) => (
        <WaitingItem
          key={`${item.op?.id ?? ""}/${item.question.title}`}
          item={item}
          alone
        />
      ))}
      {more.length > 0 && (
        <div className="mb-4 flex flex-wrap gap-2 border-t pt-6">
          {more.map((d) => (
            <TxButton key={d} tx={tx} decision={d} />
          ))}
        </div>
      )}

      {operations.length > 0 && (
        <section className="mt-12">
          <h2 className="mb-4 text-2xl font-bold">Steps</h2>
          {operations.map((op) => (
            <Step key={op.id} op={op} />
          ))}
        </section>
      )}
      <History events={events} intact={intact} />
      <section className="mt-14">
        <h2 className="mb-4 text-2xl font-bold">About</h2>
        <Values
          of={{
            ID: tx.id,
            ...(tx.parent_id ? { Parent: tx.parent_id } : {}),
            ...tx.metadata,
          }}
        />
      </section>
    </>
  )
}

function Step({ op }: { op: Operation }) {
  return (
    <article
      id={`step-${op.id}`}
      className="scroll-mt-6 border-t py-5 target:bg-muted"
    >
      <div className="flex flex-wrap items-baseline justify-between gap-x-6">
        <h3 className="font-mono font-semibold break-all">{op.operation}</h3>
        <p>
          {opWords[op.state]}
          {op.kept && ", left in place"}
        </p>
      </div>
      <p className="text-sm text-muted-foreground">
        {op.id}
        {op.depends_on?.length ? `, after ${op.depends_on.join(", ")}` : ""}
      </p>
      <div className="mt-4 grid gap-6 md:grid-cols-2">
        <Part title="Asked for" value={op.input} />
        <Part title="Got back" value={op.output} />
      </div>
      {op.error && (
        <p className="mt-4 text-sm wrap-anywhere">{visible(op.error)}</p>
      )}
      <Attempts title="Calls" list={op.attempts} />
      <Attempts title="Calls to undo it" list={op.compensation_attempts} />
    </article>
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
      <h4 className="mb-2 text-sm font-semibold">{title}</h4>
      <Values of={value} />
    </div>
  )
}

function Attempts({ title, list }: { title: string; list?: Attempt[] }) {
  if (!list?.length) return null
  return (
    <div className="mt-4 text-sm">
      <h4 className="mb-1 font-semibold">{title}</h4>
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

function History({
  events,
  intact,
}: {
  events: HistoryEvent[]
  intact: boolean
}) {
  return (
    <section className="mt-14">
      <h2 className="text-2xl font-bold">History</h2>
      {intact ? (
        <p className="mb-4 text-muted-foreground">
          The record matches its checksums.
        </p>
      ) : (
        <p role="alert" className="my-4 border border-destructive p-4">
          The record does not match its checksums. Someone or something changed
          it after it was written.
        </p>
      )}
      <ol className="text-sm">
        {events.map((e) => {
          const who = e.data?.by ? ` by ${show(e.data.by)}` : ""
          const detail = e.data?.reason ?? e.data?.error ?? e.data?.found
          return (
            <li
              key={e.id}
              className="grid gap-x-5 border-t py-2 sm:grid-cols-[13rem_10rem_1fr]"
            >
              <time
                dateTime={e.time}
                className="text-muted-foreground tabular-nums"
              >
                {clock(e.time)}
              </time>
              <span className="font-mono break-all">
                {e.operation_id ?? ""}
              </span>
              <span className="min-w-0 wrap-anywhere">
                {eventWords(e.type)}
                {who}
                {detail ? `: ${show(detail)}` : ""}
              </span>
            </li>
          )
        })}
      </ol>
    </section>
  )
}
