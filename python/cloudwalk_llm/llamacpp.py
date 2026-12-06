import asyncio
import json
import secrets
from pathlib import Path
from typing import Any, AsyncGenerator

import httpx
import openai
from google.adk.models._capabilities import LlmCapabilities
from google.adk.models.base_llm import BaseLlm
from google.adk.models.llm_request import LlmRequest
from google.adk.models.llm_response import LlmResponse
from google.genai import types
from pydantic import Field

from cloudwalk_llm.api import TRANSCRIPT_FORMATS, Image, Response, Stream, Transcript, request_for, response_of
from cloudwalk_llm.errors import LlmServerError
from cloudwalk_llm.openai import (
    PLAIN_SPACES,
    ToolCallAccumulator,
    convert_tools,
    thought_parts,
    to_chat_messages,
    tool_call_part,
    usage_metadata,
    with_system_instruction,
)
from cloudwalk_llm.config import default_config
from cloudwalk_llm.thinking import ThinkingLevel, thinking_on

FINISH_REASONS = {
    "stop": types.FinishReason.STOP,
    "tool_calls": types.FinishReason.STOP,
    "length": types.FinishReason.MAX_TOKENS,
}


def thinking_off_request(model: str) -> dict[str, Any]:
    if model.startswith("gpt-oss"):
        return {"reasoning_effort": ThinkingLevel.LOW.value}
    return {"chat_template_kwargs": {"enable_thinking": False}}


class LlamaCpp(BaseLlm):
    base_url: str
    api_key: str = ""
    timeout: float = 120.0
    retries: int = 5
    transport: httpx.AsyncBaseTransport | None = Field(default=None, exclude=True)
    temperature: float | None = None
    top_p: float | None = None
    max_tokens: int | None = None
    thinking: ThinkingLevel | None = None

    @property
    def capabilities(self) -> LlmCapabilities:
        return LlmCapabilities(output_schema_and_tools=False)

    @classmethod
    def open(cls, model: str = "", **overrides: Any) -> "LlamaCpp":
        config = default_config()
        if not config["base_url"]:
            raise ValueError("no server configured: set LLM_HOST, or host in ~/.config/cllm/config.yaml")
        return cls(model=model, **config, **overrides)

    async def generate(
        self, prompt: str, *, system: str = "", images: list[Image] | None = None,
        tools: list[dict[str, Any]] | None = None, model: str = "", thinking: ThinkingLevel | None = None,
    ) -> Response:
        request = request_for(prompt, system=system, images=images or [], tools=tools)
        async for response in self._configured_for(model, thinking).generate_content_async(request, stream=False):
            return response_of(response)
        raise LlmServerError("llama.cpp sent no answer")

    def stream(
        self, prompt: str, *, system: str = "", images: list[Image] | None = None,
        tools: list[dict[str, Any]] | None = None, model: str = "", thinking: ThinkingLevel | None = None,
    ) -> Stream:
        request = request_for(prompt, system=system, images=images or [], tools=tools)
        return Stream(self._configured_for(model, thinking).generate_content_async(request, stream=True))

    async def transcribe(self, path: str | Path, *, format: str = "text") -> Transcript:
        if format not in TRANSCRIPT_FORMATS:
            raise ValueError(f"format is text, json, srt, vtt or verbose_json, not {format!r}")
        path = Path(path)
        data = path.read_bytes()
        async with asyncio.timeout(self.timeout):
            async with self.client() as client:
                try:
                    raw = await client.audio.transcriptions.with_raw_response.create(
                        file=(path.name, data), model="whisper-1", response_format=format, extra_headers=self.headers(),
                    )
                except openai.APIStatusError as error:
                    raise LlmServerError.from_status("whisper", error.status_code, error.response.text) from None
        body = raw.text
        text = json.loads(body)["text"] if format in ("json", "verbose_json") else body
        return Transcript(text=text, body=body)

    def _configured_for(self, model: str, thinking: ThinkingLevel | None) -> "LlamaCpp":
        changes = {name: value for name, value in (("model", model), ("thinking", thinking)) if value}
        return self.model_copy(update=changes) if changes else self

    def headers(self) -> dict[str, Any]:
        return {} if self.api_key else {"Authorization": openai.omit}

    def client(self) -> openai.AsyncOpenAI:
        return openai.AsyncOpenAI(
            base_url=f"{self.base_url.rstrip('/')}/v1",
            api_key=self.api_key or "none",
            max_retries=self.retries,
            timeout=self.timeout,
            http_client=httpx.AsyncClient(transport=self.transport) if self.transport else None,
        )

    def request_body(self, llm_request: LlmRequest, stream: bool) -> dict[str, Any]:
        body: dict[str, Any] = {
            "model": self.model,
            "messages": with_system_instruction(to_chat_messages(llm_request.contents), llm_request),
            "stream": stream,
        }
        if stream:
            body["stream_options"] = {"include_usage": True}
        for key in ("temperature", "top_p", "max_tokens"):
            if getattr(self, key) is not None:
                body[key] = getattr(self, key)
        if llm_request.config.tools:
            body["tools"] = convert_tools(llm_request.config.tools)
            if requires_tool_call(llm_request):
                body["response_format"] = tool_call_format(body["tools"])
                body["reasoning_budget_tokens"] = 0
        if thinking_on(self.thinking):
            body["reasoning_effort"] = self.thinking.value
        else:
            body.update(thinking_off_request(self.model))
        return body

    async def generate_content_async(
        self, llm_request: LlmRequest, stream: bool = False
    ) -> AsyncGenerator[LlmResponse, None]:
        forced = requires_tool_call(llm_request)
        body = self.request_body(llm_request, stream)
        extra_body = {key: body.pop(key) for key in ("chat_template_kwargs", "reasoning_budget_tokens") if key in body}
        async with asyncio.timeout(self.timeout):
            async with self.client() as client:
                try:
                    completion = await client.chat.completions.create(**body, extra_body=extra_body, extra_headers=self.headers())
                    if stream:
                        async for item in self._stream(completion, forced):
                            yield item
                    else:
                        yield self._complete(completion, forced)
                except openai.APIStatusError as error:
                    raise LlmServerError.from_status("llama.cpp", error.status_code, error.response.text) from None
                except (json.JSONDecodeError, httpx.HTTPError) as error:
                    raise LlmServerError(f"llama.cpp stream failed: {error}") from None

    async def models(self) -> list[str]:
        async with asyncio.timeout(self.timeout):
            async with self.client() as client:
                try:
                    page = await client.models.list(extra_headers=self.headers())
                except openai.APIStatusError as error:
                    raise LlmServerError.from_status("llama.cpp", error.status_code, error.response.text) from None
        return [model.id for model in page.data]

    def _complete(self, completion: openai.types.chat.ChatCompletion, forced: bool) -> LlmResponse:
        if not completion.choices:
            raise LlmServerError("llama.cpp returned no choices")
        choice = completion.choices[0]
        message = choice.message
        tool_calls = [tool_call_part(call.id, call.function.name, call.function.arguments)
                      for call in message.tool_calls or [] if call.type == "function"]
        answer = answer_parts((message.content or "").translate(PLAIN_SPACES), tool_calls, forced)
        usage = completion.usage
        return LlmResponse(
            content=types.Content(role="model", parts=thought_parts(extra(message, "reasoning_content")) + answer),
            usage_metadata=usage_metadata(usage.prompt_tokens if usage else 0, usage.completion_tokens if usage else 0),
            custom_metadata=timings_of(completion),
            finish_reason=FINISH_REASONS.get(choice.finish_reason),
            partial=False,
            turn_complete=True,
        )

    async def _stream(self, chunks: openai.AsyncStream, forced: bool) -> AsyncGenerator[LlmResponse, None]:
        accumulated = ""
        reasoning = ""
        usage = None
        metadata = None
        finished = None
        tool_calls = ToolCallAccumulator()
        async for chunk in chunks:
            if chunk.usage:
                usage = usage_metadata(chunk.usage.prompt_tokens, chunk.usage.completion_tokens)
            metadata = timings_of(chunk) or metadata
            if not chunk.choices:
                continue
            finished = chunk.choices[0].finish_reason or finished
            delta = chunk.choices[0].delta
            tool_calls.add([call.model_dump() for call in delta.tool_calls or []])
            if thought := extra(delta, "reasoning_content"):
                reasoning += thought
                if thinking_on(self.thinking):
                    yield partial_response(thought_parts(thought))
            if delta.content:
                content = delta.content.translate(PLAIN_SPACES)
                accumulated += content
                if not forced:
                    yield partial_response([types.Part(text=content)])
        if not finished:
            raise LlmServerError("llama.cpp stream ended before the answer was complete")
        answer = answer_parts(accumulated, tool_calls.parts(), forced)
        yield LlmResponse(
            content=types.Content(role="model", parts=thought_parts(reasoning) + answer),
            usage_metadata=usage,
            custom_metadata=metadata,
            finish_reason=FINISH_REASONS.get(finished),
            partial=False,
            turn_complete=True,
        )


