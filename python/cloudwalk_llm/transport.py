import asyncio
from contextlib import asynccontextmanager
from typing import Any, AsyncIterator

import httpx
from google.adk.models._capabilities import LlmCapabilities
from google.adk.models.base_llm import BaseLlm
from pydantic import Field

from cloudwalk_llm.errors import LlmServerError

RETRYABLE_STATUSES = {502, 503, 504}


class HttpLlm(BaseLlm):
    base_url: str
    timeout: float = 120.0
    retries: int = 5
    retry_wait: float = 1.0
    retry_wait_max: float = 30.0
    transport: httpx.AsyncBaseTransport | None = Field(default=None, exclude=True)

    @property
    def capabilities(self) -> LlmCapabilities:
        return LlmCapabilities(output_schema_and_tools=False)

    def headers(self) -> dict[str, str]:
        return {"Content-Type": "application/json"}

    @asynccontextmanager
    async def post(self, path: str, body: dict[str, Any], server: str) -> AsyncIterator[httpx.Response]:
        async with asyncio.timeout(self.timeout):
            async with httpx.AsyncClient(transport=self.transport, timeout=self.timeout) as client:
                response = await self._send_with_retries(client, f"{self.base_url}{path}", body)
                try:
                    await raise_for_status(response, server)
                    yield response
                finally:
                    await response.aclose()

    async def _send_with_retries(self, client: httpx.AsyncClient, url: str, body: dict[str, Any]) -> httpx.Response:
        attempt = 0
        while True:
            try:
                response = await client.send(client.build_request("POST", url, json=body, headers=self.headers()), stream=True)
            except httpx.TransportError:
                if attempt >= self.retries:
                    raise
            else:
                if response.status_code not in RETRYABLE_STATUSES or attempt >= self.retries:
                    return response
                await response.aclose()
            await asyncio.sleep(min(self.retry_wait * 2**attempt, self.retry_wait_max))
            attempt += 1


async def raise_for_status(response: httpx.Response, server: str):
    if response.status_code == 200:
        return
    body = (await response.aread()).decode(errors="replace")
    raise LlmServerError(f"{server} returned status {response.status_code}: {body}")
