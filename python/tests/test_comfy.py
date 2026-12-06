import base64

import httpx
import pytest
from mcp.server.fastmcp import FastMCP
from mcp.server.transport_security import TransportSecuritySettings
from mcp.types import CallToolResult, TextContent

from cloudwalk_llm import AuthenticationError, Comfy, LlmServerError, Media, default_comfy_config

PICTURE = b"\x89PNG"


def rendered(mime, data):
    return CallToolResult(
        content=[TextContent(type="text", text="It is shown to the user above your reply.")],
        _meta={"image": {"mimeType": mime, "data": base64.b64encode(data).decode()}},
    )


def pending(job):
    return CallToolResult(content=[TextContent(type="text", text=f'It is still rendering. Call get_job with job_id "{job}" to get it.')])


class FakeComfy:
    def __init__(self, key, answers):
        self.key = key
        self.answers = list(answers)
        self.calls = []
        self.header = None
        self.mcp = FastMCP("comfyui", stateless_http=True, json_response=True,
                           transport_security=TransportSecuritySettings(enable_dns_rebinding_protection=False))
        self.app = self.mcp.streamable_http_app()
        fake = self

        async def answer(name, args):
            fake.calls.append((name, args))
            return fake.answers.pop(0)

        @self.mcp.tool()
        async def generate(prompt: str, width: int = 1024, height: int = 1024):
            return await answer("generate", {"prompt": prompt, "width": width, "height": height})

        @self.mcp.tool()
        async def video(prompt: str, seconds: int = 2, resolution: str = "480p"):
            return await answer("video", {"prompt": prompt, "seconds": seconds, "resolution": resolution})

        @self.mcp.tool()
        async def get_job(job_id: str):
            return await answer("get_job", {"job_id": job_id})

    async def __aenter__(self):
        self._running = self.mcp.session_manager.run()
        await self._running.__aenter__()
        return self

    async def __aexit__(self, *exc):
        await self._running.__aexit__(*exc)

    def transport(self):
        fake = self

        async def guarded(scope, receive, send):
            headers = dict(scope.get("headers") or [])
            fake.header = headers.get(b"authorization", b"").decode()
            if fake.header != f"Bearer {fake.key}":
                await send({"type": "http.response.start", "status": 401, "headers": [(b"content-type", b"text/plain")]})
                await send({"type": "http.response.body", "body": b"who are you"})
                return
            await fake.app(scope, receive, send)

        return httpx.ASGITransport(app=guarded)


def comfy(fake, key="mcp-key", **overrides):
    return Comfy(endpoint="http://comfy/mcp", api_key=key, transport=fake.transport(), **overrides)


