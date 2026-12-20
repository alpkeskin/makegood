import { keepPreviousData, useMutation, useQuery } from "@tanstack/react-query"
import { Link, createFileRoute } from "@tanstack/react-router"
import {
  ArrowDown,
  ArrowUp,
  ChevronLeft,
  ChevronRight,
  Columns3,
  Download,
} from "lucide-react"
import type { ReactNode } from "react"
import { useState } from "react"
import {
  ClientFilter,
  DateFilter,
  SearchBox,
  StateFilter,
} from "@/components/filters"
import { Empty, Loading, Problem, Stale } from "@/components/notice"
import { Page, moveBetweenRows } from "@/components/page"
import { TxStateLabel } from "@/components/state"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import { Course } from "@/components/wall"
import type { Filter, Transaction, TxState } from "@/lib/api"
import { api } from "@/lib/api"
import type { Dates, Range } from "@/lib/dates"
import { bounds, isDay, ranges } from "@/lib/dates"
import { exportCsv } from "@/lib/export"
import { sessionQuery } from "@/lib/queries"
import { ago, brief, clock, duration, visible, when } from "@/lib/text"
import { cn } from "@/lib/utils"
import { txStates, views } from "@/lib/words"

/** All of it is in the address, so a view can be kept and sent to others. */
type Search = Dates & {
  state?: string
  client?: string
  q?: string
  sort?: string
  page?: number
}

const inOrder = (states: string[]) =>
  txStates.filter((s) => states.includes(s)).join(",") || undefined

const sorts = ["created", "task", "client", "duration"]

export const Route = createFileRoute("/_app/transactions/")({
  validateSearch: (search: Record<string, unknown>): Search => {
    const text = (v: unknown) =>
      typeof v === "string" || typeof v === "number" ? String(v) : undefined
    const range = text(search.range)
    const page = Number(search.page)
    const found: Search = {
      state: inOrder((text(search.state) ?? "").split(",")),
      client: text(search.client) || undefined,
      q: text(search.q) || undefined,
      range: range && range in ranges ? (range as Range) : undefined,
      from: isDay(search.from) ? search.from : undefined,
      to: isDay(search.to) ? search.to : undefined,
      sort: sorts.includes((text(search.sort) ?? "").replace(/^-/, ""))
        ? text(search.sort)
        : undefined,
      page: Number.isSafeInteger(page) && page > 1 ? page : undefined,
    }
    return Object.fromEntries(
      Object.entries(found as Record<string, unknown>).filter(
        ([, v]) => v !== undefined
      )
    )
  },
  head: () => ({ meta: [{ title: "Transactions · makegood" }] }),
  component: Transactions,
})

type Column = {
  name: string
  cell: (tx: Transaction) => ReactNode
  sort?: string
  /** Hidden until someone asks for it. */
  extra?: boolean
  className?: string
}

const columns: Record<string, Column> = {
  task: {
    name: "Task",
    sort: "task",
    className: "max-w-72 min-w-36",
    cell: (tx) => (
      <Link
        to="/transactions/$id"
        params={{ id: tx.id }}
        className="block truncate font-medium underline-offset-4 hover:underline pointer-coarse:py-3"
        title={visible(tx.key ?? tx.id)}
      >
        <bdi>{visible(tx.key ?? tx.id)}</bdi>
      </Link>
    ),
  },
  state: {
    name: "State",
    cell: (tx) => <TxStateLabel state={tx.state} />,
  },
  steps: {
    name: "Steps",
    cell: (tx) => <Course operations={tx.operations ?? []} />,
  },
  operations: {
    name: "Operations",
    className: "max-w-64 truncate font-mono text-xs text-muted-foreground",
    cell: (tx) => {
      const names = new Set(tx.operations?.map((op) => op.operation))
      return <span title={[...names].join(", ")}>{[...names].join(", ")}</span>
    },
  },
  client: {
    name: "Client",
    sort: "client",
    className: "max-w-40 truncate",
    cell: (tx) => visible(tx.client),
  },
  created: {
    name: "Started",
    sort: "created",
    className: "tabular-nums",
    cell: (tx) => (
      <time
        dateTime={tx.created_at}
        title={`${clock(tx.created_at)}, ${ago(tx.created_at)}`}
      >
        {when(tx.created_at)}
      </time>
    ),
  },
  duration: {
    name: "Duration",
    sort: "duration",
    className: "text-right tabular-nums",
    cell: (tx) => tx.completed_at && duration(tx.duration_ms ?? 0),
  },
  reason: {
    name: "Reason",
    extra: true,
    className: "max-w-72 truncate",
    cell: (tx) =>
      tx.reason && <span title={visible(tx.reason)}>{visible(tx.reason)}</span>,
  },
  metadata: {
    name: "Metadata",
    extra: true,
    className: "max-w-64 truncate",
    cell: (tx) => <span title={brief(tx.metadata)}>{brief(tx.metadata)}</span>,
  },
  id: {
    name: "ID",
    extra: true,
    className: "font-mono text-xs text-muted-foreground",
    cell: (tx) => tx.id,
  },
}

