import base64
import json

import httpx
import pytest

from cloudwalk_llm import AuthenticationError, Image, LlamaCpp, LlmServerError, NotFoundError, ThinkingLevel, ToolCall, Usage
from tests.conftest import (
    SERVER_TIMINGS,
    openai_response,
    openai_stream_tool_call,
    openai_stream_with_reasoning,
    openai_tool_call_response,
)

WEATHER_TOOLS = [{"type": "function", "function": {
    "name": "get_weather", "description": "Weather now",
    "parameters": {"type": "object", "properties": {"location": {"type": "string", "enum": ["Chicago", "Paris"]}}, "required": ["location"]},
}}]


def client(server, **overrides):
    config = dict(model="test-model", base_url="http://llama", api_key="sk-test", transport=server.transport, retries=0)
    config.update(overrides)
    return LlamaCpp(**config)


class TestGenerate:
    async def test_answers_a_prompt_with_text_usage_finish_reason_and_timings_in_one_flat_response(self, server):
        server.json(openai_response("Hi there"))

        res = await client(server).generate("Hello")

        assert res.text == "Hi there"
        assert res.finish_reason == "stop"
        assert res.usage == Usage(prompt_tokens=5, completion_tokens=3, total_tokens=8)
        assert res.timings == SERVER_TIMINGS
        assert server.captured["messages"] == [{"role": "user", "content": "Hello"}]
        assert server.captured["model"] == "test-model"

    async def test_sends_the_system_message_first_and_lets_the_call_pick_the_model_and_thinking(self, server):
        server.json(openai_response("ok"))

        await client(server).generate("Hello", system="Be terse.", model="other", thinking=ThinkingLevel.HIGH)

        assert server.captured["messages"][0] == {"role": "system", "content": "Be terse."}
        assert server.captured["model"] == "other"
        assert server.captured["reasoning_effort"] == "high"

    async def test_shows_the_model_the_pictures_beside_the_prompt(self, server, tmp_path):
        server.json(openai_response("A stop sign"))
        path = tmp_path / "sign.png"
        path.write_bytes(b"\x89PNG")

        await client(server).generate("what does the sign say", images=[Image.from_path(path)])

        parts = server.captured["messages"][0]["content"]
        assert parts[0] == {"type": "text", "text": "what does the sign say"}
        assert parts[1]["image_url"] == {"url": "data:image/png;base64," + base64.b64encode(b"\x89PNG").decode()}

    def test_refuses_a_picture_whose_type_the_server_would_not_decode(self):
        with pytest.raises(ValueError, match="scan.bmp is not an image the server decodes: use png, jpg, jpeg, webp or gif"):
            Image.from_path("scan.bmp")

    async def test_offers_raw_openai_tools_untouched_and_hands_the_calls_back(self, server):
        server.json(openai_tool_call_response("get_weather", '{"location":"Chicago"}'))

        res = await client(server).generate("weather?", tools=WEATHER_TOOLS)

        assert server.captured["tools"] == WEATHER_TOOLS
        assert res.tool_calls == [ToolCall(id="call_123", name="get_weather", arguments={"location": "Chicago"})]
        assert res.text == ""
        assert res.finish_reason == "tool_calls"

    async def test_keeps_the_models_reasoning_beside_the_text(self, server):
        server.json(openai_response("42", reasoning="Let me think."))

        res = await client(server).generate("?")

        assert res.text == "42"
        assert res.reasoning == "Let me think."

    async def test_surfaces_a_server_error_by_status(self, server):
        server.respond_with(lambda request: httpx.Response(401, text="no key, no answer"))

        with pytest.raises(AuthenticationError) as raised:
            await client(server).generate("Hello")

        assert isinstance(raised.value, LlmServerError)
        assert raised.value.status == 401
        assert raised.value.body == "no key, no answer"

    async def test_tells_not_found_apart(self, server):
        server.status(404)

        with pytest.raises(NotFoundError):
            await client(server).generate("Hello")


class TestStream:
    async def test_streams_text_and_reasoning_as_they_arrive_then_the_whole_response(self, server):
        server.stream(openai_stream_with_reasoning("Let me think...", "The answer is 42"))

        async with client(server).stream("?", thinking=ThinkingLevel.LOW) as s:
            text = [delta async for delta in s.text_stream]
            res = await s.get_final()

        assert text == ["The answer is 42"]
        assert res.text == "The answer is 42"
        assert res.reasoning == "Let me think..."
        assert res.finish_reason == "stop"
        assert server.captured["stream"] is True

    async def test_gets_the_final_response_without_reading_the_deltas(self, server):
        server.stream(openai_stream_tool_call("get_weather", '{"location":"Paris"}'))

        async with client(server).stream("weather?", tools=WEATHER_TOOLS) as s:
            res = await s.get_final()

        assert res.tool_calls[0].arguments == {"location": "Paris"}

    async def test_surfaces_a_streamed_error_the_same_way(self, server):
        server.status(404)

        with pytest.raises(NotFoundError):
            async with client(server).stream("Hello") as s:
                await s.get_final()


class TestOpen:
    async def test_opens_the_client_an_app_needs_from_the_settings_alone(self, server, monkeypatch, tmp_path):
        monkeypatch.setenv("HOME", str(tmp_path))
        monkeypatch.delenv("XDG_CONFIG_HOME", raising=False)
        monkeypatch.setenv("LLM_HOST", "http://llama")
        monkeypatch.setenv("LLAMA_API_KEY", "sk-env")
        server.json(openai_response("Hi"))

        res = await LlamaCpp.open(transport=server.transport).generate("Hello")

        assert res.text == "Hi"
        assert server.headers["Authorization"] == "Bearer sk-env"
        assert json.loads(server.captured and json.dumps(server.captured))["messages"][0]["content"] == "Hello"

    def test_says_how_to_name_the_server_when_the_settings_have_none(self, monkeypatch, tmp_path):
        monkeypatch.setenv("HOME", str(tmp_path))
        monkeypatch.delenv("XDG_CONFIG_HOME", raising=False)
        monkeypatch.delenv("LLM_HOST", raising=False)

        with pytest.raises(ValueError, match="no server configured: set LLM_HOST or run `cllm config set host <host>`"):
            LlamaCpp.open()
