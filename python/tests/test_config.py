import pytest

from cloudwalk_llm import LlamaCpp, default_config
from tests.conftest import openai_response


@pytest.fixture(autouse=True)
def clean_environment(tmp_path, monkeypatch):
    monkeypatch.setenv("HOME", str(tmp_path))
    monkeypatch.delenv("XDG_CONFIG_HOME", raising=False)
    monkeypatch.delenv("LLM_HOST", raising=False)
    monkeypatch.delenv("LLAMA_API_KEY", raising=False)


def save_file(home, text):
    path = home / ".config" / "cllm" / "config.yaml"
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text)
    return path


def test_takes_the_host_and_key_from_the_environment_as_every_sdk_does(monkeypatch):
    monkeypatch.setenv("LLM_HOST", "env.example.test")
    monkeypatch.setenv("LLAMA_API_KEY", "sk-env")

    assert default_config() == {"base_url": "https://env.example.test", "api_key": "sk-env"}


def test_falls_back_to_the_config_file_one_setting_at_a_time(tmp_path, monkeypatch):
    save_file(tmp_path, "host: file.example.test\nkey: sk-file\n")
    monkeypatch.setenv("LLAMA_API_KEY", "sk-env")

    assert default_config() == {"base_url": "https://file.example.test", "api_key": "sk-env"}


def test_reads_the_file_under_xdg_config_home_when_that_is_set(tmp_path, monkeypatch):
    xdg = tmp_path / "xdg"
    (xdg / "cllm").mkdir(parents=True)
    (xdg / "cllm" / "config.yaml").write_text("host: xdg.example.test\n")
    monkeypatch.setenv("XDG_CONFIG_HOME", str(xdg))

    assert default_config()["base_url"] == "https://xdg.example.test"


def test_keeps_a_urls_scheme_and_drops_a_trailing_slash(monkeypatch):
    monkeypatch.setenv("LLM_HOST", "http://127.0.0.1:8080/")

    assert default_config()["base_url"] == "http://127.0.0.1:8080"


def test_leaves_the_config_empty_when_nothing_is_set():
    assert default_config() == {"base_url": "", "api_key": ""}


def test_says_so_when_the_file_cannot_be_located_or_read_as_config(tmp_path, monkeypatch):
    monkeypatch.delenv("HOME")
    with pytest.raises(ValueError, match=r"\$HOME"):
        default_config()

    monkeypatch.setenv("HOME", str(tmp_path))
    save_file(tmp_path, "host: [not")
    with pytest.raises(ValueError, match="config.yaml"):
        default_config()

    save_file(tmp_path, "- a list")
    with pytest.raises(ValueError, match="not a mapping"):
        default_config()


async def test_opens_the_client_an_app_needs_from_the_environment_alone(server, monkeypatch):
    monkeypatch.setenv("LLM_HOST", "http://llama")
    monkeypatch.setenv("LLAMA_API_KEY", "sk-env")
    server.json(openai_response("Hi"))

    res = await LlamaCpp.open(transport=server.transport).generate("Hello")

    assert res.text == "Hi"
    assert server.headers["Authorization"] == "Bearer sk-env"


def test_refuses_to_open_without_a_server_and_says_where_one_goes():
    with pytest.raises(ValueError, match="no server configured: set LLM_HOST, or host in ~/.config/cllm/config.yaml"):
        LlamaCpp.open()
