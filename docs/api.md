# HTTP API and MCP

Every request needs `Authorization: Bearer TOKEN`. (The web UI uses a session cookie instead, which `/mcp` does not accept.) **Agent** tokens run operations and see only their own transactions. **Operator** tokens see everything, make the decisions meant for people and manage accounts. **Viewer** tokens see everything and change nothing.

Below, "people" means an operator token, or an admin or approver who is signed in. An approver can be limited to some operations.

## HTTP

Bodies are JSON, up to 1 MiB. Unknown fields are refused.

| Request | Who | Purpose |
|---|---|---|
| `POST /v1/transactions` | agent, operator | Begin, or submit with `operations` |
| `POST /v1/preview` | agent, operator | What a request would do, without doing it. See [Preview](#preview) |
| `GET /v1/transactions` | all | List, newest first. See [Listing](#listing) |
| `GET /v1/transactions/{id}` | all | Show one |
| `POST /v1/transactions/{id}/operations` | agent, operator | Run an operation in an interactive transaction |
| `POST /v1/transactions/{id}/commit` | agent, people | Finish. Body: `{"accept_failed": ["op2"]}` if needed |
| `POST /v1/transactions/{id}/cancel`, `/compensate` | agent, people | Stop and undo |
| `POST /v1/transactions/{id}/pause`, `/resume` | people | Hold and continue |
| `POST /v1/transactions/{id}/operations/{op}/approve` | people | Answers with the transaction still waiting if a second person has to approve |
| `POST /v1/transactions/{id}/operations/{op}/reject` | people | Body: `{"reason": "..."}` |
| `POST /v1/transactions/{id}/operations/{op}/retry` | people | Try a failed operation or compensation again |
| `POST /v1/transactions/{id}/operations/{op}/resolve` | people | Body: `{"outcome": "applied", "output": {...}}`. Outcomes: `applied`, `not_applied`, `compensated`, `kept` |
| `GET /v1/transactions/{id}/events` | all | History. `intact` is false if it was changed afterwards |
| `GET /v1/events?after=&limit=` | all | Events of all transactions. Pass `next` as `after` to continue |
| `GET /v1/audit` | not agents | Decisions of people, and stops and starts of clients, newest first. Takes `by`, `type` (several with commas), `q`, `since`, `until`, `limit` and `offset` |
| `GET /v1/users`, `POST /v1/users` | operator, admin | List people, or add one: `{"name": "ann", "role": "approver", "operations": ["payment.*"]}`. The answer has the first password |
| `PATCH /v1/users/{name}` | operator, admin | Change `role`, `operations` or `disabled` |
| `POST /v1/users/{name}/password` | operator, admin | Replace the password. The answer has the new one |
| `GET /v1/channels` | operator, admin | Where notifications go, and whether they arrive |
| `POST /v1/channels` | operator, admin | Add a Slack channel: `{"name": "#refunds", "url": "https://hooks.slack.com/services/...", "link": "https://makegood.example.com", "operations": ["payment.*"], "remind_after": "4h"}`. The last two are optional |
| `PATCH /v1/channels/{name}`, `DELETE /v1/channels/{name}` | operator, admin | Change or remove a Slack channel |
| `POST /v1/channels/{name}/test` | operator, admin | Send a test message |
| `GET /v1/sweep?state=&limit=&offset=` | not agents | The last [sweep](concepts.md#sweep) and its findings, open ones first. `state` is a comma-separated list of `pending`, `open`, `resolved`, `gone`. Each finding lists the `decisions` it takes. For a duplicate, `matched_by` says how it was found: `check` or `inventory`. 404 `sweep_off` when sweep is not configured |
| `POST /v1/sweep/run` | operator, admin | Run sweep now and wait for it |
| `POST /v1/sweep/findings/{id}/{decision}` | operator, admin | `ignore`, `undo` or `acknowledge`. Undo opens a transaction of the client `sweep`, keyed `sweep-{id}`, that runs the compensation for the found ID; asking twice returns the same one |
| `GET /v1/clients` | not agents | The clients, with their limits and stops. See [Clients](#clients) |
| `POST /v1/clients/{name}/stop` | operator, admin | [Stop](concepts.md#stopping-an-agent) an agent or an operator, or everyone with `*` as the name. Body: `{"reason": "..."}`, optional |
| `POST /v1/clients/{name}/start` | operator, admin | Lift that stop |
| `GET /metrics` | not agents | Prometheus metrics |

### Begin

```json
{
  "key": "refund-order-123",
  "metadata": {"case": "7"},
  "parent_id": "tx_...",
  "idle_timeout": "15m",
  "on_failure": "compensate",
  "on_compensation_failure": "continue",
  "operations": [
    {"id": "ticket", "operation": "ticket.create", "input": {"title": "x"}},
    {"id": "note", "operation": "ticket.note", "input": {"ticket": "${operations.ticket.output.id}"}, "depends_on": ["ticket"]}
  ]
}
```

Everything is optional. Without `operations` the transaction is interactive. The answer is `201` for a new transaction and `200` for an existing one with the same key. In a submitted transaction `${` in an input always starts a template.

### Preview

Takes the same body as a transaction with `operations`. An operator can add `"client": "support-bot"` to see it as that client.

```json
{
  "ok": false,
  "problems": [{"code": "limit_reached", "message": "...", "operation_id": "op1"}],
  "operations": [{
    "id": "op1", "operation": "payment.refund", "effect": "irreversible",
    "input": {"payment": "p1", "amount": 250},
    "input_known": true,
    "approvals": 1,
    "request": {"method": "POST", "url": "https://api.example.com/refunds", "headers": {"Authorization": "Bearer env:PAY_TOKEN"}, "body": {"amount": 250}},
    "lost_reply": ["key", "person"],
    "undo": ""
  }]
}
```

- The answer is `200` also when the real request would be refused; `ok` says it. `problems` has the codes of the real request, for all operations at once. Wrong IDs, repeats inside the request and wrong dependencies are the exception: only the first is named.
- `lost_reply` is what is tried in turn: `key` and `repeat` send again, `check` looks at the service, `person` waits for a decision.
- With `"input_known": false` the input needs the result of an earlier operation. `approvals` and `request` are then missing, and limits and `unique` were not looked at.
- `request` is only for operators. For a tool of an MCP server it has `server`, `tool` and `arguments`.
- A limit is compared with today's use and the operations before it in the same request, also those that still need an approval.
- If the `key` already belongs to a transaction with the same content, nothing new would start. The answer then has only its `transaction_id` and `guidance`.

### Run an operation

```json
{"id": "step-1", "operation": "ticket.create", "input": {"title": "x"}, "allow_repeat": false}
```

The answer comes when the operation is finished, needs a person, or after 30 seconds. Check `operation.state`. When `operation.guidance` is present, it says what to do, and above all what not to do.

Sending an operation again that is already recorded returns its result. It is refused while the client is stopped and the transaction is unfinished (`409`, `stopped`), and after the client lost the right to run it (`403`, `forbidden`). `GET /v1/transactions/{id}` still shows the result.

An operation with `repeats` did the same as earlier work of this client: `{"transaction_id": "tx_...", "key": "order-1", "operation_id": "op1", "state": "SUCCEEDED"}`, with the state it had then. See [Repeats](concepts.md#repeats).

### Decisions

For people, a transaction and its operations carry `decisions`: what the one who asks can do at this moment. Where several people have to approve, `approvals` says how many and `approved_by` who already did. On a transaction they are `commit`, `compensate`, `pause` and `resume`. On an operation they are `approve`, `reject` and `retry`, or an `outcome` for `resolve`. `outputs` names the values that `applied` needs. A list has them only with `operations=true`. They can be out of date by the time you answer; makegood then refuses with `409`.

### Clients

`GET /v1/clients` answers:

```json
{
  "clients": [
    {
      "name": "support-bot",
      "role": "agent",
      "operations": ["ticket.*", "payment.refund"],
      "stopped": {"client": "support-bot", "by": "operator", "reason": "refunds look wrong", "at": "2026-12-22T16:09:50.109382Z"},
      "limits": [
        {"operations": ["payment.refund"], "runs": 50, "runs_used": 1, "sum": {"input.amount": 500}, "sum_used": {"input.amount": 300.1}}
      ]
    },
    {"name": "operator", "role": "operator"}
  ],
  "everyone": {"client": "*", "by": "operator", "at": "2026-12-22T16:09:50.127362Z"}
}
```

`runs_used` and `sum_used` are for today in UTC. `stopped` is there while the client is stopped by name, and `everyone` while all are. Without `operations` a client is not limited to some. A client without a `role` is stopped, but no longer in the configuration.

A stop answers `{"in_progress": 2}`: how many calls were still being made, without checks. If `in_progress` is missing, the client is stopped, but the calls could not be counted. Stopping a client again changes nothing: who stopped it first and why stays.

### Listing

`GET /v1/transactions` takes these, all optional:

| Parameter | Meaning |
|---|---|
| `state` | One state, or several with commas: `failed,partially_failed` |
| `q` | Part of the key, the ID, an operation's name or a metadata value |
| `client` | One client. Agents always see only their own |
| `since`, `until` | When it was created, such as `2026-01-31T00:00:00Z`. `until` itself is not included |
| `sort` | `created`, `task` (the key), `client` or `duration`, with `-` in front for the reverse. `-created` if left out |
| `limit`, `offset` | Up to 500, 100 if left out, and how many to skip |
| `before` | Only those older than this ID. To read everything, pass the last ID of each page: unlike `offset`, new transactions do not move the pages |
| `operations=true` | Include their operations |
| `for_me=true` | Only those with a question that you can answer, with their operations. `counts` ignores it |
| `counts=true` | Add `counts`: how many match in each state. It ignores `state` |

### Errors

```json
{"error": {"code": "duplicate_operation", "message": "...", "operation_id": "op1", "operation": {"...": "the earlier result"}}}
```

`unique_conflict` also has `operation`, with `transaction_id` and `key` of the transaction it is in, if the client may see that one. There, `operation_id` is the refused operation. All three are missing when the work belongs to another client. Only `operation` is missing when the details were [removed](self-hosting.md#removing-old-details).

| Status | Codes |
|---|---|
| 400 | `invalid_request`, `invalid_input`, `invalid_operation`, `invalid_resolution`, `unknown_operation`, `output_needed`, `invalid_password`, `wrong_password` |
| 401, 403 | `unauthorized`, `forbidden`, `password_change_needed` |
| 404 | `not_found`, `transaction_not_found`, `operation_not_found`, `user_not_found`, `channel_not_found`, `client_not_found` |
| 409 | `key_conflict`, `operation_conflict`, `duplicate_operation`, `unique_conflict`, `operation_failed`, `operation_unfinished`, `not_failed`, `nothing_to_commit`, `outcome_unknown`, `not_awaiting_approval`, `already_approved`, `not_retryable`, `nothing_to_resolve`, `requires_attention`, `transaction_paused`, `transaction_committed`, `transaction_stopping`, `transaction_finished`, `too_many_operations`, `name_taken`, `own_account`, `limit_reached`, `stopped`, `not_stopped` |
| 413 | `too_large` |
| 429 | `too_many_attempts` |
| 500 | `internal`, `stop_not_saved` |
| 502 | `delivery_failed` |

## MCP

The endpoint is `/mcp`, over streamable HTTP, with the same tokens.

| Tool | Purpose |
|---|---|
| `makegood_begin` | Start a transaction, or find it again by `key`. `guidance` then says how to go on |
| `makegood_status` | Show it |
| `makegood_commit` | Finish it |
| `makegood_rollback` | Stop and undo it |
| `makegood_preview` | Say what an operation would do, without doing it. Takes `operation` and `input`, needs no transaction and never shows the request |
| one per operation that the client [may run](self-hosting.md#what-an-agent-may-run) | Takes `transaction_id` and `input`, and optionally `operation_id` and `allow_repeat` |

Approvals and other human decisions are never offered as tools, whatever the token.

Give the client a timeout above 30 seconds, because an operation can take that long to answer.
