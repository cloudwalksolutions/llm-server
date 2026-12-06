#!/usr/bin/env bash
# Run the cllm binary against the live server: one green run proves the Go client
# package, the router and the instances together.
# Usage: ./tests/test-cllm.sh [test-name]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR/.."

source .env 2>/dev/null || true

GREEN='\033[0;32m'
RED='\033[0;31m'
BLUE='\033[0;34m'
NC='\033[0m'

if [[ -z "${LLM_HOST:-}" ]]; then
    echo -e "${RED}FAIL${NC}: LLM_HOST not set"
    exit 1
fi

CLLM=(./go/cllm)
[[ -n "${LLM_ENDPOINT:-}" ]] && CLLM+=(--host "$LLM_ENDPOINT")

DEFAULT_MODEL=$(yq -r .runtime.router_default config/llama.yaml)
SEEING_MODEL=$(yq -r '.instances | to_entries[] | select(.value.mmproj_file != null) | .key' config/llama.yaml | head -1)
PASSED=0
FAILED=0

pass() { echo -e "${GREEN}PASS${NC}: $1"; PASSED=$((PASSED + 1)); }
fail() { echo -e "${RED}FAIL${NC}: $1"; FAILED=$((FAILED + 1)); }

test_health_is_green() {
    echo "TEST: cllm health reports the router, the key and the models"
    local out
    out=$("${CLLM[@]}" health) || true
    if grep -q 'router  ok' <<<"$out" && grep -q 'key     ok' <<<"$out"; then
        pass "health: ${out//$'\n'/ }"
    else
        fail "health: $out"
    fi
}

test_models_lists_the_router_default() {
    echo "TEST: cllm models lists the configured router default"
    local out
    out=$("${CLLM[@]}" models) || true
    if grep -qx "$DEFAULT_MODEL" <<<"$out"; then
        pass "models lists $DEFAULT_MODEL"
    else
        fail "models did not list $DEFAULT_MODEL, got: ${out//$'\n'/ }"
    fi
}

test_streamed_and_unstreamed_answers_agree() {
    echo "TEST: a streamed and an unstreamed prompt both answer the question"
    local streamed whole
    streamed=$("${CLLM[@]}" -s "Answer with one word." "What is the capital of France?" 2>/dev/null) || true
    whole=$("${CLLM[@]}" --no-stream -s "Answer with one word." "What is the capital of France?" 2>/dev/null) || true
    if grep -qi paris <<<"$streamed" && grep -qi paris <<<"$whole"; then
        pass "both answers name Paris"
    else
        fail "streamed: '$streamed' unstreamed: '$whole'"
    fi
}

test_json_carries_usage_and_timings() {
    echo "TEST: --json carries the server's usage and timings"
    local out summary
    out=$("${CLLM[@]}" --json "Say hi.") || true
    if jq -e '.usage.total_tokens > 0 and .timings.predicted_n > 0' <<<"$out" >/dev/null 2>&1; then
        summary=$(jq -c '{usage, timings}' <<<"$out") || true
        pass "usage and timings present: $summary"
    else
        fail "no usage or timings in: $out"
    fi
}

test_tools_yield_a_call() {
    echo "TEST: --tools makes the model call the declared tool and prints the call"
    local tools out
    tools=$(mktemp)
    cat >"$tools" <<'JSON'
[{"type":"function","function":{"name":"get_weather","description":"The weather now","parameters":{"type":"object","properties":{"location":{"type":"string"}},"required":["location"]}}}]
JSON
    out=$("${CLLM[@]}" --tools "$tools" "What is the weather in Chicago right now? Use the tool." 2>/dev/null) || true
    rm -f "$tools"
    if jq -e '.[0].name == "get_weather" and (.[0].arguments.location | test("Chicago"; "i"))' <<<"$out" >/dev/null 2>&1; then
        pass "the model called get_weather for Chicago"
    else
        fail "wanted a get_weather call for Chicago, got: $out"
    fi
}

test_a_picture_is_seen() {
    echo "TEST: -a shows the model a picture"
    if [[ -z "$SEEING_MODEL" ]]; then
        echo "SKIP: no instance in config/llama.yaml has a projector"
        return
    fi
    local out
    out=$("${CLLM[@]}" -m "$SEEING_MODEL" -a tests/fixtures/img/pelican.png "What bird is this? Answer with one word." 2>/dev/null) || true
    if grep -qi pelican <<<"$out"; then
        pass "$SEEING_MODEL saw the pelican"
    else
        fail "$SEEING_MODEL did not name the pelican: '$out'"
    fi
}

test_a_wrong_key_exits_4() {
    echo "TEST: a refused key exits 4"
    local code=0
    LLAMA_API_KEY=wrong "${CLLM[@]}" models >/dev/null 2>&1 || code=$?
    if [[ $code -eq 4 ]]; then
        pass "a wrong key exits 4"
    else
        fail "a wrong key exited $code, want 4"
    fi
}

test_an_unknown_model_exits_3_and_names_the_routed() {
    echo "TEST: an unknown model exits 3 and names the models the server routes"
    local code=0 err
    err=$("${CLLM[@]}" -m no-such-model hi 2>&1 >/dev/null) || code=$?
    if [[ $code -eq 3 ]] && grep -q "$DEFAULT_MODEL" <<<"$err"; then
        pass "exit 3: $err"
    else
        fail "exited $code with '$err', want 3 naming $DEFAULT_MODEL"
    fi
}

ALL_TESTS=(
    test_health_is_green
    test_models_lists_the_router_default
    test_streamed_and_unstreamed_answers_agree
    test_json_carries_usage_and_timings
    test_tools_yield_a_call
    test_a_picture_is_seen
    test_a_wrong_key_exits_4
    test_an_unknown_model_exits_3_and_names_the_routed
)

echo -e "${BLUE}Testing cllm against $LLM_HOST${NC}"
(cd go && go build -o cllm ./cmd/cllm)
echo ""

if [[ $# -ge 1 ]]; then
    if ! declare -F "$1" >/dev/null; then
        echo -e "${RED}FAIL${NC}: unknown test $1; one of: ${ALL_TESTS[*]}"
        exit 1
    fi
    "$1"
else
    for t in "${ALL_TESTS[@]}"; do
        "$t"
        echo ""
    done
fi

echo -e "${GREEN}$PASSED passed${NC}, ${RED}$FAILED failed${NC}"
[[ $FAILED -eq 0 ]]
