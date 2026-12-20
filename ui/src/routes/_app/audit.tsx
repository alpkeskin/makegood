import { keepPreviousData, useMutation, useQuery } from "@tanstack/react-query"
import { Link, createFileRoute } from "@tanstack/react-router"
import { Download, ListFilter } from "lucide-react"
import { Person } from "@/components/avatar"
import { DateFilter, NameFilter, SearchBox } from "@/components/filters"
import { Empty, Loading, Problem, Stale } from "@/components/notice"
import { Page } from "@/components/page"
import { Pager, edges, usePageSize } from "@/components/pager"
import { Button } from "@/components/ui/button"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import type { AuditFilter } from "@/lib/api"
import { api } from "@/lib/api"
import type { Dates, Range } from "@/lib/dates"
import { bounds, isDay, ranges } from "@/lib/dates"
import { exportAudit } from "@/lib/export"
import { sessionQuery } from "@/lib/queries"
import { clock, visible, when } from "@/lib/text"
import { cn } from "@/lib/utils"
import type { AuditKind } from "@/lib/words"
import { auditDetail, auditKinds, eventWords } from "@/lib/words"

type Search = Dates & {
  q?: string
  by?: string
  kind?: AuditKind
  page?: number
}

export const Route = createFileRoute("/_app/audit")({
  validateSearch: (search: Record<string, unknown>): Search => {
    const text = (v: unknown) =>
      typeof v === "string" || typeof v === "number" ? String(v) : ""
    const page = Number(search.page)
    return {
      q: text(search.q) || undefined,
      by: text(search.by) || undefined,
      kind: Object.hasOwn(auditKinds, text(search.kind))
        ? (search.kind as AuditKind)
        : undefined,
      range: Object.hasOwn(ranges, text(search.range))
        ? (search.range as Range)
        : undefined,
      from: isDay(search.from) ? search.from : undefined,
      to: isDay(search.to) ? search.to : undefined,
      page: Number.isSafeInteger(page) && page > 1 ? page : undefined,
    }
  },
  head: () => ({ meta: [{ title: "Audit log · makegood" }] }),
  component: Audit,
})

function Audit() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  const session = useQuery(sessionQuery)
  const [size, setSize] = usePageSize()
  const { page = 1, q, by, kind } = search
  const filter = (): AuditFilter => ({
    q,
    by,
    type: kind && auditKinds[kind].types.join(","),
    ...bounds(search),
  })
  const log = useQuery({
    queryKey: ["audit", search, size],
    queryFn: () =>
      api.audit({ ...filter(), limit: size, offset: (page - 1) * size }),
    placeholderData: keepPreviousData,
    refetchInterval: 15_000,
  })
  const save = useMutation({ mutationFn: () => exportAudit(filter()) })
  const go = (next: Search) =>
    void navigate({ search: { ...search, page: undefined, ...next } })
  const filtered = Boolean(
    q || by || kind || search.range || search.from || search.to
  )
  // Only admins see changes to the settings.
  const settings = ["accounts", "channels"]
  const kinds = (Object.keys(auditKinds) as AuditKind[]).filter(
    (k) => !settings.includes(k) || session.data?.role === "admin"
  )
  const clear = (
    <Button
      variant="outline"
      className="mt-4"
      onClick={() => void navigate({ search: {} })}
    >
      {filtered ? "Clear filters" : "Go to the first page"}
    </Button>
  )

  return (
    <Page
      title="Audit log"
      about="Who decided what, and when"
      actions={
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
            {save.isPending ? "Exporting" : "Export CSV"}
          </Button>
        </>
      }
    >
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b px-4 py-2.5 lg:px-6">
        <SearchBox
          label="Search task, operation, ID"
          className="sm:w-80"
          value={q ?? ""}
          onChange={(next) => go({ q: next || undefined })}
        />
        <NameFilter
          name="Person"
          any="Anyone"
          names={log.data?.people ?? []}
          value={by}
          onChange={(next) => go({ by: next })}
        />
        <NameFilter
          name="Decision"
          icon={<ListFilter />}
          any="Any decision"
          names={kinds.map((k) => auditKinds[k].name)}
          value={kind && auditKinds[kind].name}
          onChange={(next) =>
            go({ kind: kinds.find((k) => auditKinds[k].name === next) })
          }
        />
        <DateFilter
          name="Time"
          value={search}
          onChange={(next) =>
            go({ range: undefined, from: undefined, to: undefined, ...next })
          }
        />
        {filtered && (
          <Button variant="ghost" onClick={() => void navigate({ search: {} })}>
            Clear filters
          </Button>
        )}
      </div>
      {log.error && log.data && <Stale />}
      {!log.data ? (
        log.error ? (
          <Problem error={log.error} retry={() => void log.refetch()} />
        ) : (
          <Loading>Loading the audit log</Loading>
        )
      ) : log.data.entries.length === 0 ? (
        filtered || page > 1 ? (
          <Empty title="No decision matches">{clear}</Empty>
        ) : (
          <Empty title="Nobody has decided anything yet">
            Every approval, rejection and other decision of a person is recorded
            here.
          </Empty>
        )
      ) : (
        <div
          className="min-h-0 flex-1 overflow-auto"
          aria-busy={log.isPlaceholderData}
          tabIndex={0}
          role="region"
          aria-label="Decisions"
        >
          <table className="w-full" aria-label="Decisions">
            <thead className="sticky top-0 z-10 bg-background shadow-[inset_0_-1px_var(--border)]">
              <tr>
                {[
                  "Time",
                  "Person",
                  "Decision",
                  "Task",
                  "Operation",
                  "Details",
                ].map((name) => (
                  <TableHead
                    key={name}
                    className={cn(
                      "h-9 font-normal text-muted-foreground",
                      edges
                    )}
                  >
                    {name}
                  </TableHead>
                ))}
              </tr>
            </thead>
            <tbody
              className={cn(log.isPlaceholderData && "text-muted-foreground")}
            >
              {log.data.entries.map((e) => (
                <TableRow
                  key={e.id}
                  className="h-11 [&>td]:px-3 [&>td]:py-1 [&>td]:first:pl-4 [&>td]:last:pr-4 lg:[&>td]:first:pl-6 lg:[&>td]:last:pr-6"
                >
                  <TableCell className="text-muted-foreground tabular-nums">
                    <time dateTime={e.time} title={clock(e.time)}>
                      {when(e.time)}
                    </time>
                  </TableCell>
                  <TableCell className="font-medium">
                    <Person name={e.by} />
                  </TableCell>
                  <TableCell>{eventWords(e.type)}</TableCell>
                  <TableCell className="max-w-64 truncate">
                    {e.transaction_id && (
                      <Link
                        to="/transactions/$id"
                        params={{ id: e.transaction_id }}
                        className="underline decoration-border underline-offset-4 hover:decoration-foreground pointer-coarse:py-3"
                        title={visible(e.task || e.transaction_id)}
                      >
                        <bdi>{visible(e.task || e.transaction_id)}</bdi>
                      </Link>
                    )}
                  </TableCell>
                  <TableCell className="font-mono text-xs">
                    {e.operation}
                  </TableCell>
                  <TableCell className="max-w-80 truncate text-muted-foreground">
                    <span title={auditDetail(e)}>{auditDetail(e)}</span>
                  </TableCell>
                </TableRow>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {log.data && log.data.total > 0 && (
        <Pager
          page={page}
          size={size}
          shown={log.data.entries.length}
          total={log.data.total}
          onPage={(next) => go({ page: next > 1 ? next : undefined })}
          onSize={(next) => {
            setSize(next)
            go({})
          }}
        />
      )}
    </Page>
  )
}
