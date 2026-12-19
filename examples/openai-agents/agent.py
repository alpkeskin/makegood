# /// script
# requires-python = ">=3.10"
# dependencies = ["openai-agents>=0.2"]
# ///
"""An OpenAI Agents SDK agent whose actions go through makegood.

Run it next to a makegood server and the practice API; see ../README.md.
"""

import asyncio
import os
import sys

from agents import Agent, Runner
from agents.mcp import MCPServerStreamableHttp

TASK = "Customer ann was charged twice. Refund 20 for payment pay_7 and open a ticket titled 'double charge'."
PROMPT = (
    "Do every action inside one makegood transaction. Begin it with a key that names the task, "
    "commit it when all is done, and roll it back if you cannot finish. "
    "Report success only after the commit returns COMPLETED."
)


async def main(model, task: str) -> str:
    async with MCPServerStreamableHttp(
        name="makegood",
        params={
            "url": os.environ.get("MAKEGOOD_URL", "http://127.0.0.1:7979/mcp"),
            "headers": {"Authorization": f"Bearer {os.environ['MAKEGOOD_TOKEN']}"},
        },
        # An operation can take up to 30 seconds to answer.
        client_session_timeout_seconds=40,
    ) as makegood:
        agent = Agent(name="Support", instructions=PROMPT, model=model, mcp_servers=[makegood])
        result = await Runner.run(agent, task)
        return result.final_output


if __name__ == "__main__":
    print(asyncio.run(main(os.environ.get("MODEL"), " ".join(sys.argv[1:]) or TASK)))
