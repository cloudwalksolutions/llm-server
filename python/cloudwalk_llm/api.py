import asyncio
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, AsyncIterator

from google.adk.models.llm_request import LlmRequest
from google.adk.models.llm_response import LlmResponse
from google.genai import types

IMAGE_TYPES = {".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif"}


@dataclass(frozen=True)
class Image:
    mime_type: str
    data: bytes

    @classmethod
    def from_path(cls, path: str | Path) -> "Image":
        path = Path(path)
        mime_type = IMAGE_TYPES.get(path.suffix.lower())
        if mime_type is None:
            raise ValueError(f"{path} is not an image the server decodes: use png, jpg, jpeg, webp or gif")
        return cls(mime_type, path.read_bytes())


@dataclass(frozen=True)
class ToolCall:
    id: str | None
    name: str
    arguments: dict[str, Any]


@dataclass(frozen=True)
class Usage:
    prompt_tokens: int = 0
    completion_tokens: int = 0
    total_tokens: int = 0


TRANSCRIPT_FORMATS = ("text", "json", "srt", "vtt", "verbose_json")


@dataclass(frozen=True)
class Transcript:
    text: str
    body: str


@dataclass(frozen=True)
class Response:
    text: str = ""
    reasoning: str = ""
    tool_calls: list[ToolCall] = field(default_factory=list)
    finish_reason: str = ""
    usage: Usage = Usage()
    timings: dict[str, Any] | None = None


def request_for(prompt: str, *, system: str, images: list[Image], tools: list[dict[str, Any]] | None) -> LlmRequest:
    parts = [types.Part(text=prompt)] + [types.Part(inline_data=types.Blob(mime_type=i.mime_type, data=i.data)) for i in images]
    request = LlmRequest(contents=[types.Content(role="user", parts=parts)])
    if system:
        request.config.system_instruction = system
    if tools:
        request.config.tools = [types.Tool(function_declarations=[types.FunctionDeclaration(
            name=tool["function"]["name"],
            description=tool["function"].get("description"),
            parameters_json_schema=tool["function"].get("parameters"),
        ) for tool in tools])]
    return request


def response_of(response: LlmResponse) -> Response:
    text = reasoning = ""
    calls = []
    for part in response.content.parts if response.content else []:
        if part.thought:
            reasoning += part.text or ""
        elif part.function_call:
            calls.append(ToolCall(part.function_call.id, part.function_call.name, part.function_call.args or {}))
        else:
            text += part.text or ""
    used = response.usage_metadata
    usage = Usage(used.prompt_token_count or 0, used.candidates_token_count or 0, used.total_token_count or 0) if used else Usage()
    if calls:
        finish_reason = "tool_calls"
    elif response.finish_reason == types.FinishReason.MAX_TOKENS:
        finish_reason = "length"
    else:
        finish_reason = "stop"
    timings = (response.custom_metadata or {}).get("timings")
    return Response(text=text, reasoning=reasoning, tool_calls=calls, finish_reason=finish_reason, usage=usage, timings=timings)


class Stream:
    def __init__(self, responses: AsyncIterator[LlmResponse]):
        self._responses = responses
        self._final: Response | None = None
        self._text: asyncio.Queue[str | None] = asyncio.Queue()

    async def _pump(self) -> None:
        try:
            async for response in self._responses:
                if not response.partial:
                    self._final = response_of(response)
                    continue
                for part in response.content.parts if response.content else []:
                    if part.text and not part.thought:
                        self._text.put_nowait(part.text)
        finally:
            self._text.put_nowait(None)

    @property
    async def text_stream(self) -> AsyncIterator[str]:
        while (delta := await self._text.get()) is not None:
            yield delta

    async def get_final(self) -> Response:
        await self._task
        if self._final is None:
            raise RuntimeError("the stream ended without an answer")
        return self._final

    async def __aenter__(self) -> "Stream":
        self._task = asyncio.create_task(self._pump())
        return self

    async def __aexit__(self, *_: object) -> None:
        if not self._task.done():
            await self._task
