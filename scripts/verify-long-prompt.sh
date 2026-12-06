#!/usr/bin/env bash
# Send the routed model a prompt that nearly fills its window, through the public
# address, and assert the stream never goes quiet for long while it is read.
#
#   verify-long-prompt.sh
#
# Takes minutes of the model's time, so it is not part of `make verify`.
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck disable=SC2164
cd "$SCRIPT_DIR/.."
# shellcheck source=scripts/lib/common.sh
source "$SCRIPT_DIR/lib/common.sh"

load_config "${LLAMA_CONFIG:-config/llama.yaml}" || exit 1
load_instance "$ROUTER_DEFAULT" || { echo -e "${RED}no router default to send a prompt to${NC}" >&2; exit 1; }
[[ -n "${LLM_HOST:-}" ]] || { echo -e "${RED}LLM_HOST is not set in the env file${NC}" >&2; exit 1; }

LONGEST_QUIET_ALLOWED=30
TOKENS_PER_REPEAT=5
repeats=$((INST_CONTEXT_PER_REQUEST * 85 / 100 / TOKENS_PER_REPEAT))
key=$(remote_conf_value "$INSTANCES_DIR/$ROUTER_DEFAULT.conf" LLAMA_API_KEY)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

jq -nc --arg m "$ROUTER_DEFAULT" --arg nonce "$RANDOM$RANDOM" --argjson n "$repeats" '{
    model: $m, stream: true, max_tokens: 8,
    messages: [{role: "user", content: ($nonce + " " + ("lorem ipsum dolor sit amet " * $n) + "\nReply with OK.")}]}' >"$work/body.json"

echo -e "${YELLOW}a prompt of about $((repeats * TOKENS_PER_REPEAT)) tokens to $ROUTER_DEFAULT, through the public address${NC}"

printf -v started '%(%s)T' -1
last=$started
longest=0
reports=0
first_token=""
while IFS= read -r line; do
    [[ "$line" == data:* ]] || continue
    printf -v now '%(%s)T' -1
    ((now - last > longest)) && longest=$((now - last))
    last=$now
    if [[ "$line" == *'"prompt_progress"'* ]]; then
        reports=$((reports + 1))
    elif [[ -z "$first_token" && "$line" == *'"delta"'* ]]; then
        first_token=$((now - started))
    fi
done < <(curl -sN --max-time 900 -H "Authorization: Bearer $key" -H 'Content-Type: application/json' \
    --data-binary "@$work/body.json" "https://$LLM_HOST/v1/chat/completions" || true)

if [[ -z "$first_token" ]]; then
    echo -e "  ${RED}FAIL${NC} the stream ended without a token, after $reports progress reports and $((last - started))s"
    exit 1
fi
if ((longest > LONGEST_QUIET_ALLOWED)); then
    echo -e "  ${RED}FAIL${NC} the stream was quiet for ${longest}s while the prompt was read; a proxy with an idle limit would cut it"
    exit 1
fi
echo -e "  ${GREEN}PASS${NC} the first token came after ${first_token}s and $reports progress reports, and the stream was never quiet for more than ${longest}s"
