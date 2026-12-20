# Examples

Small agents that refund a payment and open a ticket through makegood. They connect over MCP and need no makegood code.

Set up makegood and the practice API as in the [quickstart](../docs/quickstart.md), steps 1 and 2. Then, with [uv](https://docs.astral.sh/uv/) and an OpenAI key in `OPENAI_API_KEY`:

```sh
export MAKEGOOD_TOKEN="$(cat quickstart/agent.token)"

MODEL=openai:YOUR_MODEL uv run examples/langgraph/agent.py
uv run examples/openai-agents/agent.py
MODEL=openai:YOUR_MODEL uv run examples/pydantic-ai/agent.py
uv run examples/claude-agent-sdk/agent.py
```

The last one needs an Anthropic key in `ANTHROPIC_API_KEY` in place of the OpenAI key.

`MODEL` picks the model. It is optional for the OpenAI Agents SDK and the Claude Agent SDK. For another provider with LangGraph, add its LangChain package, such as `uv run --with langchain-anthropic examples/langgraph/agent.py`.

Run an example twice. The second run finds the same transaction if the agent chose the same key. If it chose another key, the refund is still refused, because the catalog allows one refund per payment.

Stop `makegood serve` while an agent works and start it again. Then look at `makegood show`.
