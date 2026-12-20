import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { createFileRoute } from "@tanstack/react-router"
import { Ellipsis, MessageSquare, Plus, Webhook } from "lucide-react"
import { useRef, useState } from "react"
import { DialogHead, OperationChoice } from "@/components/choices"
import { Empty, Loading, Problem, Stale } from "@/components/notice"
import { Page } from "@/components/page"
import { Field, FormError } from "@/components/outside"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent } from "@/components/ui/dialog"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Label } from "@/components/ui/label"
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select"
import type { Channel } from "@/lib/api"
import { ApiError, api } from "@/lib/api"
import { ago, clock } from "@/lib/text"
import { cn } from "@/lib/utils"

export const Route = createFileRoute("/_app/notifications")({
  head: () => ({ meta: [{ title: "Notifications · makegood" }] }),
  component: Notifications,
})

type Task = { task: "add" | "edit" | "remove"; channel?: Channel }

function Notifications() {
  const { data, error, refetch } = useQuery({
    queryKey: ["channels"],
    queryFn: api.channels,
    refetchInterval: 5000,
  })
  const [open, setOpen] = useState<Task>()
  // Where the focus goes back to when the dialog closes.
  const opener = useRef<HTMLElement | null>(null)
  const start = (from: HTMLElement, next: Task) => {
    opener.current = from
    setOpen(next)
  }
  const close = () => setOpen(undefined)
  const done = () => {
    // The button that led here goes away with the channel, or with the empty page.
    if (open?.task === "remove" || data?.channels.length === 0)
      opener.current = document.getElementById("content")
    close()
  }
  if (error instanceof ApiError && error.status === 403)
    return (
      <Page title="Notifications">
        <Empty title="Only admins see the notifications" />
      </Page>
    )
  const add = (
    <Button onClick={(e) => start(e.currentTarget, { task: "add" })}>
      <Plus aria-hidden="true" />
      Add Slack channel
    </Button>
  )
  return (
    <Page
      title="Notifications"
      about="Where makegood writes when a question needs a person"
      actions={data && data.channels.length > 0 && add}
    >
      {error && data && <Stale />}
      {!data ? (
        error ? (
          <Problem error={error} retry={() => void refetch()} />
        ) : (
          <Loading>Loading the channels</Loading>
        )
      ) : data.channels.length === 0 ? (
        <Empty title="Nobody is told yet">
          makegood can write to Slack when an agent needs an approval or a
          decision, with a link to the question.
          <div className="mt-5">{add}</div>
        </Empty>
      ) : (
        <div className="min-h-0 flex-1 overflow-y-auto bg-sidebar px-4 py-5 lg:p-6">
          <ul className="grid max-w-3xl gap-3">
            {data.channels.map((c) => (
              <Row key={c.name} channel={c} start={start} />
            ))}
          </ul>
        </div>
      )}
      <Dialog open={open !== undefined} onOpenChange={(on) => !on && close()}>
        {open && data && (
          <DialogContent
            className="top-[10dvh] max-h-[80dvh] translate-y-0 overflow-y-auto p-5 sm:max-w-lg"
            onCloseAutoFocus={(e) => {
              e.preventDefault()
              opener.current?.focus()
            }}
          >
            {open.task === "remove" && open.channel ? (
              <Remove name={open.channel.name} close={close} done={done} />
            ) : (
              <Slack
                channel={open.channel}
                catalog={data.operations}
                close={close}
                done={done}
              />
            )}
          </DialogContent>
        )}
      </Dialog>
    </Page>
  )
}

const reminders: Record<string, string> = {
  "": "Never",
  "30m": "Every 30 minutes",
  "1h": "Every hour",
  "4h": "Every 4 hours",
  "24h": "Every day",
}

