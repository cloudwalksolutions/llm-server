import asyncio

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


async def test_answers_each_call_with_the_next_turn_and_repeats_the_last():
    def said(text):
        return [LlmResponse(content=types.Content(role="model", parts=[types.Part(text=text)]))]

    mock = MockLlm()
    mock.set_turns(said("searching"), said("still searching"), said("found it"))

    assert [await reply(mock) for _ in range(4)] == ["searching", "still searching", "found it", "found it"]


async def test_answers_with_the_default_reply_when_it_was_set_no_turns():
    mock = MockLlm()
    mock.set_turns()

    assert await reply(mock) == "mock response"


async def test_stays_quiet_for_the_delay_it_was_given_before_answering():
    mock = MockLlm()
    mock.set_delay(1)

    with pytest.raises(TimeoutError):
        await asyncio.wait_for(reply(mock), timeout=0.05)


async def test_records_the_requests_it_was_sent():
    mock = MockLlm()

    await reply(mock)

    assert mock.requests[0].contents[0].parts[0].text == "hello"
