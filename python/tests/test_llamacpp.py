import asyncio
import base64

import httpx
import pytest
from google.adk.models.llm_request import LlmRequest
from google.genai import types

from cloudwalk_llm import LlamaCpp, LlmServerError, ThinkingLevel, extract_text
from tests.conftest import (
    collect,
    function_call,
    function_response_request,
    generate,
    openai_response,
    openai_stream,
    openai_stream_tool_call,
    openai_stream_with_reasoning,
    openai_tool_call_response,
    required_weather_request,
    user_request,
    weather_request,
)


FORCED_CALL = '{"name":"get_weather","arguments":{"location":"Chicago"}}'


def llamacpp(server, **overrides):
    config = dict(model="test-model", base_url="http://llama", transport=server.transport)
    config.update(overrides)
    return LlamaCpp(**config)


async def system_request(message, system):
    request = user_request(message)
    request.config.system_instruction = system
    return request


class TestWhenTheServerReturnsAnError:
    @pytest.mark.parametrize("stream", [False, True])
    async def test_surfaces_the_error(self, server, stream):
        server.status(500)

        with pytest.raises(LlmServerError, match="status 500"):
            await generate(llamacpp(server, retries=0), "Hello", stream)

    async def test_lets_the_caller_tell_the_status_and_the_servers_words_apart(self, server):
        server.respond_with(lambda request: httpx.Response(401, text="no key, no answer"))

        with pytest.raises(LlmServerError) as raised:
            await generate(llamacpp(server, retries=0), "Hello", stream=True)

        assert raised.value.status == 401
        assert raised.value.body == "no key, no answer"
        assert str(raised.value) == "llama.cpp returned status 401: no key, no answer"

    async def test_an_empty_choice_list_is_an_error(self, server):
        server.json({"choices": []})

        with pytest.raises(LlmServerError, match="no choices"):
            await generate(llamacpp(server), "Hello")


class TestWhenTheServerNeverAnswers:
    async def test_gives_up_once_the_request_runs_out_of_time(self, server):
        async def hang(request):
            await asyncio.sleep(1)
            return httpx.Response(200, json=openai_response("too late"))
        server.respond_with(hang)

        with pytest.raises(TimeoutError):
            await generate(llamacpp(server, timeout=0.05), "Hello")


class TestWhenATransientErrorPrecedesSuccess:
    async def test_retries_until_it_succeeds(self, server):
        def flaky(request):
            if server.hits <= 2:
                return httpx.Response(503, text="loading", headers={"Retry-After": "0"})
            return httpx.Response(200, json=openai_response("Recovered"))
        server.respond_with(flaky)

        text = await generate(llamacpp(server, retries=3), "Hello")

        assert text == "Recovered"
        assert server.hits == 3

    async def test_gives_up_after_the_configured_retries(self, server):
        server.status(503)

        with pytest.raises(LlmServerError, match="status 503"):
            await generate(llamacpp(server, retries=2), "Hello")
        assert server.hits == 3


