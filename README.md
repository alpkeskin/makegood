# makegood

**Your agent crashed in the middle of a refund. Did the money go out?**

makegood sits between AI agents and the systems they change. It records every action before it happens, finishes or undoes the work when the agent is gone, and never blindly repeats an action whose outcome is unknown.

```console
$ makegood demo
With makegood
  The refund was made. makegood was killed before it could see the reply.
  makegood is back. It does not know what happened, so it asks instead of
  sending the refund again.
  ...
    2026-12-19 21:28:57  attempt                15ms  unknown: makegood stopped during the attempt
    2026-12-19 21:28:57  attempt check           5ms  found
  Refunds made with makegood: 1

With a plain retry
  The refund was made, but the reply was lost. The agent tries again.
  Refunds made with a plain retry: 2
```

One binary, with SQLite inside. Agents connect over MCP, programs over HTTP.

## Try it

You need [Go](https://go.dev/dl/) 1.26 or newer.

```sh
go install github.com/alpkeskin/makegood/cmd/makegood@latest
makegood demo
```

Then follow the [quickstart](docs/quickstart.md) to run your own transaction.

## How it works

You write a catalog of the operations agents may run. For each one you say what can be known when things go wrong:

```yaml
operations:
  payment.refund:
    effect: irreversible
    input:
      type: object
      required: [payment, amount]
      properties: { payment: { type: string }, amount: { type: number } }
    request:
      method: POST
      url: https://api.example.com/refunds
      bearer: env:PAYMENT_TOKEN
      json: { payment: "${input.payment}", amount: "${input.amount}" }
    output: { id: "${response.id}" }
    idempotency: { header: Idempotency-Key, ttl: 24h }  # a lost request can be sent again
    unique: "${input.payment}"                          # one refund per payment
    approval_above: { input.amount: 500 }               # a person approves larger ones
```

An agent begins a transaction, runs operations and commits. If it fails, gives up or disappears, makegood compensates what was done, in reverse order. If nobody can tell what happened, the transaction waits for a person, and says so.

Agents never see your API credentials and cannot call anything outside the catalog.

## What it does not do

makegood cannot give you exactly-once effects on a service that has neither idempotency keys nor a way to look things up. It cannot make a real rollback: a compensation is a new action. Read [what is guaranteed and what is not](docs/guarantees.md) before you trust it with money.

It is not an agent framework, a general workflow engine or an MCP proxy.

## Documentation

- [Quickstart](docs/quickstart.md)
- [Concepts](docs/concepts.md): transactions, states, failure and compensation
- [Catalog reference](docs/catalog.md)
- [Guarantees and limits](docs/guarantees.md)
- [HTTP API and MCP](docs/api.md)
- [Self-hosting](docs/self-hosting.md)
- [Architecture](docs/architecture.md)
- Examples for [LangGraph and the OpenAI Agents SDK](examples/README.md)

## Status

Version 0.1 is in development. The catalog, the API and the database can still change.

## License

[Apache-2.0](LICENSE). Contributions are welcome; see [CONTRIBUTING.md](CONTRIBUTING.md).
