# Architecture

```
agents ── MCP ──┐
                ├── service ── runner ── executor ── your APIs
programs ─ HTTP ┘                │
                                 ├── engine
                                 └── store (SQLite)
```

| Package | Responsibility |
|---|---|
| `engine` | States and rules. Decides the next step. It never touches the network, the database or the clock. |
| `store` | Saves a transaction and its events in one database transaction. |
| `catalog` | Loads and validates operations, fills in templates. |
| `executor` | Makes one HTTP call, or calls one tool on an MCP server, and says what the result proves. |
| `runner` | Takes due work, saves, calls, saves the result. |
| `service` | Roles, ownership and duplicate rules, shared by HTTP and MCP. |
| `api`, `mcp`, `cli` | Thin layers on top. |
| `web` | Sign-in and the files of the web UI. |
| `ui/` | The web UI, its own package in TypeScript. It only uses the HTTP API. The build tag `ui` puts its built files into the program. |

## One step

1. Load the transaction and apply the change: a request, a result, or just the time.
2. `engine.Decide` moves it as far as it can go and marks new attempts as running.
3. Save the transaction, its events and the next due time together. If that fails, nothing happened.
4. Only now make the calls. Each result is a new change, back at step 1.

After a crash, any attempt still marked as running has an unknown outcome. That is the whole recovery: the rules for unknown outcomes do the rest.

## Choices worth knowing

- **Every call uses its own connection.** Go's HTTP client resends some requests by itself when a reused connection dies. That would be a repeat makegood does not know about.
- **SQLite with full synchronisation and an exclusive lock.** The lock goes away with the process, so a crash never leaves it behind.
- **One change at a time.** The database has one writer anyway. External calls run in parallel.
- **Each operation keeps the definition it was accepted with**, so a catalog edit cannot change how running work is undone.
