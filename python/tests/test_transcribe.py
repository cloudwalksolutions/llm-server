import json

import httpx
import pytest

from cloudwalk_llm import AuthenticationError, LlamaCpp

SPEECH = b"RIFF not really a wave"


@pytest.fixture
def recording(tmp_path):
    path = tmp_path / "jfk.wav"
    path.write_bytes(SPEECH)
    return path


class Whisper:
    def __init__(self):
        self.heard = None
        self.named = None
        self.format = None
        self.header = None
        self.path = None
        self.answer = httpx.Response(200, text="Ask not what your country can do for you.\n")

    def handle(self, request: httpx.Request) -> httpx.Response:
        self.path = request.url.path
        self.header = request.headers.get("Authorization")
        boundary = request.headers["Content-Type"].split("boundary=")[1].encode()
        for part in request.content.split(b"--" + boundary):
            if b'name="file"' in part:
                head, _, body = part.partition(b"\r\n\r\n")
                self.heard = body.rstrip(b"\r\n")
                self.named = head.split(b'filename="')[1].split(b'"')[0].decode()
            if b'name="response_format"' in part:
                self.format = part.partition(b"\r\n\r\n")[2].strip().decode()
        return self.answer

    @property
    def transport(self):
        return httpx.MockTransport(self.handle)


@pytest.fixture
def whisper():
    return Whisper()


def client(whisper):
    return LlamaCpp(model="", base_url="http://llama", api_key="sk-test", transport=whisper.transport, retries=0)


class TestTranscribe:
    async def test_sends_the_recording_with_the_key_and_returns_what_whisper_heard_as_text_by_default(self, whisper, recording):
        transcript = await client(whisper).transcribe(recording)

        assert transcript.text == "Ask not what your country can do for you.\n"
        assert transcript.body == transcript.text
        assert whisper.path == "/v1/audio/transcriptions"
        assert whisper.heard == SPEECH
        assert whisper.named == "jfk.wav"
        assert whisper.format == "text"
        assert whisper.header == "Bearer sk-test"

    async def test_asks_for_another_format_and_keeps_the_body_verbatim_beside_the_text(self, whisper, recording):
        body = {"text": "Ask not.", "segments": [{"start": 0, "end": 1.5, "text": "Ask not."}]}
        whisper.answer = httpx.Response(200, json=body)

        transcript = await client(whisper).transcribe(recording, format="verbose_json")

        assert whisper.format == "verbose_json"
        assert transcript.text == "Ask not."
        assert json.loads(transcript.body) == body

    async def test_refuses_a_format_whisper_does_not_offer_before_sending_anything(self, whisper, recording):
        with pytest.raises(ValueError, match="format is text, json, srt, vtt or verbose_json, not 'mp3'"):
            await client(whisper).transcribe(recording, format="mp3")
        assert whisper.heard is None

    async def test_surfaces_a_recording_it_cannot_read(self, whisper):
        with pytest.raises(FileNotFoundError, match="talk.wav"):
            await client(whisper).transcribe("/nowhere/talk.wav")

    async def test_surfaces_a_refused_key_as_a_status_error(self, whisper, recording):
        whisper.answer = httpx.Response(401, text="no key")

        with pytest.raises(AuthenticationError):
            await client(whisper).transcribe(recording)