class TestWithASuccessfulResponse:
    async def test_returns_the_content(self, server):
        server.json(openai_response("Hi there"))

        assert await generate(llamacpp(server), "Hello") == "Hi there"
        assert server.captured["stream"] is False
        assert server.captured["model"] == "test-model"

    async def test_returns_plain_spaces_where_the_model_writes_no_break_ones(self, server):
        server.json(openai_response("Dr. Quigley's Marina"))

        assert await generate(llamacpp(server), "Hello") == "Dr. Quigley's Marina"

    async def test_surfaces_token_usage_and_finish_reason(self, server):
        server.json(openai_response("Hi there"))

        [response] = await collect(llamacpp(server), user_request("Hello"), stream=False)

        assert response.usage_metadata.prompt_token_count == 5
        assert response.usage_metadata.candidates_token_count == 3
        assert response.finish_reason == types.FinishReason.STOP
        assert response.partial is False
        assert response.turn_complete is True

    async def test_carries_the_servers_timings_on_the_response_verbatim(self, server):
        server.json(openai_response("Hi there"))

        [response] = await collect(llamacpp(server), user_request("Hello"), stream=False)

        assert response.custom_metadata == {"timings": {"prompt_n": 5, "predicted_n": 3, "predicted_per_second": 40.5}}

    async def test_carries_no_timings_when_the_server_sends_none(self, server):
        server.json({"choices": [{"message": {"role": "assistant", "content": "Hi"}}]})

        [response] = await collect(llamacpp(server), user_request("Hello"), stream=False)

        assert response.custom_metadata is None

    async def test_shows_the_model_a_picture_beside_the_words_as_a_data_url(self, server):
        server.json(openai_response("A stop sign"))
        picture = b"\x89PNG\x00"
        request = LlmRequest(contents=[types.Content(role="user", parts=[
            types.Part(text="what does the sign say"),
            types.Part(inline_data=types.Blob(mime_type="image/png", data=picture)),
        ])])

        await collect(llamacpp(server), request, stream=False)

        assert server.captured["messages"][0]["content"] == [
            {"type": "text", "text": "what does the sign say"},
            {"type": "image_url", "image_url": {"url": "data:image/png;base64," + base64.b64encode(picture).decode()}},
        ]

    async def test_prepends_system_instruction_to_messages(self, server):
        server.json(openai_response("Hi there"))

        await collect(llamacpp(server), await system_request("Hello", "Be helpful"), stream=False)

        assert server.captured["messages"][0] == {"role": "system", "content": "Be helpful"}
        assert server.captured["messages"][1] == {"role": "user", "content": "Hello"}

    async def test_accepts_a_system_instruction_given_as_content(self, server):
        server.json(openai_response("Hi there"))
        instruction = types.Content(parts=[types.Part(text="Be helpful")])

        await collect(llamacpp(server), await system_request("Hello", instruction), stream=False)

        assert server.captured["messages"][0] == {"role": "system", "content": "Be helpful"}

    async def test_sends_the_api_key_as_a_bearer_token(self, server):
        server.json(openai_response("ok"))

        await generate(llamacpp(server, api_key="sk-test"), "Hello")

        assert server.headers["Authorization"] == "Bearer sk-test"

    async def test_sends_only_the_sampling_settings_that_are_set(self, server):
        server.json(openai_response("ok"))

        await generate(llamacpp(server, temperature=0.2, max_tokens=4096), "Hello")

        assert server.captured["temperature"] == 0.2
        assert server.captured["max_tokens"] == 4096
        assert "top_p" not in server.captured


class TestWithStreamingEnabled:
    async def test_assembles_streamed_chunks_into_the_full_response(self, server):
        server.stream(openai_stream("Hello", " world", "!"))

        assert await generate(llamacpp(server), "Hello", stream=True) == "Hello world!"
        assert server.captured["stream"] is True
        assert server.captured["stream_options"] == {"include_usage": True}

    async def test_streams_partials_then_one_final_response_with_usage(self, server):
        server.stream(openai_stream("Hello", " world", "!"))

        responses = await collect(llamacpp(server), user_request("Hello"), stream=True)

        assert [extract_text(r.content) for r in responses if r.partial] == ["Hello", " world", "!"]
        final = responses[-1]
        assert final.partial is False and final.turn_complete is True
        assert extract_text(final.content) == "Hello world!"
        assert final.usage_metadata.prompt_token_count == 5
        assert final.usage_metadata.candidates_token_count == 3

    async def test_carries_the_servers_timings_on_the_final_streamed_response(self, server):
        server.stream(openai_stream("Hello", " world"))

        responses = await collect(llamacpp(server), user_request("Hello"), stream=True)

        assert responses[-1].custom_metadata == {"timings": {"prompt_n": 5, "predicted_n": 3, "predicted_per_second": 40.5}}
        assert responses[0].custom_metadata is None

    async def test_a_stream_that_closes_before_the_model_finishes_is_an_error_not_a_short_answer(self, server):
        server.stream('data: {"choices":[{"delta":{"content":"Hel"},"finish_reason":null}]}\n\n')

        with pytest.raises(LlmServerError, match="llama.cpp stream ended before the answer was complete"):
            await generate(llamacpp(server), "Hello", stream=True)

    async def test_a_data_line_that_is_not_a_chunk_is_an_error_not_a_shorter_answer(self, server):
        server.stream("data: not a chunk\n\n" + openai_stream("Hello", " world"))

        with pytest.raises(LlmServerError, match="stream failed"):
            await generate(llamacpp(server), "Hello", stream=True)

    async def test_streams_plain_spaces_where_the_model_writes_no_break_ones(self, server):
        server.stream(openai_stream("Dr. Quigley's", " Marina"))

        responses = await collect(llamacpp(server), user_request("Hello"), stream=True)

        assert "".join(extract_text(r.content) for r in responses if r.partial) == "Dr. Quigley's Marina"


