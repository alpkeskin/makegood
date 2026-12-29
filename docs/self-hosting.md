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
  - { name: operator, role: operator, token: "file:operator.token" }
```

Clients are programs with a token. An `agent` runs operations and sees only its own transactions. An `operator` has every right and serves the command line and scripts. A `viewer` sees everything and changes nothing, which is enough for monitoring. Give each agent its own client. Transaction keys belong to a client, so two clients can use the same key. The command line acts as the first operator whose token it can read; `--client NAME` picks one.

People are not listed here. They have accounts with a password.

`catalog` can also be a [list of files](catalog.md#several-files).

Credentials for your APIs come from environment variables named in the catalog. makegood refuses to start when one is missing. Unfinished transactions keep the definitions they were accepted with, so after renaming a variable, keep the old name set as well until they are finished. It never stores, logs or returns their values.

### What an agent may run

Without more settings, an agent may run every operation in the catalog. `operations` and `daily_limits` narrow that down, for clients with the role `agent`:

```yaml
clients:
  - name: support-bot
    role: agent
    token: file:agent.token
    operations: ["ticket.*", "payment.refund"]
    daily_limits:
      - operations: ["payment.refund"]
        runs: 50
        sum: { input.amount: 500 }
```

makegood reads this when it starts, so restart it after a change. `makegood validate` checks it against the catalog. The **Agents** page of the web UI shows it, with what each agent has used today.

With `operations`, everything else is refused, and over MCP the agent sees only the tools it may run. The list is about what the agent asks for:

- The checks and compensations of an allowed operation run even if they are not in the list.
- Work that was accepted before you shorten the list goes on. The agent can no longer send such an operation again to read its result, but the transaction still shows it.

To stop new work by an agent, including work that was already accepted, [stop it](concepts.md#stopping-an-agent). Undoing goes on.

### Daily limits

Each limit has `operations` and at least one of `runs`, how often they may run in a day, and `sum`, how much a field of their input may add up to. The day is the calendar day in UTC. [Concepts](concepts.md#limits) says what counts and what happens when a limit is reached.

- All operations that match a limit share it. If several limits match an operation, each needs room for it.
- **Put only operations with the same unit and currency in one limit.** makegood adds up the numbers as they are. If one operation takes cents and another takes euros, give each its own limit.
- A field in `sum` starts with `input.`. Every operation in the limit that agents can see over MCP has to declare it as a number, or as a list with numbers. For a field inside a list, such as `input.items.amount`, all items are added up.
- An operation is refused when an amount is missing, negative or not a number, when a list has no amounts or more than 1000, or when a number has more than 50 characters.
- A new limit counts from the restart on. What ran before under no limit does not count. If you only change the number of a limit, what was used that day still counts.
- Limits and stops belong to the name of a client. A renamed client starts at zero, and a stop stays with the old name. Work that the old name began goes on without limits, and `makegood stop OLDNAME` holds it. Stop the new name as well if it should not work.
- When limited operations start, makegood adds up once what the client has used that day, and other transactions wait meanwhile. With 10,000 counted operations that takes about 0.02 seconds.

## Postgres

`database` is a SQLite file unless it is a Postgres URL. The password must not be in `makegood.yaml`: give the whole URL with `env:` or `file:`, or leave the password out and set `PGPASSWORD` or a `.pgpass` file.

```yaml
database: env:MAKEGOOD_DATABASE   # postgres://makegood@db.internal/makegood?sslmode=verify-full
```

- **One process per schema.** makegood takes a lock in Postgres, and a second process on the same schema refuses to start. If the connection that holds the lock dies, makegood stops at once, so that your service manager can start it again. Every write also checks that no other process has taken over in the meantime. Two processes never write at the same time, which is why this is not yet a way to run several makegood servers side by side.
- **Rights.** At the first start makegood creates its tables in the schema of the URL (`search_path`, normally `public`). The role needs to be able to create tables there, also when an [upgrade](#upgrading) changes the database. Otherwise it only reads and writes them.
- **`synchronous_commit` must be on**, which is the default. Without it, a crash of Postgres can lose a write that makegood already acted on, and a call could be repeated. makegood refuses to start when it is off.
- **Backups.** `pg_dump` while makegood runs, or the backups of your Postgres service. The rules under [Backup](#backup) apply the same way.

Moving an existing SQLite database to Postgres is not supported yet.

## Sweep

[Sweep](concepts.md#sweep) compares makegood's records with what the services have. It is off by default, because it calls your services:

```yaml
sweep:
  every: 1h      # at least 1m; the first run comes after one interval
  limit: 500     # optional, how many recorded resources to look up per operation and run
