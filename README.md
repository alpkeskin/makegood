<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset=".github/assets/logo-dark.svg">
    <img alt="makegood" src=".github/assets/logo-light.svg" width="340">
  </picture>
</p>

<p align="center">
  <b>Your AI agent will fail halfway. makegood won't leave it there.</b><br>
  The reliability layer for actions AI agents take in other systems.
</p>

<p align="center">
  <a href="docs/quickstart.md">Quickstart</a> ·
  <a href="docs/concepts.md">Concepts</a> ·
  <a href="docs/catalog.md">Catalog</a> ·
  <a href="docs/guarantees.md">Guarantees</a> ·
  <a href="docs/comparison.md">Comparison</a> ·
  <a href="examples/README.md">Examples</a>
</p>

<p align="center">
  <a href="https://github.com/alpkeskin/makegood/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/alpkeskin/makegood/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="go.mod"><img alt="Go 1.26 or newer" src="https://img.shields.io/badge/Go-1.26%2B-16181d"></a>
  <a href="LICENSE"><img alt="License: Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-16181d"></a>
</p>

<br>

```sh
docker run --rm ghcr.io/alpkeskin/makegood demo
```

Or with [Go](https://go.dev/dl/) 1.26 or newer: `go install github.com/alpkeskin/makegood/cmd/makegood@latest`, then `makegood demo`. It needs no account and no configuration.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/demo-dark.svg">
  <img alt="Output of makegood demo. A refund is made and makegood is killed before the reply. It comes back, looks for the refund and finds it. Refunds made with makegood: 1. Refunds made with a plain retry: 2." src=".github/assets/demo-light.svg" width="100%">
</picture>

<sub>The output of a real run, shortened, and slowed down so that you can read it. The demo really kills makegood in the middle of a refund, starts it again and counts the refunds.</sub>

## Why a retry is not enough

A request goes out, the other system does the work, and the connection drops before the reply arrives. The agent sees an error and tries again. With a refund, that looks like this:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/retry-dark.svg">
  <img alt="A plain retry after a lost reply makes two refunds. makegood writes the refund down first, looks it up after the lost reply, and ends with one." src=".github/assets/retry-light.svg" width="100%">
</picture>

makegood sits between your agents and the systems they change. It writes every action down before it happens, never blindly repeats one whose outcome is unknown, and finishes or undoes the work when the agent is gone.

## Where it helps

Refunds and messages that go out twice, servers that nobody deletes, work that stops halfway. makegood works with any HTTP API or MCP server you describe to it:

| Your agent works in | It does | Then this happens | With makegood |
|---|---|---|---|
| **Infrastructure** | Creates a server, then points a domain at it | The agent crashes in between | The server is deleted again, not left running and billed |
| **Sales** | Adds a contact, then sends a welcome e-mail | The agent loses its context and starts over | The same task key leads back to its earlier work, and nothing is sent twice |
| **Orders** | Reserves stock, then books a courier | The courier refuses the address | The stock is released |
| **Support** | Opens a ticket, then refunds a payment | The reply to the refund is lost | The refund is looked up, not made again |

## How it fits in

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/hero-dark.svg">
  <img alt="Agents reach your APIs through makegood. A new server whose reply was lost is looked up, found, and not created twice." src=".github/assets/hero-light.svg" width="100%">
</picture>

Agents create servers, send e-mails, update records and refund payments. These actions are real, they often belong together, and any of them can stop halfway. makegood runs them as one transaction.

It is not a workflow engine, an agent framework or a gateway for all your tools. The [comparison](docs/comparison.md) says when one of those is the better choice, and how to use them together.

## When a person is needed

An agent wants a server with 128 GB, which needs a person. Alice approves it. The server is created, but pointing the domain at it fails, so makegood deletes the server again and the e-mail is never sent:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/ui-dark.gif">
  <img alt="Recording of the web page. Alice opens the task launch-analytics and approves server.create. The server is created, domain.point fails, the server is deleted again, and email.send never runs. The transaction ends as undone." src=".github/assets/ui-light.gif" width="100%">
</picture>

<sub>The real web page, recorded with practice services in place of a cloud provider.</sub>

## Put it between your agent and your APIs

**1. Describe what agents may do.** `makegood init` writes a configuration and an example catalog to edit. Every operation says what can be known when things go wrong:

```yaml
operations:
  server.create:
    effect: compensatable
    input:
      type: object
      required: [name, memory_gb]
      properties: { name: { type: string }, memory_gb: { type: integer } }
    request:
      method: POST
      url: https://cloud.example.com/servers
      bearer: env:CLOUD_TOKEN
      json: { name: "${input.name}", memory: "${input.memory_gb}" }
    output: { id: "${response.id}" }
    # No reply? Look for the server by its name, which must be unique.
    check: { operation: server.find, input: { name: "${input.name}" }, found: output.id, settle: 2m }
    # The same name again, even from an agent that forgot this task? Refuse, and show the first one.
    unique: "${input.name}"
    # The transaction failed? Delete the server again.
    compensate: { operation: server.delete, input: { id: "${output.id}" } }
    # A person approves large ones.
    approval_above: { input.memory_gb: 64 }
```

`server.find` and `server.delete` are described the same way. Services with idempotency keys do not need a check.

Already using MCP servers? `makegood import` turns their tools into a [draft catalog](docs/catalog.md#tools-of-mcp-servers) for you to complete. The [catalog reference](docs/catalog.md) has every field.

There are ready-made catalogs too, written from the documentation of each service and tested with stand-ins, not yet with the services themselves:

| Service | An agent can | After a lost reply |
|---|---|---|
| [Stripe](catalogs/stripe.yaml) ([guide](docs/guides/stripe-refunds.md)) | Refund payments | Same idempotency key, then a look at the refunds |
| [Hetzner Cloud](catalogs/hetzner.yaml) ([guide](docs/guides/cloud-servers.md)) | Create servers | Looks for the server by its label |
| [Slack](catalogs/slack.yaml) | Post messages in channels | Searches the channel for the message |
| [WordPress](catalogs/wordpress.yaml) | Create posts and pages | Looks for the slug |
| [GitHub](catalogs/github.yaml) | Open issues, write comments | A person decides |

Before you let an agent run something, `makegood preview` shows what would be sent and what stands in the way, without sending it.

**2. Start it.** One binary, with SQLite inside, or [Postgres](docs/self-hosting.md#postgres) if you prefer:

```sh
makegood serve
```

With a [release](https://github.com/alpkeskin/makegood/releases), <http://127.0.0.1:7979> shows what agents did and what is waiting for a person. Add yourself with `makegood user add NAME --role admin` and sign in. makegood can also [write to Slack](docs/self-hosting.md#notifications) when something waits. `go install` builds the program without this page; `makegood list` and `makegood approve` do the same in a terminal.

**3. Connect your agent.** Each operation becomes an MCP tool:

```sh
claude mcp add --transport http makegood http://127.0.0.1:7979/mcp \
  --header "Authorization: Bearer $(cat agent.token)"
```

There are [examples](examples/README.md) for LangGraph, the OpenAI Agents SDK, Pydantic AI and the Claude Agent SDK. Programs without MCP use the [HTTP API](docs/api.md). The [quickstart](docs/quickstart.md) takes about five minutes and needs no account anywhere.

## Every transaction gets an ending

An agent begins a transaction, runs operations and commits. If it fails, gives up or never comes back, makegood settles what is open. Here, an agent sets up a new colleague:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/endings-dark.svg">
  <img alt="Everything worked: COMPLETED. A step failed: COMPENSATED, undone in reverse order. Nobody can tell what happened: REQUIRES_ATTENTION, a person decides." src=".github/assets/endings-light.svg" width="100%">
</picture>

An agent that never comes back counts as a failure after 15 quiet minutes. More cases:

| When this happens | makegood does this |
|---|---|
| makegood itself is killed | Treats calls in progress as unknown and settles them at the next start |
| The amount needs an approval | Waits for a person, who approves it in the browser or with one command |
| An agent has used up its [daily limit](docs/self-hosting.md#daily-limits) | Refuses the operation |
| You [stop an agent](docs/concepts.md#stopping-an-agent) | Starts nothing new for it, but goes on undoing what has to be undone |
| Undoing a step fails | Says so. It never reports a half-undone transaction as undone |

Agents never see your API credentials and cannot call anything outside the catalog. You can also [allow each agent only some operations](docs/self-hosting.md#what-an-agent-may-run).

## What it cannot do

- **Exactly-once effects on every service.** If a service has neither idempotency keys nor a way to look things up, a lost reply ends with a person.
- **A real rollback.** Undoing is a new action. Closing an account does not unsend the welcome e-mail.
- **Watch calls that go around it.** An agent that also holds the API key can still do anything with it.

Read [guarantees and limits](docs/guarantees.md) before you trust it with actions you cannot take back. That page also shows how it is tested: random histories of failures, and the real program killed at every point where it saves or calls.

## Documentation

| Page | What is in it |
|---|---|
| [Quickstart](docs/quickstart.md) | Run a transaction, reject one, see it undone |
| [Concepts](docs/concepts.md) | States, unknown outcomes, compensation, limits, stopping an agent |
| [Catalog reference](docs/catalog.md) | Every field, and the ready-made catalogs |
| Guides: [refunds](docs/guides/stripe-refunds.md), [cloud servers](docs/guides/cloud-servers.md) | From the credential to a connected agent |
| [Comparison](docs/comparison.md) | Workflow engines, agent frameworks, MCP gateways |
| [HTTP API and MCP](docs/api.md) | Endpoints, tools and error codes |
| [Self-hosting](docs/self-hosting.md) | Configuration, what agents may run, security, backup |
| [Architecture](docs/architecture.md) | How the pieces fit, for contributors |

## Status

makegood is young. Until version 1.0, the catalog, the API and the database can still change.

Contributions are welcome; start with [CONTRIBUTING.md](CONTRIBUTING.md). makegood is licensed under [Apache-2.0](LICENSE).