/** Adds a channel, or changes one. */
function Slack({
  channel,
  catalog,
  close,
  done,
}: {
  channel?: Channel
  catalog: string[]
  close: () => void
  done: () => void
}) {
  const client = useQueryClient()
  const [limited, setLimited] = useState(Boolean(channel?.operations))
  const [chosen, setChosen] = useState(channel?.operations ?? [])
  const remind = channel?.remind_after ?? ""
  const empty = limited && chosen.length === 0
  const save = useMutation({
    mutationFn: (form: FormData) => {
      const text = (name: string) => String(form.get(name) ?? "").trim()
      const change = {
        url: text("url") || undefined,
        link: text("link"),
        operations: limited ? chosen : [],
        remind_after: text("remind"),
      }
      return channel
        ? api.changeSlack(channel.name, change)
        : api.addSlack({ name: text("name"), ...change })
    },
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ["channels"] })
      done()
    },
  })
  return (
    <form
      className="grid min-w-0 gap-5"
      onSubmit={(e) => {
        e.preventDefault()
        save.mutate(new FormData(e.currentTarget))
      }}
    >
      <DialogHead
        title={channel ? `Change ${channel.name}` : "Add Slack channel"}
        about="Messages name the task and the operation. They never contain inputs."
      />
      {!channel && (
        <Field
          id="name"
          label="Name"
          hint="How it is called here, such as #approvals."
          maxLength={64}
          autoComplete="off"
        />
      )}
      <div className="grid gap-2">
        <Field
          id="url"
          label="Webhook address"
          type="url"
          required={!channel}
          placeholder={
            channel
              ? `Unchanged, ends in ${channel.address_end}`
              : "https://hooks.slack.com/services/..."
          }
          autoComplete="off"
          spellCheck={false}
        />
        <p className="text-sm text-muted-foreground">
          Slack gives you one for each of its channels.{" "}
          <a
            href="https://api.slack.com/messaging/webhooks"
            target="_blank"
            rel="noreferrer"
            className="text-foreground underline underline-offset-4"
          >
            How to create it
          </a>
        </p>
      </div>
      <OperationChoice
        legend="Questions about"
        catalog={catalog}
        value={limited ? chosen : undefined}
        onChange={(next) => {
          setLimited(next !== undefined)
          if (next) setChosen(next)
        }}
        kept={chosen}
      />
      <div className="grid gap-2">
        <Label htmlFor="remind">Remind while nobody answers</Label>
        <NativeSelect id="remind" name="remind" defaultValue={remind}>
          {Object.entries({ [remind]: `Every ${remind}`, ...reminders }).map(
            ([value, name]) => (
              <NativeSelectOption key={value} value={value}>
                {name}
              </NativeSelectOption>
            )
          )}
        </NativeSelect>
      </div>
      <Field
        id="link"
        label="Address of makegood"
        hint="Links in the messages start with it, so it has to work for everyone who reads them."
        type="url"
        defaultValue={channel?.link ?? location.origin}
        autoComplete="off"
        spellCheck={false}
      />
      {save.error && <FormError>{save.error.message}</FormError>}
      <div className="flex flex-wrap items-center justify-end gap-2">
        {empty && (
          <p className="mr-auto text-muted-foreground">
            Choose at least one operation.
          </p>
        )}
        <Button type="button" variant="ghost" onClick={close}>
          Cancel
        </Button>
        <Button type="submit" disabled={save.isPending || empty}>
          {save.isPending ? "Saving" : channel ? "Save" : "Add channel"}
        </Button>
      </div>
    </form>
  )
}

function Remove({
  name,
  close,
  done,
}: {
  name: string
  close: () => void
  done: () => void
}) {
  const client = useQueryClient()
  const remove = useMutation({
    mutationFn: () => api.removeSlack(name),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ["channels"] })
      done()
    },
  })
  return (
    <div className="grid gap-4">
      <DialogHead
        title={`Remove ${name}`}
        about="makegood stops writing to it and forgets its address. The webhook stays in Slack until you delete it there."
      />
      {remove.error && <FormError>{remove.error.message}</FormError>}
      <div className="flex justify-end gap-2">
        <Button variant="ghost" onClick={close}>
          Cancel
        </Button>
        <Button disabled={remove.isPending} onClick={() => remove.mutate()}>
          {remove.isPending ? "Removing" : "Remove"}
        </Button>
      </div>
    </div>
  )
}