class TestComfy:
    async def test_generates_a_picture_and_returns_its_bytes_and_type(self):
        async with FakeComfy("mcp-key", [rendered("image/png", PICTURE)]) as fake:
            media = await comfy(fake).generate("a pelican", width=640, height=480)

        assert media == Media(mime_type="image/png", data=PICTURE)
        assert fake.calls == [("generate", {"prompt": "a pelican", "width": 640, "height": 480})]
        assert fake.header == "Bearer mcp-key"

    async def test_leaves_the_size_to_the_server_when_none_is_asked_for(self):
        async with FakeComfy("mcp-key", [rendered("image/png", PICTURE)]) as fake:
            await comfy(fake).generate("a pelican")

        assert fake.calls == [("generate", {"prompt": "a pelican", "width": 1024, "height": 1024})]

    async def test_waits_for_a_clip_that_is_still_rendering_by_asking_for_its_job_until_it_is_done(self):
        clip = b"not really an mp4"
        async with FakeComfy("mcp-key", [pending("job-7"), pending("job-7"), rendered("video/mp4", clip)]) as fake:
            media = await comfy(fake).video("waves", seconds=1, resolution="720p")

        assert media == Media(mime_type="video/mp4", data=clip)
        assert fake.calls == [
            ("video", {"prompt": "waves", "seconds": 1, "resolution": "720p"}),
            ("get_job", {"job_id": "job-7"}),
            ("get_job", {"job_id": "job-7"}),
        ]

    async def test_gives_up_on_a_clip_when_the_timeout_ends(self):
        async with FakeComfy("mcp-key", [pending("job-7")] * 500) as fake:
            with pytest.raises(TimeoutError):
                await comfy(fake, timeout=0.05).video("waves")

    async def test_surfaces_the_servers_words_when_a_tool_fails(self):
        failing = CallToolResult(isError=True, content=[TextContent(type="text", text="ComfyUI is down")])
        async with FakeComfy("mcp-key", [failing]) as fake:
            with pytest.raises(LlmServerError, match="comfyui: ComfyUI is down"):
                await comfy(fake).generate("x")

    async def test_surfaces_an_answer_that_is_neither_a_picture_nor_a_job(self):
        nothing = CallToolResult(content=[TextContent(type="text", text="I made nothing")])
        async with FakeComfy("mcp-key", [nothing]) as fake:
            with pytest.raises(LlmServerError, match="comfyui answered with neither a picture nor a job: I made nothing"):
                await comfy(fake).generate("x")

    async def test_surfaces_a_picture_it_cannot_decode_as_no_picture(self):
        broken = rendered("image/png", b"")
        broken.meta["image"]["data"] = "not base64!"
        async with FakeComfy("mcp-key", [broken]) as fake:
            with pytest.raises(LlmServerError, match="neither a picture nor a job"):
                await comfy(fake).generate("x")

    async def test_surfaces_a_refused_key_as_a_status_error(self):
        async with FakeComfy("mcp-key", []) as fake:
            with pytest.raises(AuthenticationError):
                await comfy(fake, key="wrong").generate("x")


class TestDefaultComfyConfig:
    @pytest.fixture(autouse=True)
    def clean_environment(self, tmp_path, monkeypatch):
        monkeypatch.setenv("HOME", str(tmp_path))
        monkeypatch.delenv("XDG_CONFIG_HOME", raising=False)
        monkeypatch.delenv("COMFYUI_API_HOST", raising=False)
        monkeypatch.delenv("COMFYUI_MCP_KEY", raising=False)

    def test_takes_the_comfyui_host_and_key_from_the_environment_pointing_at_its_mcp_endpoint(self, monkeypatch):
        monkeypatch.setenv("COMFYUI_API_HOST", "comfy.example.test")
        monkeypatch.setenv("COMFYUI_MCP_KEY", "mcp-env")

        assert default_comfy_config() == {"endpoint": "https://comfy.example.test/mcp", "api_key": "mcp-env"}

    def test_falls_back_to_comfyui_host_and_comfyui_key_in_the_config_file(self, tmp_path):
        path = tmp_path / ".config" / "cllm" / "config.yaml"
        path.parent.mkdir(parents=True)
        path.write_text("comfyui_host: http://127.0.0.1:8188\ncomfyui_key: mcp-file\n")

        assert default_comfy_config() == {"endpoint": "http://127.0.0.1:8188/mcp", "api_key": "mcp-file"}

    def test_refuses_to_open_without_a_comfyui_and_says_where_one_goes(self):
        with pytest.raises(ValueError, match="no ComfyUI configured: set COMFYUI_API_HOST, or comfyui_host in ~/.config/cllm/config.yaml"):
            Comfy.open()

    async def test_opens_a_client_from_the_environment_alone(self, monkeypatch):
        monkeypatch.setenv("COMFYUI_API_HOST", "http://comfy")
        monkeypatch.setenv("COMFYUI_MCP_KEY", "mcp-env")
        async with FakeComfy("mcp-env", [rendered("image/png", b"\x01")]) as fake:
            media = await Comfy.open(transport=fake.transport()).generate("x")

        assert media.data == b"\x01"