def extra(model: Any, key: str) -> str:
    return (model.model_extra or {}).get(key) or ""


def timings_of(model: Any) -> dict[str, Any] | None:
    timings = (model.model_extra or {}).get("timings")
    return {"timings": timings} if timings else None


def requires_tool_call(llm_request: LlmRequest) -> bool:
    tool_config = llm_request.config.tool_config
    return bool(
        llm_request.config.tools
        and tool_config
        and tool_config.function_calling_config
        and tool_config.function_calling_config.mode == types.FunctionCallingConfigMode.ANY
    )


def tool_call_format(tools: list[dict[str, Any]]) -> dict[str, Any]:
    calls = [{
        "type": "object",
        "properties": {"name": {"const": tool["function"]["name"]}, "arguments": tool["function"]["parameters"]},
        "required": ["name", "arguments"],
    } for tool in tools]
    return {"type": "json_schema", "json_schema": {"name": "tool_call", "schema": {"anyOf": calls}}}


def answer_parts(content: str, tool_calls: list[types.Part], forced: bool) -> list[types.Part]:
    if tool_calls:
        return tool_calls
    if forced:
        return [forced_call_part(content)]
    return [types.Part(text=content)]


def forced_call_part(content: str) -> types.Part:
    try:
        call = json.loads(content)
        name = call["name"]
    except (json.JSONDecodeError, KeyError, TypeError):
        raise LlmServerError(f"llama.cpp answered a required tool call with {content[:200]!r}") from None
    return types.Part(function_call=types.FunctionCall(
        id=f"call_{secrets.token_hex(6)}", name=name, args=call.get("arguments") or {}))


def partial_response(parts: list[types.Part]) -> LlmResponse:
    return LlmResponse(content=types.Content(role="model", parts=parts), partial=True, turn_complete=False)
