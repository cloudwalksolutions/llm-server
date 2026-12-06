---
name: cllm
description: Use the team's own LLM server from the terminal with cllm: ask a local model a question, show it an image, have it pick a tool call, transcribe a recording, or make a picture or a short clip. Use when a task needs another model's answer or judgement, a transcript of audio, or an image or clip made from a description.
argument-hint: "[prompt] [-m <model>] [-a <image>] [--tools <tools.json>]"
allowed-tools:
  - Bash(cllm *)
---

Everything goes through `cllm`. Data comes back on stdout; progress and the model's reasoning go
to stderr, so stdout is always just the answer.

## Before anything

Run `cllm health`. It prints the server in use and the key's first three characters (never
more), each with where it came from (`--host`, an environment variable, or the config file),
`router ok`, how many models the server routes, and the ComfyUI endpoint when one is configured.
Every command exits with one of these:

| exit | meaning | what to do |
|---|---|---|
| 0 | done | use stdout |
| 2 | usage: a bad flag, file or format | fix the command |
| 3 | no such model; stderr names the models the server routes | pick one of those, or drop `-m` |
| 4 | the server refused the key | stop and ask the person to set `LLAMA_API_KEY`, or `key:` in `~/.config/cllm/config.yaml`. Never print a key and never read that file |
| 5 | the server failed, or the stream was cut | say what stderr said; do not retry blindly |

The server and key come from `LLM_HOST` and `LLAMA_API_KEY`, else from `host:` and `key:` in
`~/.config/cllm/config.yaml`. `--host <hostname>` overrides it for one command.

## Asking

`cllm <prompt>` streams the answer to stdout. Put long input on stdin: it goes before the
argument, so the argument reads as the instruction.

```
cat notes.md | cllm summarise this in three bullets
```

A prompt whose first word is a command name (`models`, `health`, ...) needs `--` before it.

- `-s "<system message>"` sets the system message.
- `-m <model>` picks a model; `cllm models` lists them. Without it the server's default answers.
- `-r low|medium|high` makes the model think first (off by default). Thoughts go to stderr, and
  only when stderr is a terminal, so a pipe never sees them.
- `--no-stream` waits for the whole answer instead of streaming it.
- `--json` prints one object: `text`, `reasoning`, `tool_calls`, `finish_reason`, `usage`
  (`prompt_tokens`, `completion_tokens`, `total_tokens`) and the server's `timings`.

## Showing it a picture

`cllm -a photo.png what is on the sign` (png, jpg, jpeg, webp or gif; repeat `-a` for more). An
exit 5 saying image input is not supported means that model has no vision: try another with `-m`.

## Tool calls

`cllm --tools tools.json "<prompt>"` offers the file's tool definitions, an OpenAI tools array of
`{"type":"function","function":{"name","description","parameters"}}`, and prints a JSON array of
the calls the model made, `[{"id","name","arguments"}]`, or `[]` with the model's words on stderr
when it answered in prose instead. cllm never runs a tool: you run it, and if the model should
continue from the result, put the result in a new prompt.

## Transcribing

`cllm transcribe recording.m4a` prints the text; whisper takes most audio formats. `--format
srt|vtt|json|verbose_json` prints that instead; `verbose_json` carries timed word pieces in
`segments[].words[]` (a piece that starts with a space starts a new word). Minutes of speech take
seconds.

## Pictures and clips

`cllm generate "<description>" -o picture.png` writes a still (`--width` and `--height`, 256 to
2048 in steps of 16, the server's default size when left out) and prints its path; a still takes
up to a few minutes. `cllm video "<description>" --seconds 2 -o clip.mp4` writes a short silent
clip at 480p, or at 720p only when asked (`--resolution 720p`): a 1 second clip takes about 2
minutes, 2 seconds about 7, and 720p or longer clips much more. One clip renders at a time;
asking for another while one renders waits for that one. `--open` shows the result when it is
written. Both need `COMFYUI_API_HOST` and `COMFYUI_MCP_KEY`, or `comfyui_host:` and
`comfyui_key:` in the config file; without them exit 2 says so.

## Don'ts

- No parallel bursts: one `cllm` at a time. The server has a few slots and a clip holds the GPU.
- Long input on stdin, never on the command line.
- Never retry an exit 3 or 4. Retry an exit 5 at most once, after saying what happened.
- `--timeout` (10m) and `--retries` (5) are already what apps use; leave them.

## For code, or an agent that speaks MCP

Apps use the client packages, `go/llm` and `python/cloudwalk_llm`, which read the same
environment and config file; the repo README shows them. An agent that speaks MCP can reach
ComfyUI itself at `https://$COMFYUI_API_HOST/mcp` with `Authorization: Bearer $COMFYUI_MCP_KEY`
(tools `generate`, `video`, `comic`, `edit`, `logo`, `animate`, `talk`, `remove_background`,
`upload_link` and `get_job`), and the models at `https://$LLM_HOST/v1/chat/completions` with
`Authorization: Bearer $LLAMA_API_KEY`.
