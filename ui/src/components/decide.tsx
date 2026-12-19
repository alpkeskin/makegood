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
import type { Entry } from "@/lib/text"
import { writeOutputs } from "@/lib/text"
import type { Choice } from "@/lib/words"
import { opChoice, txChoice } from "@/lib/words"

/**
 * A refusal whose question has already left the page, because someone else
 * answered it first. Nobody should believe that their answer counted.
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
  return (
    <div
      role="alert"
      className="mb-8 flex flex-wrap items-center justify-between gap-3 border border-destructive p-4"
    >
      <p>
        <strong>Your answer did not count:</strong> {decision}
        {operation && <span className="font-mono"> {operation}</span>}.{" "}
        {last.error.message}
      </p>
      <Button
        variant="outline"
        onClick={() => client.getMutationCache().clear()}
      >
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
      <DialogContent className="max-h-[90dvh] overflow-y-auto p-6 sm:max-w-lg">
        <form onSubmit={submit} className="grid min-w-0 gap-5">
          <DialogHeader>
            <DialogTitle className="pr-10 text-xl leading-tight font-bold">
              {choice.label}
              {operation && (
                <span className="mt-1 block font-mono text-sm font-normal break-all">
                  {operation.operation}
                </span>
              )}
            </DialogTitle>
            <DialogDescription className="text-base">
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
  const choice = opChoice(op, decision)
  const paused = tx.decisions?.includes("resume")
  if (paused && (decision === "approve" || decision === "retry"))
    choice.consequence =
      "The transaction is on hold. makegood runs this once someone resumes it."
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
      act={(extra) => api.decideOperation(tx.id, op.id, decision, extra)}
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
  return (
    <Confirm
      choice={txChoice(decision)}
      act={() => api.decide(tx.id, decision)}
    />
  )
}
