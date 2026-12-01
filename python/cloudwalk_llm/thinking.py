from enum import Enum


class ThinkingLevel(str, Enum):
    OFF = "off"
    LOW = "low"
    MEDIUM = "medium"
    HIGH = "high"


def thinking_on(level: ThinkingLevel | None) -> bool:
    return level is not None and level != ThinkingLevel.OFF
