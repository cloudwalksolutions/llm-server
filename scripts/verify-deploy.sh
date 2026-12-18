#!/usr/bin/env bash
# Assert the RUNNING instances match config/llama.yaml.
#
# Compares three sources per instance: yaml intent -> the target's instance
# conf -> the live process and its reported window. Drift between any two is
# what made the context bug hard to find.
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck disable=SC2164
cd "$SCRIPT_DIR/.."
# shellcheck source=scripts/lib/common.sh
source "$SCRIPT_DIR/lib/common.sh"

load_config "${LLAMA_CONFIG:-config/llama.yaml}" || exit 1

PASSED=0
FAILED=0
ok()  { echo -e "  ${GREEN}PASS${NC} $*"; PASSED=$((PASSED + 1)); }
bad() { echo -e "  ${RED}FAIL${NC} $*"; FAILED=$((FAILED + 1)); }

assert_eq() {
    local label="$1" got="$2" want="$3"
    if [[ "$got" == "$want" ]]; then
        ok "$label = $got"
    else
        bad "$label: want '$want', got '$got'"
    fi
}

# Does a streamed tool call actually work end to end?
#
# This is the only assertion here that tests a capability rather than a value,
# and it is the one the consuming app depends on. It deliberately checks
# behaviour instead of flags, because the flags are not the contract and have
# already moved once:
#   - jinja is a default rather than a flag since llama.cpp b7170, so grepping
#     the cmdline for --jinja would fail on a server that works perfectly
#   - it can still be turned off out of band, by --no-jinja, by the synthesized
#     LLAMA_ARG_NO_JINJA env var (which triggers on presence, not value), by
#     --skip-chat-parsing, or by rolling the container image back below b7170
#   - /props reports chat_template_caps.supports_tools: false on this build
#     while tool calls demonstrably work, so that field is not usable either
# Reassembling the streamed argument deltas also catches the live class of
# upstream bugs where a partial fragment like `{` is flushed before a 500.
assert_streamed_tool_call() {
    local name="$1" port="$2" key="$3" extra="${4:-{\}}" label="${5:-streamed tool call}" body quoted_body out args fr
    body=$(jq -nc --arg m "$name" --argjson mt "$((INST_REASONING_BUDGET + 256))" --argjson extra "$extra" '{
        model: $m, stream: true, max_tokens: $mt, tool_choice: "required",
        messages: [{role: "user", content: "What is the weather in Paris?"}],
        tools: [{type: "function", function: {
            name: "get_weather",
            description: "Get the current weather for a city",
            parameters: {type: "object",
                         properties: {city: {type: "string"}},
                         required: ["city"]}}}]} + $extra')

    quoted_body=$(_shq "$body")
    out=$(remote_exec "curl -s --max-time 120 -H 'Authorization: Bearer $key' \
        -H 'Content-Type: application/json' -d $quoted_body \
        http://127.0.0.1:$port/v1/chat/completions" 2>/dev/null || echo "")

    if [[ -z "$out" ]]; then
        bad "streamed tool call: no response from 127.0.0.1:$port"
        return
    fi
    # Errors come back as a JSON object, not an SSE stream.
    if grep -qE '"error"|requires --jinja|Failed to parse input' <<<"$out"; then
        local message
        message=$(grep -oE '"message":"[^"]{0,120}' <<<"$out" | head -1)
        bad "streamed tool call rejected: $message"
        return
    fi

    local frames
    frames=$(grep '^data: ' <<<"$out" | sed 's/^data: //' | grep -v '^\[DONE\]$')
    args=$(jq -rj '.choices[0].delta.tool_calls[0].function.arguments // empty' <<<"$frames" 2>/dev/null)
    fr=$(jq -r 'select(.choices[0].finish_reason != null) | .choices[0].finish_reason' <<<"$frames" 2>/dev/null | head -1)

    if [[ -z "$args" ]]; then
        local content
        content=$(jq -rj '.choices[0].delta.content // empty' <<<"$frames" 2>/dev/null | head -c 300)
        bad "$label produced no tool_calls arguments (finish_reason=${fr:-none}) content=[$content]"
        return
    fi
    if ! jq -e 'has("city")' <<<"$args" >/dev/null 2>&1; then
        bad "streamed tool args are not valid JSON with the required key: [$args]"
        return
    fi
    assert_eq "$label finish_reason" "$fr" "tool_calls"
    ok "$label args parse as JSON: $args"

    # More than one SSE frame is what "the answer arrives in more than one
    # piece" means from the app side; a single frame means buffering.
    local n
    n=$(grep -c '^data: ' <<<"$out")
    if ((n < 2)); then
        bad "response arrived in $n frame(s) — streaming has regressed to buffering"
    else
        ok "streamed in $n frames"
    fi
}

assert_progress_before_the_first_token() {
    local label="$1" model="$2" port="$3" key="$4" extra="${5:-{\}}" body quoted_body out first
    body=$(jq -nc --arg m "$model" --argjson extra "$extra" '{
        model: $m, stream: true, max_tokens: 8,
        messages: [{role: "user", content: "Say hi."}]} + $extra')
    quoted_body=$(_shq "$body")
    out=$(remote_exec "curl -s --max-time 120 -H 'Authorization: Bearer $key' \
        -H 'Content-Type: application/json' -d $quoted_body \
        http://127.0.0.1:$port/v1/chat/completions" 2>/dev/null || echo "")
    first=$(grep -m1 '^data: ' <<<"$out" | sed 's/^data: //')
    if jq -e 'has("prompt_progress")' <<<"$first" >/dev/null 2>&1; then
        ok "$label: the first frame reports prompt progress, before any token"
    else
        bad "$label: a client hears nothing until the first token; the first frame was [${first:0:300}]"
    fi
}

