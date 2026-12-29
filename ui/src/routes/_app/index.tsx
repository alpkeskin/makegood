import { useQuery } from "@tanstack/react-query"
import { Link, createFileRoute } from "@tanstack/react-router"
import { ChevronLeft } from "lucide-react"
import { useEffect, useState } from "react"
import type { Asked } from "@/components/decide"
import { DecideAll } from "@/components/decide"
import { SearchBox } from "@/components/filters"
import { Empty, Loading, Problem, Stale } from "@/components/notice"
import { Page, moveBetweenRows } from "@/components/page"
import { Mark } from "@/components/state"
import { Steps } from "@/components/steps"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { WaitingItem } from "@/components/waiting-item"
import { sessionQuery, useWaiting } from "@/lib/queries"
import { ago, brief, clock, visible } from "@/lib/text"
import { cn } from "@/lib/utils"
import type { Kind, Waiting } from "@/lib/words"
import { kinds } from "@/lib/words"

type Search = { kind?: Kind; item?: string }

export const Route = createFileRoute("/_app/")({
  validateSearch: (search: Record<string, unknown>): Search => ({
    kind:
      typeof search.kind === "string" && Object.hasOwn(kinds, search.kind)
        ? (search.kind as Kind)
        : undefined,
    item: typeof search.item === "string" ? search.item : undefined,
  }),
  component: InboxPage,
})

const marks = {
  approval: "AWAITING_APPROVAL",
  outcome: "UNKNOWN",
  failure: "FAILED",
  hold: "WAITING",
} as const

const toApprove = (i: Waiting): i is Asked =>
  i.kind === "approval" && i.op !== undefined

const sinceOf = ({ tx }: Waiting) => tx.waiting_since ?? tx.created_at

const textOf = ({ tx, op, question }: Waiting) =>
  [tx.key, tx.id, tx.client, op?.operation, question.title, brief(op?.input)]
    .join(" ")
    .toLowerCase()

function InboxPage() {
  const { data, error, refetch } = useWaiting()
  const session = useQuery(sessionQuery)
  const { kind, item: wanted } = Route.useSearch()
  const navigate = Route.useNavigate()
  const [q, setQ] = useState("")
  const [picked, setPicked] = useState<string[]>([])
  const [deciding, setDeciding] = useState<{
    decision: "approve" | "reject"
    items: Asked[]
  }>()
  // The question on the screen. It stays when others come in above it.
  const [held, setHeld] = useState<{ id?: string; place: number }>({ place: 0 })
  const all = data?.items ?? []
  // The tab says it too, for people who keep it open in the background.
  useEffect(() => {
    document.title = `${all.length > 0 ? `(${all.length}) ` : ""}Inbox · makegood`
  }, [all.length])

  if (!data)
    return (
      <Page title="Inbox">
        {error ? (
          <Problem error={error} retry={() => void refetch()} />
        ) : (
          <Loading>Looking for what needs you</Loading>
        )}
      </Page>
    )

  const items = all.filter(
    (i) => (!kind || i.kind === kind) && textOf(i).includes(q.toLowerCase())
  )
  const found = items.findIndex((i) => i.id === wanted)
  // An answered question makes way for the one that takes its place.
  const still = found >= 0 ? found : items.findIndex((i) => i.id === held.id)
  const at = still >= 0 ? still : Math.min(held.place, items.length - 1)
  const current = at >= 0 ? items[at] : undefined
  if (current && (current.id !== held.id || at !== held.place))
    setHeld({ id: current.id, place: at })
  const approvals = items.filter(toApprove)
  const oldest = all.map(sinceOf).sort().at(0)
  const chosen = approvals.filter((i) => picked.includes(i.id))

  return (
    <Page
      title="Inbox"
      about={
        oldest
          ? `${all.length}${data.more ? "+" : ""} waiting for a person, the first asked ${ago(oldest)}`
          : "What needs a person appears here"
      }
    >
      {error && <Stale />}
      {deciding && (
        <DecideAll
          {...deciding}
          onClose={(answered) => {
            setDeciding(undefined)
            if (answered) setPicked([])
          }}
        />
      )}
      {all.length === 0 ? (
        <Empty title="Nothing is waiting for you">
          {session.data?.role === "viewer"
            ? "Your account can look at everything, but not decide. An admin can change that."
            : "When an agent needs an approval, or nobody can tell what happened, the question appears here by itself."}
        </Empty>
      ) : (
        <div className="flex min-h-0 flex-1">
          <section
            aria-label="Questions"
            className={cn(
              "flex w-full min-w-0 flex-col lg:w-96 lg:shrink-0 lg:border-r",
              found >= 0 && "max-lg:hidden"
            )}
          >
            <div className="grid shrink-0 gap-2.5 border-b px-4 py-3">
              <nav
                aria-label="Kinds"
                className="-mx-2 flex overflow-x-auto p-0.5"
              >
                {[undefined, ...(Object.keys(kinds) as Kind[])].map((k) => {
                  const n = k
                    ? all.filter((i) => i.kind === k).length
                    : all.length
                  if (n === 0 && k !== kind) return null
                  return (
                    <Button
                      key={k ?? "all"}
                      variant={k === kind ? "secondary" : "ghost"}
                      size="sm"
                      aria-pressed={k === kind}
                      className={cn(
                        "shrink-0 px-2",
                        k !== kind && "font-normal text-muted-foreground"
                      )}
                      onClick={() =>
                        void navigate({ search: { kind: k }, replace: true })
                      }
                    >
                      {k ? kinds[k] : "All"}
                      <span className="font-normal text-muted-foreground tabular-nums">
                        {n}
                      </span>
                    </Button>
                  )
                })}
              </nav>
              <SearchBox label="Search questions" value={q} onChange={setQ} />
              {approvals.length > 0 && (
                <div className="flex min-h-7 items-center gap-2">
                  <label className="mr-auto flex items-center gap-2.5 text-muted-foreground">
                    <Checkbox
                      checked={
                        chosen.length === 0
                          ? false
                          : chosen.length === approvals.length ||
                            "indeterminate"
                      }
                      onCheckedChange={(on) =>
                        setPicked(on === true ? approvals.map((i) => i.id) : [])
                      }
                    />
                    {chosen.length > 0
                      ? `${chosen.length} selected`
                      : `Select all approvals`}
                  </label>
                  {chosen.length > 0 &&
                    (["reject", "approve"] as const).map((d) => (
                      <Button
                        key={d}
                        size="sm"
                        variant={d === "approve" ? "default" : "outline"}
                        onClick={() =>
                          setDeciding({ decision: d, items: chosen })
                        }
                      >
                        {d === "approve" ? "Approve" : "Reject"}
                      </Button>
                    ))}
                </div>
              )}
            </div>
            <ul
              className="min-h-0 flex-1 overflow-y-auto"
              onKeyDown={moveBetweenRows}
            >
              {items.map((item, i) => (
                <Row
                  key={item.id}
                  item={item}
                  current={i === at}
                  picked={picked.includes(item.id)}
                  onPick={(on) =>
                    setPicked(
                      on
                        ? [...picked, item.id]
                        : picked.filter((id) => id !== item.id)
                    )
                  }
                />
              ))}
              {items.length === 0 && (
                <li>
                  <Empty title="No question matches" />
                </li>
              )}
              {data.more && (
                <li className="p-4 text-muted-foreground">
                  There is more. The rest appears as you answer these.
                </li>
              )}
            </ul>
          </section>
          {current && (
            <section
              aria-label="Selected question"
              className={cn(
                "min-w-0 flex-1 overflow-y-auto bg-sidebar",
                found < 0 && "max-lg:hidden"
              )}
            >
              <Detail key={current.id} item={current} />
            </section>
          )}
        </div>
      )}
    </Page>
  )
}

