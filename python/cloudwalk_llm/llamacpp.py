import json
import secrets
from typing import Any, AsyncGenerator

import httpx
from google.adk.models.llm_request import LlmRequest
from google.adk.models.llm_response import LlmResponse
from google.genai import types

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
from cloudwalk_llm.thinking import ThinkingLevel, thinking_on
from cloudwalk_llm.transport import HttpLlm

FINISH_REASONS = {
    "stop": types.FinishReason.STOP,
    "tool_calls": types.FinishReason.STOP,
    "length": types.FinishReason.MAX_TOKENS,
}


def thinking_off_request(model: str) -> dict[str, Any]:
    if model.startswith("gpt-oss"):
        return {"reasoning_effort": ThinkingLevel.LOW.value}
    return {"chat_template_kwargs": {"enable_thinking": False}}


class LlamaCpp(HttpLlm):
    api_key: str = ""
    temperature: float | None = None
    top_p: float | None = None
    max_tokens: int | None = None
    thinking: ThinkingLevel | None = None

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

    def headers(self) -> dict[str, str]:
        headers = super().headers()
        if self.api_key:
            headers["Authorization"] = f"Bearer {self.api_key}"
        return headers

    async def generate_content_async(
        self, llm_request: LlmRequest, stream: bool = False
    ) -> AsyncGenerator[LlmResponse, None]:
        forced = requires_tool_call(llm_request)
        async with self.post("/v1/chat/completions", self.request_body(llm_request, stream), "llama.cpp") as response:
            if stream:
                async for item in self._stream(response, forced):
                    yield item
            else:
                yield self._complete(await response.aread(), forced)

    def _complete(self, raw: bytes, forced: bool) -> LlmResponse:
        payload = json.loads(raw)
        choices = payload.get("choices") or []
        if not choices:
            raise LlmServerError("llama.cpp returned no choices")
        message = choices[0].get("message") or {}
        usage = payload.get("usage") or {}
        tool_calls = [tool_call_part(call.get("id"), call["function"]["name"], call["function"].get("arguments") or "")
                      for call in message.get("tool_calls") or []]
        answer = answer_parts((message.get("content") or "").translate(PLAIN_SPACES), tool_calls, forced)
        return LlmResponse(
            content=types.Content(role="model", parts=thought_parts(message.get("reasoning_content") or "") + answer),
            usage_metadata=usage_metadata(usage.get("prompt_tokens", 0), usage.get("completion_tokens", 0)),
            finish_reason=FINISH_REASONS.get(choices[0].get("finish_reason")),
            partial=False,
            turn_complete=True,
        )

    async def _stream(self, response: httpx.Response, forced: bool) -> AsyncGenerator[LlmResponse, None]:
        accumulated = ""
        reasoning = ""
        usage = None
        tool_calls = ToolCallAccumulator()
        async for line in response.aiter_lines():
            if not line.startswith("data: ") or line == "data: [DONE]":
                continue
            try:
                chunk = json.loads(line[len("data: "):])
            except json.JSONDecodeError:
                continue
            if chunk.get("usage"):
                usage = usage_metadata(chunk["usage"].get("prompt_tokens", 0), chunk["usage"].get("completion_tokens", 0))
            choices = chunk.get("choices") or []
            if not choices:
                continue
            delta = choices[0].get("delta") or {}
            tool_calls.add(delta.get("tool_calls") or [])
            if delta.get("reasoning_content"):
                reasoning += delta["reasoning_content"]
                if thinking_on(self.thinking):
                    yield partial_response(thought_parts(delta["reasoning_content"]))
            if delta.get("content"):
                content = delta["content"].translate(PLAIN_SPACES)
                accumulated += content
                if not forced:
                    yield partial_response([types.Part(text=content)])
        answer = answer_parts(accumulated, tool_calls.parts(), forced)
        yield LlmResponse(
            content=types.Content(role="model", parts=thought_parts(reasoning) + answer),
            usage_metadata=usage,
            partial=False,
            turn_complete=True,
        )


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
