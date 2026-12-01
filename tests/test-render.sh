#!/usr/bin/env bash
# Offline tests: config validation, defaults/override merging, derived context
# arithmetic, and golden renders of the per-instance conf files.
#
# No network, no SSH, no server. Safe to run anywhere.
#
# Usage: ./tests/test-render.sh [test-name]
#        ./tests/test-render.sh --accept    regenerate golden files
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck disable=SC2164
cd "$SCRIPT_DIR/.."
# shellcheck source=scripts/lib/common.sh
source scripts/lib/common.sh

GREEN='\033[0;32m'
RED='\033[0;31m'
BLUE='\033[0;34m'
NC='\033[0m'

GOLDEN="tests/golden"
FIXTURES="tests/fixtures"
DEPLOY="./scripts/deploy-llama.sh"
export BASE_LLAMA_API_KEY=TESTKEY

PASSED=0
FAILED=0
pass() { echo -e "${GREEN}PASS${NC}: $*"; PASSED=$((PASSED + 1)); }
fail() { echo -e "${RED}FAIL${NC}: $*"; FAILED=$((FAILED + 1)); }

render() { LLAMA_CONFIG="$FIXTURES/$1.yaml" "$DEPLOY" --render "$2" 2>&1; }

# Load a fixture into the current shell so INST_* can be inspected directly
use_fixture() { load_config "$FIXTURES/$1.yaml" >/dev/null 2>&1; }

conf_val() { sed -n "s/^$2=//p" <<<"$1"; }

# ── Golden renders ────────────────────────────────────────────────────────────
check_golden() {
    local fixture="$1" inst="$2"
    local expected="$GOLDEN/$fixture.$inst.conf"
    local actual
    actual=$(mktemp)
    render "$fixture" "$inst" > "$actual"

    if [[ ! -f "$expected" ]]; then
        fail "$fixture/$inst: no golden at $expected (run --accept)"
        rm -f "$actual"; return
    fi
    if diff -u "$expected" "$actual"; then
        pass "$fixture/$inst matches golden"
    else
        fail "$fixture/$inst differs from golden (run --accept if intended)"
    fi
    rm -f "$actual"
}

test_golden_renders() {
    echo "TEST: instance confs match goldens"
    check_golden amd base
    check_golden amd overridden
    check_golden nvidia shared
}

# ── The arithmetic this whole change is about ─────────────────────────────────
test_context_is_multiplied_not_divided() {
    echo "TEST: CONTEXT_SIZE = context_per_request x parallel_slots"
    local out total slots
    out=$(render amd base)
    total=$(conf_val "$out" CONTEXT_SIZE)
    slots=$(conf_val "$out" PARALLEL_SLOTS)
    if [[ "$total" != "$((16384 * slots))" ]]; then
        fail "CONTEXT_SIZE=$total, expected $((16384 * slots))"
        return
    fi
    pass "CONTEXT_SIZE=$total = 16384 x $slots"
}

