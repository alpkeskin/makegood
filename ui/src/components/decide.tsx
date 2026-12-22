import {
  useMutation,
  useMutationState,
  useQueryClient,
} from "@tanstack/react-query"
import { useState } from "react"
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
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select"
import { Textarea } from "@/components/ui/textarea"
import { Values } from "@/components/values"
import type { OpDecision, Operation, Transaction, TxDecision } from "@/lib/api"
import { api } from "@/lib/api"
import { useStopped } from "@/lib/queries"
import type { Entry } from "@/lib/text"
import { visible, writeOutputs } from "@/lib/text"
import type { Choice, Waiting } from "@/lib/words"
import {
  NotRun,
  checkRan,
  failedIn,
  needsAnother,
  opChoice,
  runsWhen,
  txChoice,
  undoable,
} from "@/lib/words"

/**
 * A refusal whose question has already left the page, because someone else
 * answered it first. Nobody should believe that their answer counted. Also an
 * approved step that did not run: its question is gone, and its dialog with it,
 * so this dialog takes over.
 */
export function Refused() {
  const client = useQueryClient()
  const last = useMutationState({
    filters: { mutationKey: ["decide"] },
    select: ({ state, meta }) => ({ error: state.error, meta }),
  }).at(-1)
  if (!last?.error) return null
  const { decision, operation } = last.meta as {
    decision: string
    operation?: string
  }
  const close = () => client.getMutationCache().clear()
  if (last.error instanceof NotRun)
    return (
      <Dialog open onOpenChange={close}>
        <DialogContent
          className="p-5 sm:max-w-lg"
          onCloseAutoFocus={(e) => {
            e.preventDefault()
            document.getElementById("content")?.focus()
          }}
        >
          <DialogHeader>
            <DialogTitle className="pr-10 leading-tight font-semibold">
              Approved, but it did not run
              <span className="mt-1 block font-mono text-xs font-normal break-all">
                {operation}
              </span>
            </DialogTitle>
            <DialogDescription className="wrap-anywhere text-destructive">
              {last.error.message}
            </DialogDescription>
          </DialogHeader>
          <DialogClose asChild>
            <Button className="justify-self-end">Close</Button>
          </DialogClose>
        </DialogContent>
      </Dialog>
    )
  return (
    <div
      role="alert"
      className="flex shrink-0 flex-wrap items-center justify-between gap-3 border-b border-destructive bg-destructive/5 px-4 py-2 lg:px-6"
    >
      <p>
        <strong>Your answer did not count:</strong> {decision}
        {operation && <span className="font-mono"> {operation}</span>}.{" "}
        {last.error.message}
      </p>
      <Button variant="outline" onClick={close}>
        Close
      </Button>
    </div>
  )
}

