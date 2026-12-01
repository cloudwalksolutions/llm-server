import pytest
from google.genai import types

from cloudwalk_llm import LlmServerError, Ollama, ThinkingLevel, extract_text
from tests.conftest import (
    collect,
    function_call,
    function_response_request,
    generate,
    ndjson,
    ollama_response,
    ollama_stream,
    ollama_stream_tool_call,
    ollama_stream_with_thinking,
    user_request,
    weather_request,
)


def ollama(server, **overrides):
    config = dict(model="test-model", base_url="http://ollama", transport=server.transport, retry_wait=0)
    config.update(overrides)
    return Ollama(**config)


class TestWhenTheServerReturnsAnError:
    @pytest.mark.parametrize("stream", [False, True])
    async def test_surfaces_the_error(self, server, stream):
        server.status(500)

        with pytest.raises(LlmServerError, match="status 500"):
            await generate(ollama(server, retries=0), "Hello", stream)


class TestWithASuccessfulResponse:
    async def test_returns_the_content_with_usage(self, server):
        server.json(ollama_response("Test response"))

        [response] = await collect(ollama(server), user_request("Hello"), stream=False)

        assert extract_text(response.content) == "Test response"
        assert response.usage_metadata.prompt_token_count == 5
        assert response.usage_metadata.candidates_token_count == 3
        assert response.partial is False

    async def test_prepends_system_instruction_to_messages(self, server):
        server.json(ollama_response("Test response"))
        request = user_request("Hello")
        request.config.system_instruction = "You are a helpful assistant."

        await collect(ollama(server), request, stream=False)

        assert server.captured["messages"] == [
            {"role": "system", "content": "You are a helpful assistant."},
            {"role": "user", "content": "Hello"},
        ]

    async def test_sends_think_false_so_a_reasoning_model_answers_directly(self, server):
        server.json(ollama_response("Test response"))

        await generate(ollama(server), "Hello")

        assert server.captured["think"] is False

    async def test_asks_the_model_to_think_with_the_configured_effort(self, server):
        server.json(ollama_response("Test response"))

        await generate(ollama(server, thinking=ThinkingLevel.HIGH), "Hello")

        assert server.captured["think"] == "high"

    async def test_sends_sampling_settings_as_ollama_options(self, server):
        server.json(ollama_response("ok"))

        await generate(ollama(server, temperature=0.2, top_k=40, max_tokens=4096), "Hello")

        assert server.captured["options"] == {"temperature": 0.2, "top_k": 40, "num_predict": 4096}


class TestWithThinkingContent:
    async def test_returns_non_streamed_thinking_as_a_thought_beside_the_answer(self, server):
        server.json(ollama_response("The answer is 42", thinking="Let me think..."))

        [response] = await collect(ollama(server), user_request("?"), stream=False)

        assert response.content.parts == [
            types.Part(text="Let me think...", thought=True),
            types.Part(text="The answer is 42"),
        ]

    async def test_streams_thinking_as_thoughts_and_ends_with_the_thinking_beside_the_answer(self, server):
        server.stream(ollama_stream_with_thinking("Let me think...", "The answer is 42"))

        responses = await collect(ollama(server, thinking=ThinkingLevel.MEDIUM), user_request("?"), stream=True)

        assert responses[0].partial is True
        assert responses[0].content.parts == [types.Part(text="Let me think...", thought=True)]
        assert responses[-1].partial is False
        assert responses[-1].content.parts == [
            types.Part(text="Let me think...", thought=True),
            types.Part(text="The answer is 42"),
        ]


class TestWithStreamingEnabled:
    async def test_streams_partials_then_one_final_response_with_usage(self, server):
        server.stream(ollama_stream("Hello", " world", "!"))

        responses = await collect(ollama(server), user_request("Hello"), stream=True)

        assert server.captured["stream"] is True
        assert [extract_text(r.content) for r in responses if r.partial] == ["Hello", " world"]
        final = responses[-1]
        assert final.partial is False and final.turn_complete is True
        assert extract_text(final.content) == "Hello world!"
        assert final.usage_metadata.prompt_token_count == 5
        assert final.usage_metadata.candidates_token_count == 3


    async def test_a_stream_that_ends_before_it_is_done_is_an_error_not_a_short_answer(self, server):
        server.stream(ndjson({"model": "test-model", "message": {"role": "assistant", "content": "Hel"}, "done": False}))

        with pytest.raises(LlmServerError, match="broke off"):
            await generate(ollama(server), "Hello", stream=True)


class TestWithToolCalling:
    async def test_sends_tool_declarations(self, server):
        server.json(ollama_response("No tools needed"))

        await collect(ollama(server), weather_request("What is the weather?"), stream=False)

        assert server.captured["tools"][0]["function"]["name"] == "get_weather"

    async def test_sends_tool_call_arguments_back_as_json_objects_as_the_native_api_requires(self, server):
        server.json(ollama_response("It is sunny"))

        await collect(ollama(server), function_response_request("get_weather", {"temp": 72}), stream=False)

        assistant, tool = server.captured["messages"][1:]
        assert assistant["tool_calls"] == [{"function": {"name": "get_weather", "arguments": {}}}]
        assert tool == {"role": "tool", "content": '{"temp": 72}'}

    @pytest.mark.parametrize("stream", [False, True])
    async def test_parses_tool_calls_into_a_final_function_call_part(self, server, stream):
        server.stream(ollama_stream_tool_call("get_weather", {"location": "Chicago"}))

        call = function_call(await collect(ollama(server), user_request("What is the weather?"), stream=stream))

        assert call.name == "get_weather"
        assert call.args == {"location": "Chicago"}