assert_progress_keeps_coming_through_a_long_prompt() {
    local model="$1" port="$2" key="$3" body out reports count last
    body=$(jq -nc --arg m "$model" --arg nonce "$RANDOM$RANDOM" '{
        model: $m, stream: true, max_tokens: 8,
        messages: [{role: "user", content: ($nonce + " " + ("lorem ipsum dolor sit amet " * 3000) + "\nReply with OK.")}]}')
    out=$(printf '%s' "$body" | remote_exec "curl -s --max-time 300 -H 'Authorization: Bearer $key' \
        -H 'Content-Type: application/json' --data-binary @- \
        http://127.0.0.1:$port/v1/chat/completions" 2>/dev/null || echo "")
    reports=$(grep '^data: ' <<<"$out" | sed 's/^data: //' | grep -v '^\[DONE\]$' | jq -sc 'map(select(has("prompt_progress")) | .prompt_progress)' 2>/dev/null)
    count=$(jq 'length' <<<"${reports:-[]}")
    last=$(jq -c '.[-1]' <<<"${reports:-[]}")
    if ((count >= 3)); then
        ok "a long prompt reports progress $count times before its first token, the last being $last"
    else
        bad "a long prompt went quiet while it was read: progress reports were [${reports:0:300}], the stream began [${out:0:200}]"
    fi
}

# Only a working vision path can name the word in the picture, and it has to do
# so through a tool call, the shape a client uses.
assert_image_seen() {
    local name="$1" port="$2" key="$3" label="$4" image="$5" question="$6" want="$7" body out word
    # shellcheck disable=SC2312
    body=$(jq -nc --arg m "$name" --argjson mt "$((INST_REASONING_BUDGET + 256))" --arg q "$question" \
        --arg mime "image/${image##*.}" \
        --rawfile b64 <(base64 < "$image" | tr -d '\n') '("data:" + $mime + ";base64," + $b64) as $img | {
        model: $m, max_tokens: $mt, tool_choice: "required",
        messages: [{role: "user", content: [
            {type: "text", text: $q},
            {type: "image_url", image_url: {url: $img}}]}],
        tools: [{type: "function", function: {
            name: "record_word",
            description: "Record a word read from an image",
            parameters: {type: "object", properties: {word: {type: "string"}}, required: ["word"]}}}]}')
    out=$(printf '%s' "$body" | remote_exec "curl -s --max-time 180 -H 'Authorization: Bearer $key' \
        -H 'Content-Type: application/json' --data-binary @- \
        http://127.0.0.1:$port/v1/chat/completions" 2>/dev/null || echo "")
    word=$(jq -r '.choices[0].message.tool_calls[0].function.arguments | fromjson | .word' <<<"$out" 2>/dev/null)
    if [[ "${word^^}" =~ ^($want)$ ]]; then
        ok "$label: the model saw \"$word\" through a tool call"
    else
        local reply
        reply=$(jq -c '.error // .choices[0].message' <<<"$out" 2>/dev/null | head -c 200)
        bad "$label: want $want, got [${word:-$reply}]"
    fi
}

# A client may send earlier thinking back as reasoning_content; the template must
# put it back inside <think>, across turns.
assert_replays_reasoning() {
    local port="$1" key="$2" body quoted_body prompt
    body=$(jq -nc '{messages: [
        {role: "user", content: "What is the weather in Paris?"},
        {role: "assistant", content: "", reasoning_content: "replay-marker-tool",
         tool_calls: [{id: "c1", type: "function",
                       function: {name: "get_weather", arguments: "{\"city\":\"Paris\"}"}}]},
        {role: "tool", tool_call_id: "c1", content: "sunny"},
        {role: "assistant", content: "It is sunny.", reasoning_content: "replay-marker-answer"},
        {role: "user", content: "And tomorrow?"}]}')
    quoted_body=$(_shq "$body")
    prompt=$(remote_exec "curl -s --max-time 30 -H 'Authorization: Bearer $key' \
        -H 'Content-Type: application/json' -d $quoted_body \
        http://127.0.0.1:$port/apply-template" 2>/dev/null | jq -r '.prompt // empty' 2>/dev/null)
    for m in replay-marker-tool replay-marker-answer; do
        if tr -s '[:space:]' ' ' <<<"$prompt" | grep -Eq "<think> ?$m ?</think>"; then
            ok "earlier thinking replayed: $m"
        else
            bad "earlier thinking not replayed inside <think>: $m"
        fi
    done
}

echo -e "${BLUE}Verifying $REMOTE_USER@$REMOTE_HOST${NC}\n"
test_ssh || { echo -e "${RED}Cannot reach target${NC}" >&2; exit 1; }

