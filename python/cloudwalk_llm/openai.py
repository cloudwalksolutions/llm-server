import base64
import json
from typing import Any

from google.adk.models.llm_request import LlmRequest
from google.genai import types

from cloudwalk_llm.errors import LlmServerError

PLAIN_SPACES = str.maketrans({" ": " ", " ": " "})


def extract_text(content: types.Content | None) -> str:
    if content is None or not content.parts:
        return ""
    return "".join(part.text for part in content.parts if part.text and not part.thought)


def thoughts(content: types.Content) -> str:
    return "".join(part.text for part in content.parts or [] if part.text and part.thought)


def thought_parts(reasoning: str) -> list[types.Part]:
    if not reasoning:
        return []
    return [types.Part(text=reasoning, thought=True)]


def usage_metadata(prompt: int, completion: int) -> types.GenerateContentResponseUsageMetadata:
    return types.GenerateContentResponseUsageMetadata(
        prompt_token_count=prompt,
        candidates_token_count=completion,
        total_token_count=prompt + completion,
    )


def to_chat_messages(contents: list[types.Content]) -> list[dict[str, Any]]:
    messages: list[dict[str, Any]] = []
    for content in contents:
        role = "assistant" if content.role == "model" else content.role
        reasoning = thoughts(content)
        for part in content.parts or []:
            if part.function_call:
                message: dict[str, Any] = {
                    "role": "assistant",
                    "content": "",
                    "tool_calls": [{
                        "id": part.function_call.id,
                        "type": "function",
                        "function": {
                            "name": part.function_call.name,
                            "arguments": json.dumps(part.function_call.args or {}),
                        },
                    }],
                }
                if reasoning:
                    message["reasoning_content"] = reasoning
                messages.append(message)
            elif part.function_response:
                messages.append({
                    "role": "tool",
                    "tool_call_id": part.function_response.id,
                    "content": json.dumps(part.function_response.response or {}),
                })
        text = extract_text(content)
        if not text:
            continue
        shown = pictures(content)
        if shown and role == "user":
            messages.append({"role": role, "content": [{"type": "text", "text": text}, *shown]})
        else:
            messages.append({"role": role, "content": text})
    return messages


def pictures(content: types.Content) -> list[dict[str, Any]]:
    return [
        {"type": "image_url", "image_url": {
            "url": f"data:{part.inline_data.mime_type};base64,{base64.b64encode(part.inline_data.data).decode()}",
        }}
        for part in content.parts or [] if part.inline_data and part.inline_data.data
    ]


def system_text(instruction) -> str:
    if instruction is None:
        return ""
    if isinstance(instruction, str):
        return instruction
    if isinstance(instruction, types.Content):
        return extract_text(instruction)
    if isinstance(instruction, types.Part):
        return instruction.text or ""
    return "".join(system_text(item) for item in instruction)


def with_system_instruction(messages: list[dict[str, Any]], request: LlmRequest) -> list[dict[str, Any]]:
    text = system_text(request.config.system_instruction)
    if not text:
        return messages
    return [{"role": "system", "content": text}, *messages]


def convert_schema(schema: types.Schema | None) -> dict[str, Any]:
    if schema is None:
        return {"type": "object", "properties": {}}
    converted: dict[str, Any] = {"type": (schema.type or types.Type.OBJECT).lower()}
    if converted["type"] == "object":
        converted["properties"] = {name: convert_schema(sub) for name, sub in (schema.properties or {}).items()}
    if schema.required:
        converted["required"] = list(schema.required)
    return converted


def convert_tools(tools: list[types.Tool]) -> list[dict[str, Any]]:
    converted = []
    for tool in tools:
        for declaration in tool.function_declarations or []:
            parameters = declaration.parameters_json_schema or convert_schema(declaration.parameters)
            function: dict[str, Any] = {"name": declaration.name, "parameters": parameters}
            if declaration.description:
                function["description"] = declaration.description
            converted.append({"type": "function", "function": function})
    return converted


def tool_call_part(call_id: str | None, name: str, arguments: str) -> types.Part:
    try:
        args = json.loads(arguments) if arguments else {}
    except json.JSONDecodeError:
        raise LlmServerError(f"llama.cpp called {name} with arguments that are not JSON: {arguments}") from None
    return types.Part(function_call=types.FunctionCall(id=call_id, name=name, args=args))


class ToolCallAccumulator:
    def __init__(self):
        self._calls: dict[int, dict[str, str | None]] = {}

    def add(self, fragments: list[dict[str, Any]]):
        for fragment in fragments:
            call = self._calls.setdefault(fragment.get("index", 0), {"id": None, "name": "", "arguments": ""})
            if fragment.get("id"):
                call["id"] = fragment["id"]
            function = fragment.get("function") or {}
            if function.get("name"):
                call["name"] = function["name"]
            call["arguments"] = (call["arguments"] or "") + (function.get("arguments") or "")

    def parts(self) -> list[types.Part]:
        return [tool_call_part(call["id"], call["name"] or "", call["arguments"] or "") for call in self._calls.values()]
