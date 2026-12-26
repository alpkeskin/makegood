# Changelog

Until version 1.0, the catalog, the API and the database can still change. Changes that need your attention are marked **Breaking**.

## 0.5.0 - unreleased

- `makegood preview`, `POST /v1/preview` and the MCP tool `makegood_preview` say what a request would do, without doing it. See [concepts](docs/concepts.md#preview).
- A check can search a list, for services that cannot look up one thing. A list that was cut off is never taken for "not there". See [Searching a list](docs/catalog.md#searching-a-list).
- An operation that does the same as earlier work of the same client is marked with `repeats`, in the API, the web UI, `makegood show` and the agent's guidance. It is never refused for that. See [Repeats](docs/concepts.md#repeats).
- Sweep says how it found a duplicate: `matched_by` is `check` or `inventory`.
- Ready-made catalogs for [Slack](catalogs/slack.yaml), [Stripe refunds](catalogs/stripe.yaml) and [Hetzner Cloud servers](catalogs/hetzner.yaml), and guides for [refunds](docs/guides/stripe-refunds.md) and [servers](docs/guides/cloud-servers.md). They were tested with stand-ins, not yet with the services.
- A page that [compares makegood](docs/comparison.md) with workflow engines, agent frameworks and MCP gateways.
- Fixed: the ready-made catalogs for GitHub and WordPress took any 2xx page for a completed undo, such as a proxy's maintenance page. They now read the reply. If you copied one of them, copy it again.
- **Breaking**: the first start changes the database, on SQLite and Postgres. Version 0.4 cannot open it after that, so make a backup first. See [Upgrading](docs/self-hosting.md#upgrading).

## 0.4.0 - 2026-12-23

- `operations` in `makegood.yaml` lists what an agent may run. Without it, an agent may run everything, as before. See [self-hosting](docs/self-hosting.md#what-an-agent-may-run).
- An emergency stop for one agent or all of them: `makegood stop`, the web UI or the API. New requests are refused with `stopped`, accepted work waits, and undoing goes on. See [concepts](docs/concepts.md#stopping-an-agent).
- Daily limits per agent, on how often it runs operations and on the sum of an amount. See [self-hosting](docs/self-hosting.md#daily-limits).
- A new page in the web UI, Agents: what each one may run, what it used today, and who stopped it.
- New in the API: `GET /v1/clients`, `POST /v1/clients/{name}/stop` and `/start`, and the codes `limit_reached`, `stopped`, `not_stopped`, `client_not_found` and `stop_not_saved`. See the [API](docs/api.md#clients).
- A `unique_conflict` now shows the earlier operation with its result, and the ID and key of its transaction, if the client may see it. An agent that forgot its key finds its way back. See [concepts](docs/concepts.md#duplicates).
- Fixed: "Keep what was done?" in the web UI failed when another step of the transaction had failed. It now names the steps that failed and keeps the rest.
- **Breaking**: a 2xx whose body is not JSON, such as a proxy's maintenance page, is recorded as unknown when the operation declares an output. It was recorded as succeeded. This counts for compensations too, but not for `effect: none` or tools of MCP servers. The key, the check or a person now settles it, and a person can say that nothing happened. If a service really answers in plain text, `status: { 200: applied }` in the catalog keeps the old meaning. See [Reading the body](docs/catalog.md#reading-the-body).
- Fixed: a check that got text starting with a number, such as `503 Service Unavailable`, took it for "not found". It is now a failed check.
- **Breaking**: the first start changes the database, on SQLite and Postgres. Version 0.3 cannot open it after that, so make a backup first. See [Upgrading](docs/self-hosting.md#upgrading).
- **Breaking**: no client can be called `*`. makegood does not start while a client has that name.

## 0.3.0 - 2026-12-22

- Postgres as a second database, for one makegood process per schema. See [self-hosting](docs/self-hosting.md#postgres).
- Sweep compares makegood's records with the services and reports what is still there, missing, unknown or duplicate. A person decides, on the new Sweep page or through the API. It is off until `sweep:` is set. See [concepts](docs/concepts.md#sweep).
- Things made by transactions whose details were removed before this version have no record. Sweep reports them as unknown if an inventory lists them, so check before you choose undo.
- `makegood sweep` runs it now and prints the open findings.
- `inventory` in the catalog tells sweep how to list what exists.
- Webhooks can get a new message type, `findings`.
- **Breaking**: no client and no person can be called `sweep`. makegood does not start while a client has that name.
- A ready-made catalog for WordPress posts and pages: `catalogs/wordpress.yaml`.
- `reply` in the catalog reads the body of a 2xx: a service that refuses inside a 200, with an error field, with `"ok": false` or with a state such as `"status": "FAILED"`, is recorded as refused or unknown, not as succeeded. See [Reading the body](docs/catalog.md#reading-the-body).
- The docs say what `settle` has to cover: until a lost request has taken effect and the check can see it.

## 0.2.0 - 2026-12-20

- Tools of MCP servers can be operations, over HTTP or as a program that makegood starts. See the [catalog reference](docs/catalog.md#tools-of-mcp-servers).
- `makegood import` writes a draft catalog from the tools of an MCP server.
- `catalog` in `makegood.yaml` can be a list of files.
- A ready-made catalog for GitHub issues and comments: `catalogs/github.yaml`.
- Examples for Pydantic AI and the Claude Agent SDK.

## 0.1.1 - 2026-12-20

- Fixed: a submitted input that is not an object could crash the server.
- Fixed: a flood of sign-ins with made-up names could block everyone else.
- New setting `trusted_proxy` for servers behind a proxy.

## 0.1.0 - 2026-12-20

First release.