/** A button that says what will happen before it does anything. */
function Confirm({
  choice,
  operation,
  outputs = [],
  askReason,
  act,
}: {
  choice: Choice
  operation?: Operation
  outputs?: string[]
  askReason?: boolean
  act: (extra: { reason?: string; outputs?: string }) => Promise<Transaction>
}) {
  const [open, setOpen] = useState(false)
  const [reason, setReason] = useState("")
  const [fields, setFields] = useState<Partial<Record<string, Entry>>>({})
  const [wrong, setWrong] = useState<string>()
  const client = useQueryClient()
  const entry = (name: string): Entry =>
    fields[name] ?? { kind: "text", value: "" }

  const send = useMutation({
    mutationKey: ["decide"],
    meta: { decision: choice.label, operation: operation?.operation },
    mutationFn: act,
    onSuccess: () => setOpen(false),
    onError: (error) => {
      if (error instanceof NotRun) setOpen(false) // Refused shows it from here
    },
    // Also after a refusal: someone else may have decided first.
    onSettled: () => void client.invalidateQueries({ queryKey: ["tx"] }),
  })
  const submit = (event: React.FormEvent) => {
    event.preventDefault()
    const written = writeOutputs(
      Object.fromEntries(outputs.map((name) => [name, entry(name)]))
    )
    setWrong(written.wrong)
    if (written.wrong === undefined)
      send.mutate({
        reason: reason.trim(),
        outputs: outputs.length ? written.json : undefined,
      })
  }

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (send.isPending) return
        setOpen(next)
        setWrong(undefined)
        send.reset()
        client.getMutationCache().clear() // a refusal shown here was seen
      }}
    >
      <DialogTrigger asChild>
        <Button variant={choice.main ? "default" : "outline"}>
          {choice.label}
        </Button>
      </DialogTrigger>
      <DialogContent
        className="max-h-[90dvh] overflow-y-auto p-5 sm:max-w-lg"
        onCloseAutoFocus={(e) => {
          if (!send.isSuccess) return
          // The button goes away with the question.
          e.preventDefault()
          document.getElementById("content")?.focus()
        }}
      >
        <form onSubmit={submit} className="grid min-w-0 gap-4">
          <DialogHeader>
            <DialogTitle className="pr-10 leading-tight font-semibold">
              {choice.label}
              {operation && (
                <span className="mt-1 block font-mono text-xs font-normal break-all">
                  {operation.operation}
                </span>
              )}
            </DialogTitle>
            <DialogDescription className="wrap-anywhere">
              {choice.consequence}
            </DialogDescription>
          </DialogHeader>
          {operation && <Values of={operation.input} />}
          {outputs.map((name) => {
            const { kind, value } = entry(name)
            const set = (next: Partial<Entry>) =>
              setFields({ ...fields, [name]: { kind, value, ...next } })
            return (
              <div key={name} className="grid gap-2">
                <Label htmlFor={`output-${name}`}>
                  Value of <span className="font-mono">{name}</span>
                </Label>
                <div className="flex gap-2">
                  <Input
                    id={`output-${name}`}
                    value={kind === "none" ? "" : value}
                    disabled={kind === "none"}
                    onChange={(e) => set({ value: e.target.value })}
                    aria-invalid={wrong === name}
                    aria-describedby={
                      wrong === name ? `wrong-${name}` : undefined
                    }
                    className="font-mono"
                  />
                  <NativeSelect
                    aria-label={`Kind of ${name}`}
                    value={kind}
                    onChange={(e) =>
                      set({ kind: e.target.value as Entry["kind"] })
                    }
                  >
                    <NativeSelectOption value="text">Text</NativeSelectOption>
                    <NativeSelectOption value="number">
                      Number
                    </NativeSelectOption>
                    <NativeSelectOption value="none">
                      Not found
                    </NativeSelectOption>
                  </NativeSelect>
                </div>
                {wrong === name && (
                  <p id={`wrong-${name}`} className="text-destructive">
                    {kind === "number"
                      ? "Enter a number, such as 42 or 9.5."
                      : "Enter the value, or choose Not found."}
                  </p>
                )}
              </div>
            )
          })}
          {askReason && (
            <div className="grid gap-2">
              <Label htmlFor="reason">
                Reason (optional, the agent can read it)
              </Label>
              <Textarea
                id="reason"
                value={reason}
                onChange={(e) => setReason(e.target.value)}
              />
            </div>
          )}
          {send.error && (
            <p role="alert" className="text-destructive">
              {send.error.message}
            </p>
          )}
          <div className="flex flex-wrap justify-end gap-2">
            <DialogClose asChild>
              <Button type="button" variant="ghost" disabled={send.isPending}>
                Not now
              </Button>
            </DialogClose>
            <Button type="submit" disabled={send.isPending}>
              {send.isPending ? "Sending" : choice.label}
            </Button>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  )
}

export function OpButton({
  tx,
  op,
  decision,
}: {
  tx: Transaction
  op: Operation
  decision: OpDecision
}) {
  const stopped = useStopped()(tx.client)
  const choice = opChoice(op, decision, stopped)
  const paused = tx.decisions?.includes("resume")
  if (
    paused &&
    !needsAnother(op) &&
    (decision === "approve" || decision === "retry")
  )
    choice.consequence = stopped
      ? "The transaction is on hold and its agent is stopped. makegood runs this once the transaction is resumed and the agent is started again."
      : "The transaction is on hold. makegood runs this once someone resumes it."
  return (
    <Confirm
      choice={choice}
      operation={op}
      askReason={decision === "reject"}
      // Only a step that went forward has values that others need.
      outputs={
        decision === "applied" && op.state !== "COMPENSATING"
          ? op.outputs
          : undefined
      }
      act={async (extra) =>
        checkRan(
          await api.decideOperation(tx.id, op.id, decision, extra),
          op.id,
          decision
        )
      }
    />
  )
}

export function TxButton({
  tx,
  decision,
}: {
  tx: Transaction
  decision: TxDecision
}) {
  const stopped = useStopped()(tx.client)
  return (
    <Confirm
      choice={txChoice(decision, tx, stopped)}
      act={() =>
        api.decide(
          tx.id,
          decision,
          decision === "commit" ? failedIn(tx).map((op) => op.id) : []
        )
      }
    />
  )
}

export type Asked = Waiting & { op: Operation }

/**
 * One answer to several requests for approval. Every one of them is shown
 * again, and those that makegood refused, or that did not run, stay on the
 * screen. Keep it outside the list: the rows are gone before the refusals have
 * been read.
 */