/** A choice that this browser keeps. */
function useKept<T>(name: string, first: T, valid: (v: unknown) => v is T) {
  const [value, setValue] = useState<T>(() => {
    try {
      const kept: unknown = JSON.parse(localStorage.getItem(name) ?? "null")
      return valid(kept) ? kept : first
    } catch {
      return first
    }
  })
  const keep = (next: T) => {
    setValue(next)
    try {
      localStorage.setItem(name, JSON.stringify(next))
    } catch {
      // Private windows may refuse; the choice then lasts for this page.
    }
  }
  return [value, keep] as const
}

const sizes = [25, 50, 100]
const isSize = (v: unknown): v is number => sizes.includes(v as number)
const isColumns = (v: unknown): v is string[] =>
  Array.isArray(v) && v.every((c) => typeof c === "string" && c in columns)

function Transactions() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  const session = useQuery(sessionQuery)
  const [size, setSize] = useKept("page-size", 50, isSize)
  const [shown, setShown] = useKept(
    "columns",
    Object.keys(columns).filter((c) => !columns[c].extra),
    isColumns
  )
  const { page = 1, sort = "-created", state, client, q } = search
  const states = (state?.split(",") ?? []) as TxState[]
  // "The last 7 days" moves on, so it is worked out for every request.
  const filter = (): Filter => ({ state, client, q, ...bounds(search) })
  const list = useQuery({
    queryKey: ["tx", "list", search, size],
    queryFn: () =>
      api.list({
        ...filter(),
        sort,
        limit: size,
        offset: (page - 1) * size,
        counts: true,
      }),
    placeholderData: keepPreviousData,
    refetchInterval: 5000,
  })

  const go = (next: Search) =>
    void navigate({ search: { ...search, page: undefined, ...next } })
  const filtered = Boolean(
    state || client || q || search.range || search.from || search.to
  )
  const counts = list.data?.counts ?? {}
  const count = (of: TxState[]) =>
    (of.length ? of : txStates).reduce((n, s) => n + (counts[s] ?? 0), 0)
  const total = count(states)
  const rows = list.data?.transactions
  const visibleColumns = Object.entries(columns).filter(([key]) =>
    shown.includes(key)
  )

  return (
    <Page title="Transactions" actions={<ExportButton filter={filter} />}>
      <div className="grid shrink-0 gap-2 border-b px-4 py-2 lg:px-6">
        <nav aria-label="Views" className="-mx-3 flex overflow-x-auto p-1">
          {views.map((view) => {
            const on = inOrder(view.states) === state
            return (
              <Link
                key={view.name}
                to="/transactions"
                search={{
                  ...search,
                  page: undefined,
                  state: inOrder(view.states),
                }}
                aria-current={on ? "true" : undefined}
                activeOptions={{ exact: true }}
                className="flex h-7 shrink-0 items-center gap-1.5 rounded-md px-2 text-muted-foreground hover:text-foreground aria-[current]:bg-accent aria-[current]:font-medium aria-[current]:text-foreground pointer-coarse:h-11"
              >
                {view.name}
                {list.data && (
                  <span className="text-xs font-normal text-muted-foreground tabular-nums">
                    {count(view.states).toLocaleString("en")}
                  </span>
                )}
              </Link>
            )
          })}
        </nav>
        <div className="flex flex-wrap items-center gap-2">
          <SearchBox
            label="Search task, operation, ID, metadata"
            className="sm:w-80"
            value={q ?? ""}
            onChange={(next) => go({ q: next || undefined })}
          />
          <StateFilter
            value={states}
            onChange={(next) => go({ state: inOrder(next) })}
          />
          <ClientFilter
            clients={session.data?.clients ?? []}
            value={client}
            onChange={(next) => go({ client: next })}
          />
          <DateFilter
            value={search}
            onChange={(next) =>
              go({ range: undefined, from: undefined, to: undefined, ...next })
            }
          />
          {filtered && (
            <Button
              variant="ghost"
              onClick={() => void navigate({ search: { sort: search.sort } })}
            >
              Clear filters
            </Button>
          )}
          <DropdownMenu modal={false}>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" className="ml-auto">
                <Columns3 aria-hidden="true" />
                <span className="max-sm:sr-only">Columns</span>
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-44">
              {Object.entries(columns).map(([key, { name }]) => (
                <DropdownMenuCheckboxItem
                  key={key}
                  checked={shown.includes(key)}
                  disabled={key === "task"} // it leads to the transaction
                  onSelect={(e) => e.preventDefault()}
                  onCheckedChange={(on) =>
                    setShown(
                      on ? [...shown, key] : shown.filter((c) => c !== key)
                    )
                  }
                >
                  {name}
                </DropdownMenuCheckboxItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </div>
      {list.error && rows && <Stale />}
      {!rows ? (
        list.error ? (
          <Problem error={list.error} retry={() => void list.refetch()} />
        ) : (
          <Loading>Loading transactions</Loading>
        )
      ) : rows.length === 0 ? (
        page > 1 && total > 0 ? (
          <Empty title="This page is empty">
            There are fewer transactions now.
            <br />
            <Button variant="outline" className="mt-4" onClick={() => go({})}>
              Go to the first page
            </Button>
          </Empty>
        ) : filtered ? (
          <Empty title="No transaction matches these filters">
            <Button
              variant="outline"
              className="mt-4"
              onClick={() => void navigate({ search: {} })}
            >
              Clear filters
            </Button>
          </Empty>
        ) : (
          <Empty title="No agent has started a transaction yet">
            Connect one as in the{" "}
            <a
              className="underline"
              href="https://github.com/alpkeskin/makegood/blob/main/docs/quickstart.md"
            >
              quickstart
            </a>
            . It then appears here.
          </Empty>
        )
      ) : (
        <div
          className="min-h-0 flex-1 overflow-auto"
          aria-busy={list.isPlaceholderData}
          onKeyDown={moveBetweenRows}
        >
          <table className="w-full" aria-label="Transactions">
            <thead className="sticky top-0 z-10 bg-background shadow-[inset_0_-1px_var(--border)]">
              <tr>
                {visibleColumns.map(([key, column]) => (
                  <SortableHead
                    key={key}
                    column={column}
                    sort={sort}
                    onSort={(next) =>
                      go({ sort: next === "-created" ? undefined : next })
                    }
                  />
                ))}
              </tr>
            </thead>
            <tbody
              className={cn(list.isPlaceholderData && "text-muted-foreground")}
            >
              {rows.map((tx) => (
                <TableRow
                  key={tx.id}
                  data-row
                  className="h-9 cursor-pointer focus-within:bg-muted/50"
                  // For the mouse. The link in the row serves everyone else.
                  onClick={(e) => {
                    if (
                      (e.target as Element).closest("a") ||
                      getSelection()?.toString()
                    )
                      return
                    void navigate({
                      to: "/transactions/$id",
                      params: { id: tx.id },
                    })
                  }}
                >
                  {visibleColumns.map(([key, { cell, className }]) => (
                    <TableCell
                      key={key}
                      className={cn(
                        "px-3 py-1 first:pl-4 last:pr-4 lg:first:pl-6 lg:last:pr-6",
                        className
                      )}
                    >
                      {cell(tx)}
                    </TableCell>
                  ))}
                </TableRow>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {rows && total > 0 && (
        <footer className="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-1 border-t px-4 py-1.5 text-muted-foreground lg:px-6">
          <p role="status" className="tabular-nums">
            {rows.length > 0 &&
              `${((page - 1) * size + 1).toLocaleString("en")} to ${((page - 1) * size + rows.length).toLocaleString("en")} of `}
            {total.toLocaleString("en")}
          </p>
          <div className="ml-auto flex items-center gap-2">
            <label htmlFor="size" className="max-sm:sr-only">
              Rows per page
            </label>
            <NativeSelect
              id="size"
              size="sm"
              value={size}
              onChange={(e) => {
                setSize(Number(e.target.value))
                go({})
              }}
            >
              {sizes.map((n) => (
                <NativeSelectOption key={n}>{n}</NativeSelectOption>
              ))}
            </NativeSelect>
            <Button
              variant="outline"
              size="icon-sm"
              aria-label="Previous page"
              disabled={page === 1}
              onClick={() => go({ page: page > 2 ? page - 1 : undefined })}
            >
              <ChevronLeft aria-hidden="true" />
            </Button>
            <Button
              variant="outline"
              size="icon-sm"
              aria-label="Next page"
              disabled={page * size >= total}
              onClick={() => go({ page: page + 1 })}
            >
              <ChevronRight aria-hidden="true" />
            </Button>
          </div>
        </footer>
      )}
    </Page>
  )
}

function SortableHead({
  column: { name, sort: by, className },
  sort,
  onSort,
}: {
  column: Column
  sort: string
  onSort: (sort: string) => void
}) {
  const right = className?.includes("text-right")
  const head = cn(
    "h-9 px-3 font-normal text-muted-foreground first:pl-4 last:pr-4 lg:first:pl-6 lg:last:pr-6",
    right && "text-right"
  )
  if (!by) return <TableHead className={head}>{name}</TableHead>
  const up = sort === by
  const down = sort === `-${by}`
  const Arrow = up ? ArrowUp : ArrowDown
  return (
    <TableHead
      className={head}
      aria-sort={up ? "ascending" : down ? "descending" : undefined}
    >
      <button
        type="button"
        className={cn(
          "group inline-flex h-7 items-center gap-1 rounded-sm hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring pointer-coarse:h-11",
          (up || down) && "font-medium text-foreground",
          right && "flex-row-reverse"
        )}
        onClick={() => onSort(up ? `-${by}` : down ? by : defaultOrder(by))}
      >
        {name}
        <Arrow
          aria-hidden="true"
          className={cn("size-3.5", !up && !down && "invisible")}
        />
      </button>
    </TableHead>
  )
}

/** Names start at A; times and durations at the newest and the longest. */
const defaultOrder = (by: string) =>
  by === "task" || by === "client" ? by : `-${by}`

function ExportButton({ filter }: { filter: () => Filter }) {
  const [rows, setRows] = useState(0)
  const save = useMutation({
    mutationFn: () => exportCsv(filter(), setRows),
    onMutate: () => setRows(0),
  })
  return (
    <>
      {save.error && (
        <p role="alert" className="text-destructive">
          Nothing was exported. {save.error.message}
        </p>
      )}
      <Button
        variant="outline"
        disabled={save.isPending}
        onClick={() => save.mutate()}
        title="Everything that matches the filters, on all pages"
      >
        <Download aria-hidden="true" />
        {save.isPending
          ? `Exporting${rows ? ` ${rows.toLocaleString("en")}` : ""}`
          : "Export CSV"}
      </Button>
    </>
  )
}
