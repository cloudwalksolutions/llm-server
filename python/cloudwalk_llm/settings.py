import os
from dataclasses import dataclass
from pathlib import Path

import yaml

ENV = {"host": "LLM_HOST", "key": "LLAMA_API_KEY", "comfyui_host": "COMFYUI_API_HOST", "comfyui_key": "COMFYUI_MCP_KEY"}


@dataclass(frozen=True)
class Setting:
    value: str = ""
    source: str = ""


@dataclass(frozen=True)
class Settings:
    host: Setting = Setting()
    key: Setting = Setting()
    comfyui_host: Setting = Setting()
    comfyui_key: Setting = Setting()

    @classmethod
    def load(cls) -> "Settings":
        saved = read_saved()
        return cls(**{name: resolved(os.environ.get(env, ""), saved.get(name, "")) for name, env in ENV.items()})

    @property
    def base_url(self) -> str:
        if "://" in self.host.value:
            return self.host.value.rstrip("/")
        return f"https://{self.host.value}"


def save_settings(**fields: str) -> None:
    saved = read_saved()
    saved.update(fields)
    path = settings_path()
    path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    path.write_text(yaml.safe_dump({name: value for name, value in saved.items() if value}))
    path.chmod(0o600)


def resolved(env: str, file: str) -> Setting:
    if env:
        return Setting(env, "env")
    if file:
        return Setting(file, "file")
    return Setting()


def settings_path() -> Path:
    if xdg := os.environ.get("XDG_CONFIG_HOME"):
        return Path(xdg) / "cllm" / "config.yaml"
    home = os.environ.get("HOME")
    if not home:
        raise ValueError("$HOME is not set, so there is nowhere to keep the config")
    return Path(home) / ".config" / "cllm" / "config.yaml"


def read_saved() -> dict[str, str]:
    path = settings_path()
    if not path.exists():
        return {}
    try:
        loaded = yaml.safe_load(path.read_text()) or {}
    except yaml.YAMLError as error:
        raise ValueError(f"{path}: {error}") from None
    if not isinstance(loaded, dict):
        raise ValueError(f"{path}: not a mapping of settings")
    return {name: str(loaded[name]) for name in ENV if loaded.get(name)}
