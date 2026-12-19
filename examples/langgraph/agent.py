# /// script
# requires-python = ">=3.10"
# dependencies = ["langchain>=1.0", "langchain-mcp-adapters>=0.1", "langchain-openai>=1.0"]
# ///
"""A LangGraph agent whose actions go through makegood.

Run it next to a makegood server and the practice API; see ../README.md.
"""

import asyncio
import os
import sys

from langchain.agents import create_agent
from langchain_mcp_adapters.client import MultiServerMCPClient

TASK = "Customer ann was charged twice. Refund 20 for payment pay_7 and open a ticket titled 'double charge'."
PROMPT = (
    "Do every action inside one makegood transaction. Begin it with a key that names the task, "
    "commit it when all is done, and roll it back if you cannot finish. "
    "Report success only after the commit returns COMPLETED."
)


async def main(model, task: str) -> str:
    client = MultiServerMCPClient(
        {
            "makegood": {
                "transport": "streamable_http",
                "url": os.environ.get("MAKEGOOD_URL", "http://127.0.0.1:7979/mcp"),
                "headers": {"Authorization": f"Bearer {os.environ['MAKEGOOD_TOKEN']}"},
            }
        }
    )
    agent = create_agent(model, await client.get_tools(), system_prompt=PROMPT)
    result = await agent.ainvoke({"messages": [{"role": "user", "content": task}]})
    return result["messages"][-1].text


if __name__ == "__main__":
    # MODEL is "provider:name", in the form LangChain's init_chat_model takes.
    print(asyncio.run(main(os.environ["MODEL"], " ".join(sys.argv[1:]) or TASK)))
