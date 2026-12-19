# Quickstart

You will run a transaction against a practice API, see it finish, and make one that is undone. It takes about five minutes.

## 1. Install

With [Go](https://go.dev/dl/) 1.26 or newer:

```sh
go install github.com/alpkeskin/makegood/cmd/makegood@latest
```

If the shell cannot find `makegood`, add `$(go env GOPATH)/bin` to your `PATH`.

## 2. Start

Create a configuration with an example catalog:

```sh
makegood init quickstart
cd quickstart
```

Start the practice API in a second terminal. It prints what really happens:

```sh
makegood demo --api
```

Start makegood in a third terminal, inside `quickstart`:

```sh
makegood serve
```

## 3. Run a transaction

Back in the first terminal, send two operations as one transaction:

```sh
curl -s http://127.0.0.1:7979/v1/transactions \
  -H "Authorization: Bearer $(cat agent.token)" \
  -d '{
    "key": "order-1",
    "operations": [
      {"id": "ticket", "operation": "ticket.create", "input": {"title": "late parcel"}},
      {"id": "refund", "operation": "payment.refund", "input": {"payment": "pay_1", "amount": 20},
       "depends_on": ["ticket"]}
    ]
  }'
```

Look at it:

```sh
makegood list
```

It is `COMPLETED`, and the practice API printed one ticket and one refund. Send the same request again: you get the same transaction back, and nothing more happens. That is what `key` is for.

## 4. Say no, and see it undone

Refunds above 500 need a person. This one waits after its ticket was made:

```sh
curl -s http://127.0.0.1:7979/v1/transactions \
  -H "Authorization: Bearer $(cat agent.token)" \
  -d '{
    "key": "order-2",
    "operations": [
      {"id": "ticket", "operation": "ticket.create", "input": {"title": "wrong size"}},
      {"id": "refund", "operation": "payment.refund", "input": {"payment": "pay_2", "amount": 900},
       "depends_on": ["ticket"]}
    ]
  }'
makegood list --state waiting
```

Reject it, with the transaction ID from the list:

```sh
makegood reject TRANSACTION refund --reason "not our fault"
makegood show TRANSACTION
```

The refund never happened. The ticket was closed again, and the transaction is `COMPENSATED`.

## 5. Connect an agent

Add makegood to any agent that speaks MCP over HTTP:

- address: `http://127.0.0.1:7979/mcp`
- header: `Authorization: Bearer ` and the content of `agent.token`

With Claude Code, for example:

```sh
claude mcp add --transport http makegood http://127.0.0.1:7979/mcp \
  --header "Authorization: Bearer $(cat agent.token)"
```

The [examples](../examples/README.md) do the same from LangGraph and the OpenAI Agents SDK.

## Next

Replace the example in `catalog.yaml` with your own operations. The [catalog reference](catalog.md) explains every field, and `makegood validate` checks your work.
