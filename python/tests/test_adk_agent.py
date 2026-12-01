import httpx
from google.adk.agents import Agent
from google.adk.runners import Runner
from google.adk.sessions import InMemorySessionService
from google.genai import types

from cloudwalk_llm import LlamaCpp, Ollama
from tests.conftest import ollama_response, openai_response, openai_tool_call_response


def get_weather(location: str) -> dict:
    """Gets the weather for a location."""
    return {"forecast": f"snowing in {location}"}


async def ask(model, question: str) -> str:
    sessions = InMemorySessionService()
    session = await sessions.create_session(app_name="test", user_id="u")
    runner = Runner(
        agent=Agent(name="assistant", model=model, instruction="Answer briefly.", tools=[get_weather]),
        app_name="test",
        session_service=sessions,
    )
    reply = ""
    async for event in runner.run_async(
        user_id="u",
        session_id=session.id,
        new_message=types.Content(role="user", parts=[types.Part(text=question)]),
    ):
        if event.content and event.content.parts and not event.partial:
            reply += "".join(part.text or "" for part in event.content.parts if not part.thought)
    return reply


async def test_an_adk_agent_calls_a_tool_through_llamacpp_and_answers_from_its_result(server):
    def respond(request):
        if server.hits == 1:
            return httpx.Response(200, json=openai_tool_call_response("get_weather", '{"location":"Chicago"}'))
        return httpx.Response(200, json=openai_response("It is snowing in Chicago."))
    server.respond_with(respond)
    model = LlamaCpp(model="test-model", base_url="http://llama", transport=server.transport)

    reply = await ask(model, "What is the weather in Chicago?")

    assert reply == "It is snowing in Chicago."
    tool_message = server.captured["messages"][-1]
    assert tool_message["role"] == "tool"
    assert tool_message["tool_call_id"] == "call_123"
    assert "snowing in Chicago" in tool_message["content"]
    system = server.captured["messages"][0]
    assert system["role"] == "system"
    assert "Answer briefly." in system["content"]


async def test_an_adk_agent_answers_through_ollama(server):
    server.json(ollama_response("Hello there."))
    model = Ollama(model="test-model", base_url="http://ollama", transport=server.transport)

    assert await ask(model, "Say hello") == "Hello there."
