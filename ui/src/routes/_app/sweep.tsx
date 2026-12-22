import {
  keepPreviousData,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query"
import { Link, createFileRoute } from "@tanstack/react-router"
import { ListFilter } from "lucide-react"
import { useState } from "react"
import { Person } from "@/components/avatar"
import { NameFilter } from "@/components/filters"
import { Empty, Loading, Problem, Stale } from "@/components/notice"
import { Page } from "@/components/page"
import { Pager, edges, usePageSize } from "@/components/pager"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import type { Finding, FindingDecision, SweepReport } from "@/lib/api"
import { ApiError, api } from "@/lib/api"
import { sessionQuery } from "@/lib/queries"
import { ago, clock, visible, when } from "@/lib/text"
import { cn } from "@/lib/utils"
import { findingDecisions, findingKinds } from "@/lib/words"

const states = {
  open: { name: "Open", ask: "open" },
  decided: { name: "Decided", ask: "resolved" },
  gone: { name: "Gone on its own", ask: "gone" },
} as const
type State = keyof typeof states

export const Route = createFileRoute("/_app/sweep")({
  validateSearch: (
    search: Record<string, unknown>
  ): { state?: State; page?: number } => {
    const page = Number(search.page)
    return {
      state:
        typeof search.state === "string" &&
        search.state !== "open" &&
        Object.hasOwn(states, search.state)
          ? (search.state as State)
          : undefined,
      page: Number.isSafeInteger(page) && page > 1 ? page : undefined,
    }
  },
  head: () => ({ meta: [{ title: "Sweep · makegood" }] }),
  component: Sweep,
})

function lastRun(last: SweepReport) {
  if (!last.at) return "Sweep has not run yet."
  return `Last run ${ago(last.at)}: ${last.checked} checked, ${last.listed} listed, ${last.opened} new.`
}

function Sweep() {
  const { state = "open", page = 1 } = Route.useSearch()
  const navigate = Route.useNavigate()
  const client = useQueryClient()
  const session = useQuery(sessionQuery)
  const decides =
    session.data?.role === "admin" || session.data?.role === "operator"
  const [size, setSize] = usePageSize()
  const list = useQuery({
    queryKey: ["sweep", state, page, size],
    queryFn: () =>
      api.sweep({
        state: states[state].ask,
        limit: size,
        offset: (page - 1) * size,
      }),
    placeholderData: keepPreviousData,
    refetchInterval: 15_000,
    retry: (n, error) =>
      n < 3 && !(error instanceof ApiError && error.status === 404),
  })
  const run = useMutation({
    mutationFn: api.sweepNow,
    onSettled: () => void client.invalidateQueries({ queryKey: ["sweep"] }),
  })
  const off = list.error instanceof ApiError && list.error.status === 404
  const go = (next: { state?: State; page?: number }) =>
    void navigate({ search: { state: next.state, page: next.page } })
  const errors = list.data?.last.errors ?? []

  return (
    <Page
      title="Sweep"
      about={
        list.data
          ? lastRun(list.data.last)
          : "Compares makegood's records with what the services have"
      }
      actions={
        decides &&
        !off && (
          <>
            {run.error && (
              <p role="alert" className="text-destructive">
                Sweep did not run. {run.error.message}
              </p>
            )}
            <Button
              variant="outline"
              disabled={run.isPending}
              onClick={() => run.mutate()}
              title="Asks every service now, which can take a while"
            >
              {run.isPending ? "Sweeping" : "Sweep now"}
            </Button>
          </>
        )
      }
    >
      {!off && (
        <div className="flex shrink-0 flex-wrap items-center gap-2 border-b px-4 py-2.5 lg:px-6">
          <NameFilter
            name="Findings"
            icon={<ListFilter />}
            any={states.open.name}
            names={[states.decided.name, states.gone.name]}
            value={state === "open" ? "" : states[state].name}
            onChange={(next) =>
              go({
                state: (Object.keys(states) as State[]).find(
                  (s) => s !== "open" && states[s].name === next
                ),
              })
            }
          />
        </div>
      )}
      {errors.length > 0 && (
        <div
          role="status"
          className="shrink-0 border-b bg-repair/20 px-4 py-2 lg:px-6"
        >
          <p>The last run could not check everything:</p>
          <ul className="list-inside list-disc">
            {errors.map((e) => (
              <li key={e} className="break-words">
                {visible(e)}
              </li>
            ))}
          </ul>
        </div>
      )}
      {list.error && list.data && <Stale />}
      {off ? (
        <Empty title="Sweep is off">
          <p>
            Add this to the configuration and restart makegood. Sweep then
            compares what makegood made with what the services have.
          </p>
          <pre className="mt-3 rounded-md border px-3 py-2 text-left font-mono text-xs">
            {"sweep:\n  every: 1h"}
          </pre>
        </Empty>
      ) : !list.data ? (
        list.error ? (
          <Problem error={list.error} retry={() => void list.refetch()} />
        ) : (
          <Loading>Loading what sweep found</Loading>
        )
      ) : list.data.findings.length === 0 ? (
        state === "open" && page === 1 ? (
          <Empty title={list.data.last.at ? "No open findings" : "Not run yet"}>
            {!list.data.last.at
              ? "The first run comes after one interval, or when an admin presses Sweep now."
              : errors.length > 0
                ? "But the last run could not check everything, see above."
                : "The last run found nothing that needs a person."}
          </Empty>
        ) : (
          <Empty title="Nothing here">
            <Button variant="outline" className="mt-4" onClick={() => go({})}>
              Show open findings
            </Button>
          </Empty>
        )
      ) : (
        <div
          className="min-h-0 flex-1 overflow-auto"
          aria-busy={list.isPlaceholderData}
          tabIndex={0}
          role="region"
          aria-label="Findings"
        >
          <table className="w-full" aria-label="Findings">
            <thead className="sticky top-0 z-10 bg-background shadow-[inset_0_-1px_var(--border)]">
              <tr>
                {[
                  "Found",
                  "What",
                  "Operation",
                  "Resource",
                  "Transaction",
                  state === "open" ? "Decide" : "Decision",
                ].map((name) => (
                  <TableHead
                    key={name}
                    className={cn(
                      "h-9 font-normal text-muted-foreground",
                      edges,
                      // On a phone these are in the row's first cell.
                      [
                        "Found",
                        "Operation",
                        "Resource",
                        "Transaction",
                      ].includes(name) && "max-md:hidden",
                      name === "What" && "max-md:pl-4!"
                    )}
                  >
                    {name}
                  </TableHead>
                ))}
              </tr>
            </thead>
            <tbody
              className={cn(list.isPlaceholderData && "text-muted-foreground")}
            >
              {list.data.findings.map((f) => (
                <TableRow
                  key={f.id}
                  className="[&>td]:px-3 [&>td]:py-2 [&>td]:align-top [&>td]:first:pl-4 [&>td]:last:pr-4 lg:[&>td]:first:pl-6 lg:[&>td]:last:pr-6"
                >
                  <TableCell className="text-muted-foreground tabular-nums max-md:hidden">
                    <time dateTime={f.first_seen} title={clock(f.first_seen)}>
                      {when(f.first_seen)}
                    </time>
                  </TableCell>
                  <TableCell className="whitespace-normal max-md:pl-4! md:min-w-56">
                    <p className="font-medium">{findingKinds[f.kind].name}</p>
                    <p className="text-muted-foreground">
                      {findingKinds[f.kind].about(f)}
                    </p>
                    <p className="mt-1 font-mono text-xs break-all md:hidden">
                      {f.operation} {visible(f.resource_id)}
                    </p>
                  </TableCell>
                  <TableCell className="font-mono text-xs max-md:hidden">
                    {f.operation}
                  </TableCell>
                  <TableCell className="max-w-56 truncate font-mono text-xs max-md:hidden">
                    <span title={visible(f.resource_id)}>
                      {visible(f.resource_id)}
                    </span>
                  </TableCell>
                  <TableCell className="max-w-48 truncate max-md:hidden">
                    {f.transaction_id && (
                      <Link
                        to="/transactions/$id"
                        params={{ id: f.transaction_id }}
                        className="underline decoration-border underline-offset-4 hover:decoration-foreground pointer-coarse:py-3"
                        title={f.transaction_id}
                      >
                        {f.transaction_id}
                      </Link>
                    )}
                  </TableCell>
                  <TableCell>
                    <Decide finding={f} may={decides} />
                  </TableCell>
                </TableRow>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {list.data && list.data.total > 0 && (
        <Pager
          page={page}
          size={size}
          shown={list.data.findings.length}
          total={list.data.total}
          onPage={(next) => go({ state, page: next > 1 ? next : undefined })}
          onSize={(next) => {
            setSize(next)
            go({ state })
          }}
        />
      )}
    </Page>
  )
}

/** What was decided, or the buttons to decide. Undo asks first. */
function Decide({ finding: f, may }: { finding: Finding; may: boolean }) {
  const client = useQueryClient()
  const [asking, setAsking] = useState(false)
  const send = useMutation({
    mutationFn: (decision: FindingDecision) =>
      api.decideFinding(f.id, decision),
    onSuccess: () => setAsking(false),
    onSettled: () => void client.invalidateQueries({ queryKey: ["sweep"] }),
  })
  if (f.decision) {
    return (
      <div className="grid gap-0.5">
        <p>{findingDecisions[f.decision].done}</p>
        {f.decided_by && (
          <p className="flex items-center gap-1.5 text-muted-foreground">
            <Person name={f.decided_by} />
          </p>
        )}
        {f.undo_transaction && (
          <Link
            to="/transactions/$id"
            params={{ id: f.undo_transaction }}
            className="underline decoration-border underline-offset-4 hover:decoration-foreground"
          >
            See the undo
          </Link>
        )}
      </div>
    )
  }
  if (f.state === "gone")
    return (
      <span className="text-muted-foreground">
        No longer there {f.last_seen && ago(f.last_seen)}
      </span>
    )
  if (!may)
    return (
      <span className="text-muted-foreground">
        {f.state === "pending" ? "Not sure yet" : "An admin decides"}
      </span>
    )
  return (
    <div className="grid gap-1">
      {f.undo_transaction && (
        <Link
          to="/transactions/$id"
          params={{ id: f.undo_transaction }}
          className="underline decoration-border underline-offset-4 hover:decoration-foreground"
        >
          The last undo did not help
        </Link>
      )}
      <div className="flex gap-2">
        {f.decisions.map((d) =>
          d === "undo" ? (
            <Dialog
              key={d}
              open={asking}
              onOpenChange={(next) => {
                if (send.isPending) return
                setAsking(next)
                send.reset()
              }}
            >
              <DialogTrigger asChild>
                <Button size="sm" variant="outline">
                  {findingDecisions.undo.label}
                </Button>
              </DialogTrigger>
              <DialogContent className="p-5 sm:max-w-lg">
                <DialogHeader>
                  <DialogTitle className="pr-10 leading-tight font-semibold">
                    Undo {f.operation} for{" "}
                    <span className="font-mono">{visible(f.resource_id)}</span>?
                  </DialogTitle>
                  <DialogDescription>
                    makegood opens a transaction that runs the undo of{" "}
                    {f.operation} for this ID, usually deleting it at the
                    service. It is recorded and checked like any other work.
                  </DialogDescription>
                </DialogHeader>
                {send.error && (
                  <p role="alert" className="text-destructive">
                    {send.error.message}
                  </p>
                )}
                <div className="flex flex-wrap justify-end gap-2">
                  <DialogClose asChild>
                    <Button
                      type="button"
                      variant="ghost"
                      disabled={send.isPending}
                    >
                      Not now
                    </Button>
                  </DialogClose>
                  <Button
                    disabled={send.isPending}
                    onClick={() => send.mutate("undo")}
                  >
                    {send.isPending ? "Sending" : "Undo it"}
                  </Button>
                </div>
              </DialogContent>
            </Dialog>
          ) : (
            <Button
              key={d}
              size="sm"
              variant="outline"
              disabled={send.isPending}
              onClick={() => send.mutate(d)}
              title={
                d === "ignore"
                  ? "Keep it as it is, and do not report it again"
                  : "Note that the service no longer has it"
              }
            >
              {findingDecisions[d].label}
            </Button>
          )
        )}
      </div>
      {send.error && !asking && (
        <p role="alert" className="text-destructive">
          {send.error.message}
        </p>
      )}
    </div>
  )
}