if [[ "$RUNTIME_GPU" == "amd" ]]; then
    echo -e "${YELLOW}gpu memory${NC}"
    cmdline=$(remote_exec "cat /proc/cmdline")
    gib() { remote_exec "cat /sys/class/drm/card*/device/$1 2>/dev/null | sort -n | tail -1" | awk '{printf "%d", $1/1073741824}'; }
    vram=$(gib mem_info_vram_total)
    gtt=$(gib mem_info_gtt_total)
    if ((vram <= 2)); then
        ok "BIOS carve-out is ${vram} GiB"
    else
        bad "BIOS carve-out is ${vram} GiB; set the UMA frame buffer to its minimum"
    fi
    if ((gtt >= 110)); then
        ok "GTT is ${gtt} GiB"
    else
        bad "GTT is ${gtt} GiB, want at least 110"
    fi
    ram=$(remote_exec "awk '/^MemTotal/ {printf \"%d\", \$2/1048576}' /proc/meminfo")
    if ((ram - gtt >= 12)); then
        ok "the system keeps $((ram - gtt)) GiB the GPU cannot take"
    else
        bad "the GPU may take ${gtt} of ${ram} GiB, leaving the system $((ram - gtt)); want at least 12"
    fi
    for arg in amd_iommu=off amdgpu.gttsize; do
        if [[ "$cmdline" == *"$arg"* ]]; then
            bad "kernel cmdline still has $arg"
        else
            ok "kernel cmdline has no $arg"
        fi
    done
    gtt_free=$((gtt - $(gib mem_info_gtt_used)))
    if ((gtt_free >= GTT_FREE_FLOOR_GIB)); then
        ok "free GTT is ${gtt_free} GiB"
    else
        bad "free GTT is ${gtt_free} GiB, want at least $GTT_FREE_FLOOR_GIB"
    fi
    echo ""
fi

mem_available=$(remote_exec "awk '/^MemAvailable/ {printf \"%d\", \$2/1048576}' /proc/meminfo")
if ((mem_available >= MEM_AVAILABLE_FLOOR_GIB)); then
    ok "MemAvailable is ${mem_available} GiB"
else
    bad "MemAvailable is ${mem_available} GiB, want at least $MEM_AVAILABLE_FLOOR_GIB"
fi
echo ""

check_comfyui_is_published() {
    local code
    [[ -n "${COMFYUI_API_HOST:-}" && -n "${COMFYUI_API_KEY:-}" ]] \
        || { bad "COMFYUI_API_HOST and COMFYUI_API_KEY must be set in the env file"; return; }
    code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 15 "https://$COMFYUI_API_HOST/system_stats")
    assert_eq "ComfyUI API without the key" "$code" 401
    code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 15 -H @<(printf 'Authorization: Bearer %s' "$COMFYUI_API_KEY") \
        "https://$COMFYUI_API_HOST/system_stats")
    assert_eq "ComfyUI API with the key" "$code" 200
    code=$(remote_exec "curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:$COMFYUI_UI_PORT/" 2>/dev/null)
    assert_eq "ComfyUI web UI behind Access" "$code" 200
}

check_comfyui_generates_on_the_gpu() {
    local comfy="http://127.0.0.1:$COMFYUI_PORT" device id start image file png
    device=$(remote_exec "curl -s $comfy/system_stats" | jq -r '.devices[0].type // "none"')
    if [[ "$device" != cpu && "$device" != none ]]; then
        ok "ComfyUI runs on $device"
    else
        bad "ComfyUI runs on $device, want a GPU"
    fi

    file=$(mktemp)
    comfyui_render "smoke generation" "$(<tests/fixtures/comfyui/smoke.api.json)" "$file" \
        && assert_real_256_png "smoke generation" "$file"
    rm -f "$file"
}

comfyui_render() {
    local label="$1" workflow="$2" out="$3" comfy="http://127.0.0.1:$COMFYUI_PORT" id entry error image start now
    id=$(jq -c '{prompt: .}' <<<"$workflow" \
        | remote_exec "curl -s -H 'Content-Type: application/json' --data-binary @- $comfy/prompt" \
        | jq -r '.prompt_id // empty')
    [[ -n "$id" ]] || { bad "ComfyUI refused the $label workflow"; return 1; }
    start=$(date +%s)
    until entry=$(remote_exec "curl -s $comfy/history/$id" | jq -c --arg id "$id" '.[$id] // empty') && [[ -n "$entry" ]]; do
        now=$(date +%s)
        ((now - start < 600)) || { bad "$label did not finish in 600s"; return 1; }
        sleep 3
    done
    error=$(jq -r '.status.messages[]? | select(.[0] == "execution_error") | .[1].exception_message' <<<"$entry")
    [[ -z "$error" ]] || { bad "$label failed: $error"; return 1; }
    image=$(jq -r '[.outputs[].images[]?.filename] | first // empty' <<<"$entry")
    remote_exec "curl -s '$comfy/view?type=output&filename=$image'" >"$out"
}

assert_router_model_sees() {
    local label="$1" image="$2" question="$3" want="$4" key
    load_instance "$ROUTER_DEFAULT" || { bad "$label: no router default to look with"; return; }
    key=$(remote_conf_value "$INSTANCES_DIR/$ROUTER_DEFAULT.conf" LLAMA_API_KEY)
    assert_image_seen "$ROUTER_DEFAULT" "$INST_PORT" "$key" "$label" "$image" "$question" "$want"
}

