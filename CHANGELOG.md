# Changelog

Until version 1.0, the catalog, the API and the database can still change. Changes that need your attention are marked **Breaking**.

## Unreleased

- Postgres as a second database, for one makegood process per schema. See [self-hosting](docs/self-hosting.md#postgres).
- A ready-made catalog for WordPress posts and pages: `catalogs/wordpress.yaml`.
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
