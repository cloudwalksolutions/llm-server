import json
import os
from urllib.request import urlopen

import pytest
from google.genai import types

from cloudwalk_llm import Comfy, LlamaCpp, LlmServerError, Ollama, ThinkingLevel, extract_text
from tests.conftest import collect, function_call, function_response_request, generate, required_weather_request, weather_request

pytestmark = pytest.mark.integration

OLLAMA_TEST_MODEL = "qwen2.5:3b"


@pytest.fixture
def live():
    if not os.environ.get("LLAMACPP_API_KEY"):
        pytest.skip("LLAMACPP_API_KEY not set")

    def build(thinking=None, api_key=None):
        return LlamaCpp(
            model=os.environ["LLAMACPP_MODEL"],
            base_url=os.environ["LLAMACPP_BASE_URL"],
            api_key=api_key or os.environ["LLAMACPP_API_KEY"],
            max_tokens=4096,
            thinking=thinking,
            timeout=300,
        )
    return build


class TestLlamaCppAgainstTheLiveServer:
    async def test_generates_a_text_response(self, live):
        assert await generate(live(), "Say hello")

    async def test_generates_a_small_picture_through_the_comfyui_mcp_endpoint(self):
        if not os.environ.get("COMFYUI_MCP_KEY"):
            pytest.skip("COMFYUI_MCP_KEY not set")

        media = await Comfy.open().generate("a pelican on a pier", width=256, height=256)

        assert media.mime_type == "image/png"
        assert media.data[:4] == b"\x89PNG"

    async def test_transcribes_the_recording_in_the_fixtures_through_the_router(self, live):
        transcript = await live().transcribe("../tests/fixtures/audio/jfk.wav", format="verbose_json")

        assert "ask not what your country can do for you" in transcript.text.lower()
        assert '"segments"' in transcript.body

    async def test_returns_parseable_json_when_thinking_is_off(self, live):
        text = await generate(live(ThinkingLevel.OFF), 'Reply with ONLY this JSON, no other text: {"ok": true}')

        assert json.loads(text) == {"ok": True}

    async def test_answers_with_the_answer_never_the_reasoning_behind_it(self, live):
        text = await generate(live(ThinkingLevel.LOW), "What is 17 times 23? Reply with only the number.")

        assert text.strip() == "391"

    async def test_rejects_an_invalid_api_key(self, live):
        with pytest.raises(LlmServerError, match="status 401"):
            await generate(live(api_key="invalid-api-key"), "Say hello")

    @pytest.mark.parametrize("stream", [False, True])
    async def test_calls_a_tool_when_given_a_function_declaration(self, live, stream):
        call = function_call(await collect(live(), weather_request("What is the weather in Chicago?"), stream))

        assert call.name == "get_weather"
        assert "location" in call.args

    async def test_calls_a_tool_when_the_turn_requires_one_even_if_it_would_rather_answer(self, live):
        call = function_call(await collect(live(), required_weather_request("Say hello to me."), stream=False))

        assert call is not None and call.name == "get_weather"

    async def test_answers_from_a_tools_result_after_its_own_reasoning_is_sent_back(self, live):
        model = live(ThinkingLevel.MEDIUM)
        request = weather_request("What is the weather in Chicago?")
        responses = await collect(model, request, stream=False)
        call = function_call(responses)
        assert call is not None

        request.contents += [responses[-1].content, types.Content(role="user", parts=[types.Part(function_response=types.FunctionResponse(
            id=call.id, name=call.name, response={"forecast": "snowing, 12 degrees"}))])]
        answer = extract_text((await collect(model, request, stream=False))[-1].content)

        assert "snow" in answer.lower()


@pytest.fixture(scope="module")
def ollama_base_url():
    if os.environ.get("USE_OLLAMA") != "true":
        pytest.skip("USE_OLLAMA not enabled")
    local = os.environ.get("OLLAMA_BASE_URL", "http://localhost:11434")
    try:
        urlopen(f"{local}/api/version", timeout=2)
    except OSError:
        from testcontainers.ollama import OllamaContainer

        with OllamaContainer("ollama/ollama:0.5.12") as container:
            container.pull_model(OLLAMA_TEST_MODEL)
            yield container.get_endpoint()
        return
    urlopen(f"{local}/api/pull", data=json.dumps({"name": OLLAMA_TEST_MODEL, "stream": False}).encode(), timeout=1800)
    yield local


@pytest.fixture
def ollama(ollama_base_url):
    return Ollama(model=OLLAMA_TEST_MODEL, base_url=ollama_base_url, timeout=300)


class TestOllamaAgainstALiveServer:
    async def test_generates_a_text_response(self, ollama):
        assert await generate(ollama, "Say hello")

    @pytest.mark.parametrize("stream", [False, True])
    async def test_calls_a_tool_when_given_a_function_declaration(self, ollama, stream):
        call = function_call(await collect(ollama, weather_request("What is the weather in Chicago?"), stream))

        assert call.name == "get_weather"
        assert "location" in call.args

    async def test_answers_a_request_carrying_a_prior_tool_call(self, ollama):
        responses = await collect(ollama, function_response_request("get_weather", {"temperature": 72}), stream=False)

        assert extract_text(responses[-1].content)