```

**Before you undo something unknown, check what it is.** An inventory can list things that makegood made but has no ID for, and they show up as unknown. Choose ignore for them. This happens when:

- the operation had no `check` in the catalog when it ran,
- the details of the transaction were [removed](#removing-old-details) before version 0.3,
- a person settled the operation without its ID, and the inventory has no `match`.

With more resources than `limit`, each run takes those that were looked up longest ago. Findings are on the **Sweep** page, where operators and admins decide, and go to the [notifications](#notifications). `makegood sweep` runs it now and prints what is open. The name `sweep` is reserved, so no client or person can have it.

## Web UI

Releases include a page for people at the address in `listen`. People sign in with their name and password and see what waits for them, what agents did, and where it broke. They can approve several steps at once, search and filter all transactions, share a filtered view by its address, and save it as a CSV file. The **Agents** page shows what each agent may run and used today, and [stops](concepts.md#stopping-an-agent) one or all of them. While a stop is in force, every page says so. A session lasts 12 hours and is kept in memory, so a restart signs everyone out.

Programs built with `go install` do not have the page. From a copy of the repository, build it in with Node 22 or newer:

```sh
npm --prefix ui ci
npm --prefix ui run build
go build -tags ui ./cmd/makegood
```

## People

While makegood runs, add the first admin on the server:

```sh
makegood user add alice --role admin
```

It prints a first password, which alice has to replace when signing in. Admins add everyone else in the web UI or with the same command.

| Role | Sees | Decides about | Manages people |
|---|---|---|---|
| `viewer` | everything | nothing | no |
| `approver` | everything | everything, or only the operations you choose, such as `payment.*` | no |
| `admin` | everything | everything | yes |

- An approver with chosen operations decides about a whole transaction (pause, undo, commit) only if all its operations are among them.
- Admins can [stop and start agents](concepts.md#stopping-an-agent). Everyone else sees who is stopped.
- People cannot start work, so nobody approves what they started.
- For large amounts, `second_approval_above` in the [catalog](catalog.md) asks for two different people.
- Changed rights count from the next click. Disabling an account or resetting its password ends its sessions. Accounts are not deleted, because the records name them.
- After five wrong passwords for a name from one address, makegood makes that address wait, longer each time. Behind a proxy all people share one address, and a stranger could lock someone out, unless you set `trusted_proxy`. See [Security](#security).
- Forgotten password: an admin resets it, or `makegood user password NAME` on the server. There is no reset by e-mail.

**Audit log** in the web UI lists every decision of a person and every stop and start of a client, with filters and CSV export. Admins also see changes to accounts there. Unlike the history of a transaction it has no checksums.

There is no single sign-on and no second factor yet.

## Security

- Passwords are stored as salted PBKDF2 hashes. Anyone with the operator token has every right, including over accounts. Keep it on the server.
- makegood listens on localhost by default and has no TLS. Without it, passwords can be read on the way. To reach it from other machines, put a TLS proxy in front and allow requests to take more than 30 seconds. Let it set `X-Forwarded-Proto: https` and pass the `Host` header on, so that the session cookie only travels over TLS and the web UI can tell its own requests from those of other sites.
- Behind that proxy, set `trusted_proxy: true` in `makegood.yaml`. makegood then limits wrong passwords by the last address in `X-Forwarded-For`, so the proxy has to add the address of the client there. Leave it out if makegood can also be reached without the proxy, because anyone could then claim any address.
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

### With Docker

Every release is also an image for amd64 and arm64, with the web UI. It works in `/data`. This writes the configuration to `./makegood`:

```sh
mkdir makegood
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD/makegood:/data" ghcr.io/alpkeskin/makegood:v0.5.0 init
```

In `makegood/makegood.yaml`, set `listen: 0.0.0.0:7979`, because localhost inside a container cannot be reached from outside. Then start it, here for this machine only:

```sh
docker run -d --name makegood --restart unless-stopped --stop-timeout 60 \
  --user "$(id -u):$(id -g)" -v "$PWD/makegood:/data" --env-file credentials \
  -p 127.0.0.1:7979:7979 ghcr.io/alpkeskin/makegood:v0.5.0
