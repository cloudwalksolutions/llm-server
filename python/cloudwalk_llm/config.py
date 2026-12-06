import os
from pathlib import Path
from typing import Any

import yaml


def default_config() -> dict[str, str]:
    saved = read_config_file()
    return {
        "base_url": host_url(os.environ.get("LLM_HOST") or saved.get("host", "")),
        "api_key": os.environ.get("LLAMA_API_KEY") or saved.get("key", ""),
    }


def host_url(host: str) -> str:
    if not host:
        return ""
    if "://" in host:
        return host.rstrip("/")
    return f"https://{host}"


def config_path() -> Path:
    if xdg := os.environ.get("XDG_CONFIG_HOME"):
        return Path(xdg) / "cllm" / "config.yaml"
    home = os.environ.get("HOME")
    if not home:
        raise ValueError("$HOME is not set, so there is no config file to read")
    return Path(home) / ".config" / "cllm" / "config.yaml"


def read_config_file() -> dict[str, Any]:
    path = config_path()
    if not path.exists():
        return {}
    try:
        loaded = yaml.safe_load(path.read_text()) or {}
    except (yaml.YAMLError, OSError) as error:
        raise ValueError(f"{path}: {error}") from None
    if not isinstance(loaded, dict):
        raise ValueError(f"{path}: not a mapping of settings")
    return {name: str(value) for name, value in loaded.items() if value}
