import json

import httpx
import pytest
from google.adk.models.llm_request import LlmRequest
from google.genai import types


class FakeServer:
    def __init__(self):
        self.captured = None
        self.headers = None
        self.hits = 0
        self._respond = lambda request: httpx.Response(200, json={})

    def respond_with(self, respond):
        self._respond = respond

    def status(self, code):
        self.respond_with(lambda request: httpx.Response(code, text="boom", headers={"Retry-After": "0"}))

    def json(self, payload):
        self.respond_with(lambda request: httpx.Response(200, json=payload))

    def stream(self, body: str):
        self.respond_with(lambda request: httpx.Response(200, content=body.encode()))

    def handle(self, request: httpx.Request) -> httpx.Response:
        self.hits += 1
        self.headers = request.headers
        self.path = request.url.path
        if request.content:
            self.captured = json.loads(request.content)
        return self._respond(request)

    @property
    def transport(self):
        return httpx.MockTransport(self.handle)


@pytest.fixture
def server():
    return FakeServer()


def user_request(message: str) -> LlmRequest:
    return LlmRequest(contents=[types.Content(role="user", parts=[types.Part(text=message)])])


def weather_tool() -> types.Tool:
    return types.Tool(function_declarations=[types.FunctionDeclaration(
        name="get_weather",
        description="Gets the weather for a location",
        parameters=types.Schema(
            type=types.Type.OBJECT,
            properties={"location": types.Schema(type=types.Type.STRING)},
            required=["location"],
        ),
    )])


def weather_request(message: str) -> LlmRequest:
    request = user_request(message)
    request.config.tools = [weather_tool()]
    return request


def required_weather_request(message: str) -> LlmRequest:
    request = weather_request(message)
    request.config.tool_config = types.ToolConfig(
        function_calling_config=types.FunctionCallingConfig(mode=types.FunctionCallingConfigMode.ANY),
    )
    return request


def function_response_request(fn_name: str, result: dict) -> LlmRequest:
    return LlmRequest(contents=[
        types.Content(role="user", parts=[types.Part(text="original question")]),
        types.Content(role="model", parts=[types.Part.from_function_call(name=fn_name, args={})]),
        types.Content(role="user", parts=[types.Part.from_function_response(name=fn_name, response=result)]),
    ])


async def collect(model, request: LlmRequest, stream: bool):
    return [response async for response in model.generate_content_async(request, stream=stream)]


def text_of(content: types.Content | None) -> str:
    if content is None:
        return ""
    return "".join(part.text for part in content.parts if part.text and not part.thought)


async def generate(model, message: str, stream: bool = False) -> str:
    responses = await collect(model, user_request(message), stream)
    return "".join(text_of(response.content) for response in responses if not response.partial)


def function_call(responses):
    for response in responses:
        for part in response.content.parts if response.content else []:
            if part.function_call:
                return part.function_call
    return None


SERVER_TIMINGS = {"prompt_n": 5, "predicted_n": 3, "predicted_per_second": 40.5}


def openai_response(content: str, reasoning: str | None = None) -> dict:
    message = {"role": "assistant", "content": content}
    if reasoning is not None:
        message["reasoning_content"] = reasoning
    return {
        "choices": [{"message": message, "finish_reason": "stop"}],
        "usage": {"prompt_tokens": 5, "completion_tokens": 3},
        "timings": SERVER_TIMINGS,
    }


def openai_tool_call_response(fn_name: str, args_json: str) -> dict:
    return {"choices": [{
        "message": {
            "role": "assistant",
            "content": "",
            "tool_calls": [{"id": "call_123", "type": "function", "function": {"name": fn_name, "arguments": args_json}}],
        },
        "finish_reason": "tool_calls",
    }]}


def sse(*chunks: dict) -> str:
    return "".join(f"data: {json.dumps(chunk)}\n\n" for chunk in chunks) + "data: [DONE]\n\n"


def openai_stream(*words: str) -> str:
    chunks = [{"choices": [{"delta": {"content": word}, "finish_reason": "stop" if i == len(words) - 1 else None}]}
              for i, word in enumerate(words)]
    chunks.append({"choices": [], "usage": {"prompt_tokens": 5, "completion_tokens": 3, "total_tokens": 8}, "timings": SERVER_TIMINGS})
    return sse(*chunks)


def openai_stream_with_reasoning(reasoning: str, content: str) -> str:
    return sse(
        {"choices": [{"delta": {"reasoning_content": reasoning}, "finish_reason": None}]},
        {"choices": [{"delta": {"content": content}, "finish_reason": "stop"}]},
    )


def openai_stream_tool_call(fn_name: str, args_json: str) -> str:
    mid = len(args_json) // 2
    return sse(
        {"choices": [{"index": 0, "delta": {"tool_calls": [{"index": 0, "id": "call_123", "type": "function",
                                                           "function": {"name": fn_name, "arguments": args_json[:mid]}}]},
                      "finish_reason": None}]},
        {"choices": [{"index": 0, "delta": {"tool_calls": [{"index": 0, "function": {"arguments": args_json[mid:]}}]},
                      "finish_reason": None}]},
        {"choices": [{"index": 0, "delta": {}, "finish_reason": "tool_calls"}]},
    )


def ollama_response(content: str, thinking: str | None = None) -> dict:
    message = {"role": "assistant", "content": content}
    if thinking is not None:
        message["thinking"] = thinking
    return {"model": "test-model", "message": message, "done": True, "prompt_eval_count": 5, "eval_count": 3}


def ndjson(*chunks: dict) -> str:
    return "".join(json.dumps(chunk) + "\n" for chunk in chunks)


def ollama_stream(*words: str) -> str:
    chunks = []
    for i, word in enumerate(words):
        done = i == len(words) - 1
        chunk = {"model": "test-model", "message": {"role": "assistant", "content": word}, "done": done}
        if done:
            chunk.update(prompt_eval_count=5, eval_count=3)
        chunks.append(chunk)
    return ndjson(*chunks)


def ollama_stream_with_thinking(thinking: str, content: str) -> str:
    return ndjson(
        {"model": "test-model", "message": {"role": "assistant", "thinking": thinking}, "done": False},
        {"model": "test-model", "message": {"role": "assistant", "content": content}, "done": True},
    )


def ollama_stream_tool_call(fn_name: str, args: dict) -> str:
    return ndjson({
        "model": "test-model",
        "message": {"role": "assistant", "tool_calls": [{"function": {"name": fn_name, "arguments": args}}]},
        "done": True,
    })