middle_frame() {
    local clip="$1" out="$2" name workflow
    name=$(remote_exec "cat > /tmp/verify-clip.webp && curl -s -F image=@/tmp/verify-clip.webp -F overwrite=true http://127.0.0.1:$COMFYUI_PORT/upload/image" <"$clip" \
        | jq -r '.name // empty')
    [[ -n "$name" ]] || { bad "ComfyUI refused the clip upload"; return 1; }
    workflow=$(jq -nc --arg n "$name" '{
        "1": {class_type: "LoadImage", inputs: {image: $n}},
        "2": {class_type: "ImageFromBatch", inputs: {image: ["1", 0], batch_index: 12, length: 1}},
        "3": {class_type: "SaveImage", inputs: {images: ["2", 0], filename_prefix: "verify-frame"}}}')
    comfyui_render "frame extraction" "$workflow" "$out"
}

assert_real_256_png() {
    local label="$1" file="$2" png bytes
    png=$(xxd -p -s 16 -l 8 "$file")
    if [[ "$png" == 0000010000000100 ]]; then
        ok "$label is a 256x256 PNG"
    else
        bad "$label is not a 256x256 PNG (IHDR $png)"
    fi
    bytes=$(($(wc -c <"$file")))
    if ((bytes > 20000)); then
        ok "$label has detail ($bytes bytes)"
    else
        bad "$label is $bytes bytes, too small to be a real image"
    fi
}

check_comfyui_mcp_generates() {
    local mcp="https://${COMFYUI_API_HOST:-}/mcp" code file viewer
    [[ -n "${COMFYUI_MCP_KEY:-}" ]] || { bad "COMFYUI_MCP_KEY must be set in the env file"; return; }
    code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 15 -X POST "$mcp")
    assert_eq "MCP without the key" "$code" 401

    file=$(mktemp)
    mcp_call generate '{"prompt":"a red apple on a wooden table, studio photo","width":256,"height":256}' \
        | jq -r '._meta.image | select(.mimeType == "image/png") | .data' \
        | base64 -d >"$file" 2>/dev/null
    assert_real_256_png "MCP generate" "$file"
    assert_router_model_sees "MCP generate shows its prompt" "$file" \
        "Record in one word the main object in this picture." 'APPLES?'
    check_comfyui_mcp_edits_an_upload "$file"
    rm -f "$file"

    viewer=$(mcp_rpc resources/read '{"uri":"ui://comfyui/viewer"}' | jq -r '.contents[0].mimeType')
    assert_eq "MCP viewer, which shows the picture in the chat" "$viewer" "text/html;profile=mcp-app"
}

check_comfyui_mcp_edits_an_upload() {
    local picture="$1" link image result edited reuse_code edit_args magic preview
    link=$(mcp_call upload_link '{}' | jq -r '.content[0].text' | grep -o 'https://[^ ]*/upload/[^ ]*')
    [[ -n "$link" ]] || { bad "MCP upload_link gave no link"; return; }
    image=$(curl -sf --max-time 60 -T "$picture" "$link" | jq -r '.image_id // empty')
    if [[ -n "$image" ]]; then
        ok "MCP upload stored the picture as $image"
    else
        bad "MCP upload was refused"
        return
    fi
    reuse_code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 60 -T "$picture" "$link")
    assert_eq "MCP upload link used twice" "$reuse_code" 403

    edit_args=$(jq -nc --arg i "$image" '{prompt: "make the apple bright blue", images: [$i]}')
    result=$(mcp_finished edit "$edit_args")
    edited=$(mktemp)
    jq -r '._meta.image | select(.mimeType == "image/png") | .data' <<<"$result" | base64 -d >"$edited" 2>/dev/null
    magic=$(xxd -p -l 8 "$edited")
    if [[ "$magic" == 89504e470d0a1a0a ]]; then
        ok "MCP edit is a PNG"
        assert_router_model_sees "MCP edit follows its instruction" "$edited" \
            "Record in one word the color of the apple." 'BLUE'
    else
        preview=$(head -c 200 <<<"$result")
        bad "MCP edit is not a PNG: $preview"
    fi
    rm -f "$edited"
    check_comfyui_mcp_cuts_out "$image"
    check_comfyui_mcp_animates "$image"
    check_comfyui_mcp_talks "$image"
}

