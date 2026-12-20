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
| `request` | See below. |
| `output` | The fields to keep from the response. Nothing else of it is stored. |
| `idempotency` | `header` names the header for the key, `ttl` is how long the service remembers it. makegood makes the key and never uses it after `ttl`. A request that certainly did not take effect gets a new key when it is sent again after `ttl`, or when a person asks for the retry. |
| `safe_to_repeat` | `true` if doing it twice is the same as doing it once. |
| `check` | How to find out whether it happened. `operation` must have `effect: none`. `found` names the output that proves it; null, `false`, `0` and anything empty mean "not there". If the service answers 404 for something that is not there, give the check operation `status: { 404: applied }`; otherwise a 404 counts as a failed check, and after `max_attempts` of them a person has to decide. The check must declare every output of the operation it checks. `settle` is the longest time a lost request can still take effect. **If it is too short, a duplicate is possible.** |
| `compensate` | The operation that counteracts this one. Its input can use `input` and `output`. |
| `unique` | At most one live or successful run per value. The value is free again when the operation failed or was compensated. |
| `approval_above` | Input fields and limits, such as `{ input.amount: 500 }`. A person approves above the limit, and also when the field is missing or not a number. For a field inside a list, such as `input.items.amount`, every item is compared, not their sum. |
| `second_approval_above` | Like `approval_above`, but two different people have to approve, such as `{ input.amount: 10000 }`. |
| `retry` | `max_attempts` (default 3), `initial` (1s) and `max` (1m). The wait doubles each time. |
| `timeout` | For one attempt. Default 30s. |
| `status` | Changes what a status code means, such as `{ 404: applied }`. Values: `applied`, `not_applied`, `rejected`, `unknown`. |
| `sensitive` | Fields to hide in API replies and tools, such as `[input.email, output.token]`. They are still stored in the database. |
| `expose` | Operations used only as a check or compensation are hidden from agents over MCP. `true` shows them. |

### A check must recognise this one action

Look for something that only this action has, such as a reference the caller makes up. In the example that is `ref`. If the check looked for the title, it could find another customer's ticket with the same title. makegood would take that ticket for the lost one, and a rollback would close it. For the same reason, do not use `allow_repeat` with an operation whose check cannot tell the two apart.

`approval_above`, `second_approval_above` and `unique` apply when an operation runs forward, not when it compensates another.

## Request

| Field | Meaning |
|---|---|
| `method` | `GET`, `HEAD`, `POST`, `PUT`, `PATCH` or `DELETE` |
| `url` | `http` or `https`. The host must be written out. Values in the path and query are escaped. |
| `bearer` | `env:NAME`, sent as `Authorization: Bearer` |
| `headers` | Text or `env:NAME`. Headers that look like credentials must use `env:`. |
| `json` or `form` | The body |

Redirects are not followed. Responses are read up to 1 MiB.

## Templates

`${input.payment}` looks up a value. A template that is the whole text keeps the value's type, so `"${input.amount}"` sends a number. There are no functions or conditions. A template can only use an input that is required or has a default, so a missing value is found when the catalog is loaded.

Write dates and very large numbers in quotes, such as `"2024-06-01"`. YAML would change them, so makegood refuses them without quotes.

## Names

Use letters, digits, `_` and `-`, with dots between parts. MCP does not allow dots, so `ticket.create` becomes the tool `ticket_create`.

## Example: Stripe refunds

Stripe takes form bodies and remembers idempotency keys. This has not been tested against Stripe; check its documentation for the current key lifetime.

```yaml
operations:
  stripe.refund:
    effect: irreversible
    input:
      type: object
      required: [payment_intent, amount]
      properties: { payment_intent: { type: string }, amount: { type: integer, minimum: 1 } }
    request:
      method: POST
      url: https://api.stripe.com/v1/refunds
      bearer: env:STRIPE_SECRET_KEY
      form: { payment_intent: "${input.payment_intent}", amount: "${input.amount}" }
    output: { id: "${response.id}" }
    idempotency: { header: Idempotency-Key, ttl: 23h }
    unique: "${input.payment_intent}"
```
