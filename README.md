# LLM Server

Setup and remote management for local LLM inference servers, with optional Cloudflare
Tunnel exposure.

To put a chat in front of it for a whole team, with web search, a terminal that runs code and
image generation, install [Shannon](https://shannon.money) and point it at this server.

## Install

| Backend | Script | OS | Use case |
|---------|--------|----|----------|
| **llama.cpp (AMD)** | `scripts/install-llama.sh` | Fedora | AMD GPU (Strix Halo), Vulkan |
| **llama.cpp (NVIDIA)** | `scripts/install-llama-nvidia.sh` | Ubuntu/Mint | NVIDIA GPU, CUDA |

```bash
sudo ./scripts/install-llama.sh          # or install-llama-nvidia.sh
```

Each downloads models, writes a systemd service, installs `llm-status` / `llm-health` /
`llm-logs` / `llm-switch`, and optionally sets up a Cloudflare Tunnel via
`scripts/setup-cloudflare.sh`.

An Ollama installer also exists (`scripts/install-ollama.sh`), but none of the management
or test targets below work against it — see `specs/ollama.md`.

## Architecture

A target may run **one llama-server instance per model**, each on its own loopback port,
with nginx routing on the request's `model` field:

```
client -> cloudflared -> nginx :8080 (njs router, /etc/llama-router/models.json)
                           |-> 127.0.0.1:8081  llama-server@<model-a>
                           |-> 127.0.0.1:8082  llama-server@<model-b>
                           `-> 127.0.0.1:8083  llama-server@<model-c>
```

`llama-server@.service` is rendered from `templates/llama-server@.service.in` and
installed by `make deploy` — **that template is the argv**, so every llama-server flag is
in git and reviewable. Each instance also reads `/opt/llm/instances/<name>.conf`, which
deploy renders per model and systemd expands as `${VAR}` inside the unit.

Because all instances share the template, changing it restarts all of them; `make
deploy-dry` says so before you apply. The nginx njs router and its `models.json` remain
target-owned and are not managed here.

## Setup

Create `.env` (gitignored):

```bash
LLM_HOST='llm.example.com'        # public endpoint, used by the test targets
LLAMA_API_KEY='<64-char key>'     # must match the key on the target
SSH_PASS='...'                    # or SSH_KEY='~/.ssh/id_ed25519'
LLM_SSH_HOST='10.0.0.9'           # the target, for deploy and the SSH-based targets
LLM_SSH_USER='youruser'
LLM_SSH_JUMP=''                   # optional ssh -J host, when the target is not directly reachable
```

Then `make setup` to create `config/llama.yaml` from the example. The target's address
lives only in `.env`; a `remote:` block in the config is refused.

## Configuration

`config/llama.yaml` has a `defaults:` block and a per-instance `instances:` block.
Full schema and commentary: `config/llama.example.yaml`.

llama.cpp decodes WebP images and video by running ffmpeg, which our images do not ship.
`runtime.ffmpeg` pins a static build by URL and sha256; deploy installs it in `/opt/llm/ffmpeg` and
mounts it into every instance. Animated WebP needs ffmpeg 9.0 or newer with the full decoder set:
Fedora's `ffmpeg-free` leaves the animated decoder out.

```yaml
defaults:
  cache_type_k: q8_0
  cache_type_v: q8_0        # must equal cache_type_k
  flash_attn: false

instances:
  my-model:
    port: 8082
    model_file: Qwen3-14B-Q4_K_M.gguf
    context_per_request: 16384      # what ONE request gets
    parallel_slots: 8
```

**`context_per_request` is the number that matters.** llama.cpp's `-c` is a *total* it
divides across slots (`n_ctx_seq = PAD256(n_ctx / n_parallel)` unless `--kv-unified`),
so setting `-c` directly is how you end up serving 2816-token windows by accident.
Deploy derives `-c = context_per_request × parallel_slots` and refuses to proceed if the
result wouldn't survive llama.cpp's rounding.

## Deploy

```bash
make deploy-dry   # diffs the unit + each conf; names exactly what would restart
make deploy       # writes what changed, restarts only that, auto-rolls back on failure
make verify       # yaml == conf == live process == /props == /slots, + a real tool call
```

Deploy preflights the target (runtime, GPU, instance files, router map agreement),
preserves each instance's API key rather than rewriting it, reads back what it wrote
before restarting anything, and touches only what actually changed. It also refuses
configs that would break the target rather than discovering it at restart time: an
invalid KV cache type, a missing container image, two instances on one port, an instance
name that would not survive interpolation, or a control character in any value.

## Testing

```bash
make lint          # shellcheck
make test-unit     # offline: config refusal, derived context, defaults/overrides, goldens
make verify        # live: config vs deployed vs process vs /slots, a streamed tool call, and an image read where a projector is set
make verify-long-prompt  # live, minutes of the model's time: a prompt that nearly fills the window, through the public address, never quiet for long
make test-drift    # asserts verify actually goes RED when the target drifts
make test-context  # effective window, long prompts, tool-shaped turns, truncation
make test          # API smoke test
make test-models   # model selection
make benchmark     # k6 load test, compared against bench/baseline.json
make bench-agent   # streamed + tool-calling + multi-turn; gates on correctness
```

`test-unit` needs nothing — no network, no SSH, no server. `verify`, `test-drift` and
`bench-agent` need SSH. The rest need a reachable endpoint.

`make test-context` reads the required window from `config/llama.yaml` for the instance
under test, so it is correct for every instance rather than asserting one fixed number.
Target a specific instance with `LLM_MODEL=<name>`.

To test the origin directly and rule out CDN problems:

```bash
LLM_ENDPOINT=http://<host>:8080 make test-context
LLM_ENDPOINT=http://<host>:8080 make benchmark
```

### Load testing

`make benchmark` runs two shapes — decode-heavy (short prompt, control) and
prefill-heavy (long prompt, sensitive to context changes) — records llama.cpp's own
`timings`, and diffs against the committed `bench/baseline.json`. Exit codes: `1`
hard failure, `3` inconclusive (too few iterations), `99` k6 SLO breach, `2` bad k6 config.

Errors gate hard; latency and throughput are advisory, because run-to-run variance on
this hardware is wider than any useful tolerance. See `specs/context-window-deploy.md`
for how to turn them into real gates.

Accept a new baseline when a trade is deliberate:

```bash
make benchmark-accept && git commit bench/baseline.json
```

### Agent-workload benchmark

`make benchmark` cannot see the things that actually break for an agent: it sends no
`tools`, does not stream, and is single-turn. `make bench-agent` replays a recorded
multi-turn tool-using session (`tests/fixtures/agent-session.json`) with streaming on,
and **gates hard on correctness** — tool-argument JSON validity, schema conformance,
`finish_reason`, that the answer arrives in more than one frame, and that warm turns
actually reuse the prompt cache. Those are binary properties, so they cannot flake.
Latency is recorded but advisory, as above.

The replayed history is the *recorded* assistant/tool message rather than the model's live
output, so the prompt prefix is identical every run and percentiles stay comparable.

A fixture turn can name the facts its answer must contain (`expect_contains`) or the exact
arguments its tool call must carry (`args_match`). `BENCH_TOOL_CHOICE=turn` forces a call on
tool turns and forbids one on answer turns.

Long-context sessions are generated, not committed, at any depth up to the window:

```bash
tests/fixtures/make-long-session.sh 240000 /tmp/long.json   # ~240k tokens of history
FIXTURE=/tmp/long.json BENCH_ITERATIONS=1 make bench-agent
```

The history is this repo's own, pinned to one commit, with facts planted at 10/50/90%
depth and questions only recall can answer, then a tool call after the long prefix.
Keep `BENCH_OUT_DIR` apart from the fixture's directory: the report is named for the label.

### Measuring, rather than assuming, what a setting costs

```bash
make kv-study-plan   # disk/time budget and target headroom; changes nothing
make kv-study        # measures KV quantization cost -> specs/kv-quant-study.md
```

Compares `f16` / `q8_0` / `q4_0` KV cache — plus the asymmetric arms that isolate whether
K or V is the sensitive one — over two corpora, one prose and one built from real
tool-calling turns, using `llama-perplexity --kl-divergence`. It reports tail KLD and
top-1 token agreement rather than means, because a malformed tool call is a handful of
tokens going wrong.

It studies the routed model at `STUDY_CTX` × `STUDY_CHUNKS` tokens and loads its own copy of
that model, so on a full GPU it refuses until instances are stopped; `--plan` says whether it
fits. The tool-calling corpus is rendered by the live instance, so build it first
(`--corpora`) and stop instances after. The reference logits for one context live in host
RAM: at 131072 they are OOM-killed, so 65536 × 2 chunks is this host's ceiling.

```bash
STUDY_CTX=65536 STUDY_CHUNKS=2 ./scripts/kv-quant-study.sh --corpora
BENCH_DEPTHS=0,32768,131072,250000 ./scripts/kv-quant-study.sh --bench   # prefill per KV type at each depth
STUDY_DIR=/opt/llm/kv-study ./scripts/kv-quant-study.sh --clean          # remove every study's files
```

`--bench` measures time, so stop every instance first: traffic on another one halves it.

## Server management

Every command below covers all instances, or one with `INSTANCE=<name>`:

```bash
make status      # per instance: unit state, restarts, window, slots, metrics, flash-attn
make logs        # recent logs           make logs-f    # live tail
make start | stop | restart | enable | disable
make config      # the target's deployed conf per instance (API key redacted)
make ssh         # SSH in
```

`make status` reads everything from the server rather than inferring it from config,
including the *resolved* flash-attention state — `flash_attn: false` in the config does
not mean it is off. There is no KV-cache-utilisation metric to report; llama.cpp removed
it, so context pressure comes from the per-slot window plus the observed peak.

## Models

```bash
make list-models
make add-model REPO=org/repo MODEL=file.gguf
make switch-model MODEL=file.gguf INSTANCE=name
```

## Whisper

`config/whisper.yaml` runs one [whisper.cpp](https://github.com/ggml-org/whisper.cpp) server on
the GPU, and `enabled:` says whether it runs; `make deploy` converges it. The router serves it at
OpenAI's `/v1/audio/transcriptions`, behind the same key as the models:

```bash
curl https://$LLM_HOST/v1/audio/transcriptions -H "Authorization: Bearer $LLAMA_API_KEY" \
  -F file=@speech.wav -F response_format=verbose_json
```

Its answer is whisper.cpp's, not OpenAI's exactly: with `verbose_json`, the timed words are word
pieces inside each segment (`segments[].words[]`), where a piece that begins with a space starts a
new word. There is no top-level `words`.

```bash
make add-model REPO=ggerganov/whisper.cpp MODEL=ggml-large-v3-turbo.bin   # once, or to change model_file
make deploy
make verify           # transcribes tests/fixtures/audio/jfk.wav through the router
```

## ComfyUI

`config/comfyui.yaml` holds ComfyUI's settings and models, and `enabled:` says whether it
runs; `make deploy` converges it. ComfyUI shares the GPU's memory with the models and
cannot cap itself on this hardware, so enabling it means disabling an instance
(`enabled: false` in `config/llama.yaml`) to make room.

```bash
make comfyui-models   # after changing its models
make deploy
make verify           # includes a real generation while ComfyUI is enabled
```

`make deploy` also owns the tunnel's routes in `/etc/cloudflared/config.yml`. With
these in `.env`, it publishes ComfyUI's API, which refuses a request without the key,
and its web UI, which has no key and must be gated by Cloudflare Access:

```bash
COMFYUI_API_KEY=<openssl rand -hex 32>
COMFYUI_API_HOST=<api hostname>
COMFYUI_UI_HOST=<web UI hostname>
```

An MCP server for ComfyUI, `comfyui-mcp/`, with `generate` (Z-Image Turbo stills), `comic`
(xkcd-style strips drawn by Qwen-Image 2512, with the dialogue lettered in Humor Sans rather than
drawn by the model), `edit` (Qwen-Image-Edit 2511 instruction edits of up to three pictures),
`remove_background` (BiRefNet cutouts), `logo` (Qwen-Image 2512, as a transparent PNG and an SVG
traced by the vtracer CLI that `vtracer:` in `config/comfyui.yaml` pins, as `runtime.ffmpeg` pins
ffmpeg), `video` (Wan 2.2 14B clips, as animated WebP), `animate` (Wan 2.2 14B image-to-video,
or first-to-last frame) and `talk` (Wan 2.2 S2V talking heads, as MP4 with the sound, timed with
the pinned ffprobe), plus `get_job` for a job still rendering,
runs beside it and is published at
`https://<api hostname>/mcp`, where it takes its own key, so either key can be rotated
alone. Deploying it needs `uv` on the machine you deploy from. `https://<api hostname>/upload/`
takes no key: it accepts only the single-use, 10-minute links that `upload_link` hands out, so a
chat's sandbox can put a user's picture into `edit`.

```bash
COMFYUI_MCP_KEY=<openssl rand -hex 32>
```

## Clients

Apps talk to this server through two packages, `go/llm` and `python/cloudwalk_llm`, built on
the official OpenAI and MCP SDKs. Both open from the same configuration, ask a model with a
flat request and answer, stream, attach pictures, offer tools, transcribe through whisper and
render through ComfyUI; both also plug into Google ADK agents and speak to an Ollama.

| Language | Path | Install |
|---|---|---|
| Go | `go/llm` | `go get github.com/cloudwalksolutions/llm-server/go@go/vX.Y.Z` |
| Python | `python/cloudwalk_llm` | `cloudwalk-llm @ git+https://github.com/cloudwalksolutions/llm-server@python/vX.Y.Z#subdirectory=python` |

Configuration is read the way every SDK reads it: `LLM_HOST` and `LLAMA_API_KEY` from the
environment, else `host:` and `key:` in `~/.config/cllm/config.yaml`; ComfyUI the same way with
`COMFYUI_API_HOST` and `COMFYUI_MCP_KEY`, else `comfyui_host:` and `comfyui_key:`.

```go
client, err := llm.Open()
res, err := client.Generate(ctx, llm.Request{
    Prompt: "what does the sign say", System: "Be terse.",
    Images: []llm.Image{picture},   // llm.ImageFile("sign.png")
    Tools:  toolsJSON,              // an OpenAI tools array, untouched
})
res.Text, res.Reasoning, res.ToolCalls, res.FinishReason, res.Usage, res.Timings

for ev, err := range client.Stream(ctx, req) { /* llm.TextDelta, llm.ReasoningDelta, llm.Done */ }
transcript, err := client.Transcribe(ctx, llm.TranscribeRequest{Path: "talk.wav", Format: "verbose_json"})
comfy, err := llm.OpenComfy()
media, err := comfy.Generate(ctx, llm.ImageRequest{Prompt: "a pelican on a pier"})
```

```python
client = LlamaCpp.open()
res = await client.generate("what does the sign say", system="Be terse.", images=[Image.from_path("sign.png")], tools=tools)
async with client.stream("...") as s:
    async for delta in s.text_stream: ...
    res = await s.get_final()
transcript = await client.transcribe("talk.wav", format="verbose_json")
media = await Comfy.open().generate("a pelican on a pier")
```

Errors are typed by status: `*llm.Error` with `llm.ErrUnauthorized` and `llm.ErrNotFound` in
Go; `AuthenticationError` and `NotFoundError` under `LlmServerError` in Python.

A release of the packages is two tags on the same commit, `go/vX.Y.Z` and `python/vX.Y.Z`,
because Go finds a module in a subdirectory only by a tag carrying that prefix; pick the newest
of each from `git tag --list 'go/v*' 'python/v*'`.

`make test-unit` runs both packages offline. `make go-integration` and `make py-integration` run
them against the server in `.env` (chat, whisper and ComfyUI) and an Ollama: a local one when it
answers on `OLLAMA_BASE_URL`, otherwise a Docker container that pulls `qwen2.5:3b` (about 2 GB)
the first time. `USE_OLLAMA=false` skips the Ollama half.

## cllm

`cllm` is the Go package as a binary, for a person at a terminal or a coding agent: it carries no
logic of its own, so whatever it proves against the server, an app with the same configuration
gets.

```bash
curl -fsSL https://cloudwalksolutions.dev/cllm | sh      # or: brew install --cask cloudwalksolutions/tap/cllm
export LLM_HOST=llm.example.com LLAMA_API_KEY=...        # or host: and key: in ~/.config/cllm/config.yaml
cllm health
cllm what is the capital of france
cat notes.md | cllm summarise this
cllm -a photo.png what is on the sign
cllm --tools tools.json "weather in Chicago?"            # prints the calls the model made, never runs them
cllm transcribe meeting.m4a --format srt
cllm generate "a pelican on a pier" -o pelican.png --open
cllm video "waves on a beach" --seconds 2 -o waves.mp4
cllm skills install                                      # teaches Claude Code and pi to use all of the above
```

Exit codes: 2 usage, 3 no such model (stderr names the routed ones), 4 the key was refused,
5 the server failed. A merge to `main` that touches `go/` releases the next patch version as a
GitHub release and a Homebrew cask; `go/vX.Y.Z` and `python/vX.Y.Z` tags are the packages'
own.

## Docs

- `config/llama.example.yaml` — full config schema
- `templates/llama-server@.service.in` — the actual llama-server argv
- `specs/context-window-deploy.md` — architecture, measured memory and prefill, why the routed model runs its shape
- `specs/kv-quant-study.md` — measured cost of KV quantization (generated by `make kv-study`)
- `specs/ollama.md` — why the Ollama backend is installable but unmanaged

## License

[Apache-2.0](LICENSE). See [NOTICE](NOTICE).

## Contributors

- [Walker O'Brien](https://github.com/walkerobrien-cw)
