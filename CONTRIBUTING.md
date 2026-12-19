# Contributing

```sh
go vet ./...
go test -count=1 -race ./...
```

The tests need no network, except to download Go modules the first time. `go test ./internal/runner -run Random -seeds 20000` searches longer for broken rules. When it finds one, it prints a seed that `-seed N` repeats.

- Start with a test that fails.
- Rules belong in `internal/engine`. It must not import network, database or clock code.
- Never make a call whose attempt is not saved.
- When the outcome of a call is in doubt, it is unknown. Do not guess.

For larger changes, open an issue first. Do not report security problems in public issues; use GitHub's private vulnerability reporting.

Contributions are licensed under [Apache-2.0](LICENSE).
