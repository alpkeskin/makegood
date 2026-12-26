# How makegood compares

**Temporal orchestrates workflows. makegood protects the side effects.**

makegood is the reliability layer for actions AI agents take in other systems. It does not run your agent, plan its steps or host tools. It sits where an agent's action leaves your side, and answers one question: did it happen, and what now?

Statements about other products come from their own documentation, read on 2026-12-26.

## After a lost reply

A request goes out, the service does the work, and the reply never arrives. This is where the tools differ:

| | What it does |
|---|---|
| A plain retry | Sends the request again. The work can be done twice |
| A workflow engine such as Temporal | Runs the step again by default. The step ["may be executed more than once"](https://docs.temporal.io/activity-definition), so Temporal recommends that you make it idempotent |
| An agent framework such as LangGraph | Continues from its last saved state. ["If a node fails after committing a side effect but before completing, retrying the node can repeat the effect"](https://docs.langchain.com/oss/python/langgraph/interrupts) |
| An MCP gateway such as Docker's | [Its page](https://docs.docker.com/ai/mcp-catalog-and-toolkit/mcp-gateway/) describes routing, credentials, access control and logging. It does not mention lost replies |
| makegood | Sends again only with the same idempotency key or where the catalog says that repeating is safe. Otherwise it looks at the service, and if that is not possible it asks a person |

MCP lets a tool say that it is idempotent, but [all such properties are hints](https://modelcontextprotocol.io/specification/2025-11-25/schema), and not to be used for decisions when the server is not trusted. In makegood you state it in the catalog.

## Workflow engines

With Temporal, developers write the workflow in code, and it survives crashes. Undoing works too: [in your program you define the compensations](https://temporal.io/blog/compensating-actions-part-of-a-complete-breakfast-with-sagas), and the engine makes sure that they run.

- **Choose a workflow engine** when you know the steps beforehand, when they run for days, or when most of the work is your own code.
- **Choose makegood** when an agent decides the steps while it works, and when you want to describe an API once, in a file, instead of writing idempotent code for every call.
- **Use both** when a workflow has a step that an agent carries out. The agent's actions go through makegood, and the ID of the workflow is a good `key` for the transaction.

## Agent frameworks

LangGraph, the OpenAI Agents SDK, Pydantic AI and others run the agent. Several of them save its state and can wait for a person. That brings back the agent, not the world outside it. makegood is used from inside them; there are [examples](../examples/README.md).

You may not need makegood if your agent only reads, or if everything it changes is in one database that you control. Use that database's transactions.

## MCP gateways

A gateway decides which tools an agent reaches, and with which credentials. makegood keeps credentials away from agents too, and can limit what each may run, but it is not a gateway for all your tools: every operation has to be described first.

- **Choose a gateway** to give many people access to many servers.
- **Choose makegood** for the few operations where doing it twice or half is expensive.
- **Use both** by letting makegood call the MCP servers behind the gateway.

## What makegood does not do better

- It is young, and its database, API and catalog can still change. One process uses one database at a time.
- It cannot promise [exactly-once effects](guarantees.md#what-it-cannot-guarantee). Neither can the others.
- Somebody has to write the catalog, and a wrong catalog can cause the duplicate it should prevent.
