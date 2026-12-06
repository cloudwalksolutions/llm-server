import asyncio
import base64
import os
import re
from dataclasses import dataclass
from typing import Any

import httpx
from mcp import ClientSession
from mcp.client.streamable_http import streamable_http_client
from mcp.types import CallToolResult, TextContent

from cloudwalk_llm.config import host_url, read_config_file
from cloudwalk_llm.errors import LlmServerError

JOB_ID = re.compile(r'job_id "([^"]+)"')


@dataclass(frozen=True)
class Media:
    mime_type: str
    data: bytes


def default_comfy_config() -> dict[str, str]:
    saved = read_config_file()
    host = host_url(os.environ.get("COMFYUI_API_HOST") or saved.get("comfyui_host", ""))
    return {
        "endpoint": f"{host}/mcp" if host else "",
        "api_key": os.environ.get("COMFYUI_MCP_KEY") or saved.get("comfyui_key", ""),
    }


class Comfy:
    def __init__(self, endpoint: str, api_key: str = "", timeout: float = 1200.0,
                 transport: httpx.AsyncBaseTransport | None = None):
        self.endpoint = endpoint
        self.api_key = api_key
        self.timeout = timeout
        self.transport = transport

    @classmethod
    def open(cls, **overrides: Any) -> "Comfy":
        config = default_comfy_config()
        if not config["endpoint"]:
            raise ValueError("no ComfyUI configured: set COMFYUI_API_HOST, or comfyui_host in ~/.config/cllm/config.yaml")
        return cls(**config, **overrides)

    async def generate(self, prompt: str, *, width: int | None = None, height: int | None = None) -> Media:
        args: dict[str, Any] = {"prompt": prompt}
        if width:
            args["width"] = width
        if height:
            args["height"] = height
        return await self._render("generate", args)

    async def video(self, prompt: str, *, seconds: int | None = None, resolution: str | None = None) -> Media:
        args: dict[str, Any] = {"prompt": prompt}
        if seconds:
            args["seconds"] = seconds
        if resolution:
            args["resolution"] = resolution
        return await self._render("video", args)

    async def _render(self, tool: str, args: dict[str, Any]) -> Media:
        headers = {"Authorization": f"Bearer {self.api_key}"} if self.api_key else {}
        status: dict[str, Any] = {}
        http = httpx.AsyncClient(transport=self.transport, headers=headers, timeout=httpx.Timeout(self.timeout),
                                 event_hooks={"response": [lambda r: remember(status, r)]})

        failure: BaseException
        try:
            async with asyncio.timeout(self.timeout), http:
                async with streamable_http_client(self.endpoint, http_client=http) as (read, write, _):
                    async with ClientSession(read, write) as session:
                        await session.initialize()
                        return await poll(session, tool, args)
        except* (LlmServerError, TimeoutError) as group:
            failure = leaf(group)
        except* Exception as group:
            if status.get("code", 0) >= 400:
                failure = LlmServerError.from_status("comfyui", status["code"], status["body"])
            else:
                failure = LlmServerError(f"comfyui request failed: {leaf(group)}")
        raise failure from None


def leaf(error: BaseException) -> BaseException:
    while isinstance(error, BaseExceptionGroup):
        error = error.exceptions[0]
    return error


async def poll(session: ClientSession, tool: str, args: dict[str, Any]) -> Media:
    while True:
        result = await session.call_tool(tool, args)
        text = spoken(result)
        if result.isError:
            raise LlmServerError(f"comfyui: {text}")
        if media := shown(result):
            return media
        job = JOB_ID.search(text)
        if job is None:
            raise LlmServerError(f"comfyui answered with neither a picture nor a job: {text}")
        tool, args = "get_job", {"job_id": job.group(1)}


async def remember(status: dict[str, Any], response: httpx.Response) -> None:
    if response.status_code >= 400:
        await response.aread()
        status["code"], status["body"] = response.status_code, response.text.strip()


def spoken(result: CallToolResult) -> str:
    return "\n".join(content.text for content in result.content if isinstance(content, TextContent))


def shown(result: CallToolResult) -> Media | None:
    image = (result.meta or {}).get("image")
    if not isinstance(image, dict):
        return None
    try:
        return Media(mime_type=str(image.get("mimeType", "")), data=base64.b64decode(image.get("data", ""), validate=True))
    except ValueError:
        return None
