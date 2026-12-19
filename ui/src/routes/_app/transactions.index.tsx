import {
  keepPreviousData,
  useInfiniteQuery,
  useQuery,
} from "@tanstack/react-query"
import { Link, createFileRoute } from "@tanstack/react-router"
import { Loading, Problem, Stale } from "@/components/notice"
import { Button } from "@/components/ui/button"
import { Label } from "@/components/ui/label"
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { Course } from "@/components/wall"
import type { TxState } from "@/lib/api"
import { api } from "@/lib/api"
import { sessionQuery } from "@/lib/queries"
import { ago, clock, visible } from "@/lib/text"
import { txWords } from "@/lib/words"

type Search = { state?: TxState; client?: string }

export const Route = createFileRoute("/_app/transactions/")({
  validateSearch: (search: Record<string, unknown>): Search => ({
    ...(typeof search.state === "string" && search.state in txWords
      ? { state: search.state as TxState }
      : {}),
    ...(typeof search.client === "string" ? { client: search.client } : {}),
  }),
  head: () => ({ meta: [{ title: "All transactions · makegood" }] }),
  component: Transactions,
})

const pageSize = 50

function Transactions() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  const session = useQuery(sessionQuery)
  const list = useInfiniteQuery({
    queryKey: ["tx", "list", search],
    queryFn: ({ pageParam }) =>
      api.list({ ...search, before: pageParam, limit: pageSize }),
    initialPageParam: "",
    getNextPageParam: (page) =>
      page.length === pageSize ? page[page.length - 1].id : undefined,
    placeholderData: keepPreviousData,
    refetchInterval: 5000,
  })
  const rows = list.data?.pages.flat()
  const filtered = Boolean(search.state || search.client)
  const filter = (next: Search) =>
    void navigate({ search: { ...search, ...next }, replace: true })

  return (
    <>
      <h1 className="text-4xl font-extrabold">All transactions</h1>
      <div className="mt-8 mb-6 flex flex-wrap gap-4">
        <div className="grid gap-2">
          <Label htmlFor="state">State</Label>
          <NativeSelect
            id="state"
            value={search.state ?? ""}
            onChange={(e) =>
              filter({ state: (e.target.value || undefined) as TxState })
            }
          >
            <NativeSelectOption value="">Any state</NativeSelectOption>
            {Object.entries(txWords).map(([state, words]) => (
              <NativeSelectOption key={state} value={state}>
                {words}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </div>
        <div className="grid gap-2">
          <Label htmlFor="client">Client</Label>
          <NativeSelect
            id="client"
            value={search.client ?? ""}
            onChange={(e) => filter({ client: e.target.value || undefined })}
          >
            <NativeSelectOption value="">Any client</NativeSelectOption>
            {session.data?.clients.map((name) => (
              <NativeSelectOption key={name} value={name}>
                {name}
              </NativeSelectOption>
            ))}
          </NativeSelect>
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
        <div className="border border-dashed border-mortar p-8">
          <p className="font-semibold">
            {filtered
              ? "No transaction matches these filters"
              : "No agent has started a transaction yet"}
          </p>
          {filtered ? (
            <Button
              variant="outline"
              className="mt-4"
              onClick={() => void navigate({ search: {}, replace: true })}
            >
              Show all
            </Button>
          ) : (
            <p className="mt-1 text-muted-foreground">
              Connect one as in the{" "}
              <a
                className="underline"
                href="https://github.com/alpkeskin/makegood/blob/main/docs/quickstart.md"
              >
                quickstart
              </a>
              . It then appears here.
            </p>
          )}
        </div>
      ) : (
        <>
          <Table className="text-base">
            <TableHeader>
              <TableRow>
                <TableHead>Task</TableHead>
                <TableHead>State</TableHead>
                <TableHead>Steps</TableHead>
                <TableHead className="max-sm:hidden">Client</TableHead>
                <TableHead className="max-sm:hidden">Started</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map((tx) => (
                <TableRow key={tx.id}>
                  <TableCell className="max-w-72 min-w-32 whitespace-normal sm:min-w-44">
                    <Link
                      to="/transactions/$id"
                      params={{ id: tx.id }}
                      className="inline-flex min-h-11 items-center font-semibold wrap-break-word underline-offset-4 hover:underline"
                    >
                      <bdi>{visible(tx.key ?? tx.id)}</bdi>
                    </Link>
                  </TableCell>
                  <TableCell className="whitespace-normal">
                    {txWords[tx.state]}
                  </TableCell>
                  <TableCell>
                    <Course operations={tx.operations ?? []} />
                  </TableCell>
                  <TableCell className="max-sm:hidden">
                    {visible(tx.client)}
                  </TableCell>
                  <TableCell className="max-sm:hidden">
                    <time dateTime={tx.created_at} title={clock(tx.created_at)}>
                      {ago(tx.created_at)}
                    </time>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
          {list.hasNextPage && (
            <Button
              variant="outline"
              className="mt-6"
              disabled={list.isFetchingNextPage}
              onClick={() => void list.fetchNextPage()}
            >
              {list.isFetchingNextPage ? "Loading" : "Show older ones"}
            </Button>
          )}
        </>
      )}
    </>
  )
}