check_comfyui_mcp_talks() {
    local tone link audio result start talk streams lengths talk_args now preview
    tone=$(mktemp)
    remote_exec "$FFMPEG_DIR/ffmpeg -v error -f lavfi -i sine=frequency=220:duration=3 -f wav -" >"$tone" 2>/dev/null
    link=$(mcp_call upload_link '{}' | jq -r '.content[0].text' | grep -o 'https://[^ ]*/upload/[^ ]*')
    audio=$(curl -sf --max-time 60 -T "$tone" "$link" | jq -r '.audio_id // empty')
    rm -f "$tone"
    if [[ -n "$audio" ]]; then
        ok "MCP upload stored the voice clip as $audio"
    else
        bad "MCP upload refused the voice clip"
        return
    fi

    start=$(date +%s)
    talk_args=$(jq -nc --arg i "$1" --arg a "$audio" '{image: $i, audio: $a, prompt: "an apple on a table"}')
    result=$(mcp_finished talk "$talk_args")
    talk=$(mktemp)
    jq -r '._meta.image | select(.mimeType == "video/mp4") | .data' <<<"$result" | base64 -d >"$talk" 2>/dev/null
    if [[ -s "$talk" ]]; then
        now=$(date +%s)
        ok "MCP talk is an MP4, made in $((now - start))s"
    else
        preview=$(head -c 200 <<<"$result")
        bad "MCP talk is not an MP4: $preview"
        rm -f "$talk"
        return
    fi
    streams=$(remote_exec "cat > /tmp/verify-talk.mp4 && $FFMPEG_DIR/ffprobe -v error -show_entries stream=codec_type -of csv=p=0 /tmp/verify-talk.mp4 | sort | tr '\n' ' '" <"$talk")
    assert_eq "MCP talk streams" "$streams" "audio video "
    lengths=$(remote_exec "for s in a:0 v:0; do $FFMPEG_DIR/ffprobe -v error -select_streams \$s -show_entries stream=duration -of csv=p=0 /tmp/verify-talk.mp4; done | tr '\n' ' '")
    if awk '{exit !($1 - $2 < 0.5 && $2 - $1 < 0.5)}' <<<"$lengths"; then
        ok "MCP talk video lasts as long as its sound ($lengths)"
    else
        bad "MCP talk video and sound lengths differ: $lengths"
    fi
    rm -f "$talk"
}

check_comfyui_mcp_animates() {
    local result start file frame animate_args magic now preview
    start=$(date +%s)
    animate_args=$(jq -nc --arg i "$1" '{image: $i, prompt: "the camera slowly circles the apple", seconds: 1}')
    result=$(mcp_finished animate "$animate_args")
    file=$(mktemp)
    jq -r '._meta.image | select(.mimeType == "image/webp") | .data' <<<"$result" | base64 -d >"$file" 2>/dev/null
    magic=$(head -c 4 "$file")
    if [[ "$magic" == RIFF ]] && grep -q ANIM "$file"; then
        now=$(date +%s)
        ok "MCP animate is an animated WebP, made in $((now - start))s"
        frame=$(mktemp)
        middle_frame "$file" "$frame" \
            && assert_router_model_sees "MCP animate keeps the picture" "$frame" \
                "Record in one word the main object in this scene." 'APPLES?'
        rm -f "$frame"
    else
        preview=$(head -c 200 <<<"$result")
        bad "MCP animate is not an animated WebP: $preview"
    fi
    rm -f "$file"
}