class TestWithToolCalling:
    async def test_includes_tool_declarations_in_the_request(self, server):
        server.json(openai_response("No tools needed"))

        await collect(llamacpp(server), weather_request("What is the weather?"), stream=False)

        assert server.captured["tools"] == [{"type": "function", "function": {
            "name": "get_weather",
            "description": "Gets the weather for a location",
            "parameters": {"type": "object", "properties": {"location": {"type": "string"}}, "required": ["location"]},
        }}]
        assert "tool_choice" not in server.captured

    async def test_sends_a_declarations_raw_json_schema_untouched_enums_and_all(self, server):
        server.json(openai_response("No tools needed"))
        schema = {"type": "object", "properties": {"location": {"type": "string", "enum": ["Chicago", "Paris"]}}, "required": ["location"]}
        request = user_request("What is the weather?")
        request.config.tools = [types.Tool(function_declarations=[types.FunctionDeclaration(
            name="get_weather", description="Weather now", parameters_json_schema=schema,
        )])]

        await collect(llamacpp(server), request, stream=False)

        function = server.captured["tools"][0]["function"]
        assert function["parameters"] == schema
        assert function["description"] == "Weather now"

    async def test_a_required_call_constrains_the_reply_to_one_call_of_a_declared_tool(self, server):
        server.json(openai_response(FORCED_CALL))

        await collect(llamacpp(server), required_weather_request("What is the weather?"), stream=False)

        assert "tool_choice" not in server.captured
        assert server.captured["tools"]
        assert server.captured["reasoning_budget_tokens"] == 0
        assert server.captured["response_format"] == {"type": "json_schema", "json_schema": {
            "name": "tool_call",
            "schema": {"anyOf": [{
                "type": "object",
                "properties": {
                    "name": {"const": "get_weather"},
                    "arguments": {"type": "object", "properties": {"location": {"type": "string"}}, "required": ["location"]},
                },
                "required": ["name", "arguments"],
            }]},
        }}

    async def test_a_required_call_comes_back_as_a_function_call_part(self, server):
        server.json(openai_response(FORCED_CALL))

        [response] = await collect(llamacpp(server), required_weather_request("What is the weather?"), stream=False)

        [part] = response.content.parts
        assert part.function_call.id.startswith("call_")
        assert part.function_call.name == "get_weather"
        assert part.function_call.args == {"location": "Chicago"}

    async def test_a_required_call_streams_no_json_as_answer_text(self, server):
        server.stream(openai_stream(FORCED_CALL[:20], FORCED_CALL[20:]))

        responses = await collect(llamacpp(server), required_weather_request("What is the weather?"), stream=True)

        [final] = responses
        assert final.partial is False
        assert final.content.parts[0].function_call.args == {"location": "Chicago"}

    async def test_a_reply_that_is_not_a_declared_tool_call_is_an_error(self, server):
        server.json(openai_response("Hello! How can I help?"))

        with pytest.raises(LlmServerError, match="required tool call"):
            await collect(llamacpp(server), required_weather_request("What is the weather?"), stream=False)

    async def test_parses_tool_calls_into_function_call_parts(self, server):
        server.json(openai_tool_call_response("get_weather", '{"location":"Chicago"}'))

        call = function_call(await collect(llamacpp(server), user_request("What is the weather?"), stream=False))

        assert call.id == "call_123"
        assert call.name == "get_weather"
        assert call.args == {"location": "Chicago"}

    async def test_parses_streamed_tool_calls_into_a_final_function_call_part(self, server):
        server.stream(openai_stream_tool_call("get_weather", '{"location":"Chicago"}'))

        responses = await collect(llamacpp(server), user_request("What is the weather?"), stream=True)

        assert [r for r in responses if r.partial] == []
        call = function_call(responses)
        assert call.id == "call_123"
        assert call.name == "get_weather"
        assert call.args == {"location": "Chicago"}

    async def test_a_call_whose_arguments_are_not_json_is_an_error_not_a_call_with_no_arguments(self, server):
        server.json(openai_tool_call_response("get_weather", '{"location": '))

        with pytest.raises(LlmServerError, match='llama.cpp called get_weather with arguments that are not JSON: {"location": '):
            await collect(llamacpp(server), user_request("What is the weather?"), stream=False)

    async def test_a_streamed_call_whose_arguments_are_not_json_is_an_error(self, server):
        server.stream(openai_stream_tool_call("get_weather", '{"location": '))

        with pytest.raises(LlmServerError, match="arguments that are not JSON"):
            await collect(llamacpp(server), user_request("What is the weather?"), stream=True)

    async def test_sends_a_function_response_back_as_a_tool_message(self, server):
        server.json(openai_response("It is sunny in Chicago"))

        responses = await collect(llamacpp(server), function_response_request("get_weather", {"temp": 72}), stream=False)

        assert extract_text(responses[0].content) == "It is sunny in Chicago"
        assistant, tool = server.captured["messages"][1:]
        assert assistant["role"] == "assistant"
        assert assistant["tool_calls"][0]["function"] == {"name": "get_weather", "arguments": "{}"}
        assert tool == {"role": "tool", "tool_call_id": None, "content": '{"temp": 72}'}

    async def test_sends_the_models_earlier_reasoning_back_with_the_tool_call_it_led_to(self, server):
        server.json(openai_response("It is sunny in Chicago"))
        request = function_response_request("get_weather", {"temp": 72})
        request.contents[1].parts.insert(0, types.Part(text="I should look the weather up.", thought=True))

        await collect(llamacpp(server), request, stream=False)

        assistant = server.captured["messages"][1]
        assert assistant["reasoning_content"] == "I should look the weather up."
        assert assistant["content"] == ""


