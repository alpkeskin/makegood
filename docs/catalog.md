# Catalog reference

The catalog lists the operations agents may run. `makegood validate` checks it, and makegood refuses to start with a catalog that has mistakes.

An excerpt; the operations it refers to (`ticket.find`, `ticket.close`) are defined the same way:

```yaml
operations:
  ticket.create:
    description: Open a support ticket.
    effect: compensatable
    input:
      type: object
      required: [ref, title]
      properties: { ref: { type: string }, title: { type: string } }
    request:
      method: POST
      url: https://api.example.com/tickets
      bearer: env:TICKET_TOKEN
      json: { ref: "${input.ref}", title: "${input.title}" }
    output: { id: "${response.id}" }
    check: { operation: ticket.find, input: { ref: "${input.ref}" }, found: output.id, settle: 2m }
    compensate: { operation: ticket.close, input: { id: "${output.id}" } }
```

Changes take effect after a restart. Work in progress keeps the definition it was accepted with.

## Fields

| Field | Meaning |
|---|---|
| `description` | Shown to agents as the tool's description. |
| `effect` | `none`, `reversible`, `compensatable` or `irreversible`. Without it the effect is treated as unspecified, which is as strict as irreversible. `reversible` and `compensatable` need `compensate`. |
| `input` | A JSON Schema (draft 2020-12) for the input. Defaults at the top level are filled in. |
| `request` | The HTTP call. See [Request](#request). |
| `tool` | A tool on an MCP server, in place of `request`. See [Tools of MCP servers](#tools-of-mcp-servers). |
| `output` | The fields to keep from the response. Nothing else of it is stored. |
| `idempotency` | `header` names the header for the key, `ttl` is how long the service remembers it. makegood makes the key and never uses it after `ttl`. A request that certainly did not take effect gets a new key when it is sent again after `ttl`, or when a person asks for the retry. |
| `safe_to_repeat` | `true` if doing it twice is the same as doing it once. |
| `check` | How to find out whether it happened. `operation` must have `effect: none`. `found` names the output that proves it; null, `false`, `0` and anything empty mean "not there". If the service answers 404 for something that is not there, give the check operation `status: { 404: applied }`; otherwise a 404 counts as a failed check, and after `max_attempts` of them a person has to decide. The check must declare every output of the operation it checks. `settle` is the longest time until a lost request has taken effect and shows up in the check's lookup. **If it is too short, a duplicate is possible.** See [Choosing settle](#choosing-settle). |
| `check.list` | For services that can only list, not look up one thing. See [Searching a list](#searching-a-list). |
| `inventory` | Optional, for [sweep](concepts.md#sweep). An operation that lists what exists at the service. See [Inventory](#inventory). |
| `compensate` | The operation that counteracts this one. Its input can use `input` and `output`. The check must not find what compensate removed: a check that still finds an undone effect says it is still there. |
| `unique` | At most one live or successful run per value. The value is free again when the operation failed or was compensated, but not when somebody removes the result directly at the service. See [Duplicates](concepts.md#duplicates). |
| `approval_above` | Input fields and limits, such as `{ input.amount: 500 }`. A person approves above the limit, and also when the field is missing or not a number. For a field inside a list, such as `input.items.amount`, every item is compared, not their sum. It looks at one operation at a time. For a total per day, see [daily limits](self-hosting.md#daily-limits). |
| `second_approval_above` | Like `approval_above`, but two different people have to approve, such as `{ input.amount: 10000 }`. |
| `retry` | `max_attempts` (default 3), `initial` (1s) and `max` (1m). The wait doubles each time. |
| `timeout` | For one attempt. Default 30s. |
| `status` | Changes what a status code means, such as `{ 404: applied }`. Values: `applied`, `not_applied`, `rejected`, `unknown`. |
| `reply` | Rules for a reply that says it succeeded but refuses in its body. See [Reading the body](#reading-the-body). |
| `sensitive` | Fields to hide in API replies and tools, such as `[input.email, output.token]`. They are still stored in the database. |
| `expose` | Operations used only as a check, a compensation or an inventory are hidden from agents over MCP. `true` shows them. |

`approval_above`, `second_approval_above` and `unique` apply when an operation runs forward, not when it compensates another.

### Choosing settle

`settle` has to cover everything between sending a request and the check being able to see its effect:

- the client's timeout, since a request can still arrive after makegood stopped waiting,
- plus the longest time the service can work on one request, such as a proxy timeout or PHP's `max_execution_time`,
- plus any lag of the lookup behind the write, such as a read replica or a queue.

A "not found" before then means nothing. If the service gives no bound for one of these, declare no `check`: a lost reply then goes to a person, which is better than a duplicate.

### Reading the body

Some services answer 200 and put a refusal in the body. Without `reply` makegood counts such an answer as succeeded. With it, the first rule that matches decides. A rule matches when every field in `present` is there, every field in `absent` is not, and every field in `equals` has its value:

```yaml
  erp.order.create:
    # ... request and output as usual
    reply:
      - present: ["${response.order_no}", "${response.error}"]   # refused, but the order may exist
        outcome: unknown
      - present: ["${response.error}"]
        outcome: rejected
```

A service that answers `{"ok": false}` when it refuses, and only then:

```yaml
    reply:
      - absent: ["${response.ok}"]
        outcome: rejected
```

A service that answers with a state:

```yaml
    reply:
      - equals: { "${response.status}": FAILED }
        outcome: rejected
```

`equals` compares exactly: `FAILED` is not `failed`, and `"7"` is not `7`. Numbers are equal when their values are, so `7` is `7.0`. For several values, write one rule for each.

- "There" means what it means for `found`: not missing, null, `false`, `0` or empty.
- Rules are read only for a reply that would otherwise count as succeeded, including a code that `status` made `applied`. On a check with `status: { 404: applied }`, a rule that matches the body of that 404 turns every "not there" into no answer. `outcome` is `rejected`, `not_applied` or `unknown`, never `applied`: a rule cannot make a failure look like a success.
- `rejected` and `not_applied` say that nothing happened. If that is wrong, `rejected` leaves an effect that nobody undoes, and `not_applied` sends the request again. If you are not sure, say `unknown`: makegood then settles it as any unknown outcome, with the key, the check or a person.
- A body that is not JSON matches no rule. If the operation has an effect and declares an `output`, makegood counts such a reply as unknown, because it may be a proxy's maintenance page. `status: { 200: applied }` makes it count as succeeded. Without an `output`, any 2xx counts as succeeded, a maintenance page too, so declare one if the service returns something. A rule with `absent` also needs a JSON object or list: a body that is `null`, a number or text says nothing about missing fields.
- Rules work the same for tools of MCP servers. There, a reply that is not JSON still counts as succeeded.

### A check must recognise this one action

Look for something that only this action has, such as a reference the caller makes up. In the example that is `ref`. If the check looked for the title, it could find another customer's ticket with the same title. makegood would take that ticket for the lost one, and a rollback would close it. For the same reason, do not use `allow_repeat` with an operation whose check cannot tell the two apart.

### Searching a list

Some services, such as Slack, have no way to look up one thing. The check then reads a list and searches it:

```yaml
  slack.message.post:
    # ... request, output and compensate as usual
    check:
      operation: slack.message.list
      input: { channel: "${input.channel}", after: "${sent.after}", before: "${sent.before}" }
      list:
        items: output.messages                               # where the list is
        more: output.more                                    # says that the list was cut off
        match: { metadata.event_payload.ref: "${input.ref}" } # field of an item, and the value it must have
        output: { ts: ts }                                   # output of this operation, and the field of the item
      found: output.ts
      settle: 1m
```

- **"Not in the list" counts only when the list is complete.** If `more` says that there is more, or the list is missing, the check has failed. After `max_attempts` of those, a person decides.
- **The reply has to say it.** `false`, null or empty in the field behind `more` means that nothing was cut off. If the field is missing, nobody knows, and the check has failed. For a service that leaves the field out on the last page, a lost request therefore ends with a person.
- For a service that returns a bare list, ask for 100 items and declare `more: "${response.99.id}"` in the listing: item 100 exists only when the page is full.
- `match` needs at least one field, and every field has to be equal. Numbers are compared by value. If a value of `match` is empty, the operation is refused before it is sent. Match on a plain reference that the service stores unchanged: one that it shortens or escapes is not found, and the work is repeated.
- `doubt` is optional: values of a field with which a match proves nothing, such as `{ status: [failed, canceled] }`. If only such items match, the check has failed.
- `list.output` has to name every `output` of the operation, and the one in `found`.
- `${sent.after}` and `${sent.before}` are the time in which the effect can have appeared, in Unix seconds: from 5 minutes before the first request to `settle` plus 5 minutes after the last one. Use them if the service can filter by time, so that a busy list is not cut off. **The 5 minutes are for clocks that differ.** If the clocks of makegood and the service are further apart, an effect can be missed and repeated.
- One page is read, up to 1 MiB. Ask for as many items as fit.

### Inventory

With `inventory`, [sweep](concepts.md#sweep) also finds what makegood has no record of:

```yaml
  server.create:
    # ... request, output, check and compensate as usual
    inventory:
      operation: server.list     # effect: none, and needs no input
      items: output.items        # its output that holds the list
      id: id                     # the field of an item to compare with the check's found
      match: { name: name }      # optional: field of an item, then input of the check

  server.list:
    effect: none
    request: { method: GET, url: "https://api.example.com/servers?tag=makegood" }
    output: { items: "${response.servers}" }
```

- **List only what makegood makes.** Otherwise everything that others made shows up as unknown. If the service has tags or labels, send a fixed one in the `request` that creates, and filter the list by it.
- **Only one page is read.** Ask for the largest page the service allows. What is on later pages is not seen.
- With `match`, an extra item that answers to the same check as a recorded one is reported as a duplicate. Without it, it is reported as unknown.

## Request

| Field | Meaning |
|---|---|
| `method` | `GET`, `HEAD`, `POST`, `PUT`, `PATCH` or `DELETE` |
| `url` | `http` or `https`. The host must be written out. Values in the path and query are escaped. |
| `bearer` | `env:NAME`, sent as `Authorization: Bearer` |
| `headers` | Text or `env:NAME`. Headers that look like credentials must use `env:`. |
| `json` or `form` | The body |

Redirects are not followed. Responses are read up to 1 MiB.

## Tools of MCP servers

Tools that you already use through MCP can be operations too. Agents then call them through makegood, which holds the credentials:

```yaml
servers:
  tickets: { url: "https://mcp.example.com/mcp", bearer: env:TICKETS_TOKEN }
  files: { command: [npx, -y, some-mcp-server], env: { API_KEY: env:FILES_KEY } }

operations:
  ticket.create:
    effect: compensatable
    input:
      type: object
      required: [ref, title]
      properties: { ref: { type: string }, title: { type: string } }
    tool: { server: tickets, name: create_ticket }
    output: { id: "${response.id}" }
    check: { operation: ticket.find, input: { ref: "${input.ref}" }, found: output.id, settle: 2m }
    compensate: { operation: ticket.close, input: { id: "${output.id}" } }
```

| Field | Meaning |
|---|---|
| `servers.NAME.url` | A server over streamable HTTP, with `bearer` and `headers` as in a request. OAuth sign-in is not supported. |
| `servers.NAME.command` | A program to start, with its arguments. It gets the variables in `env` and basics such as `PATH` and `HOME`, but not the credentials of other services. |
| `tool.server`, `tool.name` | Which tool to call |
| `tool.arguments` | What to send. The whole input if left out. |
| `tool.on_error` | What it means when the tool reports an error: `unknown` (default), `rejected` or `not_applied`. |

`${response}` is the tool's structured result, or its text. Text that is JSON can be looked into, such as `${response.id}`. A check needs JSON, because makegood cannot tell "no results" from a result in words.

**A tool's error does not prove that nothing happened.** The tool may have failed halfway, so the outcome is unknown until a check answers it or a person does. Set `on_error: rejected` only if the tool reports errors before it changes anything.

Every call opens its own session. A server started with `command` starts each time, inside `timeout`, and forgets what it kept in memory. `idempotency` and `status` need a `request`.

### Write a draft

`makegood import` asks a server for its tools and writes a catalog for them:

```sh
makegood import tickets --url https://mcp.example.com/mcp --bearer env:TICKETS_TOKEN > tickets.yaml
makegood import files --env API_KEY=env:FILES_KEY -- npx -y some-mcp-server > files.yaml
```

The draft is valid, but not finished. MCP does not say what to do after a lost reply, or how to undo something. Delete the operations you do not need, then add `effect`, `check` and `compensate` to those that change something. Until then, their lost replies wait for a person and a rollback cannot undo them. Where a server claims that a tool only reads, the draft says `effect: none`. Check that claim.

## Several files

`catalog` in `makegood.yaml` can be a list, such as `catalog: [catalog.yaml, tickets.yaml]`. The files are read as one catalog and can refer to each other. No operation or server can be defined twice.

## Templates

`${input.payment}` looks up a value. A template that is the whole text keeps the value's type, so `"${input.amount}"` sends a number. There are no functions or conditions. A template can only use an input that is required or has a default, so a missing value is found when the catalog is loaded.

Write dates and very large numbers in quotes, such as `"2024-06-01"`. YAML would change them, so makegood refuses them without quotes.

## Names

Use letters, digits, `_` and `-`, with dots between parts. MCP does not allow dots, so `ticket.create` becomes the tool `ticket_create`.

## Ready-made: GitHub

[`catalogs/github.yaml`](../catalogs/github.yaml) opens and reads issues and writes comments. Download it next to your catalog, set `GITHUB_TOKEN`, and add it in `makegood.yaml`:

```yaml
catalog: [catalog.yaml, github.yaml]
```

GitHub offers no safe way to repeat these, so a lost reply waits for a person. A rollback closes the issue and deletes the comment. The comments at the top of the file say which token it needs and how it was tested.

## Ready-made: WordPress

[`catalogs/wordpress.yaml`](../catalogs/wordpress.yaml) creates posts and pages. Replace the site in it with yours, set `WORDPRESS_AUTHORIZATION` from an application password as the file explains, and add it to `catalog` like the GitHub one.

WordPress has no idempotency keys, so a lost reply is settled by looking for the slug. A rollback moves the post or page to the trash. Check that `settle` covers how long your site can take for one request.

## Ready-made: Slack

[`catalogs/slack.yaml`](../catalogs/slack.yaml) posts messages in channels. Slack has no idempotency keys, so every message carries a reference in its metadata, and a lost reply is settled by [searching](#searching-a-list) the channel for it. A rollback deletes the message. The file says which rights the app needs and what was not tried.

## Ready-made: Stripe

[`catalogs/stripe.yaml`](../catalogs/stripe.yaml) refunds payments. It uses Stripe's idempotency keys and, when Stripe repeats a stored error, looks for the refund. The [guide](guides/stripe-refunds.md) goes from the key to a connected agent.

## Ready-made: Hetzner Cloud

[`catalogs/hetzner.yaml`](../catalogs/hetzner.yaml) creates servers and deletes them on a rollback. It has an `inventory`, so [sweep](concepts.md#sweep) finds servers that were left behind. See the [guide](guides/cloud-servers.md).

These three were written from the documentation of each service and tested with stand-ins, not yet with the services themselves. If you miss one, [ask for it](https://github.com/alpkeskin/makegood/issues/new?template=catalog.yml) or [add it](../CONTRIBUTING.md#a-catalog-for-another-service).
