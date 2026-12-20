import { useQuery } from "@tanstack/react-query"
import { Link, createFileRoute } from "@tanstack/react-router"
import { ShieldCheck } from "lucide-react"
import type { ReactNode } from "react"
import { CopyButton } from "@/components/copy"
import { TxButton } from "@/components/decide"
import { Empty, Loading, Problem, Stale } from "@/components/notice"
import { Page } from "@/components/page"
import { TxStateLabel } from "@/components/state"
import { Person } from "@/components/avatar"
import { Steps } from "@/components/steps"
import { WaitingItem } from "@/components/waiting-item"
import { Course } from "@/components/wall"
import type { HistoryEvent, Transaction } from "@/lib/api"
import { ApiError } from "@/lib/api"
import { transactionQuery } from "@/lib/queries"
import { clock, duration, show, visible } from "@/lib/text"
import { eventWords, finding, txLabels, txWords, waitingIn } from "@/lib/words"

export const Route = createFileRoute("/_app/transactions/$id")({
  head: () => ({ meta: [{ title: "Transaction · makegood" }] }),
  component: TransactionPage,
})

function TransactionPage() {
  const { id } = Route.useParams()
  const { data, error, refetch } = useQuery(transactionQuery(id))
  if (!data)
    return (
      <Page title={<Crumb name={id} />}>
        {error instanceof ApiError && error.status === 404 ? (
          <Empty title="There is no such transaction">
            <Link to="/transactions" className="underline underline-offset-4">
              See all transactions
            </Link>
          </Empty>
        ) : error ? (
          <Problem error={error} retry={() => void refetch()} />
        ) : (
          <Loading>Loading the transaction</Loading>
        )}
      </Page>
    )

  const { tx, events, intact } = data
  const operations = tx.operations ?? []
  const questions = waitingIn(tx)
  // What a question already offers is not repeated in the bar.
  const more = (tx.decisions ?? []).filter(
    (d) => !questions.some((q) => q.decisions.includes(d))
  )
  return (
    <Page
      title={<Crumb name={tx.key ?? tx.id} />}
      actions={
        more.length > 0 && (
          <div className="flex gap-2">
            {more.map((d) => (
              <TxButton key={d} tx={tx} decision={d} />
            ))}
          </div>
        )
      }
    >
      {error && <Stale />}
      <div className="min-h-0 flex-1 overflow-y-auto lg:flex">
        <div className="min-w-0 flex-1 bg-sidebar px-4 py-5 lg:overflow-y-auto lg:p-6">
          <Summary tx={tx} />
          {questions.length > 0 && (
            <div className="mb-8 grid gap-4">
              {questions.map((item) => (
                <WaitingItem key={item.id} item={item} />
              ))}
            </div>
          )}
          <section>
            <h2 className="mb-2.5 font-semibold">Steps</h2>
            {tx.erased_at ? (
              <p className="rounded-lg border border-dashed bg-background p-5 text-muted-foreground">
                The steps and the history were removed on {clock(tx.erased_at)},
                because the transaction is older than this server keeps. What
                people decided is still in the audit log.
              </p>
            ) : operations.length > 0 ? (
              <Steps operations={operations} />
            ) : (
              <p className="rounded-lg border border-dashed bg-background p-5 text-muted-foreground">
                The agent has not run anything in it yet.
              </p>
            )}
          </section>
          {!tx.erased_at && <History events={events} intact={intact} />}
        </div>
        <About tx={tx} />
      </div>
    </Page>
  )
}

function Crumb({ name }: { name: string }) {
  return (
    <>
      <Link
        to="/transactions"
        className="font-normal text-muted-foreground hover:text-foreground"
      >
        Transactions
      </Link>
      <span aria-hidden="true" className="text-muted-foreground">
        /
      </span>
      <bdi className="truncate" title={visible(name)}>
        {visible(name)}
      </bdi>
    </>
  )
}

/** How it stands, before any detail. */
function Summary({ tx }: { tx: Transaction }) {
  const reason = [
    txWords[tx.state] !== txLabels[tx.state] && txWords[tx.state],
    tx.reason && visible(tx.reason),
  ].filter(Boolean)
  return (
    <div className="mb-6 flex flex-wrap items-center gap-x-4 gap-y-2">
      <TxStateLabel state={tx.state} />
      <p className="min-w-0 flex-1 basis-48 wrap-anywhere text-muted-foreground">
        {reason.join(": ")}
      </p>
      {tx.operations && tx.operations.length > 1 && (
        <Course operations={tx.operations} />
      )}
    </div>
  )
}