function Row({
  item,
  current,
  picked,
  onPick,
}: {
  item: Waiting
  current: boolean
  picked: boolean
  onPick: (on: boolean) => void
}) {
  const { id, kind, tx, op, question } = item
  const since = sinceOf(item)
  return (
    <li
      data-row
      className={cn(
        "relative grid grid-cols-[1rem_minmax(0,1fr)] gap-x-3 border-b px-4 py-3 hover:bg-muted/50",
        current && "lg:bg-accent lg:hover:bg-accent"
      )}
    >
      <span className="z-10 mt-0.5">
        {kind === "approval" ? (
          <Checkbox
            checked={picked}
            onCheckedChange={(on) => onPick(on === true)}
            aria-label={`Select ${op?.operation} of ${visible(tx.key ?? tx.id)}`}
          />
        ) : (
          <Mark state={marks[kind]} />
        )}
      </span>
      <Link
        from="/"
        to="/"
        search={(old) => ({ ...old, item: id })}
        aria-current={current ? "true" : undefined}
        className="min-w-0 after:absolute after:inset-0 focus-visible:outline-none focus-visible:after:outline-2 focus-visible:after:-outline-offset-2 focus-visible:after:outline-ring"
      >
        <span className="flex gap-3">
          <span className="truncate font-medium">{question.title}</span>
          <time
            dateTime={since}
            title={`Waits since ${clock(since)}`}
            className="ml-auto shrink-0 text-xs leading-5 text-muted-foreground"
          >
            {ago(since)}
          </time>
        </span>
        <span className="block truncate text-muted-foreground">
          {brief(op?.input) || question.body}
        </span>
        <span className="block truncate text-xs text-muted-foreground">
          {visible(tx.key ?? tx.id)}, {visible(tx.client)}
        </span>
        {op?.repeats && (
          <span className="block truncate text-xs font-medium">
            Same as {visible(op.repeats.key ?? op.repeats.transaction_id)}
          </span>
        )}
      </Link>
    </li>
  )
}

function Detail({ item }: { item: Waiting }) {
  const { tx } = item
  return (
    <div className="mx-auto max-w-3xl px-4 py-5 lg:px-8 lg:py-8">
      <Link
        from="/"
        to="/"
        search={(old) => ({ ...old, item: undefined })}
        className="mb-4 -ml-1 inline-flex min-h-11 items-center gap-1 text-muted-foreground lg:hidden"
      >
        <ChevronLeft aria-hidden="true" className="size-4" />
        All questions
      </Link>
      <p className="mb-4 text-muted-foreground">
        Task{" "}
        <Link
          to="/transactions/$id"
          params={{ id: tx.id }}
          className="font-medium break-all text-foreground underline decoration-border underline-offset-4 hover:decoration-foreground"
        >
          <bdi>{visible(tx.key ?? tx.id)}</bdi>
        </Link>{" "}
        by {visible(tx.client)}, started{" "}
        <time dateTime={tx.created_at} title={clock(tx.created_at)}>
          {ago(tx.created_at)}
        </time>
      </p>
      <WaitingItem item={item} />
      {tx.operations && tx.operations.length > 0 && (
        <section className="mt-8">
          <h2 className="mb-2.5 font-semibold">
            All steps of this transaction
          </h2>
          <Steps operations={tx.operations} />
        </section>
      )}
    </div>
  )
}