class TestWithReasoningContent:
    async def test_returns_non_streamed_reasoning_as_a_thought_beside_the_answer(self, server):
        server.json(openai_response("The answer is 42", reasoning="Let me think about the bilge"))

        [response] = await collect(llamacpp(server), user_request("review this job"), stream=False)

        assert response.content.parts == [
            types.Part(text="Let me think about the bilge", thought=True),
            types.Part(text="The answer is 42"),
        ]

    async def test_streams_reasoning_as_thoughts_and_ends_with_the_reasoning_beside_the_answer(self, server):
        server.stream(openai_stream_with_reasoning("Let me think...", "The answer is 42"))

        responses = await collect(llamacpp(server, thinking=ThinkingLevel.MEDIUM), user_request("?"), stream=True)

        assert responses[0].partial is True
        assert responses[0].content.parts == [types.Part(text="Let me think...", thought=True)]
        assert responses[-1].partial is False
        assert responses[-1].content.parts == [
            types.Part(text="Let me think...", thought=True),
            types.Part(text="The answer is 42"),
        ]


class TestWithAThinkingLevel:
    async def test_asks_the_server_to_reason_with_that_much_effort(self, server):
        server.json(openai_response("{}"))

        await generate(llamacpp(server, thinking=ThinkingLevel.HIGH), "hi")

        assert server.captured["reasoning_effort"] == "high"
        assert "chat_template_kwargs" not in server.captured


class TestWithThinkingDisabled:
    @pytest.mark.parametrize("thinking", [None, ThinkingLevel.OFF])
    async def test_tells_the_server_not_to_think_via_chat_template_kwargs(self, server, thinking):
        server.json(openai_response("{}"))

        await generate(llamacpp(server, thinking=thinking), "hi")

        assert server.captured["chat_template_kwargs"] == {"enable_thinking": False}
        assert "reasoning_effort" not in server.captured

    async def test_asks_gpt_oss_which_always_reasons_to_reason_as_little_as_it_can(self, server):
        server.json(openai_response("{}"))

        await generate(llamacpp(server, model="gpt-oss-120b", thinking=ThinkingLevel.OFF), "hi")

        assert server.captured["reasoning_effort"] == "low"
        assert "chat_template_kwargs" not in server.captured

    async def test_streams_only_the_answer_keeping_the_reasoning_a_model_does_anyway_on_the_final_response(self, server):
        server.stream(openai_stream_with_reasoning("Let me think...", "The answer is 42"))

        responses = await collect(llamacpp(server, model="gpt-oss-120b", thinking=ThinkingLevel.OFF), user_request("Hello"), stream=True)

        assert responses[0].content.parts == [types.Part(text="The answer is 42")]
        assert responses[-1].content.parts == [
            types.Part(text="Let me think...", thought=True),
            types.Part(text="The answer is 42"),
        ]


class TestModels:
    async def test_lists_the_models_the_server_routes_in_the_servers_order(self, server):
        server.json({"object": "list", "data": [
            {"id": "qwen", "object": "model", "owned_by": "llama-server"},
            {"id": "gpt-oss", "object": "model", "owned_by": "llama-server"},
        ]})

        ids = await llamacpp(server, api_key="sk-test").models()

        assert ids == ["qwen", "gpt-oss"]
        assert server.path == "/v1/models"
        assert server.headers["Authorization"] == "Bearer sk-test"

    async def test_surfaces_a_refused_key_as_a_status_error(self, server):
        server.status(401)

        with pytest.raises(LlmServerError) as raised:
            await llamacpp(server, retries=0).models()

        assert raised.value.status == 401


class TestCapabilities:
    def test_does_not_claim_output_schema_with_tools(self, server):
        assert llamacpp(server).capabilities.output_schema_and_tools is False
