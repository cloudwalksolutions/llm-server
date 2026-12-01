#!/usr/bin/env bash
# Usage: ./scripts/comfyui-models.sh
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$SCRIPT_DIR/lib/common.sh"

# shellcheck disable=SC2310
load_config "${LLAMA_CONFIG:-config/llama.yaml}" || exit 1
[[ "$COMFYUI_CONFIGURED" == true ]] || { echo -e "${RED}$COMFYUI_CONFIG does not exist${NC}" >&2; exit 1; }
# shellcheck disable=SC2310
test_ssh || { echo -e "${RED}Cannot reach target${NC}" >&2; exit 1; }
# shellcheck disable=SC2310
remote_exec "command -v hf >/dev/null 2>&1" \
    || { echo -e "${RED}'hf' CLI not found on the target; run the install script first${NC}" >&2; exit 1; }

STAGING="$COMFYUI_DIR/.staging"
STAGING_Q=$(_shq "$STAGING")

download_from_huggingface() {
    local m="$1" repo revision file q_cache q_repo q_file q_revision
    repo=$(yq "$m.repo" "$COMFYUI_CONFIG")
    revision=$(yq "$m.revision" "$COMFYUI_CONFIG")
    file=$(yq "$m.file" "$COMFYUI_CONFIG")
    echo -e "  ${CYAN}download${NC} $repo@${revision:0:12} $file" >&2
    q_cache=$(_shq "$STAGING/.cache")
    q_repo=$(_shq "$repo")
    q_file=$(_shq "$file")
    q_revision=$(_shq "$revision")
    remote_exec "HF_HUB_CACHE=$q_cache hf download $q_repo $q_file --revision $q_revision --local-dir $STAGING_Q >/dev/null"
    echo "$STAGING/$file"
}

download_from_civitai() {
    local m="$1" version staged q_staged
    version=$(yq "$m.civitai" "$COMFYUI_CONFIG")
    staged="$STAGING/civitai-$version"
    q_staged=$(_shq "$staged")
    echo -e "  ${CYAN}download${NC} civitai model version $version" >&2
    printf '%s' "${CIVITAI_API_TOKEN:+Authorization: Bearer $CIVITAI_API_TOKEN}" \
        | remote_exec "mkdir -p $STAGING_Q && curl -fsSL -H @- -o $q_staged https://civitai.com/api/download/models/$version"
    echo "$staged"
}

count=$(yq '.models | length' "$COMFYUI_CONFIG")
for ((i = 0; i < count; i++)); do
    m=".models[$i]"
    sha256=$(yq "$m.sha256" "$COMFYUI_CONFIG")
    dest="$COMFYUI_DIR/models/$(yq "$m.dest" "$COMFYUI_CONFIG")"
    q_dest=$(_shq "$dest")

    # shellcheck disable=SC2310
    present=$(remote_exec "sha256sum $q_dest 2>/dev/null" | cut -d' ' -f1 || true)
    if [[ "$present" == "$sha256" ]]; then
        echo -e "  ${GREEN}present${NC}  $dest"
        continue
    fi

    if [[ "$(yq "$m | has(\"civitai\")" "$COMFYUI_CONFIG" || true)" == true ]]; then
        staged=$(download_from_civitai "$m")
    else
        staged=$(download_from_huggingface "$m")
    fi
    q_staged=$(_shq "$staged")
    actual=$(remote_exec "sha256sum $q_staged" | cut -d' ' -f1)
    if [[ "$actual" != "$sha256" ]]; then
        remote_exec "rm -f $q_staged"
        echo -e "${RED}sha256 mismatch for $dest: got $actual, want $sha256. Not using it.${NC}" >&2
        exit 1
    fi
    dest_dir=$(dirname "$dest")
    q_dest_dir=$(_shq "$dest_dir")
    remote_exec "mkdir -p $q_dest_dir && mv $q_staged $q_dest"
    echo -e "  ${GREEN}verified${NC} $dest"
done
remote_exec "rm -rf $STAGING_Q"
echo -e "${GREEN}Every ComfyUI model matches its pin${NC}"
