<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset=".github/assets/logo-dark.svg">
    <img alt="makegood" src=".github/assets/logo-light.svg" width="340">
  </picture>
</p>

<p align="center">
  <b>Finish what your AI agent started, or undo it.</b><br>
  An open-source server that keeps refunds, orders and tickets right when agents crash, retry or disappear.
</p>

<p align="center">
  <a href="docs/quickstart.md">Quickstart</a> ·
  <a href="docs/concepts.md">Concepts</a> ·
  <a href="docs/catalog.md">Catalog</a> ·
  <a href="docs/guarantees.md">Guarantees</a> ·
  <a href="examples/README.md">Examples</a>
</p>

<p align="center">
  <a href="https://github.com/alpkeskin/makegood/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/alpkeskin/makegood/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="go.mod"><img alt="Go 1.26 or newer" src="https://img.shields.io/badge/Go-1.26%2B-16181d"></a>
  <a href="LICENSE"><img alt="License: Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-16181d"></a>
</p>

<br>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/hero-dark.svg">
  <img alt="Agents reach your APIs through makegood. A refund whose reply was lost is looked up, found, and not sent twice." src=".github/assets/hero-light.svg" width="100%">
</picture>

## Did the money go out?

Your agent asks for a refund. The payment API makes it, and the connection drops before the reply arrives. The agent sees an error and does what agents do: it tries again.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/retry-dark.svg">
  <img alt="A plain retry after a lost reply makes two refunds. makegood writes the refund down first, looks it up after the lost reply, and ends with one." src=".github/assets/retry-light.svg" width="100%">
</picture>

## Watch it recover

You need [Go](https://go.dev/dl/) 1.26 or newer.

```sh
go install github.com/alpkeskin/makegood/cmd/makegood@latest
makegood demo
```

The demo kills makegood in the middle of a refund, starts it again, and counts the refunds that were really made:

```text
With makegood
  The refund was made. makegood was killed before it could see the reply.
  makegood is back. It does not know what happened, so it asks instead of
  sending the refund again.
  ...
        attempt                17ms  unknown: makegood stopped during the attempt
        attempt check           6ms  found

  Refunds made with makegood: 1

With a plain retry
  The refund was made, but the reply was lost. The agent tries again.
  Refunds made with a plain retry: 2
```

## Put it between your agent and your APIs

**1. Describe what agents may do.** `makegood init` writes a configuration and an example catalog to edit. Every operation says what can be known when things go wrong:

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

**2. Start it.** One binary, with SQLite inside:

```sh
makegood serve
```

**3. Connect your agent.** Each operation becomes an MCP tool:

```sh
claude mcp add --transport http makegood http://127.0.0.1:7979/mcp \
  --header "Authorization: Bearer $(cat agent.token)"
```

There are examples for [LangGraph and the OpenAI Agents SDK](examples/README.md). Programs without MCP use the [HTTP API](docs/api.md). The [quickstart](docs/quickstart.md) takes about five minutes and needs no account anywhere.

## Every transaction gets an ending

An agent begins a transaction, runs operations and commits. If it fails, gives up or never comes back, makegood settles what is open.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/endings-dark.svg">
  <img alt="Everything worked: COMPLETED. A step failed: COMPENSATED, undone in reverse order. Nobody can tell what happened: REQUIRES_ATTENTION, a person decides." src=".github/assets/endings-light.svg" width="100%">
</picture>

| When this happens | makegood does this |
|---|---|
| The agent crashes or loses its context | Finds the transaction again by its key, or undoes it after 15 quiet minutes |
| makegood itself is killed | Treats calls in progress as unknown and settles them at the next start |
| The agent asks for the same thing twice | Returns the first result instead of doing it again |
| The amount is above your limit | Waits for a person, who approves it with one command |
| Undoing a step fails | Says so. It never reports a half-undone transaction as undone |

Agents never see your API credentials and cannot call anything outside the catalog.

## What it cannot do

- **Exactly-once effects on every service.** If a service has neither idempotency keys nor a way to look things up, a lost reply ends with a person.
- **A real rollback.** Undoing is a new action. Closing a ticket does not unsend its e-mail.
- **Watch calls that go around it.** An agent that also holds the API key can still do anything with it.

Read [guarantees and limits](docs/guarantees.md) before you trust it with money. That page also shows how it is tested: random histories of failures, and the real program killed at every point where it saves or calls.

## Documentation

| Page | What is in it |
|---|---|
| [Quickstart](docs/quickstart.md) | Run a transaction, reject one, see it undone |
| [Concepts](docs/concepts.md) | States, unknown outcomes, compensation |
| [Catalog reference](docs/catalog.md) | Every field, with a Stripe example |
| [HTTP API and MCP](docs/api.md) | Endpoints, tools and error codes |
| [Self-hosting](docs/self-hosting.md) | Configuration, security, backup |
| [Architecture](docs/architecture.md) | How the pieces fit, for contributors |

## Status

Version 0.1 is in development. The catalog, the API and the database can still change.

Contributions are welcome; start with [CONTRIBUTING.md](CONTRIBUTING.md). makegood is licensed under [Apache-2.0](LICENSE).
