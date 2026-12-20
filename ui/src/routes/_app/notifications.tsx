import { useMutation, useQuery } from "@tanstack/react-query"
import { createFileRoute } from "@tanstack/react-router"
import { Empty, Loading, Problem, Stale } from "@/components/notice"
import { Page } from "@/components/page"
import { Button } from "@/components/ui/button"
import type { Channel } from "@/lib/api"
import { ApiError, api } from "@/lib/api"
import { ago, clock } from "@/lib/text"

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
    <Page title="Notifications">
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
        <div className="min-h-0 flex-1 overflow-y-auto px-4 py-5 lg:px-6">
          <div className="max-w-3xl">
            <p className="max-w-prose text-muted-foreground">
              makegood sends a message when a question needs a person, with a
              link to it. Channels are set in{" "}
              <code className="font-mono text-xs">makegood.yaml</code>.
            </p>
            {data.channels.length > 0 ? (
              <ul className="mt-5 divide-y rounded-md border">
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
                  className="mt-3 overflow-x-auto rounded-md border bg-muted p-3 font-mono text-xs leading-5"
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

const types = { slack: "Slack", webhook: "Webhook", email: "E-mail" }

function Row({ channel: c }: { channel: Channel }) {
  const test = useMutation({ mutationFn: () => api.testChannel(c.name) })
  const facts = [
    c.to?.join(", "),
    c.operations ? `only ${c.operations.join(", ")}` : "all operations",
    c.remind_after &&
      `reminds every ${c.remind_after.replace(/(?<=[hm])0[ms]/g, "")}`,
  ]
  return (
    <li className="flex flex-wrap items-start justify-between gap-x-6 gap-y-3 p-4">
      <div className="min-w-0 flex-1 basis-64">
        <h2 className="font-medium">
          {c.name}{" "}
          <span className="font-normal text-muted-foreground">
            {types[c.type]}
          </span>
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
