import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { createFileRoute } from "@tanstack/react-router"
import { CircleAlert } from "lucide-react"
import { useRef, useState } from "react"
import { DialogHead } from "@/components/choices"
import { Empty, Loading, Problem, Stale } from "@/components/notice"
import { Page } from "@/components/page"
import { edges } from "@/components/pager"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent } from "@/components/ui/dialog"
import { Label } from "@/components/ui/label"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import { Textarea } from "@/components/ui/textarea"
import type { Client } from "@/lib/api"
import { api, everyone } from "@/lib/api"
import { clientsQuery, sessionQuery } from "@/lib/queries"
import { ago, clock, visible } from "@/lib/text"
import { cn } from "@/lib/utils"
import { callsLeft, limitsUsed } from "@/lib/words"

export const Route = createFileRoute("/_app/agents")({
  head: () => ({ meta: [{ title: "Agents · makegood" }] }),
  component: Agents,
})

/** Without a client it is about all of them. */
type Task = { start: boolean; client?: Client }

function Agents() {
  const session = useQuery(sessionQuery)
  const manages =
    session.data?.role === "admin" || session.data?.role === "operator"
  const { data, error, refetch } = useQuery(clientsQuery)
  const [task, setTask] = useState<Task>()
  const allStopped = data?.everyone !== undefined
  // A viewer starts no work, so there is nothing to stop.
  const clients = data?.clients.filter((c) => c.role !== "viewer") ?? []

  return (
    <Page
      title="Agents"
      about="What each one may run, and what it used today (UTC)"
      actions={
        manages &&
        data && (
          <Button
            variant="outline"
            onClick={() => setTask({ start: allStopped })}
          >
            {allStopped ? "Start all agents" : "Stop all agents"}
          </Button>
        )
      }
    >
      {error && data && <Stale />}
      {!data ? (
        error ? (
          <Problem error={error} retry={() => void refetch()} />
        ) : (
          <Loading>Loading the agents</Loading>
        )
      ) : clients.length === 0 ? (
        <Empty title="No agents are configured">
          Add a client with the role agent to the configuration and restart
          makegood.
        </Empty>
      ) : (
        <div
          className="min-h-0 flex-1 overflow-auto"
          tabIndex={0}
          role="region"
          aria-label="Agents"
        >
          <table className="w-full" aria-label="Agents">
            <thead className="sticky top-0 z-10 bg-background shadow-[inset_0_-1px_var(--border)]">
              <tr>
                {["Name", "Operations", "Used today", "State"].map((name) => (
                  <TableHead
                    key={name}
                    className={cn(
                      "h-9 font-normal text-muted-foreground",
                      edges,
                      // On a small screen these are in the row's first cell.
                      name !== "Name" && "max-lg:hidden"
                    )}
                  >
                    {name}
                  </TableHead>
                ))}
                {manages && (
                  <TableHead className={cn("h-9", edges)}>
                    <span className="sr-only">Actions</span>
                  </TableHead>
                )}
              </tr>
            </thead>
            <tbody>
              {clients.map((c) => (
                <TableRow
                  key={c.name}
                  className="[&>td]:px-3 [&>td]:py-3 [&>td]:align-top [&>td]:wrap-anywhere [&>td]:whitespace-normal [&>td]:first:pl-4 [&>td]:last:pr-4 lg:[&>td]:first:pl-6 lg:[&>td]:last:pr-6"
                >
                  <TableCell className="min-w-40">
                    <p className="font-medium">{visible(c.name)}</p>
                    {c.role !== "agent" && (
                      <p className="text-muted-foreground">
                        {c.role ? "Operator" : "No longer configured"}
                      </p>
                    )}
                    <div className="mt-2 grid gap-2 lg:hidden">
                      <State of={c} allStopped={allStopped} />
                      <Operations of={c} />
                      <Limits of={c} />
                    </div>
                  </TableCell>
                  <TableCell className="min-w-32 max-lg:hidden">
                    <Operations of={c} />
                  </TableCell>
                  <TableCell className="min-w-56 max-lg:hidden">
                    <Limits of={c} />
                  </TableCell>
                  <TableCell className="min-w-40 max-lg:hidden">
                    <State of={c} allStopped={allStopped} />
                  </TableCell>
                  {manages && (
                    <TableCell className="text-right">
                      <Button
                        size="sm"
                        variant="outline"
                        aria-label={`${c.stopped ? "Start" : "Stop"} ${visible(c.name)}`}
                        onClick={() =>
                          setTask({ start: c.stopped !== undefined, client: c })
                        }
                      >
                        {c.stopped ? "Start" : "Stop"}
                      </Button>
                    </TableCell>
                  )}
                </TableRow>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {task && (
        <Act
          {...task}
          allStopped={allStopped}
          close={() => setTask(undefined)}
        />
      )}
    </Page>
  )
}

function Operations({ of: { role, operations } }: { of: Client }) {
  if (!role) return null
  return operations ? (
    <p className="font-mono text-xs leading-5">{operations.join(", ")}</p>
  ) : (
    <p>Every operation</p>
  )
}

function Limits({ of: { role, limits } }: { of: Client }) {
  if (!role) return null
  if (!limits) return <p className="text-muted-foreground">No daily limit</p>
  return (
    <ul className="grid gap-2">
      {limits.map((l, i) => (
        <li key={i}>
          <p className="font-mono text-xs leading-5 text-muted-foreground">
            {l.operations.join(", ")}
          </p>
          {limitsUsed(l).map(({ text, full }) => (
            <p
              key={text}
              className="flex flex-wrap items-center gap-x-2 tabular-nums"
            >
              {text}
              {full && (
                <span className="inline-flex items-center gap-1 rounded-sm bg-repair/20 px-1.5 py-0.5 text-xs font-medium whitespace-nowrap">
                  <CircleAlert aria-hidden="true" className="size-3.5" />
                  Limit reached
                </span>
              )}
            </p>
          ))}
        </li>
      ))}
    </ul>
  )
}

/** Both stops can be in force, and lifting one leaves the other. */
function State({
  of: { stopped },
  allStopped,
}: {
  of: Client
  allStopped: boolean
}) {
  const held = stopped !== undefined || allStopped
  return (
    <div className="grid justify-items-start gap-1">
      <span
        className={cn(
          "rounded-sm px-2 py-1 text-xs font-medium whitespace-nowrap",
          held ? "bg-repair/20" : "bg-success/10 text-success"
        )}
      >
        {held ? "Stopped" : "Active"}
      </span>
      {stopped && (
        <p>
          Stopped on its own by {visible(stopped.by)},{" "}
          <time dateTime={stopped.at} title={clock(stopped.at)}>
            {ago(stopped.at)}
          </time>
          {stopped.reason && `: ${visible(stopped.reason)}`}
        </p>
      )}
      {allStopped && (
        <p>{stopped ? "Also stopped" : "Stopped"} with all agents</p>
      )}
    </div>
  )
}

function about({ start, client }: Task, allStopped: boolean) {
  if (start && !client)
    return "Work that was waiting goes on at once. An agent that was also stopped on its own stays stopped."
  if (start)
    return allStopped
      ? "All agents are stopped too, so it starts no work until that stop is lifted as well."
      : "Work that was waiting goes on at once."
  return `${
    client
      ? "It starts no new work until someone starts it again."
      : "No client starts new work until someone lifts this stop. That includes operators."
  } Calls in progress cannot be taken back. Undoing goes on.`
}

/** Asks before it stops or starts, then says what a stop could not hold back. */
function Act({
  start,
  client,
  allStopped,
  close,
}: Task & { allStopped: boolean; close: () => void }) {
  const queries = useQueryClient()
  const [opener] = useState(() => document.activeElement as HTMLElement | null)
  // A client that is not configured leaves the list with its stop.
  const leaves = useRef(false)
  const verb = start ? "Start" : "Stop"
  const name = client ? visible(client.name) : "all agents"
  const target = client?.name ?? everyone
  const act = useMutation({
    mutationFn: async (reason: string) => {
      if (!start) return api.stopClient(target, reason)
      await api.startClient(target)
    },
    onSuccess: (stopped) => {
      if (stopped) return
      leaves.current = client !== undefined && !client.role
      close()
    },
    // Also after an error: a stop that could not be saved holds all the same.
    onSettled: () => {
      void queries.invalidateQueries({ queryKey: ["clients"] })
      void queries.invalidateQueries({ queryKey: ["tx"] })
    },
  })
  return (
    <Dialog open onOpenChange={() => !act.isPending && close()}>
      <DialogContent
        className="max-h-[90dvh] overflow-y-auto p-5 wrap-anywhere sm:max-w-lg"
        onCloseAutoFocus={(e) => {
          e.preventDefault()
          const back =
            opener?.isConnected && !leaves.current
              ? opener
              : document.getElementById("content")
          back?.focus()
        }}
      >
        {act.data ? (
          <div className="grid gap-4">
            <div role="status">
              <DialogHead
                title={client ? `${name} is stopped` : "All agents are stopped"}
                about={callsLeft(act.data.in_progress)}
              />
            </div>
            <Button className="justify-self-end" autoFocus onClick={close}>
              Done
            </Button>
          </div>
        ) : (
          <form
            className="grid min-w-0 gap-4"
            onSubmit={(e) => {
              e.preventDefault()
              const reason = new FormData(e.currentTarget).get("reason")
              act.mutate(String(reason ?? "").trim())
            }}
          >
            <DialogHead
              title={`${verb} ${name}`}
              about={about({ start, client }, allStopped)}
            />
            {!start && (
              <div className="grid gap-2">
                <Label htmlFor="reason">
                  Reason (optional, everyone who signs in can read it)
                </Label>
                <Textarea id="reason" name="reason" />
              </div>
            )}
            {act.error && (
              <p role="alert" className="text-destructive">
                {act.error.message}
              </p>
            )}
            <div className="flex flex-wrap justify-end gap-2">
              <Button
                type="button"
                variant="ghost"
                disabled={act.isPending}
                onClick={close}
              >
                {act.error ? "Close" : "Cancel"}
              </Button>
              <Button type="submit" disabled={act.isPending}>
                {act.isPending ? "Sending" : verb}
              </Button>
            </div>
          </form>
        )}
      </DialogContent>
    </Dialog>
  )
}
