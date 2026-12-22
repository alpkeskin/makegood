# Concepts

**Transaction:** one piece of business made of several operations, such as "refund the customer and tell them".

**Operation:** one action on another system, such as a single API call. Agents can only run operations from your [catalog](catalog.md).

**Compensation:** the action you define to counteract a completed operation. It is a new action, not a rollback. Closing a ticket does not unsend the e-mail it caused.

**Unknown outcome:** the request may have reached the other system, but no usable reply came back. A timeout does not prove that an action failed.

## Two ways to use a transaction

**Interactive.** Begin, run operations one at a time while reading the results, then commit or cancel. This suits agents. If nothing happens for 15 minutes (`idle_timeout`), makegood treats the transaction as abandoned and compensates it. Waiting for an approval does not count. If a person approved something and the agent did not continue after it succeeded, makegood does not undo it. The transaction becomes `REQUIRES_ATTENTION` and a person commits or compensates it.

**Submitted.** Send all operations in one request. makegood runs them by itself, independent ones in parallel. `depends_on` sets the order, and inputs can use earlier outputs: `"${operations.ticket.output.id}"`.

## What a reply means

| What happened | Meaning |
|---|---|
| 2xx | Succeeded |
| No connection was made, or 429 | Not applied. Tried again by the retry policy |
| Other 4xx, except 408 and 409 | Failed, not applied |
| 3xx, 408, 409, 5xx, a timeout or a lost connection | Unknown |
| makegood stopped during the attempt | Unknown |
| 2xx without a declared output | Succeeded, but a person has to supply the output |

`status` in the catalog changes the meaning of a code for one operation, and `reply` the meaning of a 2xx that refuses in its body ([Reading the body](catalog.md#reading-the-body)). An operation with `effect: none` can always be tried again, and its missing outputs are simply `null`.

## How an unknown outcome is settled

In this order:

1. An idempotency key is declared and its `ttl` has not passed: send again with the same key.
2. `safe_to_repeat: true`: send again.
3. A `check` is declared: look. If the effect is there, the operation succeeded. If it is not, that counts only after `settle`, because the request may still be on its way, or done but not yet visible to the lookup.
4. Otherwise the transaction becomes `REQUIRES_ATTENTION` and a person decides.

While a transaction is being undone, step 3 comes first. Sending a request again could cause the very effect that is about to be undone.

## Failure

A submitted transaction follows `on_failure`:

- `compensate` (default): undo what was done.
- `pause`: stop and wait for a person, who can retry or compensate.
- `keep`: stop and leave what was done. The transaction ends `PARTIALLY_FAILED`.

In an interactive transaction the agent sees the failure and decides. It cannot commit past a failed operation by accident: the failure has to be named in `accept_failed`.

## Compensation

- Unknown outcomes are settled first.
- Compensations run one at a time, in reverse order of dependency, latest first. They follow the same rules for retries and unknown outcomes. A compensation does not have to be `safe_to_repeat`: without a key, a repeat or a check, an unknown outcome of an undo goes to a person.
- If one fails, the others still run. Set `on_compensation_failure: stop` to stop instead.
- A failed or missing compensation always ends in `REQUIRES_ATTENTION`, never in `COMPENSATED`.

## Duplicates

- The same transaction `key` with the same content returns the existing transaction. With different content it is refused. For an interactive transaction the key alone decides, and the settings of the first request stay in force. An agent that lost its context uses this to find its way back. The key stays taken after the transaction has ended: an agent that comes back after it was compensated gets it with what was done and undone, and has to choose a new key to start again.
- The same operation ID returns the recorded result.
- The same operation with the same input under a new ID is refused, with the earlier result attached, unless `allow_repeat` is set.
- `unique` in the catalog allows one live or successful run per value across all transactions.

## Transaction states

| State | Meaning |
|---|---|
| `CREATED` | Saved, nothing started |
| `RUNNING` | Open or working |
| `WAITING` | Needs an approval, or is paused |
| `COMPENSATING` | Undoing completed operations |
| `REQUIRES_ATTENTION` | A person must decide |
| `COMPLETED` | Committed. All operations succeeded or their failure was accepted |
| `COMPENSATED` | Every effect was compensated |
| `FAILED` | Failed, and no effect is left |
| `PARTIALLY_FAILED` | Failed, and effects were knowingly kept |
| `CANCELLED` | Stopped before any effect |

The last five are final.

## Sweep

makegood settles its own attempts. Sweep looks for what slipped past that, by comparing makegood's records with the services at an interval. It is off until you [turn it on](self-hosting.md#sweep).

| Finding | Meaning | A person can |
|---|---|---|
| Still there | makegood undid it, but the check still finds it | undo it again, or ignore it |
| Missing | The records say it exists, but the check does not find it | acknowledge it |
| Unknown | The service lists it, but makegood has no record of it | undo it, or ignore it |
| Duplicate | The service has another one for the same request | undo it, or ignore it |

The first two need only a `check`. Unknown needs an [`inventory`](catalog.md#inventory) in the catalog. Duplicates are found by the check when it returns another ID, or by an inventory with `match`.

- **Sweep changes nothing at a service.** It only looks. When a person chooses undo, makegood runs the compensation in a transaction of its own, by the client `sweep`, with the same guarantees as other work. Undo is offered only when the compensation needs nothing but the ID.
- Something that was just made is left alone until `settle` has passed. What the inventory turns up is reported only when two runs at least `settle` apart have seen it.
- A finding that is no longer true closes by itself, when a later run sees that.
- An undo that failed, or after which the thing is still there, opens the finding again.
- Nothing new is reported as left over while an operation that is not settled may have made it: its outcome is open, or its reply lacked the ID. The run then names the transactions to settle. An operation that was sent after sweep first saw the thing holds it back only if it asked for the same.
- A thing that makegood has a live record of is never offered for undo.
- An operation that was removed from the catalog may have been renamed, so its records count for every operation that sweep looks at. Until they are erased, a thing that has the same ID as one of them is not reported, and an operation of it that is not settled holds new findings back.

## When a person is needed

`makegood list --state requires_attention` shows what is waiting, and `makegood show` says why.

| Situation | What to do |
|---|---|
| An outcome is unknown | Find out, then `makegood resolve TX OP applied --output '{"id":"..."}'` or `not_applied`. The output is needed if the operation declares one |
| A reply lacked an output | `makegood resolve TX OP applied --output '{"id":"..."}'` |
| A compensation failed | `makegood retry TX OP`, or undo it by hand and `makegood resolve TX OP compensated` |
| An effect has no compensation | Undo it by hand and resolve it as `compensated`, or leave it with `kept` |
| Approved work is done, but the agent is gone | `makegood commit TX` to keep everything, or `makegood compensate TX` to undo it |
| An approval is waiting | `makegood approve TX OP` or `makegood reject TX OP` |
