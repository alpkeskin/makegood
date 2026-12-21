# Guarantees and limits

## What makegood guarantees

- A record of the attempt is on disk before any external call is made. If it cannot be saved, the call is not made.
- Work that was accepted survives a crash or restart of makegood.
- An operation with an unknown outcome is not repeated unless the catalog says how that is safe.
- A failed or missing compensation is always visible. The transaction is never reported as `COMPENSATED`.
- A transaction is never `COMPLETED` while an operation is unfinished, unknown, or failed without that being accepted.
- One makegood process uses a database at a time.

These hold as long as the disk keeps what it confirmed and the catalog tells the truth.

## What it cannot guarantee

- **Exactly-once effects everywhere.** This needs help from the other service: idempotency keys, or a reliable way to look. Without either, a lost reply ends with a person.
- **Knowing what a failed MCP tool did.** A tool that reports an error may have done part of its work. Without a check, that ends with a person too.
- **Isolation.** Others can see the steps in between, such as a ticket that is closed again a minute later.
- **A real rollback.** A compensation is a new action and may not undo every side effect.
- **Protection from a wrong catalog.** If `settle` is shorter than the time until a lost request is visible to the check, `ttl` is longer than the service's real memory, or `safe_to_repeat` is not true, a duplicate is possible.
- **Late arrivals of repeated calls.** With `safe_to_repeat`, a lost request can arrive after a later one was already compensated. Use a key or a check where that matters.
- **Control over calls that go around it.** If an agent also holds the API credential, makegood cannot see what it does. [Sweep](concepts.md#sweep) can find what was left behind, but only afterwards, and only what the service lists.
- **Recovery without the database.** Back it up.

## How this is tested

- The rules are tested one by one, without a network or a database.
- A simulation runs random histories of failures, lost replies, late arrivals, crashes and human decisions, and compares makegood's record with what really happened. `go test ./internal/runner -run Random -seeds 60000` runs as many as you like.
- The real program is killed at every point where it saves or calls, then started and killed again during recovery: `go test ./test/crash -v`.

Power loss and broken disks are not simulated. For those makegood relies on SQLite with full synchronisation, or on Postgres with `synchronous_commit` on.
