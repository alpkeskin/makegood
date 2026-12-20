# Self-hosting

makegood is one program and one database file. Run one process per database, on a disk that persists. There is no automatic failover in this version.

## Configuration

`makegood init` writes `makegood.yaml`:

```yaml
listen: 127.0.0.1:7979
database: makegood.db
catalog: catalog.yaml
clients:
  - { name: support-bot, role: agent, token: "file:agent.token" }
  - { name: alice, role: operator, token: "env:ALICE_TOKEN" }
```

Give each agent and each person their own client. Names appear in the history, so you can see who approved what. The command line acts as the first operator whose token it can read; `--client alice` picks one. Transaction keys belong to a client, so two clients can use the same key.

Credentials for your APIs come from environment variables named in the catalog. makegood refuses to start when one is missing. Unfinished transactions keep the definitions they were accepted with, so after renaming a variable, keep the old name set as well until they are finished. It never stores, logs or returns their values.

## Web UI

Releases include a page for people at the address in `listen`. Operators sign in with their own token and see what waits for them, what agents did, and where it broke. They can approve several steps at once, search and filter all transactions, share a filtered view by its address, and save it as a CSV file. The session is kept in memory for 12 hours, so a restart signs everyone out. The token itself is not kept in the browser.

Programs built with `go install` do not have the page. From a copy of the repository, build it in with Node 22 or newer:

```sh
npm --prefix ui ci
npm --prefix ui run build
go build -tags ui ./cmd/makegood
```

## Security

- makegood listens on localhost by default and has no TLS. To reach it from other machines, put a TLS proxy in front and allow requests to take more than 30 seconds. Let it set `X-Forwarded-Proto: https` and pass the `Host` header on, so that the session cookie only travels over TLS and the web UI can tell its own requests from those of other sites.
- Do not give agents the API credentials as well. They could go around makegood.
- Agents must not be able to read the operator token or `makegood.db`.
- Inputs are stored in the database in plain form, including fields marked `sensitive`. Protect the file and its backups. makegood creates it readable only by its owner.
- The history reveals edits, but not a rewrite by someone who can recompute all of it.

## Running it

Paths in `makegood.yaml` are relative to that file. The service user must be able to write to the folder of the database, so keep it apart from the configuration:

```yaml
database: /var/lib/makegood/makegood.db
```

A systemd unit, which creates that folder:

```ini
[Service]
ExecStart=/usr/local/bin/makegood serve --config /etc/makegood/makegood.yaml
EnvironmentFile=/etc/makegood/credentials
User=makegood
StateDirectory=makegood
Restart=always
TimeoutStopSec=60

[Install]
WantedBy=multi-user.target
```

On `SIGTERM` makegood starts nothing new and waits for calls in progress, up to their timeout. Set `TimeoutStopSec` above your longest one. If it is killed anyway, those calls are unknown at the next start and are settled by the usual rules.

Logs are JSON lines on standard error. Each line about a transaction has `transaction_id`, and `operation_id` where it applies.

## Watching

`makegood list --state requires_attention` and `--state waiting` show what needs a person, like the first page of the web UI. For alerts, read `GET /v1/events` and look for `transaction.requires_attention` and `operation.approval_required`.

## Backup

Stop makegood and copy `makegood.db` together with `makegood.db-wal` if it exists, or take a snapshot of the disk. While makegood runs, other programs cannot open the database.

After restoring an old backup, makegood does not know about calls made since then and could repeat them. Review unfinished transactions on a copy before you start it.

## Upgrading

Stop, replace the program, start. Until version 1.0, read the release notes first.
