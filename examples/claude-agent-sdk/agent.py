# /// script
# requires-python = ">=3.10"
# dependencies = ["claude-agent-sdk>=0.2"]
# ///
"""A Claude Agent SDK agent whose actions go through makegood.

Run it next to a makegood server and the practice API; see ../README.md.
"""

import asyncio
import os
import sys

from claude_agent_sdk import ClaudeAgentOptions, ResultMessage, query

TASK = "Customer ann was charged twice. Refund 20 for payment pay_7 and open a ticket titled 'double charge'."
PROMPT = (
    "Do every action inside one makegood transaction. Begin it with a key that names the task, "
    "commit it when all is done, and roll it back if you cannot finish. "
    "Report success only after the commit returns COMPLETED."
)


async def main(model, task: str) -> str:
    options = ClaudeAgentOptions(
        model=model,
        system_prompt=PROMPT,
        mcp_servers={
            "makegood": {
                "type": "http",
                "url": os.environ.get("MAKEGOOD_URL", "http://127.0.0.1:7979/mcp"),
                "headers": {"Authorization": f"Bearer {os.environ['MAKEGOOD_TOKEN']}"},
            }
        },
        # Only makegood. A shell or another MCP server could go around it.
        tools=[],
        strict_mcp_config=True,
        setting_sources=[],
        allowed_tools=["mcp__makegood"],
    )
    answer = ""
    async for message in query(prompt=task, options=options):
        if isinstance(message, ResultMessage):
            answer = message.result or message.subtype
    return answer


if __name__ == "__main__":
    print(asyncio.run(main(os.environ.get("MODEL"), " ".join(sys.argv[1:]) or TASK)))