alpha_at_corner_and_center() {
    uv run --quiet --project "$COMFYUI_MCP_SOURCE" python -I -c '
import sys, PIL.Image
picture = PIL.Image.open(sys.argv[1]).convert("RGBA")
print(picture.getpixel((0, 0))[3], picture.getpixel((picture.width // 2, picture.height // 2))[3])' "$1"
}

check_comfyui_mcp_cuts_out() {
    local result cutout alpha cutout_args
    cutout_args=$(jq -nc --arg i "$1" '{image: $i}')
    result=$(mcp_finished remove_background "$cutout_args")
    cutout=$(mktemp)
    jq -r '._meta.downloads[0].data // empty' <<<"$result" | base64 -d >"$cutout" 2>/dev/null
    alpha=$(alpha_at_corner_and_center "$cutout" 2>&1)
    if awk '{exit !($1 == 0 && $2 >= 250)}' <<<"$alpha"; then
        ok "MCP cutout is transparent at the corner and opaque at the center ($alpha)"
    else
        bad "MCP cutout alpha at the corner and the center is $alpha, want 0 and at least 250"
    fi
    rm -f "$cutout"
}

check_comfyui_mcp_draws_a_logo() {
    local result png svg corner_alpha svg_head svg_bytes preview
    result=$(mcp_finished logo '{"description":"a red rocket","text":"ACME"}')
    png=$(mktemp)
    svg=$(mktemp)
    jq -r '._meta.downloads[] | select(.name == "logo.png") | .data' <<<"$result" | base64 -d >"$png" 2>/dev/null
    jq -r '._meta.downloads[] | select(.name == "logo.svg") | .data' <<<"$result" | base64 -d >"$svg" 2>/dev/null
    corner_alpha=$(alpha_at_corner_and_center "$png" 2>&1 | cut -d' ' -f1)
    assert_eq "MCP logo alpha at the corner" "$corner_alpha" "0"
    svg_head=$(head -c 5 "$svg")
    if [[ "$svg_head" == "<?xml" ]] && grep -q "<path" "$svg"; then
        svg_bytes=$(wc -c <"$svg" | tr -d ' ')
        ok "MCP logo has an SVG traced by vtracer ($svg_bytes bytes)"
    else
        preview=$(head -c 200 <<<"$result")
        bad "MCP logo has no SVG: $preview"
    fi
    assert_router_model_sees "MCP logo draws its text" "$png" "Record the word written in this logo." 'ACME'
    rm -f "$png" "$svg"
}

mcp_rpc() {
    local method="$1" params="$2"
    jq -nc --arg m "$method" --argjson p "$params" '{jsonrpc: "2.0", id: 1, method: $m, params: $p}' \
        | curl -s --max-time 290 -H @<(printf 'Authorization: Bearer %s' "$COMFYUI_MCP_KEY") \
            -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
            --data @- "https://$COMFYUI_API_HOST/mcp" \
        | sed -n 's/^data: //p' | jq -c '.result // .error'
}

mcp_call() {
    local call
    call=$(jq -nc --arg t "$1" --argjson a "$2" '{name: $t, arguments: $a}')
    mcp_rpc tools/call "$call"
}

mcp_finished() {
    local start result job now job_args
    start=$(date +%s)
    result=$(mcp_call "$1" "$2")
    while job=$(jq -r '.content[0].text // "" | capture("job_id \"(?<id>[^\"]+)\"").id // empty' <<<"$result") && [[ -n "$job" ]]; do
        now=$(date +%s)
        ((now - start < 1200)) || { echo '{"error": "did not finish in 1200s"}'; return; }
        job_args=$(jq -nc --arg j "$job" '{job_id: $j}')
        result=$(mcp_call get_job "$job_args")
    done
    echo "$result"
}

check_comfyui_mcp_draws_a_comic() {
    local result start file magic now preview
    start=$(date +%s)
    result=$(mcp_finished comic '{"panels":[{"scene":"a stick figure waving","lines":[{"speaker":"ALICE","text":"Hello world"}]}]}')
    file=$(mktemp)
    jq -r '._meta.image | select(.mimeType == "image/png") | .data' <<<"$result" | base64 -d >"$file" 2>/dev/null
    magic=$(xxd -p -l 8 "$file")
    if [[ "$magic" == 89504e470d0a1a0a ]]; then
        now=$(date +%s)
        ok "MCP comic is a PNG, drawn in $((now - start))s"
        assert_router_model_sees "MCP comic letters its dialogue" "$file" \
            "In this comic a speaker's name is followed by what they say. Record the first word of what is said, after the name and never the name." 'HELLO'
    else
        preview=$(head -c 200 <<<"$result")
        bad "MCP comic is not a PNG: $preview"
    fi
    rm -f "$file"
}

check_comfyui_mcp_makes_video() {
    local result start file bytes frame riff webp now preview
    start=$(date +%s)
    result=$(mcp_finished video '{"prompt":"ocean waves rolling onto a sandy beach","seconds":1}')
    file=$(mktemp)
    jq -r '._meta.image | select(.mimeType == "image/webp") | .data' <<<"$result" | base64 -d >"$file" 2>/dev/null
    riff=$(head -c 4 "$file")
    webp=$(head -c 12 "$file" | tail -c 4)
    if [[ "$riff" == RIFF && "$webp" == WEBP ]] && grep -q ANIM "$file"; then
        now=$(date +%s)
        ok "MCP video is an animated WebP, made in $((now - start))s"
    else
        preview=$(head -c 200 <<<"$result")
        bad "MCP video is not an animated WebP: $preview"
    fi
    bytes=$(($(wc -c <"$file")))
    if ((bytes > 20000)); then
        ok "MCP video has detail ($bytes bytes)"
    else
        bad "MCP video is $bytes bytes, too small to be a real clip"
    fi
    frame=$(mktemp)
    middle_frame "$file" "$frame" \
        && assert_router_model_sees "MCP video shows its prompt" "$frame" \
            "Record in one word what this scene shows." 'BEACH|OCEAN|SEA|WAVES?|SHORE|COAST|SURF(ING)?|SAND'
    rm -f "$file" "$frame"
}

if [[ "$COMFYUI_CONFIGURED" == true ]]; then
    echo -e "${YELLOW}comfyui${NC}"
    if [[ "$COMFYUI_ENABLED" == true ]]; then
        comfyui_state=$(remote_exec "systemctl is-active comfyui" 2>/dev/null)
        assert_eq "systemd active" "$comfyui_state" "active"
        lockup_timeout=$(remote_exec "cat /sys/module/amdgpu/parameters/lockup_timeout" 2>/dev/null)
        assert_eq "GPU lockup timeout ms, so a long ComfyUI kernel cannot get the LLM's queue reset" \
            "$lockup_timeout" "10000"
        check_comfyui_generates_on_the_gpu
        check_comfyui_is_published
        check_comfyui_mcp_generates
        check_comfyui_mcp_makes_video
        check_comfyui_mcp_draws_a_comic
        vtracer_sha=$(remote_exec "test -x $VTRACER_DIR/vtracer && cat $VTRACER_DIR/.sha256" 2>/dev/null)
        assert_eq "vtracer is the pinned build" "$vtracer_sha" "$VTRACER_SHA256"
        check_comfyui_mcp_draws_a_logo
    else
        comfyui_state=$(remote_exec "systemctl is-active comfyui" 2>/dev/null)
        assert_eq "systemd active" "$comfyui_state" "inactive"
    fi
    echo ""
fi

check_whisper_transcribes_through_the_router() {
    local key code out text timed speech=/tmp/verify-speech.wav repeated=/tmp/verify-speech-repeated.wav
    code=$(remote_exec "curl -s -o /dev/null -w '%{http_code}' -X POST http://127.0.0.1:8080$WHISPER_ROUTE" 2>/dev/null)
    assert_eq "transcription without the key" "$code" 401
    load_instance "$ROUTER_DEFAULT" || { bad "transcription: no router default to take the key from"; return; }
    key=$(remote_conf_value "$INSTANCES_DIR/$ROUTER_DEFAULT.conf" LLAMA_API_KEY)
    out=$(remote_exec "cat > $speech && $FFMPEG_DIR/ffmpeg -v error -y -stream_loop 3 -i $speech -c copy $repeated \
        && curl -s --max-time 180 -H 'Authorization: Bearer $key' \
        -F file=@$repeated -F response_format=verbose_json http://127.0.0.1:8080$WHISPER_ROUTE; rm -f $speech $repeated" \
        <tests/fixtures/audio/jfk.wav 2>/dev/null || echo "")
    text=$(jq -r '.text // "" | gsub("\\s+"; " ") | ascii_downcase' <<<"$out" 2>/dev/null)
    if [[ "$text" == *"ask not what your country can do for you"* ]]; then
        ok "transcription: Whisper heard the speech in a recording over 1 MB"
    else
        bad "transcription: wanted the fixture's speech, got ${out:0:200}"
        return
    fi
    timed=$(jq '[.segments[].words[] | select(.end > .start)] | length' <<<"$out" 2>/dev/null)
    if ((${timed:-0} > 10)); then
        ok "transcription: $timed word pieces carry their own start and end"
    else
        bad "transcription: wanted word pieces with times, got ${timed:-none}"
    fi
}

if [[ "$WHISPER_CONFIGURED" == true ]]; then
    echo -e "${YELLOW}whisper${NC}"
    whisper_state=$(remote_exec "systemctl is-active whisper-server" 2>/dev/null)
    if [[ "$WHISPER_ENABLED" == true ]]; then
        assert_eq "systemd active" "$whisper_state" "active"
        check_whisper_transcribes_through_the_router
    else
        assert_eq "systemd active" "$whisper_state" "inactive"
    fi
    echo ""
fi

for name in "${INSTANCE_NAMES[@]}"; do
    load_instance "$name" || { echo -e "${RED}bad config for $name${NC}"; FAILED=$((FAILED + 1)); continue; }
    echo -e "${YELLOW}$name${NC} (port $INST_PORT)"

    unit="llama-server@$name"
    unit_state=$(remote_exec "systemctl is-active $unit" 2>/dev/null)
    assert_eq "systemd active" "$unit_state" "active"

    conf="$INSTANCES_DIR/$name.conf"
    conf_value=$(remote_conf_value "$conf" CONTEXT_SIZE)
    assert_eq "conf CONTEXT_SIZE"   "$conf_value" "$INST_TOTAL_CONTEXT"
    conf_value=$(remote_conf_value "$conf" PARALLEL_SLOTS)
    assert_eq "conf PARALLEL_SLOTS" "$conf_value" "$INST_PARALLEL_SLOTS"
    conf_value=$(remote_conf_value "$conf" CACHE_TYPE_K)
    assert_eq "conf CACHE_TYPE_K"   "$conf_value" "$INST_CACHE_TYPE_K"
    conf_value=$(remote_conf_value "$conf" MODEL_FILE)
    assert_eq "conf MODEL_FILE"     "$conf_value" "$INST_MODEL_FILE"

    # The running process, not just the file on disk.
    #
    # MainPID rather than `pgrep -f -- '--alias NAME ' | head -1`: two processes
    # match that pattern (the podman client and the containerized server) and
    # head -1 picked whichever had the lower PID. MainPID is the unit's own
    # process — the podman client — whose argv carries the full flag list.
    cmdline=$(live_cmdline "$unit")
    if [[ -z "$cmdline" ]]; then
        bad "could not read the live cmdline"
    else
        live_value=$(cmdline_arg -c "$cmdline")
        assert_eq "live -c"  "$live_value"  "$INST_TOTAL_CONTEXT"
        live_value=$(cmdline_arg -np "$cmdline")
        assert_eq "live -np" "$live_value" "$INST_PARALLEL_SLOTS"
        live_value=$(cmdline_arg --reasoning-budget "$cmdline")
        assert_eq "live --reasoning-budget" "$live_value" "$INST_REASONING_BUDGET"
        live_value=$(cmdline_arg --cache-ram "$cmdline")
        assert_eq "live --cache-ram MiB" "$live_value" "${INST_CACHE_RAM:-unset}"
        if grep -qF -- "--reasoning-budget-message $INST_REASONING_BUDGET_MESSAGE" <<<"$cmdline"; then
            ok "live --reasoning-budget-message"
        else
            bad "live --reasoning-budget-message is not '$INST_REASONING_BUDGET_MESSAGE'"
        fi
    fi

    # What a client actually gets. Read on the target's loopback port, so this
    # works regardless of what the reverse proxy exposes.
    key=$(remote_conf_value "$conf" LLAMA_API_KEY)
    if [[ -n "$key" && "$cmdline" == *"$key"* ]]; then
        bad "the API key is on the process command line, readable by any local user"
    else
        ok "the API key is not on the process command line"
    fi
    props=$(remote_exec "curl -sf -H 'Authorization: Bearer $key' http://127.0.0.1:$INST_PORT/props" 2>/dev/null || echo "")
    slot_ctx=$(jq -r '.default_generation_settings.n_ctx // empty' <<<"$props" 2>/dev/null || echo "")
    if [[ -n "$slot_ctx" ]]; then
        assert_eq "effective n_ctx/request" "$slot_ctx" "$INST_CONTEXT_PER_REQUEST"
    else
        bad "could not read /props on 127.0.0.1:$INST_PORT"
    fi
    for k in $(jq -r 'keys[]' <<<"$INST_SAMPLING"); do
        have=$(jq -r --arg k "$k" '.default_generation_settings.params[$k] // "unset"' <<<"$props" 2>/dev/null)
        want=$(jq -r --arg k "$k" '.[$k]' <<<"$INST_SAMPLING")
        if [[ "$have" != "unset" ]] && jq -en --argjson h "$have" --argjson w "$want" '($h - $w) | fabs < 1e-6' >/dev/null; then
            ok "effective $k = $have"
        else
            bad "effective $k: want '$want', got '$have'"
        fi
    done

    # /props reports one number for the whole server. /slots reports what each
    # slot actually got, so it catches a divergence /props would average away,
    # and proves the slot COUNT too — which nothing else here checks.
    slots=$(remote_exec "curl -sf -H 'Authorization: Bearer $key' http://127.0.0.1:$INST_PORT/slots" 2>/dev/null || echo "")
    if [[ -z "$slots" ]] || ! jq -e 'type == "array"' <<<"$slots" >/dev/null 2>&1; then
        bad "could not read /slots on 127.0.0.1:$INST_PORT"
    else
        slot_count=$(jq -r 'length' <<<"$slots")
        assert_eq "slot count" "$slot_count" "$INST_PARALLEL_SLOTS"
        # unique so a single mismatched slot cannot hide behind seven correct ones
        slot_ctxs=$(jq -r '[.[].n_ctx] | unique | join(",")' <<<"$slots")
        assert_eq "every slot n_ctx" "$slot_ctxs" "$INST_CONTEXT_PER_REQUEST"
    fi

    assert_streamed_tool_call "$name" "$INST_PORT" "$key"
    assert_streamed_tool_call "$name" "$INST_PORT" "$key" \
        '{"reasoning_budget_tokens": 0, "max_tokens": 128}' "tool call with a per-request budget of 0"
    if ((INST_PARALLEL_SLOTS > 1)); then
        tmp=$(mktemp -d)
        for s in 1 2; do
            (assert_streamed_tool_call "$name" "$INST_PORT" "$key" '{}' "concurrent tool call $s/2") >"$tmp/$s" &
        done
        wait
        cat "$tmp/1" "$tmp/2"
        PASSED=$((PASSED + $(cat "$tmp/1" "$tmp/2" | grep -c PASS)))
        FAILED=$((FAILED + $(cat "$tmp/1" "$tmp/2" | grep -c FAIL)))
        rm -rf "$tmp"
    fi
    vision=$(jq -r '.modalities.vision // false' <<<"$props" 2>/dev/null)
    want_vision=$([[ -n "$INST_MMPROJ_FILE" ]] && echo true || echo false)
    assert_eq "vision" "$vision" "$want_vision"
    if [[ -n "$INST_MMPROJ_FILE" ]]; then
        tmp=$(mktemp -d)
        for s in $(seq 1 "$INST_PARALLEL_SLOTS"); do
            (assert_image_seen "$name" "$INST_PORT" "$key" "image read $s/$INST_PARALLEL_SLOTS" \
                tests/fixtures/img/pelican.png "Record the single word written in this image." PELICAN) >"$tmp/$s" &
        done
        wait
        cat "$tmp"/*
        PASSED=$((PASSED + $(cat "$tmp"/* | grep -c PASS)))
        FAILED=$((FAILED + $(cat "$tmp"/* | grep -c FAIL)))
        rm -rf "$tmp"
        assert_image_seen "$name" "$INST_PORT" "$key" "animated WebP read" \
            tests/fixtures/img/mango.webp "Record the single word written in this image." MANGO
    fi
    if jq -e '.chat_template_caps.supports_preserve_reasoning == true' <<<"$props" >/dev/null 2>&1; then
        assert_replays_reasoning "$INST_PORT" "$key"
    fi
    assert_progress_before_the_first_token "asked for progress" "$name" "$INST_PORT" "$key" '{"return_progress": true}'
    echo ""
done

# nginx routes by this map; a mismatch means requests never reach the instance.
echo -e "${YELLOW}router${NC}"
router=$(remote_exec "cat $ROUTER_MAP 2>/dev/null" || echo "")
for name in "${INSTANCE_NAMES[@]}"; do
    load_instance "$name" || continue
    backend=$(jq -r --arg n "$name" '.[$n] // "missing"' <<<"$router" 2>/dev/null || echo missing)
    assert_eq "$name -> backend" "$backend" "127.0.0.1:$INST_PORT"
done
if load_instance "$ROUTER_DEFAULT"; then
    key=$(remote_conf_value "$INSTANCES_DIR/$ROUTER_DEFAULT.conf" LLAMA_API_KEY)
    assert_progress_before_the_first_token "a streamed chat through the router" "$ROUTER_DEFAULT" 8080 "$key"
    assert_progress_keeps_coming_through_a_long_prompt "$ROUTER_DEFAULT" 8080 "$key"
fi

echo ""
echo "─────────────────────────────────────────"
echo -e "${GREEN}$PASSED passed${NC}, ${RED}$FAILED failed${NC}"
[[ "$FAILED" -eq 0 ]]
