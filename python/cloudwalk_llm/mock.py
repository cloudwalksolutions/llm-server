import asyncio
from typing import AsyncGenerator

from google.adk.models._capabilities import LlmCapabilities
from google.adk.models.base_llm import BaseLlm
from google.adk.models.llm_request import LlmRequest
from google.adk.models.llm_response import LlmResponse
from google.genai import types
from pydantic import PrivateAttr


def text_response(text: str) -> LlmResponse:
    return LlmResponse(content=types.Content(role="model", parts=[types.Part(text=text)]), partial=False, turn_complete=True)


class MockLlm(BaseLlm):
    model: str = "mock-llm"
    _turns: list[list[LlmResponse]] = PrivateAttr(default_factory=lambda: [[text_response("mock response")]])
    _delay: float = PrivateAttr(default=0.0)
    _errors: list[Exception] = PrivateAttr(default_factory=list)
    _requests: list[LlmRequest] = PrivateAttr(default_factory=list)

    @property
    def capabilities(self) -> LlmCapabilities:
        return LlmCapabilities(output_schema_and_tools=False)

    @property
    def requests(self) -> list[LlmRequest]:
        return self._requests

    def set_text(self, text: str):
        self.set_turns([text_response(text)])

    def set_responses(self, *responses: LlmResponse):
        self.set_turns(list(responses))

    def set_turns(self, *turns: list[LlmResponse]):
        """Answers each call with the next turn's responses, repeating the last turn once the others are used."""
        self._turns = list(turns) or [[text_response("mock response")]]

    def set_delay(self, seconds: float):
        """Waits this long before answering each call, like a model that is slow to start."""
        self._delay = seconds

    def set_error(self, error: Exception):
        self._errors = [error]

    async def generate_content_async(
        self, llm_request: LlmRequest, stream: bool = False
    ) -> AsyncGenerator[LlmResponse, None]:
        self._requests.append(llm_request)
        await asyncio.sleep(self._delay)
        if self._errors:
            raise self._errors.pop(0)
        turn = self._turns.pop(0) if len(self._turns) > 1 else self._turns[0]
        for response in turn:
            yield response
