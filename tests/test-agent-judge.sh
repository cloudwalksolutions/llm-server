#!/usr/bin/env bash
set -uo pipefail
# shellcheck disable=SC2164
cd "$(dirname "${BASH_SOURCE[0]}")/.."
source scripts/lib/agent-judge.sh

PASSED=0 FAILED=0
WORK=$(mktemp -d); trap 'rm -rf "$WORK"' EXIT

frame()   { printf 'data: %s\n' "$1"; }
content() { local f; f=$(jq -nc --arg c "$1" '{choices:[{delta:{content:$c}}]}'); frame "$f"; }
call()    { local f; f=$(jq -nc --argjson i "$1" --arg n "$2" --arg a "$3" \
                '{choices:[{delta:{tool_calls:[{index:$i,function:{name:$n,arguments:$a}}]}}]}'); frame "$f"; }
finish()  { frame "{\"choices\":[{\"delta\":{},\"finish_reason\":\"$1\"}]}"; }

expect_verdict() {
    local name="$1" want="$2" turn="$3" sse="$WORK/s"
    cat > "$sse"
    judge_turn "$turn" "$sse"
    if [[ "$VERDICT" == "$want" ]]; then
        PASSED=$((PASSED + 1)); echo "PASS: $name"
    else
        FAILED=$((FAILED + 1)); echo "FAIL: $name — want $want, got $VERDICT ($NOTE)"
    fi
}

lookup='{"expect":"tool_call","tools":["get_customers"],"required_args":["query"]}'
resolve='{"expect":"tool_call","tools":["get_customers","get_users"]}'
answer='{"expect":"content"}'

stream=$(call 0 get_customers '{"query":'; call 0 "" '"acme"}'; finish tool_calls)
expect_verdict "the expected tool with its required args passes" ok "$lookup" <<<"$stream"

stream=$(content "Acme is a customer."; finish stop)
expect_verdict "an answer where a tool was needed is a missing call" missing "$lookup" <<<"$stream"

stream=$(call 0 get_users '{"query":"acme"}'; finish tool_calls)
expect_verdict "calling a different tool is the wrong tool" wrong_tool "$lookup" <<<"$stream"

stream=$(call 0 get_customers '{"id":1}'; finish tool_calls)
expect_verdict "a call without a required arg fails the schema" schema "$lookup" <<<"$stream"

stream=$(call 0 get_customers '{"q":"a"}'; call 1 get_users '{"q":"a"}'; finish tool_calls)
expect_verdict "a turn needing two tools passes when both are called" ok "$resolve" <<<"$stream"

stream=$(call 0 get_customers '{"q":"a"}'; finish tool_calls)
expect_verdict "calling one of them first is a step an agent loop finishes" ok "$resolve" <<<"$stream"

stream=$(call 0 get_customers '{"query":"acme"}'; finish tool_calls)
expect_verdict "a tool call on a turn that needed an answer is unexpected" unexpected_call "$answer" <<<"$stream"

stream=$(content "Here is the summary."; finish stop)
expect_verdict "an answer on an answer turn passes" ok "$answer" <<<"$stream"

recall='{"expect":"content","expect_contains":["ACME-4821","Port 5432"]}'

stream=$(content "The ticket is ACME-4821."; finish stop)
expect_verdict "an answer missing an expected fact is a wrong answer" wrong_answer "$recall" <<<"$stream"

stream=$(content "acme-4821 is blocked on port
5432."; finish stop)
expect_verdict "expected facts match regardless of case and spacing" ok "$recall" <<<"$stream"

ticket='{"expect":"tool_call","tools":["get_users","jira_get_issue"],"args_match":{"key":"ACME-4821"}}'

stream=$(call 0 jira_get_issue '{"key":"ACME-4812"}'; finish tool_calls)
expect_verdict "a call with the wrong argument value is wrong args" wrong_args "$ticket" <<<"$stream"

stream=$(call 0 jira_get_issue '{"key":"ACME-48210"}'; finish tool_calls)
expect_verdict "an argument that merely contains the expected value is wrong args" wrong_args "$ticket" <<<"$stream"

stream=$(call 0 get_users '{"q":"a"}'; call 1 jira_get_issue '{"key":"ACME-4821","fields":"status"}'; finish tool_calls)
expect_verdict "the matching call may come after another" ok "$ticket" <<<"$stream"

echo ""
echo "$PASSED passed, $FAILED failed"
((FAILED == 0))
