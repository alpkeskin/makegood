# /// script
# requires-python = ">=3.10"
# dependencies = ["pydantic-ai-slim[mcp,openai]>=2.0"]
# ///
"""A Pydantic AI agent whose actions go through makegood.

Run it next to a makegood server and the practice API; see ../README.md.
"""

import asyncio
import os
import sys

from pydantic_ai import Agent
from pydantic_ai.mcp import MCPToolset

TASK = "Customer ann was charged twice. Refund 20 for payment pay_7 and open a ticket titled 'double charge'."
PROMPT = (
    "Do every action inside one makegood transaction. Begin it with a key that names the task, "
    "commit it when all is done, and roll it back if you cannot finish. "
    "Report success only after the commit returns COMPLETED."
)


async def main(model, task: str) -> str:
    makegood = MCPToolset(
        os.environ.get("MAKEGOOD_URL", "http://127.0.0.1:7979/mcp"),
        headers={"Authorization": f"Bearer {os.environ['MAKEGOOD_TOKEN']}"},
        # An operation can take up to 30 seconds to answer.
        read_timeout=40,
        # The model reads what makegood says. It is not told to try again.
        tool_error_behavior="failed",
    )
    agent = Agent(model, instructions=PROMPT, toolsets=[makegood])
    async with agent:
        return (await agent.run(task)).output


if __name__ == "__main__":
    # MODEL is "provider:name", in the form Pydantic AI takes.
    print(asyncio.run(main(os.environ["MODEL"], " ".join(sys.argv[1:]) or TASK)))
