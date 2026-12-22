# Changelog

Until version 1.0, the catalog, the API and the database can still change. Changes that need your attention are marked **Breaking**.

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
