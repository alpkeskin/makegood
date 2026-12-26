# Let an agent refund Stripe payments

The danger with refunds is the lost reply: Stripe has made the refund, the connection drops, the agent sees an error and refunds again. In this guide an agent can refund up to a daily amount, larger refunds wait for a person, and a lost reply does not lead to a second one.

The catalog was written from Stripe's documentation and tested with a stand-in, not with Stripe itself. Use a test mode key until you have seen it work.

## 1. Set it up

With makegood [installed](../quickstart.md#1-install):

```sh
makegood init refunds
cd refunds
curl -fsSLO https://raw.githubusercontent.com/alpkeskin/makegood/main/catalogs/stripe.yaml
export STRIPE_SECRET_KEY=rk_test_...
```

Create the key in Stripe as a restricted key that may write refunds and nothing else. The agent never sees it.

In `makegood.yaml`, use the new catalog and say what the agent may do:

```yaml
listen: 127.0.0.1:7979
database: makegood.db
catalog: stripe.yaml
clients:
  - name: support-bot
    role: agent
    token: file:agent.token
    operations: ["stripe.refund.create"]
    daily_limits:
      - operations: ["stripe.refund.create"]
        runs: 20
        sum: { input.amount: 20000 }   # 200.00, in cents
  - name: operator
    role: operator
    token: file:operator.token
```

Amounts are added up as they are. If you refund in several currencies, read [daily limits](../self-hosting.md#daily-limits) first.

```sh
makegood validate
makegood serve
```

## 2. Look before the agent acts

In a second terminal, in the same directory, ask what a refund would do. This sends nothing to Stripe:

```sh
makegood preview stripe.refund.create --as support-bot \
  --input '{"payment_intent":"pi_123","amount":25000,"ref":"ticket-812"}'
```

```text
stripe.refund.create  irreversible
  input       {"payment_intent":"pi_123","amount":25000,"ref":"ticket-812"}
  request     POST https://api.stripe.com/v1/refunds
  ...
  approval    one person
  lost reply  send again with the same key, then look for it at the service, then ask a person
  undo        not possible
  problem     limit_reached: the daily limit of 20000 for input.amount is reached: 0 used, 25000 asked for; it starts again at 00:00 UTC
```

A refund of 2500 passes. Above 10000 a person has to approve; change `approval_above` in `stripe.yaml` to move that line.

## 3. Connect the agent

```sh
claude mcp add --transport http makegood http://127.0.0.1:7979/mcp \
  --header "Authorization: Bearer $(cat agent.token)"
```

The agent gets the tool `stripe_refund_create`. There are [examples](../../examples/README.md) for other frameworks.

`ref` names this one refund, such as the number of the support ticket. Tell the agent where to take it from. The same `ref` for the same payment is refused the second time, and the agent is shown the first refund.

## 4. What happens when something goes wrong

| This happens | makegood does this |
|---|---|
| The reply is lost | Sends the same request with the same idempotency key. Stripe answers with the first refund |
| Stripe answers 500 | Stripe [stores that answer](https://docs.stripe.com/api/idempotent_requests) for the key, so asking again does not help. makegood looks for the `ref` in the refunds of the payment. If it is not there after an hour, the refund counts as not made |
| The refund is there, but `failed` or `canceled` | A person decides. The customer did not get the money |
| Neither gives an answer | A person decides. `makegood list --state requires_attention` shows it |
| The agent starts over and asks again | It is refused with `unique_conflict`, with the first refund attached |
| A later step of the same transaction fails | The refund stays: it cannot be undone. Put it last |

A refund can be `pending` and fail days later. The output `status` says what Stripe answered at the time; makegood does not follow it.

## If you use an MCP server for Stripe

`makegood import` writes a draft from the tools of an MCP server. It cannot know what to do after a lost reply, so the draft has to be completed:

```sh
makegood import stripe --url https://mcp.example.com/mcp --bearer env:STRIPE_MCP_TOKEN > draft.yaml
```

Add these to the tool that refunds, as `stripe.yaml` has them:

- `effect: irreversible`
- `unique`, with a reference that names this one refund
- `check`, if there is a tool that lists refunds with that reference. Without it, a lost reply waits for a person

`idempotency` works only for an HTTP `request`, not for a tool. That is why the ready-made catalog calls Stripe directly.