const types = {
  slack: ["Slack", MessageSquare],
  webhook: ["Webhook", Webhook],
} as const

function Row({
  channel: c,
  start,
}: {
  channel: Channel
  start: (from: HTMLElement, next: Task) => void
}) {
  const menu = useRef<HTMLButtonElement>(null)
  const test = useMutation({ mutationFn: () => api.testChannel(c.name) })
  const [type, Icon] = types[c.type]
  const facts = [
    c.operations ? `Only ${c.operations.join(", ")}` : "All operations",
    c.remind_after
      ? (reminders[c.remind_after] ?? `Every ${c.remind_after}`).replace(
          "Every",
          "reminds every"
        )
      : "no reminders",
    c.address_end && `address ends in ${c.address_end}`,
    c.type === "webhook" && "set in makegood.yaml",
  ]
  return (
    <li className="flex flex-wrap items-start gap-x-4 gap-y-3 rounded-lg border bg-background p-5 shadow-xs">
      <span className="grid size-9 shrink-0 place-items-center rounded-md border bg-muted">
        <Icon aria-hidden="true" className="size-4" />
      </span>
      <div className="min-w-0 flex-1 basis-56">
        <h2 className="flex flex-wrap items-center gap-x-2 gap-y-1 font-semibold">
          {c.name}
          <span className="font-normal text-muted-foreground">{type}</span>
          {(c.failures > 0 || c.delivered_at) && (
            <span
              className={cn(
                "rounded-sm px-2 py-0.5 text-xs font-medium",
                c.failures > 0
                  ? "bg-destructive/10 text-destructive"
                  : "bg-success/10 text-success"
              )}
            >
              {c.failures > 0 ? "Failing" : "Working"}
            </span>
          )}
        </h2>
        <p className="mt-0.5 wrap-anywhere text-muted-foreground">
          {facts.filter(Boolean).join(", ")}
        </p>
        <p className="mt-2">
          {c.delivered_at ? (
            <>
              Last message arrived{" "}
              <time dateTime={c.delivered_at} title={clock(c.delivered_at)}>
                {ago(c.delivered_at)}
              </time>
            </>
          ) : (
            "No message was needed yet"
          )}
        </p>
        {c.failures > 0 && (
          <p role="alert" className="mt-1 wrap-anywhere text-destructive">
            Failed {c.failures === 1 ? "once" : `${c.failures} times`} since:{" "}
            {c.error}. makegood keeps trying.
          </p>
        )}
        <p role="status" className="wrap-anywhere">
          {test.isSuccess && "The test message was accepted."}
        </p>
        {test.error && (
          <p role="alert" className="wrap-anywhere text-destructive">
            {test.error.message}
          </p>
        )}
      </div>
      <Button
        variant="outline"
        disabled={test.isPending}
        onClick={() => test.mutate()}
      >
        {test.isPending ? "Sending" : "Send test"}
        <span className="sr-only"> to {c.name}</span>
      </Button>
      {c.type === "slack" && (
        <DropdownMenu modal={false}>
          <DropdownMenuTrigger asChild>
            <Button
              ref={menu}
              variant="ghost"
              size="icon"
              aria-label={`Actions for ${c.name}`}
            >
              <Ellipsis aria-hidden="true" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-36">
            {(["edit", "remove"] as const).map((task) => (
              <DropdownMenuItem
                key={task}
                onSelect={() =>
                  menu.current && start(menu.current, { task, channel: c })
                }
              >
                {task === "edit" ? "Change" : "Remove"}
              </DropdownMenuItem>
            ))}
          </DropdownMenuContent>
        </DropdownMenu>
      )}
    </li>
  )
}
