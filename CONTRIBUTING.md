# Contributing

```sh
go vet ./...
go test -count=1 -race ./...
```

The tests need no network, except to download Go modules the first time. `go test ./internal/runner -run Random -seeds 20000` searches longer for broken rules. When it finds one, it prints a seed that `-seed N` repeats.

The web UI is in `ui/` and needs Node 22 or newer. `npm run dev` there serves it at port 3000 and uses the makegood server at `127.0.0.1:7979`. Before you send a change, run `npm run check`, `npm test` and `npm run build`.

- Start with a test that fails.
- Rules belong in `internal/engine`. It must not import network, database or clock code.
- Never make a call whose attempt is not saved.
- When the outcome of a call is in doubt, it is unknown. Do not guess.

## A catalog for another service

Ready-made catalogs are in `catalogs/`, with a stand-in for each service in `internal/cli/`. They are the easiest way to help, and need no Go for the catalog itself.

- Take every statement about the service from its documentation, and write into the file when you read it.
- Find out first what happens after a lost reply: an idempotency key, a check by a reference that only this one action has, or a person. If the documentation does not say that an error means "nothing happened", it is `unknown`.
- An undo may touch only what this operation made.
- Say in the file whether it was tried with the real service or only with the stand-in.
- Test at least: it works, the reply is lost, the request is lost, the service refuses, and undoing, also with a maintenance page as the answer.

## Before you send it

For larger changes, open an issue first. Do not report security problems in public issues; use GitHub's private vulnerability reporting.

Contributions are licensed under [Apache-2.0](LICENSE).