function About({ tx }: { tx: Transaction }) {
  const metadata = Object.entries(tx.metadata ?? {})
  return (
    <aside
      aria-label="About this transaction"
      className="shrink-0 border-t px-4 py-5 lg:w-80 lg:overflow-y-auto lg:border-t-0 lg:border-l lg:px-5"
    >
      <dl className="grid gap-3">
        <Fact name="Client">{visible(tx.client)}</Fact>
        <Fact name="Started">
          <time dateTime={tx.created_at}>{clock(tx.created_at)}</time>
        </Fact>
        {tx.completed_at && (
          <>
            <Fact name="Finished">
              <time dateTime={tx.completed_at}>{clock(tx.completed_at)}</time>
            </Fact>
            <Fact name="Duration">{duration(tx.duration_ms ?? 0)}</Fact>
          </>
        )}
        {tx.parent_id && (
          <Fact name="Parent">
            <Link
              to="/transactions/$id"
              params={{ id: tx.parent_id }}
              className="font-mono text-xs underline underline-offset-4"
            >
              {visible(tx.parent_id)}
            </Link>
          </Fact>
        )}
        {tx.key && <Copied name="Key" value={tx.key} />}
        <Copied name="ID" value={tx.id} />
      </dl>
      {metadata.length > 0 && (
        <>
          <h2 className="mt-5 mb-3 border-t pt-5 font-semibold">Metadata</h2>
          <dl className="grid gap-3">
            {metadata.map(([name, value]) => (
              <Fact key={name} name={visible(name)}>
                <bdi>{visible(value)}</bdi>
              </Fact>
            ))}
          </dl>
        </>
      )}
    </aside>
  )
}

function Fact({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[5.5rem_minmax(0,1fr)] gap-3">
      <dt className="wrap-anywhere text-muted-foreground">{name}</dt>
      <dd className="wrap-anywhere">{children}</dd>
    </div>
  )
}

function Copied({ name, value }: { name: string; value: string }) {
  return (
    <Fact name={name}>
      <span className="flex items-start gap-1">
        <bdi className="min-w-0 font-mono text-xs leading-5">
          {visible(value)}
        </bdi>
        <span className="-my-1">
          <CopyButton text={value} what={name} />
        </span>
      </span>
    </Fact>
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
    <section className="mt-8">
      <div className="mb-2 flex flex-wrap items-baseline justify-between gap-x-4">
        <h2 className="font-semibold">History</h2>
        {intact && (
          <p className="flex items-center gap-1.5 text-xs text-muted-foreground">
            <ShieldCheck aria-hidden="true" className="size-3.5 text-success" />
            The record matches its checksums
          </p>
        )}
      </div>
      {!intact && (
        <p
          role="alert"
          className="mb-3 rounded-md border border-destructive p-3 text-destructive"
        >
          The record does not match its checksums. Someone or something changed
          it after it was written.
        </p>
      )}
      <div
        className="overflow-x-auto rounded-lg border bg-background shadow-xs"
        tabIndex={0}
        role="region"
        aria-label="History"
      >
        <table className="w-full text-left">
          <thead>
            <tr className="border-b text-muted-foreground [&>th]:h-10 [&>th]:px-4 [&>th]:font-normal">
              <th>Time</th>
              <th>Event</th>
              <th>Step</th>
              <th>By</th>
            </tr>
          </thead>
          <tbody>
            {events.map((e) => {
              const detail =
                e.data?.reason ??
                e.data?.error ??
                (typeof e.data?.found === "string"
                  ? finding(e.data.found)
                  : undefined)
              return (
                <tr
                  key={e.id}
                  className="border-b align-top last:border-b-0 [&>td]:px-4 [&>td]:py-2.5"
                >
                  <td className="whitespace-nowrap text-muted-foreground tabular-nums">
                    <time dateTime={e.time}>{clock(e.time)}</time>
                  </td>
                  <td className="min-w-48 wrap-anywhere">
                    {eventWords(e.type)}
                    {detail ? (
                      <span className="text-muted-foreground">
                        {" "}
                        {show(detail)}
                      </span>
                    ) : null}
                  </td>
                  <td className="font-mono text-xs leading-5 whitespace-nowrap">
                    {e.operation_id}
                  </td>
                  <td className="whitespace-nowrap">
                    {e.data?.by ? <Person name={show(e.data.by)} /> : null}
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
    </section>
  )
}