# The argv the unit would hand the container engine, by running its own sh -c
# wrapper with the rendered conf as the environment and a stub for the engine.
launch_argv() {
    local fixture="$1" inst="$2" stub script conf
    stub=$(mktemp -d)
    printf '#!/bin/sh\nprintf "%%s\\n" "$@"\n' > "$stub/engine"; chmod +x "$stub/engine"
    script=$(render_unit "$fixture" | awk '
        /^ExecStart=\/bin\/sh -c / { on = 1; sub(/^ExecStart=\/bin\/sh -c \047/, "") }
        on { sub(/\\$/, ""); print }
        on && /\047$/ { exit }' | tr '\n' ' ' | sed "s/' *\$//")
    script=${script//%i/$inst}
    script=$(sed -E "s#exec [^ ]+ run#exec $stub/engine run#" <<<"$script")
    conf=$(render "$fixture" "$inst")
    ( set -a; eval "$conf"; set +a; sh -c "$script" )
    rm -rf "$stub"
}

test_vision_launches_only_with_a_projector() {
    echo "TEST: mmproj_file and image_min_tokens reach llama-server, and nothing is passed without them"
    local with without mmproj min_tokens
    with=$(launch_argv amd overridden | tr '\n' ' ')
    without=$(launch_argv amd base | tr '\n' ' ')
    mmproj=$(cmdline_arg --mmproj "$with")
    min_tokens=$(cmdline_arg --image-min-tokens "$with")
    if [[ "$mmproj" == "/models/Proj-B.gguf" \
          && "$min_tokens" == "1024" \
          && "$without" != *"--mmproj"* && "$without" != *"--image-min-tokens"* ]]; then
        pass "--mmproj and --image-min-tokens only where configured"
    else
        fail "with: $with | without: $without"
    fi
}

test_refuses_a_pool_smaller_than_one_request() {
    echo "TEST: a kv_pool below context_per_request is refused, since no request could get its window"
    local cfg out rc
    cfg=$(mktemp)
    yq '.instances.shared.kv_pool = 4096' "$FIXTURES/nvidia.yaml" > "$cfg"
    out=$(LLAMA_CONFIG="$cfg" "$DEPLOY" --render shared 2>&1); rc=$?
    rm -f "$cfg"
    if ((rc != 0)) && grep -q "kv_pool" <<<"$out"; then
        pass "pool smaller than a request refused"
    else
        fail "rc=$rc: $out"
    fi
}

test_kv_unified_shares_one_pool() {
    echo "TEST: kv_unified:true launches one --kv-unified pool of kv_pool tokens"
    local argv ctx
    argv=$(launch_argv nvidia shared | tr '\n' ' ')
    ctx=$(cmdline_arg -c "$argv")
    if [[ "$argv" == *" --kv-unified "* && "$ctx" == "16384" ]]; then
        pass "--kv-unified -c 16384 for 2 slots of up to 8192"
    else
        fail "argv: $argv"
    fi
}

# The number must survive llama.cpp's PAD256 rounding, or the config lies.
test_derivation_round_trips() {
    echo "TEST: derived -c yields the requested window after PAD256"
    local n eff bad=0
    use_fixture amd
    for n in "${INSTANCE_NAMES[@]}"; do
        load_instance "$n" || { fail "could not load $n"; return; }
        eff=$(effective_ctx_per_request "$INST_TOTAL_CONTEXT" "$INST_PARALLEL_SLOTS" "$INST_KV_UNIFIED")
        if [[ "$eff" != "$INST_CONTEXT_PER_REQUEST" ]]; then
            fail "$n: asked $INST_CONTEXT_PER_REQUEST, llama.cpp would give $eff"
            bad=1
        fi
    done
    ((bad == 0)) && pass "all instances round-trip through PAD256"
}

# The behaviour that matters is that deploy REFUSES such a config, not that a
# helper computes a number. 16000 x 4 = 64000, which divides back to 16000 but
# PAD256s up to 16128 — so the config would silently serve a window 128 tokens
# wider than it asked for. This is the reachable failure shape; the derivation
# guard runs only in --check/--dry-run/apply, never in --render.
test_refuses_a_window_it_cannot_deliver() {
    echo "TEST: deploy refuses a context that cannot survive PAD256"
    local cfg out rc msg
    cfg=$(mktemp)
    yq '.instances.base.context_per_request = 16000' "$FIXTURES/amd.yaml" > "$cfg"
    out=$(LLAMA_CONFIG="$cfg" "$DEPLOY" --check 2>&1)
    rc=$?
    rm -f "$cfg"
    if ((rc == 0)); then
        fail "16000/request was accepted; llama.cpp would serve 16128"
        return
    fi
    grep -q '16128' <<<"$out" || { fail "message does not name the window actually served"; return; }
    # shellcheck disable=SC2001
    msg=$(sed 's/\x1b\[[0-9;]*m//g' <<<"$out" | head -1)
    pass "refused: $msg"
}

test_accepts_a_window_it_can_deliver() {
    echo "TEST: the guard is not simply refusing everything"
    local out rc msg
    out=$(LLAMA_CONFIG="$FIXTURES/amd.yaml" "$DEPLOY" --check 2>&1)
    rc=$?
    if ((rc != 0)); then
        # shellcheck disable=SC2001
        msg=$(sed 's/\x1b\[[0-9;]*m//g' <<<"$out" | head -1)
        fail "a valid config was refused: $msg"
        return
    fi
    pass "valid config passes --check"
}

# ── Defaults / override merging ───────────────────────────────────────────────
test_defaults_apply() {
    echo "TEST: an instance without overrides inherits defaults"
    local out v
    out=$(render amd base)
    v=$(conf_val "$out" THREADS_GEN)
    [[ "$v" == "12" ]] || { fail "THREADS_GEN not inherited"; return; }
    v=$(conf_val "$out" CACHE_TYPE_K)
    [[ "$v" == "q8_0" ]] || { fail "CACHE_TYPE_K not inherited"; return; }
    v=$(conf_val "$out" DRAFT_MAX)
    [[ "$v" == "16" ]] || { fail "DRAFT_MAX not inherited"; return; }
    v=$(conf_val "$out" REASONING_BUDGET)
    [[ "$v" == "512" ]] || { fail "REASONING_BUDGET not inherited"; return; }
    v=$(conf_val "$out" REASONING)
    [[ "$v" == "auto" ]] || { fail "REASONING not inherited"; return; }
    v=$(conf_val "$out" REASONING_BUDGET_MESSAGE)
    [[ "$v" == '"Answer now."' ]] || { fail "REASONING_BUDGET_MESSAGE not inherited"; return; }
    pass "defaults inherited"
}

test_overrides_win() {
    echo "TEST: instance values override defaults"
    local out v
    out=$(render amd overridden)
    v=$(conf_val "$out" THREADS_GEN)
    [[ "$v" == "8" ]] || { fail "THREADS_GEN override ignored"; return; }
    v=$(conf_val "$out" CACHE_TYPE_K)
    [[ "$v" == "f16" ]] || { fail "CACHE_TYPE_K override ignored"; return; }
    v=$(conf_val "$out" DRAFT_MAX)
    [[ "$v" == "24" ]] || { fail "DRAFT_MAX override ignored"; return; }
    v=$(conf_val "$out" REASONING_BUDGET)
    [[ "$v" == "0" ]] || { fail "REASONING_BUDGET override ignored"; return; }
    v=$(conf_val "$out" REASONING)
    [[ "$v" == "off" ]] || { fail "REASONING override ignored"; return; }
    pass "overrides applied"
}

# yq's // operator treats false and "" as absent, so a `false` override of a
# `true` default silently reverted. Regression test.
test_false_override_is_not_swallowed() {
    echo "TEST: a false override of a true default survives"
    local base over out
    out=$(render amd base)
    base=$(conf_val "$out" FLASH_ATTN)
    out=$(render amd overridden)
    over=$(conf_val "$out" FLASH_ATTN)
    if [[ "$base" != "true" ]]; then
        fail "default flash_attn:true did not apply (got '$base')"
        return
    fi
    if [[ "$over" != "false" ]]; then
        fail "instance flash_attn:false was swallowed (got '$over')"
        return
    fi
    pass "true default, false override both preserved"
}

test_empty_string_default_is_not_swallowed() {
    echo "TEST: draft_model:\"\" stays empty rather than falling through"
    local out draft
    out=$(render amd base)
    draft=$(conf_val "$out" DRAFT_MODEL)
    if [[ -n "$draft" ]]; then
        fail "empty draft_model rendered as '$draft'"
        return
    fi
    out=$(render amd overridden)
    draft=$(conf_val "$out" DRAFT_MODEL)
    [[ "$draft" == "Draft-B.gguf" ]] \
        || { fail "draft_model override ignored"; return; }
    pass "empty and set draft_model both correct"
}

test_api_key_is_preserved_not_generated() {
    echo "TEST: the rendered conf carries the key it was given"
    local out key
    out=$(render amd base)
    key=$(conf_val "$out" LLAMA_API_KEY)
    [[ "$key" == "TESTKEY" ]] \
        || { fail "LLAMA_API_KEY not taken from the target"; return; }
    pass "API key passed through, never invented"
}

# ── Validation ────────────────────────────────────────────────────────────────
expect_reject() {
    local label="$1" expr="$2" out rc cfg msg
    cfg=$(mktemp)
    yq "$expr" "$FIXTURES/amd.yaml" > "$cfg"
    out=$(LLAMA_CONFIG="$cfg" "$DEPLOY" --render base 2>&1)
    rc=$?
    rm -f "$cfg"
    if ((rc == 0)); then
        fail "$label was accepted but should be rejected"
    else
        msg=$(head -1 <<<"$out" | sed 's/\x1b\[[0-9;]*m//g')
        pass "$label rejected: $msg"
    fi
}

test_rejects_bad_config() {
    echo "TEST: invalid configs are rejected, not silently deployed"
    expect_reject "ubatch > batch"          '.defaults.ubatch_size = 4096'
    expect_reject "asymmetric cache types"  '.instances.base.cache_type_v = "f16"'
    expect_reject "zero parallel_slots"     '.instances.base.parallel_slots = 0'
    expect_reject "unknown runtime engine"  '.runtime.engine = "containerd"'
    expect_reject "missing context"         'del(.instances.base.context_per_request)'
    expect_reject "missing model_file"      'del(.instances.base.model_file)'
    expect_reject "non-numeric slots"       '.instances.base.parallel_slots = "many"'
}

# Every config below rendered and deployed cleanly before this suite existed.
# Each one breaks the target in a way that only surfaces as a failed health
# check minutes later, or — for the last two — not at all.
test_rejects_configs_that_break_the_target() {
    echo "TEST: configs that would break the running server are refused"

    # A typo'd cache type deploys fine, then the container refuses to start and
    # the deploy burns its full 300s health-check timeout per instance.
    expect_reject "misspelled cache_type" \
        '.instances.base.cache_type_k = "q8-0" | .instances.base.cache_type_v = "q8-0"'

    # Renders CONTAINER_IMAGE=null, which podman reports as an opaque error.
    expect_reject "missing container_image" 'del(.defaults.container_image)'

    # llama.cpp decodes WebP and video only through this ffmpeg.
    expect_reject "missing runtime.ffmpeg" 'del(.runtime.ffmpeg)'
    expect_reject "ffmpeg without a sha256" '.runtime.ffmpeg.sha256 = "latest"'

    # One instance wins the bind; the other crash-loops. The router-map check
    # only compares each name against its own port, so nothing else sees this.
    expect_reject "two instances on one port" '.instances.overridden.port = 8082'

    # Names interpolate into a yq expression and a remote `sudo bash -c`. A
    # quote here produced a wall of yq lexer errors rather than a config error.
    expect_reject "instance name with a quote" \
        '.instances["bad\"name"] = .instances.base'
    expect_reject "instance name with a space" \
        '.instances["bad name"] = .instances.base'

    # systemd's EnvironmentFile is line-oriented and last-wins, and
    # CONTAINER_IMAGE is the last line rendered — so a newline in a value can
    # append LLAMA_API_KEY= and silently disable auth.
    expect_reject "newline in model_file" \
        '.instances.base.model_file = "A.gguf
EVIL=1"'
    expect_reject "newline in container_image" \
        '.defaults.container_image = "img:tag
LLAMA_API_KEY="'
    expect_reject "reasoning mode llama.cpp does not know" '.defaults.reasoning = "maybe"'
    expect_reject "double quote in reasoning_budget_message" \
        '.defaults.reasoning_budget_message = "say \"hi\""'
}

# llama.cpp's own default for --cache-reuse is 0 (disabled). The schema could
# not express it, because the validator rejected every non-positive integer.
test_accepts_zero_where_llama_cpp_means_disabled() {
    echo "TEST: cache_reuse:0 and draft_max:0 are legal, not errors"
    local cfg out rc msg reuse
    cfg=$(mktemp)
    yq '.defaults.cache_reuse = 0 | .defaults.draft_max = 0' "$FIXTURES/amd.yaml" > "$cfg"
    out=$(LLAMA_CONFIG="$cfg" "$DEPLOY" --render base 2>&1)
    rc=$?
    rm -f "$cfg"
    if ((rc != 0)); then
        # shellcheck disable=SC2001
        msg=$(sed 's/\x1b\[[0-9;]*m//g' <<<"$out" | head -1)
        fail "zero was rejected: $msg"
        return
    fi
    reuse=$(conf_val "$out" CACHE_REUSE)
    [[ "$reuse" == "0" ]] || { fail "CACHE_REUSE did not render as 0"; return; }
    pass "0 accepted and rendered for both"
}

# But a negative or non-numeric value still has to fail.
test_still_rejects_non_integers_where_zero_is_allowed() {
    echo "TEST: relaxing to unsigned did not relax to anything"
    expect_reject "negative cache_reuse"    '.defaults.cache_reuse = -1'
    expect_reject "non-numeric cache_reuse" '.defaults.cache_reuse = "lots"'
}

# llama.cpp force-enables flash attention when the V cache is quantized, so
# flash_attn:false is a no-op there. It must warn, not block: production runs
# this combination and it works.
test_warns_quantized_kv_with_flash_attn_false() {
    echo "TEST: quantized V + flash_attn:false warns but still renders"
    local cfg out rc
    cfg=$(mktemp)
    yq '.instances.base.flash_attn = false' "$FIXTURES/amd.yaml" > "$cfg"
    out=$(LLAMA_CONFIG="$cfg" "$DEPLOY" --render base 2>&1)
    rc=$?
    rm -f "$cfg"

    if ((rc != 0)); then
        fail "a working production combination was rejected"
        return
    fi
    if ! grep -qi 'flash attention' <<<"$out"; then
        fail "no warning that flash_attn:false has no effect"
        return
    fi
    grep -q '^CONTEXT_SIZE=' <<<"$out" || { fail "conf did not render"; return; }
    pass "warned, and still rendered"
}

test_no_warning_when_cache_is_f16() {
    echo "TEST: f16 cache with flash_attn:false warns about nothing"
    local out
    out=$(render amd overridden)   # f16 + flash_attn:false
    if grep -qi 'flash attention' <<<"$out"; then
        fail "spurious flash attention warning for an f16 cache"
        return
    fi
    pass "no warning for f16 + flash_attn:false"
}

# The example is what `make setup` copies and what error messages point at.
# It rots silently otherwise — it was left on the old flat schema once already.
test_example_config_is_valid() {
    echo "TEST: config/llama.example.yaml loads and renders"
    local out rc name
    for name in my-model my-small-model; do
        out=$(LLAMA_CONFIG=config/llama.example.yaml "$DEPLOY" --render "$name" 2>&1)
        rc=$?
        if ((rc != 0)); then
            fail "example config failed to render '$name'"
            # shellcheck disable=SC2001
            sed 's/\x1b\[[0-9;]*m//g' <<<"$out" | head -3
            return
        fi
        grep -q '^CONTEXT_SIZE=' <<<"$out" || { fail "example '$name' produced no CONTEXT_SIZE"; return; }
    done
    pass "example config is valid and renders every instance"
}

test_comfyui_example_is_valid() {
    echo "TEST: config/comfyui.example.yaml loads, with a model from each source"
    local out msg
    if ! out=$(COMFYUI_CONFIG=config/comfyui.example.yaml LLAMA_CONFIG=config/llama.example.yaml "$DEPLOY" --render comfyui 2>&1); then
        # shellcheck disable=SC2001
        msg=$(sed 's/\x1b\[[0-9;]*m//g' <<<"$out" | head -1)
        fail "comfyui example failed to load: $msg"
        return
    fi
    pass "comfyui example is valid"
}

expect_comfyui_reject() {
    local label="$1" expr="$2" out cfg msg
    cfg=$(mktemp)
    yq "$expr" config/comfyui.example.yaml > "$cfg"
    if out=$(COMFYUI_CONFIG="$cfg" LLAMA_CONFIG=config/llama.example.yaml "$DEPLOY" --render comfyui 2>&1); then
        fail "$label was accepted but should be rejected"
    else
        msg=$(head -1 <<<"$out" | sed 's/\x1b\[[0-9;]*m//g')
        pass "$label rejected: $msg"
    fi
    rm -f "$cfg"
}

test_comfyui_refuses_an_unpinned_vtracer() {
    echo "TEST: the logo tool traces SVGs only with the vtracer pinned by URL and sha256"
    expect_comfyui_reject "missing vtracer"          'del(.vtracer)'
    expect_comfyui_reject "vtracer without a sha256" '.vtracer.sha256 = "latest"'
    expect_comfyui_reject "vtracer over plain http"  '.vtracer.url = "http://example.com/vtracer.tar.gz"'
}

test_whisper_example_is_valid() {
    echo "TEST: config/whisper.example.yaml loads"
    local out msg
    if ! out=$(WHISPER_CONFIG=config/whisper.example.yaml LLAMA_CONFIG=config/llama.example.yaml "$DEPLOY" --render whisper 2>&1); then
        # shellcheck disable=SC2001
        msg=$(sed 's/\x1b\[[0-9;]*m//g' <<<"$out" | head -1)
        fail "whisper example failed to load: $msg"
        return
    fi
    pass "whisper example is valid"
}

expect_whisper_reject() {
    local label="$1" expr="$2" out cfg msg
    cfg=$(mktemp)
    yq "$expr" config/whisper.example.yaml > "$cfg"
    if out=$(WHISPER_CONFIG="$cfg" LLAMA_CONFIG=config/llama.example.yaml "$DEPLOY" --render whisper 2>&1); then
        fail "$label was accepted but should be rejected"
    else
        msg=$(head -1 <<<"$out" | sed 's/\x1b\[[0-9;]*m//g')
        pass "$label rejected: $msg"
    fi
    rm -f "$cfg"
}

test_whisper_refuses_a_config_it_cannot_serve() {
    echo "TEST: Whisper needs a model, an image and a port of its own"
    expect_whisper_reject "missing model_file"         'del(.model_file)'
    expect_whisper_reject "a model path that escapes"  '.model_file = "../etc/passwd"'
    expect_whisper_reject "missing container_image"    'del(.container_image)'
    expect_whisper_reject "the router's own port"      '.port = 8080'
    expect_whisper_reject "an instance's port"         '.port = 8082'
}

test_whisper_is_published_on_loopback_only() {
    echo "TEST: Whisper publishes one port, on loopback, and serves the transcription path"
    local unit published
    unit=$(render amd whisper)
    grep -q -- '-p 127.0.0.1:8192:8192' <<<"$unit" || { fail "Whisper is not published on loopback 8192: $unit"; return; }
    published=$(grep -c -- ' -p ' <<<"$unit")
    [[ $published == 1 ]] || { fail "Whisper publishes more than one port"; return; }
    grep -q -- '--inference-path /v1/audio/transcriptions' <<<"$unit" || { fail "Whisper does not serve /v1/audio/transcriptions"; return; }
    pass "loopback only"
}

test_router_sends_transcription_to_whisper_behind_the_key() {
    echo "TEST: the router sends /v1/audio/transcriptions to Whisper, after the same key check as the models"
    local router block
    router=$(render amd router)
    block=$(sed -n '/location = \/v1\/audio\/transcriptions {/,/}/p' <<<"$router")
    grep -q 'auth_request /_key_check;' <<<"$block" || { fail "transcription is not behind the key check: $block"; return; }
    grep -q 'proxy_pass http://127.0.0.1:8192;' <<<"$block" || { fail "transcription does not reach Whisper: $block"; return; }
    pass "transcription routed behind the key"
}

test_router_has_no_transcription_route_without_whisper() {
    echo "TEST: a target with no Whisper config has no transcription route"
    local router
    router=$(WHISPER_CONFIG=/nonexistent/whisper.yaml render amd router)
    if grep -q '/v1/audio/transcriptions' <<<"$router"; then
        fail "the router routes transcription with no Whisper configured"
        return
    fi
    pass "no route without Whisper"
}

test_example_documents_every_key() {
    echo "TEST: the example documents every key load_instance reads"
    local missing=() k
    for k in port model_file context_per_request parallel_slots kv_unified \
             batch_size ubatch_size threads_gen threads_batch threads_http \
             cache_reuse cache_type_k cache_type_v flash_attn draft_model \
             draft_max reasoning reasoning_budget reasoning_budget_message container_image \
             kv_pool mmproj_file image_min_tokens; do
        grep -qE "^\s*$k:" config/llama.example.yaml || missing+=("$k")
    done
    if ((${#missing[@]} > 0)); then
        fail "example is missing: ${missing[*]}"
        return
    fi
    pass "every key documented"
}

# Config values interpolate into a remote shell string, so quoting is the
# difference between a deploy and a command injection.
test_remote_quoting_is_safe() {
    echo "TEST: _shq neutralises shell metacharacters"
    local out
    out=$(_shq "'; touch /tmp/pwned_shq_test #")
    if [[ -e /tmp/pwned_shq_test ]]; then
        rm -f /tmp/pwned_shq_test
        fail "_shq allowed command execution"
        return
    fi
    # eval of the quoted form must reproduce the literal, not run anything
    local round
    round=$(eval "printf '%s' $out")
    if [[ "$round" != "'; touch /tmp/pwned_shq_test #" ]]; then
        fail "_shq did not round-trip: got '$round'"
        return
    fi
    [[ -e /tmp/pwned_shq_test ]] && { rm -f /tmp/pwned_shq_test; fail "_shq executed on eval"; return; }
    pass "_shq round-trips and executes nothing"
}

test_a_new_file_takes_its_directorys_owner() {
    echo "TEST: a privileged write of a file that does not exist yet keeps it readable by the deploy user"
    local ran
    ran=$(
        remote_exec() {
            case "$1" in
                "stat -c '%U:%G' /opt/llm/instances/new.conf"*) return 1 ;;
                "stat -c '%U:%G' /opt/llm/instances"*) echo "deployer:deployers" ;;
                *) ;;
            esac
        }
        remote_exec_sudo() { printf '%s\n' "$*"; }
        echo "X=1" | remote_write_sudo /opt/llm/instances/new.conf 640
    )
    [[ "$ran" == *"install -m 640 -o deployer -g deployers"* ]] || { fail "new file not given the directory's owner: $ran"; return; }
    pass "new file owned like its directory"
}

test_the_remote_suite_says_why_an_unreachable_server_fails() {
    echo "TEST: tests/test-remote.sh against a closed port prints why it failed, not just a non-zero exit"
    local here out rc=0 empty
    here=$(pwd)
    empty=$(mktemp -d)
    out=$(cd "$empty" && LLM_ENDPOINT=http://127.0.0.1:1 "$here/tests/test-remote.sh" localhost KEY 2>&1) || rc=$?
    rm -rf "$empty"
    if ((rc != 0)) && [[ "$out" == *"Server not reachable"* ]]; then
        pass "unreachable server reported"
    else
        fail "exit $rc, output: ${out:0:300}"
    fi
}

test_the_remote_suite_fails_out_loud_on_a_non_json_reply() {
    echo "TEST: tests/test-remote.sh prints FAIL when the chat endpoint answers with an HTML error page"
    local here out rc=0 empty port server
    here=$(pwd)
    empty=$(mktemp -d)
    port=$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
    python3 - "$port" <<'PY' &
import http.server, sys
class Gateway(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200); self.end_headers(); self.wfile.write(b"ok")
    def do_POST(self):
        self.send_response(502); self.end_headers(); self.wfile.write(b"<html>Bad Gateway</html>")
    def log_message(self, *args):
        pass
http.server.HTTPServer(("127.0.0.1", int(sys.argv[1])), Gateway).serve_forever()
PY
    server=$!
    for _ in $(seq 50); do curl -s "http://127.0.0.1:$port/health" >/dev/null 2>&1 && break; sleep 0.1; done
    out=$(cd "$empty" && LLM_ENDPOINT="http://127.0.0.1:$port" "$here/tests/test-remote.sh" localhost KEY 2>&1) || rc=$?
    kill "$server" 2>/dev/null
    wait "$server" 2>/dev/null
    rm -rf "$empty"
    if ((rc != 0)) && [[ "$out" == *"FAIL"*"No response"* ]]; then
        pass "HTML reply reported as no response"
    else
        fail "exit $rc, output: ${out:0:400}"
    fi
}

test_the_model_selection_suite_says_why_it_failed() {
    echo "TEST: tests/test-model-selection.sh against a closed port prints FAIL, not just a non-zero exit"
    local out rc=0 tree
    tree=$(mktemp -d)
    mkdir -p "$tree/tests"
    cp tests/test-model-selection.sh "$tree/tests/"
    out=$(LLM_HOST=localhost LLM_ENDPOINT=http://127.0.0.1:1 "$tree/tests/test-model-selection.sh" test_api_lists_models 2>&1) || rc=$?
    rm -rf "$tree"
    if ((rc != 0)) && [[ "$out" == *"FAIL"* ]]; then
        pass "unreachable server reported"
    else
        fail "exit $rc, output: ${out:0:300}"
    fi
}

test_a_local_address_is_local_under_pipefail() {
    echo "TEST: a target address on this machine needs no SSH, whatever the caller's pipefail"
    local local_rc=0 remote_rc=0
    (
        set -o pipefail
        hostname() {
            [[ "${1:-}" == -I ]] || { echo box; return; }
            printf '10.0.0.5 '
            seq -f '172.16.%g.1' 1 20000 | tr '\n' ' '
        }
        REMOTE_HOST=10.0.0.5 _is_local_host
    ) || local_rc=$?
    (
        hostname() { [[ "${1:-}" == -I ]] && echo "10.0.0.5 " || echo box; }
        REMOTE_HOST=10.0.0.50 _is_local_host
    ) || remote_rc=$?
    if ((local_rc == 0 && remote_rc != 0)); then
        pass "10.0.0.5 is local, 10.0.0.50 is not"
    else
        fail "local exit $local_rc (want 0), remote exit $remote_rc (want non-zero)"
    fi
}

test_a_failing_yq_fails_the_load() {
    echo "TEST: when yq fails on one key, loading fails rather than leaving that value empty"
    local stub real_yq instance_rc=0 config_rc=0
    stub=$(mktemp -d)
    real_yq=$(command -v yq)
    printf '#!/bin/sh\ncase "$*" in *"%s"*) exit 1 ;; esac\nexec %s "$@"\n' draft_model "$real_yq" > "$stub/yq"
    chmod +x "$stub/yq"
    (use_fixture amd; PATH="$stub:$PATH" load_instance base >/dev/null 2>&1) || instance_rc=$?
    printf '#!/bin/sh\ncase "$*" in *"%s"*) exit 1 ;; esac\nexec %s "$@"\n' router_default "$real_yq" > "$stub/yq"
    (PATH="$stub:$PATH" load_config "$FIXTURES/amd.yaml" >/dev/null 2>&1) || config_rc=$?
    rm -rf "$stub"
    if ((instance_rc != 0 && config_rc != 0)); then
        pass "load_instance and load_config both fail"
    else
        fail "load_instance exit $instance_rc, load_config exit $config_rc"
    fi
}

test_a_failed_check_is_not_an_absent_file() {
    echo "TEST: a file check that cannot reach the target fails, rather than reporting the file absent"
    local answers rc=0
    answers=$(
        # shellcheck disable=SC2329
        remote_exec() { [[ "$1" == "test -f /x" ]] && return 0; [[ "$1" == "test -f /gone" ]] && return 1; return 255; }
        # shellcheck disable=SC2329
        remote_exec_sudo() { [[ "$1" == "test -e /y" ]]; }
        remote_has -f /x
        remote_has -f /gone
        remote_has --sudo -e /y
        remote_has -f /unreachable 2>/dev/null
    ) || rc=$?
    if [[ "$answers" == $'yes\nno\nyes' && "$rc" == 255 ]]; then
        pass "yes, no, and an SSH failure is an error"
    else
        fail "answers=[${answers//$'\n'/,}] exit $rc"
    fi
}

test_router_map_points_default_at_the_configured_instance() {
    echo "TEST: _default follows the instance runtime.router_default names"
    local after v
    after=$(router_map_default '{"a":"127.0.0.1:8081","b":"127.0.0.1:8082","_default":"127.0.0.1:8081"}' 8082)
    v=$(jq -r ._default <<<"$after")
    [[ "$v" == "127.0.0.1:8082" ]] || { fail "_default not moved: $after"; return; }
    v=$(jq -r .a <<<"$after")
    [[ "$v" == "127.0.0.1:8081" ]] || { fail "other route changed: $after"; return; }
    pass "_default moved, routes untouched"
}

test_router_map_drops_a_retired_instance_and_keeps_the_rest() {
    echo "TEST: retiring an instance removes only its route"
    local after v
    after=$(router_map_without '{"a":"127.0.0.1:8081","b":"127.0.0.1:8082","_default":"127.0.0.1:8081"}' b)
    v=$(jq -r 'has("b")' <<<"$after")
    [[ "$v" == "false" ]] || { fail "retired route kept: $after"; return; }
    v=$(jq -r .a <<<"$after")
    [[ "$v" == "127.0.0.1:8081" ]] || { fail "other route changed: $after"; return; }
    v=$(jq -r ._default <<<"$after")
    [[ "$v" == "127.0.0.1:8081" ]] || { fail "_default changed: $after"; return; }
    pass "retired route removed, others untouched"
}

test_router_map_gains_a_new_instance_and_keeps_the_rest() {
    echo "TEST: adding an instance routes its name without disturbing existing routes"
    local before after v
    before='{"a":"127.0.0.1:8081","_default":"127.0.0.1:8081"}'
    after=$(router_map_with "$before" b 8084)
    v=$(jq -r .b <<<"$after")
    [[ "$v" == "127.0.0.1:8084" ]] || { fail "new instance not routed: $after"; return; }
    v=$(jq -r .a <<<"$after")
    [[ "$v" == "127.0.0.1:8081" ]] || { fail "existing route changed: $after"; return; }
    v=$(jq -r ._default <<<"$after")
    [[ "$v" == "127.0.0.1:8081" ]] || { fail "_default changed: $after"; return; }
    pass "new route added, others untouched"
}

test_agent_gate_fails_a_run_that_stopped_early() {
    echo "TEST: the agent benchmark passes only when every planned turn ran clean"
    local result
    result=$(mktemp)
    echo '{"correctness":{"turns":1,"httpErrors":0}}' > "$result"
    if agent_gate "$result" 24 >/dev/null; then
        fail "a run that stopped after 1 of 24 turns passed"
    else
        pass "a run that stopped early fails"
    fi
    echo '{"correctness":{"turns":24,"httpErrors":0}}' > "$result"
    if agent_gate "$result" 24 >/dev/null; then
        pass "a complete clean run passes"
    else
        fail "a complete clean run failed"
    fi
    echo '{"correctness":{"turns":0,"httpErrors":0}}' > "$result"
    if agent_gate "$result" 0 >/dev/null; then
        fail "a run of zero turns passed"
    else
        pass "a run that tested nothing fails"
    fi
    rm -f "$result"
}

test_sudo_gets_the_password_over_key_auth() {
    echo "TEST: key auth still feeds SSH_PASS to sudo, which has no tty to prompt on"
    local sent quoted
    quoted=$(_shq "pa ss'word")
    sent=$(
        _ssh_run() { printf '%s' "${*: -1}"; }
        # shellcheck disable=SC2030
        SSH_AUTH=key SSH_PASS="pa ss'word" REMOTE_USER=u REMOTE_HOST=h
        remote_exec_sudo "true"
    )
    if [[ "$sent" == *"| sudo -S bash -c"* && "$sent" == *"$quoted"* ]]; then
        pass "key auth pipes the password to sudo -S"
    else
        fail "key auth ran: $sent"
    fi
}

test_long_session_hides_each_fact_at_its_depth() {
    echo "TEST: the long session hides each planted fact at its depth, and asks for exactly it"
    local out haystack placed
    out=$(mktemp)
    tests/fixtures/make-long-session.sh 20000 "$out" >/dev/null 2>&1 || { fail "generator failed"; rm -f "$out"; return; }
    haystack=$(jq -r '[.turns[].replay_tool.content // empty] | join("")' "$out")
    placed=$(jq -r --arg h "$haystack" '
        [.turns[] | select(.depth_pct) | .fact as $fact
         | (($h | index($fact)) / ($h | length) * 100 | round) as $at
         | select(($at - .depth_pct | fabs) <= 2 and all(.expect_contains[]; inside($fact)))]
        | length' "$out")
    if [[ "$placed" == 3 ]] && (( ${#haystack} > 20000 * 5 / 2 )); then
        pass "3 facts at 10/50/90% of ${#haystack} chars"
    else
        fail "placed=$placed haystack=${#haystack} chars"
    fi
    rm -f "$out"
}

test_now_ms_is_epoch_milliseconds() {
    echo "TEST: now_ms is whole epoch milliseconds, on any platform's date"
    local a b now
    a=$(now_ms); b=$(now_ms)
    now=$(date +%s)
    if [[ "$a" =~ ^[0-9]{13}$ ]] && ((b >= a)) && ((a / 1000 - now <= 1)); then
        pass "now_ms=$a"
    else
        fail "now_ms gave '$a' then '$b'"
    fi
}

test_cmdline_arg_reads_the_value_after_its_exact_flag() {
    echo "TEST: a live cmdline yields each flag's own value, never a longer flag's"
    local cmdline="llama-server --alias m -ctk q8_0 --cache-ram 1024 -c 262144 -np 2 -c 9"
    local c np ram fa got
    c=$(cmdline_arg -c "$cmdline")
    np=$(cmdline_arg -np "$cmdline")
    ram=$(cmdline_arg --cache-ram "$cmdline")
    fa=$(cmdline_arg -fa "$cmdline")
    got="$c/$np/$ram/$fa"
    if [[ "$got" == "262144/2/1024/" ]]; then
        pass "first value of each exact flag, empty when absent"
    else
        fail "got $got"
    fi
}

# Prints "<user>@<host> <ssh argv>" as load_config resolves them from a .env holding only "$@".
ssh_target_from_env() {
    local dir config="$PWD/$FIXTURES/amd.yaml"
    dir=$(mktemp -d)
    printf '%s\n' "$@" > "$dir/.env"
    (
        unset LLM_SSH_HOST LLM_SSH_USER LLM_SSH_JUMP
        cd "$dir" && load_config "$config" >/dev/null 2>&1
        SSH_AUTH=key SSH_KEY=k
        # shellcheck disable=SC2031
        printf '%s@%s ' "$REMOTE_USER" "$REMOTE_HOST"
        _ssh_argv | tr '\0' ' '
    )
    rm -rf "$dir"
}

test_flash_attention_is_read_from_what_the_process_runs_with() {
    echo "TEST: flash attention is stated from the live argv, which a running quantized V cache proves"
    local explicit quantized unknown
    explicit=$(flash_attn_state "llama-server -fa off --cache-type-v f16")
    quantized=$(flash_attn_state "llama-server --cache-type-k q8_0 --cache-type-v q8_0")
    unknown=$(flash_attn_state "llama-server --cache-type-v f16")
    if [[ "$explicit" == off* && "$quantized" == enabled* && "$unknown" == auto* ]]; then
        pass "explicit, proven by the V cache, or honestly unresolved"
    else
        fail "explicit='$explicit' quantized='$quantized' unknown='$unknown'"
    fi
}

test_ssh_target_and_jump_come_from_env() {
    echo "TEST: the SSH target and its jump host come from .env, the jump only when set"
    local jumped direct
    jumped=$(ssh_target_from_env LLM_SSH_HOST=target.test LLM_SSH_USER=op LLM_SSH_JUMP=hop@jump.test)
    direct=$(ssh_target_from_env LLM_SSH_HOST=target.test LLM_SSH_USER=op)
    if [[ "$jumped" == "op@target.test "*"-J hop@jump.test "* && "$direct" == "op@target.test "* && "$direct" != *"-J"* ]]; then
        pass "target from .env, jump only when configured"
    else
        fail "with jump: '$jumped'; without: '$direct'"
    fi
}

# ── Unit template ─────────────────────────────────────────────────────────────
render_unit() { LLAMA_CONFIG="$FIXTURES/$1.yaml" "$DEPLOY" --render unit 2>&1; }

# The unit is the argv. A placeholder that survives rendering installs a unit
# systemd cannot start, and the failure would land as an opaque container error
# minutes into a deploy.
test_unit_renders_with_nothing_left_unresolved() {
    echo "TEST: the rendered unit has no unresolved placeholders"
    local out fixture found bad=0
    for fixture in amd nvidia; do
        out=$(render_unit "$fixture")
        if grep -q '@[A-Z_]\+@' <<<"$out"; then
            found=$(grep -o '@[A-Z_]\+@' <<<"$out" | sort -u | tr '\n' ' ')
            fail "$fixture: unresolved $found"
            bad=1
        elif ! grep -q '^\[Service\]' <<<"$out"; then
            fail "$fixture: output is not a systemd unit"
            bad=1
        fi
    done
    ((bad == 0)) && pass "both fixtures render a complete unit"
}

# runtime.engine and runtime.gpu have to reach the argv, or the unit would launch
# the wrong container runtime with the wrong device flags.
test_unit_reflects_engine_and_gpu() {
    echo "TEST: runtime.engine and runtime.gpu change the rendered argv"
    local amd nvidia
    amd=$(render_unit amd)
    nvidia=$(render_unit nvidia)

    grep -q '/usr/bin/podman run' <<<"$amd"    || { fail "amd fixture did not render podman"; return; }
    grep -q -- '--device /dev/kfd' <<<"$amd"   || { fail "amd fixture lost the AMD devices"; return; }
    grep -q -- '--gpus all' <<<"$amd"          && { fail "amd fixture rendered NVIDIA flags"; return; }

    grep -q '/usr/bin/docker run' <<<"$nvidia" || { fail "nvidia fixture did not render docker"; return; }
    grep -q -- '--gpus all' <<<"$nvidia"       || { fail "nvidia fixture lost --gpus all"; return; }
    grep -q -- '--device /dev/kfd' <<<"$nvidia" && { fail "nvidia fixture rendered AMD devices"; return; }

    # The CUDA server image has llama-server as its ENTRYPOINT, so repeating the
    # command word there would be parsed as a model argument.
    # shellcheck disable=SC1003
    grep -qE '^\s+llama-server \\' <<<"$amd" || { fail "amd fixture lost the llama-server command word"; return; }
    # shellcheck disable=SC1003
    grep -qE '^\s+llama-server \\' <<<"$nvidia" && { fail "nvidia fixture must not name llama-server (it is the ENTRYPOINT)"; return; }

    pass "engine, GPU flags and command word all follow runtime.*"
}

test_unit_loads_models_without_mmap_by_its_current_name() {
    echo "TEST: the unit disables mmap with --load-mode none, not the removed --no-mmap"
    local unit
    unit=$(render_unit amd)
    grep -q -- '--no-mmap' <<<"$unit" && { fail "unit still passes the removed --no-mmap"; return; }
    grep -q -- '-lm none' <<<"$unit"  || { fail "unit does not pass -lm none"; return; }
    # shellcheck disable=SC2016
    grep -q -- '--reasoning-budget ${REASONING_BUDGET}' <<<"$unit" || { fail "unit does not cap reasoning"; return; }
    # shellcheck disable=SC2016
    grep -q -- '--reasoning ${REASONING}' <<<"$unit" || { fail "unit does not set the reasoning mode"; return; }
    # shellcheck disable=SC2016
    grep -q -- '--reasoning-budget-message "${REASONING_BUDGET_MESSAGE}"' <<<"$unit" || { fail "unit does not end capped reasoning with the message"; return; }
    pass "mmap disabled by -lm none, reasoning capped"
}

test_unit_drafts_with_the_current_speculative_flags() {
    echo "TEST: a draft model runs with --spec-type and --spec-draft-n-max, not the removed --draft-max"
    local unit out spec
    unit=$(render_unit amd)
    grep -q -- '--draft-max' <<<"$unit" && { fail "unit still passes the removed --draft-max"; return; }
    # shellcheck disable=SC2016
    grep -q -- '--spec-type $SPEC_TYPE -md /models/$DRAFT_MODEL --spec-draft-n-max $DRAFT_MAX' <<<"$unit" \
        || { fail "unit does not pass the speculative type and draft count"; return; }
    out=$(render amd overridden)
    spec=$(conf_val "$out" SPEC_TYPE)
    [[ "$spec" == "draft-mtp" ]] \
        || { fail "spec_type override ignored"; return; }
    pass "speculative decoding uses the current flags"
}

test_unit_decodes_media_with_the_pinned_ffmpeg() {
    echo "TEST: llama-server runs the pinned ffmpeg, mounted read-only, to decode WebP and video"
    local unit
    unit=$(render_unit amd)
    grep -q -- '-v /opt/llm/ffmpeg:/opt/ffmpeg:ro' <<<"$unit" || { fail "unit does not mount the ffmpeg dir read-only"; return; }
    grep -q -- '--video-ffmpeg-dir /opt/ffmpeg' <<<"$unit" || { fail "unit does not point llama-server at it"; return; }
    pass "ffmpeg mounted and passed"
}

test_unit_gives_flash_attention_a_value() {
    echo "TEST: flash_attn: true renders -fa on"
    local unit
    unit=$(render_unit amd)
    grep -q 'FA_ARG="-fa on"' <<<"$unit" || { fail "unit renders a bare -fa"; return; }
    pass "flash attention flag carries its value"
}

# resources: was dead config until deploy owned the unit. Assert it lands.
test_router_has_a_backend_for_every_instance() {
    echo "TEST: the nginx router has one named backend per instance port, and no other"
    local conf ports
    conf=$(LLAMA_CONFIG="$FIXTURES/amd.yaml" "$DEPLOY" --render router 2>&1)
    ports=$(sed -nE 's/.*location @backend_127_0_0_1_([0-9]+).*/\1/p' <<<"$conf" | sort | tr '\n' ' ')
    [[ "$ports" == "8082 8083 " ]] || { fail "backends for ports [$ports], want [8082 8083 ]"; return; }
    grep -q 'proxy_pass http://127.0.0.1:8083;' <<<"$conf" || { fail "8083 backend does not proxy to 8083"; return; }
    grep -q 'js_content llama_router.routeRequest;' <<<"$conf" || { fail "router lost its njs routing"; return; }
    pass "one backend per instance"
}

test_router_refuses_a_default_that_is_not_an_instance() {
    echo "TEST: the router is not rendered when runtime.router_default names no instance"
    local cfg out rc=0
    cfg=$(mktemp)
    yq '.runtime.router_default = "retired"' "$FIXTURES/amd.yaml" > "$cfg"
    out=$(LLAMA_CONFIG="$cfg" "$DEPLOY" --render router 2>&1) || rc=$?
    rm -f "$cfg"
    if ((rc != 0)) && [[ "$out" == *"router_default names retired"* && "$out" != *"KEY_CHECK"* ]]; then
        pass "refused, naming the missing instance"
    else
        fail "exit $rc, output: ${out:0:300}"
    fi
}

test_comfyui_is_published_on_loopback_only() {
    echo "TEST: ComfyUI publishes one port, on loopback"
    local unit published
    unit=$(render amd comfyui)
    grep -q -- '-p 127.0.0.1:8188:8188' <<<"$unit" || { fail "ComfyUI is not published on loopback 8188"; return; }
    published=$(grep -c -- ' -p ' <<<"$unit")
    [[ $published == 1 ]] || { fail "ComfyUI publishes more than one port"; return; }
    pass "loopback only"
}

test_tunnel_routes_each_hostname_then_refuses_the_rest() {
    echo "TEST: the tunnel routes each hostname to its local service, and 404s anything else"
    local cfg tunnel ingress
    cfg=$(render_tunnel_config TUNNEL-ID /etc/cloudflared/TUNNEL-ID.json \
        llm.example=http://localhost:8080 comfyui-api.example=http://127.0.0.1:8189)
    tunnel=$(yq '.tunnel' <<<"$cfg")
    [[ "$tunnel" == TUNNEL-ID ]] || { fail "tunnel id lost: $cfg"; return; }
    ingress=$(yq -o=json -I=0 '.ingress' <<<"$cfg")
    [[ "$ingress" == '[{"hostname":"llm.example","service":"http://localhost:8080"},{"hostname":"comfyui-api.example","service":"http://127.0.0.1:8189"},{"service":"http_status:404"}]' ]] \
        || { fail "ingress is $ingress"; return; }
    pass "every hostname routed, the rest refused"
}

test_a_disabled_instance_is_not_deployed() {
    echo "TEST: an instance with enabled: false is left out of the deploy"
    local cfg
    cfg=$(mktemp)
    yq '.instances.overridden.enabled = false' "$FIXTURES/amd.yaml" > "$cfg"
    load_config "$cfg" >/dev/null 2>&1
    rm -f "$cfg"
    [[ "${INSTANCE_NAMES[*]}" == "base" ]] || { fail "deployed instances are [${INSTANCE_NAMES[*]}], want [base]"; return; }
    pass "only enabled instances are deployed"
}

test_unit_carries_resource_limits() {
    echo "TEST: resources: reaches the unit's Limit* directives"
    local cfg out
    cfg=$(mktemp)
    yq '.resources.limit_nofile = 4242 | .resources.limit_memlock = "unlimited"' \
        "$FIXTURES/amd.yaml" > "$cfg"
    out=$(LLAMA_CONFIG="$cfg" "$DEPLOY" --render unit 2>&1)
    rm -f "$cfg"
    grep -q '^LimitNOFILE=4242$'      <<<"$out" || { fail "limit_nofile did not reach LimitNOFILE"; return; }
    grep -q '^LimitMEMLOCK=unlimited$' <<<"$out" || { fail "limit_memlock did not reach LimitMEMLOCK"; return; }
    pass "both limits rendered"
}

# Per-instance values must NOT be baked into the shared unit — they belong in the
# per-model conf that systemd expands. Baking one in would silently give every
# instance the first instance's setting.
test_unit_leaves_per_instance_values_to_systemd() {
    echo "TEST: the shared unit references \${VAR}, never a concrete instance value"
    local out
    out=$(render_unit amd)
    # shellcheck disable=SC2016
    grep -q -- '-c ${CONTEXT_SIZE}' <<<"$out" || { fail "-c was not left as \${CONTEXT_SIZE}"; return; }
    # shellcheck disable=SC2016
    grep -q -- '-np ${PARALLEL_SLOTS}' <<<"$out" || { fail "-np was not left as \${PARALLEL_SLOTS}"; return; }
    # 65536 is amd/base's derived total; finding it here would mean it got baked in.
    if grep -qE -- '-c[[:space:]]+[0-9]+' <<<"$out"; then
        fail "a literal -c value was baked into the shared unit"
        return
    fi
    grep -q '%i' <<<"$out" || { fail "the systemd instance placeholder %i was lost"; return; }
    pass "per-instance values stay as \${VAR} / %i"
}

test_refuses_a_target_address_in_the_config() {
    echo "TEST: a remote: block is refused, naming the .env keys that replace it"
    local cfg out rc
    cfg=$(mktemp)
    yq '.remote = {"host": "h", "user": "u"}' "$FIXTURES/amd.yaml" > "$cfg"
    out=$(LLAMA_CONFIG="$cfg" "$DEPLOY" --render base 2>&1)
    rc=$?
    rm -f "$cfg"
    if ((rc != 0)) && grep -q 'LLM_SSH_HOST' <<<"$out"; then
        pass "remote: refused, pointing at .env"
    else
        fail "rc=$rc: $out"
    fi
}

test_rejects_flat_legacy_schema() {
    echo "TEST: the old single-instance schema fails with a clear message"
    local cfg out rc
    cfg=$(mktemp)
    printf 'runtime: {engine: podman, gpu: amd}\nllama: {context_size: 32768, parallel_slots: 8}\n' > "$cfg"
    out=$(LLAMA_CONFIG="$cfg" "$DEPLOY" --render base 2>&1)
    rc=$?
    rm -f "$cfg"
    if ((rc == 0)); then
        fail "legacy flat schema was accepted"
        return
    fi
    grep -qi 'instances' <<<"$out" || { fail "message does not mention instances"; return; }
    pass "legacy flat schema rejected"
}

# ── Runner ────────────────────────────────────────────────────────────────────
accept_goldens() {
    mkdir -p "$GOLDEN"
    rm -f "$GOLDEN"/*.conf "$GOLDEN"/*.unit 2>/dev/null
    local pair
    for pair in "amd base" "amd overridden" "nvidia shared"; do
        # shellcheck disable=SC2086
        set -- $pair
        render "$1" "$2" > "$GOLDEN/$1.$2.conf"
        echo "wrote $GOLDEN/$1.$2.conf"
    done
}

if [[ "${1:-}" == "--accept" ]]; then
    accept_goldens
    exit 0
fi

echo -e "${BLUE}Offline render + config tests${NC}\n"

# Without this guard a typo'd test name printed "command not found" and the
# suite exited 0 having run nothing.
if [[ $# -ge 1 ]]; then
    declare -F "$1" >/dev/null || { echo -e "${RED}no such test: $1${NC}" >&2; exit 2; }
    "$1"
else
    for t in test_golden_renders \
             test_context_is_multiplied_not_divided \
             test_kv_unified_shares_one_pool \
             test_refuses_a_pool_smaller_than_one_request \
             test_vision_launches_only_with_a_projector \
             test_derivation_round_trips \
             test_refuses_a_window_it_cannot_deliver \
             test_accepts_a_window_it_can_deliver \
             test_defaults_apply \
             test_overrides_win \
             test_false_override_is_not_swallowed \
             test_empty_string_default_is_not_swallowed \
             test_api_key_is_preserved_not_generated \
             test_rejects_bad_config \
             test_rejects_configs_that_break_the_target \
             test_accepts_zero_where_llama_cpp_means_disabled \
             test_still_rejects_non_integers_where_zero_is_allowed \
             test_warns_quantized_kv_with_flash_attn_false \
             test_no_warning_when_cache_is_f16 \
             test_unit_renders_with_nothing_left_unresolved \
             test_unit_reflects_engine_and_gpu \
             test_unit_carries_resource_limits \
             test_unit_leaves_per_instance_values_to_systemd \
             test_rejects_flat_legacy_schema \
             test_example_config_is_valid \
             test_comfyui_example_is_valid \
             test_comfyui_refuses_an_unpinned_vtracer \
             test_whisper_example_is_valid \
             test_whisper_refuses_a_config_it_cannot_serve \
             test_whisper_is_published_on_loopback_only \
             test_router_sends_transcription_to_whisper_behind_the_key \
             test_router_has_no_transcription_route_without_whisper \
             test_example_documents_every_key \
             test_remote_quoting_is_safe \
             test_agent_gate_fails_a_run_that_stopped_early \
             test_sudo_gets_the_password_over_key_auth \
             test_ssh_target_and_jump_come_from_env \
             test_flash_attention_is_read_from_what_the_process_runs_with \
             test_refuses_a_target_address_in_the_config \
             test_cmdline_arg_reads_the_value_after_its_exact_flag \
             test_now_ms_is_epoch_milliseconds \
             test_long_session_hides_each_fact_at_its_depth \
             test_unit_loads_models_without_mmap_by_its_current_name \
             test_unit_gives_flash_attention_a_value \
             test_unit_decodes_media_with_the_pinned_ffmpeg \
             test_unit_drafts_with_the_current_speculative_flags \
             test_router_map_gains_a_new_instance_and_keeps_the_rest \
             test_a_new_file_takes_its_directorys_owner \
             test_a_failed_check_is_not_an_absent_file \
             test_a_failing_yq_fails_the_load \
             test_a_local_address_is_local_under_pipefail \
             test_the_remote_suite_says_why_an_unreachable_server_fails \
             test_the_remote_suite_fails_out_loud_on_a_non_json_reply \
             test_the_model_selection_suite_says_why_it_failed \
             test_router_has_a_backend_for_every_instance \
             test_router_refuses_a_default_that_is_not_an_instance \
             test_comfyui_is_published_on_loopback_only \
             test_a_disabled_instance_is_not_deployed \
             test_tunnel_routes_each_hostname_then_refuses_the_rest \
             test_router_map_points_default_at_the_configured_instance \
             test_router_map_drops_a_retired_instance_and_keeps_the_rest; do
        "$t"
        echo ""
    done
fi

echo "─────────────────────────────────────────"
echo -e "${GREEN}$PASSED passed${NC}, ${RED}$FAILED failed${NC}"
[[ "$FAILED" -eq 0 ]]
