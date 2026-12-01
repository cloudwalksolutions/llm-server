import pytest
from google.adk.models.llm_response import LlmResponse
from google.genai import types

from cloudwalk_llm import MockLlm, extract_text
from tests.conftest import collect, user_request


async def reply(mock):
    responses = await collect(mock, user_request("hello"), stream=False)
    return extract_text(responses[-1].content)


async def test_answers_with_a_default_reply():
    assert await reply(MockLlm()) == "mock response"


async def test_answers_with_the_text_it_was_given_every_time():
    mock = MockLlm()
    mock.set_text("391")

    assert await reply(mock) == "391"
    assert await reply(mock) == "391"


async def test_replays_the_responses_it_was_given_in_order():
    first = LlmResponse(content=types.Content(role="model", parts=[types.Part(text="Let")]), partial=True)
    last = LlmResponse(content=types.Content(role="model", parts=[types.Part(text="Let me")]), partial=False)
    mock = MockLlm()
    mock.set_responses(first, last)

    assert await collect(mock, user_request("hello"), stream=True) == [first, last]


async def test_raises_a_set_error_once_then_answers_again():
    mock = MockLlm()
    mock.set_error(RuntimeError("LLM error"))

    with pytest.raises(RuntimeError, match="LLM error"):
        await reply(mock)
    assert await reply(mock) == "mock response"


async def test_records_the_requests_it_was_sent():
    mock = MockLlm()

    await reply(mock)

    assert mock.requests[0].contents[0].parts[0].text == "hello"
