import os
import stat

import pytest

from cloudwalk_llm import Setting, Settings, save_settings


@pytest.fixture(autouse=True)
def clean_environment(tmp_path, monkeypatch):
    monkeypatch.setenv("HOME", str(tmp_path))
    monkeypatch.delenv("XDG_CONFIG_HOME", raising=False)
    for name in ("LLM_HOST", "LLAMA_API_KEY", "COMFYUI_API_HOST", "COMFYUI_MCP_KEY"):
        monkeypatch.delenv(name, raising=False)


def test_gives_an_app_the_host_and_key_cllm_saved_and_says_they_came_from_the_file():
    save_settings(host="llm.example.test", key="sk-file")

    settings = Settings.load()

    assert settings.host == Setting("llm.example.test", "file")
    assert settings.key == Setting("sk-file", "file")
    assert settings.base_url == "https://llm.example.test"


def test_lets_the_environment_win_over_the_file_one_setting_at_a_time(monkeypatch):
    save_settings(host="file.example.test", key="sk-file")
    monkeypatch.setenv("LLM_HOST", "env.example.test")

    settings = Settings.load()

    assert settings.host == Setting("env.example.test", "env")
    assert settings.key == Setting("sk-file", "file")


def test_keeps_a_urls_scheme_and_drops_a_trailing_slash(monkeypatch):
    monkeypatch.setenv("LLM_HOST", "http://127.0.0.1:8080/")

    assert Settings.load().base_url == "http://127.0.0.1:8080"


def test_carries_the_comfyui_host_and_key_the_same_way(monkeypatch):
    save_settings(comfyui_host="comfy.example.test")
    monkeypatch.setenv("COMFYUI_MCP_KEY", "mcp-env")

    settings = Settings.load()

    assert settings.comfyui_host == Setting("comfy.example.test", "file")
    assert settings.comfyui_key == Setting("mcp-env", "env")


def test_writes_the_file_for_the_user_alone_under_xdg_config_home_when_set(tmp_path, monkeypatch):
    monkeypatch.setenv("XDG_CONFIG_HOME", str(tmp_path / "xdg"))

    save_settings(key="sk-secret")

    path = tmp_path / "xdg" / "cllm" / "config.yaml"
    assert stat.S_IMODE(os.stat(path).st_mode) == 0o600
    assert "sk-secret" in path.read_text()


def test_says_so_when_there_is_nowhere_to_keep_the_file(monkeypatch):
    monkeypatch.delenv("HOME")

    with pytest.raises(ValueError, match=r"\$HOME"):
        Settings.load()


def test_refuses_a_file_it_cannot_read_as_settings(tmp_path):
    path = tmp_path / ".config" / "cllm" / "config.yaml"
    path.parent.mkdir(parents=True)
    path.write_text("host: [not")

    with pytest.raises(ValueError, match="config.yaml"):
        Settings.load()