docker exec makegood makegood user add alice --role admin
```

The image has neither Node nor Python. To use [MCP servers that run as a program](catalog.md#tools-of-mcp-servers), build an image that adds what they need, or reach them over HTTP.

`credentials` has the environment variables that your catalog names, one `NAME=value` per line. `--stop-timeout` does what `TimeoutStopSec` does above.

### With Kubernetes

One pod with the same image serves the web UI, the API and MCP. In `makegood.yaml`, keep the database on the volume and read the tokens from the environment:

```yaml
listen: 0.0.0.0:7979
database: /data/makegood.db
catalog: catalog.yaml
clients:
  - { name: agent, role: agent, token: "env:AGENT_TOKEN" }
  - { name: operator, role: operator, token: "env:OPERATOR_TOKEN" }
```

Store it with your catalog, and the tokens with the credentials that the catalog names, here `PAYMENT_TOKEN`:

```sh
kubectl create configmap makegood --from-file=makegood.yaml --from-file=catalog.yaml
kubectl create secret generic makegood \
  --from-literal=AGENT_TOKEN="$(openssl rand -hex 32)" \
  --from-literal=OPERATOR_TOKEN="$(openssl rand -hex 32)" \
  --from-literal=PAYMENT_TOKEN="$PAYMENT_TOKEN"
```

Then apply this:

```yaml
apiVersion: apps/v1
kind: StatefulSet
metadata: { name: makegood }
spec:
  serviceName: makegood
  replicas: 1 # never more: one process per database
  selector: { matchLabels: { app: makegood } }
  template:
    metadata: { labels: { app: makegood } }
    spec:
      terminationGracePeriodSeconds: 60 # like TimeoutStopSec above
      securityContext: { runAsNonRoot: true, runAsUser: 65532, fsGroup: 65532 }
      containers:
        - name: makegood
          image: ghcr.io/alpkeskin/makegood:v0.5.0
          args: [serve, --config, /etc/makegood/makegood.yaml]
          envFrom: [{ secretRef: { name: makegood } }]
          ports: [{ containerPort: 7979 }]
          readinessProbe: { httpGet: { path: /, port: 7979 } }
          volumeMounts:
            - { name: config, mountPath: /etc/makegood }
            - { name: data, mountPath: /data }
      volumes: [{ name: config, configMap: { name: makegood } }]
  volumeClaimTemplates:
    - metadata: { name: data }
      spec:
        accessModes: [ReadWriteOnce]
        resources: { requests: { storage: 5Gi } }
---
apiVersion: v1
kind: Service
metadata: { name: makegood }
spec:
  selector: { app: makegood }
  ports: [{ port: 7979 }]
```

There is no default account. Once the pod is ready, add the first admin, who signs in with the printed password and replaces it:

```sh
kubectl rollout status statefulset/makegood
kubectl exec makegood-0 -- makegood user add alice --role admin --config /etc/makegood/makegood.yaml
kubectl port-forward service/makegood 7979   # then open http://127.0.0.1:7979
```

- Agents in the same namespace use `http://makegood:7979/mcp`. For people, put an Ingress with TLS in front, as described under [Security](#security).
- Use a block storage volume, not NFS, where SQLite's locks are not reliable.
- After changing the configuration or the catalog, run `kubectl rollout restart statefulset/makegood`.

### Stopping and logs