export function DecideAll({
  items: asked,
  decision,
  onClose,
}: {
  items: Asked[] // as they were when the dialog opened
  decision: "approve" | "reject"
  onClose: (answered: boolean) => void
}) {
  const [reason, setReason] = useState("")
  const [answered, setAnswered] = useState(0)
  const [opener] = useState(() => document.activeElement as HTMLElement | null)
  const client = useQueryClient()
  const label = decision === "approve" ? "Approve" : "Reject"
  const halfway = asked.filter(({ op }) => needsAnother(op)).length
  const isHeld = useStopped()
  const held = asked.filter(({ tx }) => isHeld(tx.client)).length
  const lasting = asked.filter(({ op }) => !undoable(op)).length

  const send = useMutation({
    mutationFn: async (all: Asked[]) => {
      const refused: { item: Asked; error: Error }[] = []
      for (const [i, item] of all.entries()) {
        try {
          const tx = await api.decideOperation(
            item.tx.id,
            item.op.id,
            decision,
            { reason: reason.trim() }
          )
          checkRan(tx, item.op.id, decision)
        } catch (error) {
          refused.push({ item, error: error as Error })
        }
        setAnswered(i + 1)
      }
      return refused
    },
    onSuccess: (refused) => {
      if (refused.length === 0) onClose(true)
    },
    onSettled: () => void client.invalidateQueries({ queryKey: ["tx"] }),
  })
  const refused = send.data?.length ? send.data : undefined
  const someNotRun = refused?.some(({ error }) => error instanceof NotRun)

  return (
    <Dialog
      open
      onOpenChange={() => {
        if (!send.isPending) onClose(send.isSuccess)
      }}
    >
      <DialogContent
        className="flex max-h-[90dvh] flex-col p-5 sm:max-w-xl"
        onCloseAutoFocus={(e) => {
          e.preventDefault()
          const back = opener?.isConnected
            ? opener
            : document.getElementById("content")
          back?.focus()
        }}
      >
        <DialogHeader>
          <DialogTitle className="pr-10 leading-tight font-semibold">
            {refused
              ? `${refused.length} of ${asked.length} ${someNotRun ? "did not go through" : "answers did not count"}`
              : `${label} ${asked.length} ${asked.length === 1 ? "step" : "steps"}`}
          </DialogTitle>
          <DialogDescription>
            {refused
              ? someNotRun
                ? "The others did. Below is what happened to these."
                : "The others did. These are still as they were, or someone else answered first."
              : decision === "reject"
                ? "None of these will run. The agent, or the rule each transaction was started with, decides what happens to the other steps."
                : `${runsWhen(held, asked.length)} ${lasting === 0 ? "All of them can be undone later." : lasting === asked.length ? "None of them has an automatic undo." : `${lasting} of them ${lasting === 1 ? "has" : "have"} no automatic undo.`}${halfway > 0 ? ` ${halfway} of them ${halfway === 1 ? "runs" : "run"} only after another person has approved too.` : ""}`}
          </DialogDescription>
        </DialogHeader>
        <ul
          className="min-h-0 overflow-y-auto rounded-md border"
          tabIndex={0}
          aria-label="Steps"
        >
          {(refused ?? asked.map((item) => ({ item, error: undefined }))).map(
            ({ item, error }) => (
              <li key={item.id} className="border-b p-3 last:border-b-0">
                <p className="mb-1.5 flex flex-wrap justify-between gap-x-4">
                  <span className="font-mono text-xs font-semibold break-all">
                    {item.op.operation}
                  </span>
                  <span className="text-xs break-all text-muted-foreground">
                    <bdi>{visible(item.tx.key ?? item.tx.id)}</bdi>
                  </span>
                </p>
                {error ? (
                  <p role="alert" className="text-destructive">
                    {error.message}
                  </p>
                ) : (
                  <Values of={item.op.input} />
                )}
              </li>
            )
          )}
        </ul>
        {decision === "reject" && !refused && (
          <div className="grid gap-2">
            <Label htmlFor="reason-all">
              Reason (optional, the agents can read it)
            </Label>
            <Textarea
              id="reason-all"
              value={reason}
              onChange={(e) => setReason(e.target.value)}
            />
          </div>
        )}
        <div className="flex flex-wrap justify-end gap-2">
          <DialogClose asChild>
            <Button type="button" variant="ghost" disabled={send.isPending}>
              {refused ? "Close" : "Not now"}
            </Button>
          </DialogClose>
          {!refused && (
            <Button
              disabled={send.isPending}
              onClick={() => send.mutate(asked)}
            >
              {send.isPending
                ? `Sending ${answered} of ${asked.length}`
                : `${label} ${asked.length}`}
            </Button>
          )}
        </div>
      </DialogContent>
    </Dialog>
  )
}
