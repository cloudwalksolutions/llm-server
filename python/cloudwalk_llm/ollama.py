import json
from typing import Any, AsyncGenerator

import httpx
from google.adk.models.llm_request import LlmRequest
from google.adk.models.llm_response import LlmResponse
from google.genai import types

from cloudwalk_llm.errors import LlmServerError
from cloudwalk_llm.openai import convert_tools, thought_parts, to_chat_messages, usage_metadata, with_system_instruction
from cloudwalk_llm.thinking import ThinkingLevel, thinking_on
from cloudwalk_llm.transport import HttpLlm


def to_ollama_messages(messages: list[dict[str, Any]]) -> list[dict[str, Any]]:
    converted = []
    for message in messages:
        ollama_message: dict[str, Any] = {"role": message["role"], "content": message["content"]}
        if message.get("tool_calls"):
            ollama_message["tool_calls"] = [
                {"function": {"name": call["function"]["name"], "arguments": json.loads(call["function"]["arguments"])}}
                for call in message["tool_calls"]
            ]
        converted.append(ollama_message)
    return converted


def answer_parts(content: str, tool_calls: list[dict[str, Any]]) -> list[types.Part]:
    if not tool_calls:
        return [types.Part(text=content)]
    return [types.Part(function_call=types.FunctionCall(name=call["function"]["name"], args=call["function"].get("arguments") or {}))
            for call in tool_calls]


def final_response(thinking: str, content: str, tool_calls: list[dict[str, Any]], last: dict[str, Any]) -> LlmResponse:
    return LlmResponse(
        content=types.Content(role="model", parts=thought_parts(thinking) + answer_parts(content, tool_calls)),
        usage_metadata=usage_metadata(last.get("prompt_eval_count", 0), last.get("eval_count", 0)),
        partial=False,
        turn_complete=True,
    )


class Ollama(HttpLlm):
    temperature: float | None = None
    top_p: float | None = None
    top_k: int | None = None
    max_tokens: int | None = None
    thinking: ThinkingLevel | None = None

    def request_body(self, llm_request: LlmRequest, stream: bool) -> dict[str, Any]:
        body: dict[str, Any] = {
            "model": self.model,
            "messages": to_ollama_messages(with_system_instruction(to_chat_messages(llm_request.contents), llm_request)),
            "stream": stream,
            "think": self.thinking.value if thinking_on(self.thinking) else False,
        }
        options = {name: value for name, value in (
            ("temperature", self.temperature),
            ("top_p", self.top_p),
            ("top_k", self.top_k),
            ("num_predict", self.max_tokens),
        ) if value is not None}
        if options:
            body["options"] = options
        if llm_request.config.tools:
            body["tools"] = convert_tools(llm_request.config.tools)
        return body

    async def generate_content_async(
        self, llm_request: LlmRequest, stream: bool = False
    ) -> AsyncGenerator[LlmResponse, None]:
        async with self.post("/api/chat", self.request_body(llm_request, stream), "ollama") as response:
            async for item in self._read(response, stream):
                yield item

    async def _read(self, response: httpx.Response, stream: bool) -> AsyncGenerator[LlmResponse, None]:
        thinking = ""
        content = ""
        tool_calls: list[dict[str, Any]] = []
        async for line in response.aiter_lines():
            if not line.strip():
                continue
            try:
                chunk = json.loads(line)
            except json.JSONDecodeError:
                continue
            message = chunk.get("message") or {}
            tool_calls += message.get("tool_calls") or []
            thinking += message.get("thinking") or ""
            content += message.get("content") or ""
            if chunk.get("done"):
                yield final_response(thinking, content, tool_calls, chunk)
                return
            if stream and message.get("thinking") and thinking_on(self.thinking):
                yield LlmResponse(content=types.Content(role="model", parts=thought_parts(message["thinking"])),
                                  partial=True, turn_complete=False)
            if stream and message.get("content"):
                yield LlmResponse(content=types.Content(role="model", parts=[types.Part(text=message["content"])]),
                                  partial=True, turn_complete=False)
        raise LlmServerError("ollama stream broke off before it was done")