On `SIGTERM` makegood starts nothing new and waits for calls in progress, up to their timeout. Set `TimeoutStopSec` above your longest one. If it is killed anyway, those calls are unknown at the next start and are settled by the usual rules.

Logs are JSON lines on standard error. Each line about a transaction has `transaction_id`, and `operation_id` where it applies.

## Watching

### Notifications

makegood can write to Slack when something needs a person, with a link to the question. Admins set this up in the web UI under **Notifications**: create an [incoming webhook](https://api.slack.com/messaging/webhooks) in Slack, paste its address, and choose which operations the channel hears about and how often it is reminded. Changes count at once. The same page shows whether messages arrive and sends a test.

- Messages name the task, the client and the operation, and give the reason when a decision is needed, which can quote the answer of another system. They never contain inputs.
- If a message cannot be delivered, makegood tries again until it can, at most five minutes apart, also after a restart. Questions answered in the meantime are left out. In rare cases a message arrives twice.
- A new channel starts with what comes up from then on. With reminders it also hears about what was open already.
- The address of a Slack webhook is a secret. It is stored in the database in plain form and never shown again, apart from its last four characters.

Other programs can get the same as a webhook. Because makegood then sends requests to any address, also inside your network, only whoever runs the server can set it, in `makegood.yaml`:

```yaml
public_url: https://makegood.example.com   # where people open the web UI
notify:
  - name: pager
    url: env:PAGER_URL
    secret: env:PAGER_SECRET       # optional
    operations: ["payment.*"]      # optional, only questions about these
    remind_after: 4h               # optional, again for as long as nobody answers
```

A webhook gets JSON: `{"id", "type", "questions": [...]}`, where `type` is `questions`, `reminder`, `findings` or `test`. Each question has `kind` (`approval` or `decision`), `transaction_id`, `task`, `client`, `operation_id`, `operation`, `approvals`, `reason`, `waiting_since` and `link`; empty ones are left out. A message of type `findings` has `findings` from [sweep](#sweep) instead, each with `kind` (`still_there`, `missing`, `unknown` or `duplicate`), `operation`, `resource_id`, `other_id`, `transaction_id` and `link`. With a `secret`, the header `Makegood-Signature: t=TIME,v1=HEX` carries the HMAC-SHA256 of `TIME.BODY`.

### Metrics

`GET /metrics` is in the Prometheus format. Give Prometheus the token of a client with role `viewer`. Worth an alert:

| Metric | When |
|---|---|
| `makegood_oldest_question_seconds` | a question waits longer than you accept. It also rises while a transaction is paused or its client is stopped |
| `makegood_notification_failures` | above 0 for a while: messages do not arrive |
| `makegood_calls_total{outcome="unknown"}` | rises: a service stops answering |

`makegood_transactions` counts transactions by state, and `makegood_calls_seconds_total` is the time spent in calls.

`makegood list --state requires_attention` and `--state waiting` show what needs a person in a terminal.

## Removing old details

By default makegood keeps everything. With

```yaml
retention_days: 365
```

it removes the details of a transaction that many days after it ended: inputs, outputs, calls, history and metadata. The key, the state and the values of `unique` stay, so nothing can run a second time because its record was cleaned up. The audit log stays too, including the reasons people gave. So does what counted towards a [daily limit](#daily-limits): the client, the day, the operation and the summed amounts. This cannot be undone, and backups still have the details.

## Backup

For Postgres, see [Postgres](#postgres). For SQLite, stop makegood and copy `makegood.db` together with `makegood.db-wal` if it exists, or take a snapshot of the disk. While makegood runs, other programs cannot open the database.

After restoring an old backup, makegood does not know about calls made since then and could repeat them. Review unfinished transactions on a copy before you start it.

## Upgrading

Stop, replace the program, start. Until version 1.0, read the release notes first.

Make a backup before. A newer version may change the database when it starts, and the older one then refuses to open it.

Versions 0.4 and 0.5 change the database at their first start, on SQLite and on Postgres. After that, the only way back is the backup. You can go from 0.3 to 0.5 directly.
