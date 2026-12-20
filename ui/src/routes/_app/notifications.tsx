import { useMutation, useQuery } from "@tanstack/react-query"
import { createFileRoute } from "@tanstack/react-router"
import { Mail, MessageSquare, Webhook } from "lucide-react"
import { Empty, Loading, Problem, Stale } from "@/components/notice"
import { Page } from "@/components/page"
import { Button } from "@/components/ui/button"
import type { Channel } from "@/lib/api"
import { ApiError, api } from "@/lib/api"
import { ago, clock } from "@/lib/text"
import { cn } from "@/lib/utils"

export const Route = createFileRoute("/_app/notifications")({
  head: () => ({ meta: [{ title: "Notifications · makegood" }] }),
  component: Notifications,
})

const example = `public_url: https://makegood.example.com
notify:
  - name: approvals
    type: slack
    url: env:SLACK_WEBHOOK_URL
    remind_after: 4h`

function Notifications() {
  const { data, error, refetch } = useQuery({
    queryKey: ["channels"],
    queryFn: api.channels,
    refetchInterval: 5000,
  })
  return (
    <Page
      title="Notifications"
      about="Where makegood writes when a question needs a person"
    >
      {error && data && <Stale />}
      {!data ? (
        error instanceof ApiError && error.status === 403 ? (
          <Empty title="Only admins see the notifications" />
        ) : error ? (
          <Problem error={error} retry={() => void refetch()} />
        ) : (
          <Loading>Loading the channels</Loading>
        )
      ) : (
        <div className="min-h-0 flex-1 overflow-y-auto bg-sidebar px-4 py-5 lg:p-6">
          <div className="max-w-3xl">
            <p className="max-w-prose text-muted-foreground">
              Every message links to the question. Channels are set in{" "}
              <code className="font-mono text-xs">makegood.yaml</code>.
            </p>
            {data.channels.length > 0 ? (
              <ul className="mt-5 grid gap-3">
                {data.channels.map((c) => (
                  <Row key={c.name} channel={c} />
                ))}
              </ul>
            ) : (
              <>
                <h2 className="mt-6 font-semibold">No channel yet</h2>
                <p className="mt-1 max-w-prose text-muted-foreground">
                  Add one like this and start makegood again. E-mail and
                  webhooks work too.
                </p>
                <pre
                  className="mt-3 overflow-x-auto rounded-md border bg-background p-4 font-mono text-xs leading-5"
                  tabIndex={0}
                  aria-label="Example configuration"
                >
                  {example}
                </pre>
              </>
            )}
          </div>
        </div>
      )}
    </Page>
  )
}

const types = {
  slack: ["Slack", MessageSquare],
  webhook: ["Webhook", Webhook],
  email: ["E-mail", Mail],
} as const

function Row({ channel: c }: { channel: Channel }) {
  const test = useMutation({ mutationFn: () => api.testChannel(c.name) })
  const [type, Icon] = types[c.type]
  const facts = [
    c.to?.join(", "),
    c.operations ? `only ${c.operations.join(", ")}` : "all operations",
    c.remind_after &&
      `reminds every ${c.remind_after.replace(/(?<=[hm])0[ms]/g, "")}`,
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
          {facts.filter(Boolean).join("; ")}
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
    </li>
  )
}
