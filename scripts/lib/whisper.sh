#!/usr/bin/env bash

WHISPER_TEMPLATES="$(dirname "${BASH_SOURCE[0]}")/../../templates"
WHISPER_UNIT_PATH=/etc/systemd/system/whisper-server.service
WHISPER_ROUTE=/v1/audio/transcriptions

load_whisper() {
    WHISPER_CONFIG="${WHISPER_CONFIG:-$(dirname "$CONFIG_FILE")/whisper.yaml}"
    WHISPER_CONFIGURED=false
    WHISPER_ENABLED=false
    [[ -f "$WHISPER_CONFIG" ]] || return 0
    WHISPER_CONFIGURED=true
    WHISPER_ENABLED=$(yq '.enabled' "$WHISPER_CONFIG")
    WHISPER_PORT=$(yq '.port' "$WHISPER_CONFIG")
    WHISPER_IMAGE=$(yq '.container_image // ""' "$WHISPER_CONFIG")
    WHISPER_MODEL=$(yq '.model_file // ""' "$WHISPER_CONFIG")
    _require_enum "whisper enabled" "$WHISPER_ENABLED" true false || return 1
    _require_int "whisper port" "$WHISPER_PORT" || return 1
    _require_str "whisper container_image" "$WHISPER_IMAGE" || return 1
    _require_no_control_chars "whisper container_image" "$WHISPER_IMAGE" || return 1
    _require_safe_path "whisper model_file" "$WHISPER_MODEL" relative || return 1

    local taken=" 8080 " n
    for n in "${INSTANCE_NAMES[@]}"; do
        taken+="$(_ivalue "$n" port) "
    done
    if [[ "$COMFYUI_CONFIGURED" == true ]]; then
        taken+="$COMFYUI_PORT $COMFYUI_API_PORT $COMFYUI_UI_PORT $COMFYUI_MCP_PORT "
    fi
    [[ "$taken" == *" $WHISPER_PORT "* ]] && { _cfg_err "whisper port $WHISPER_PORT is already taken"; return 1; }
    return 0
}

render_whisper_unit() {
    local body
    body=$(<"$WHISPER_TEMPLATES/whisper-server.service.in")
    body="${body//@ENGINE_BIN@//usr/bin/$RUNTIME_ENGINE}"
    body="${body//@GPU_ARGS@/$(container_gpu_args)}"
    body="${body//@MODELS_DIR@/$MODELS_DIR}"
    body="${body//@WHISPER_PORT@/$WHISPER_PORT}"
    body="${body//@WHISPER_IMAGE@/$WHISPER_IMAGE}"
    body="${body//@WHISPER_MODEL@/$WHISPER_MODEL}"
    printf '%s\n' "$body"
}

render_whisper_route() {
    [[ "$WHISPER_ENABLED" == true ]] || return 0
    cat <<EOF

    location = $WHISPER_ROUTE {
        auth_request /_key_check;
        client_max_body_size 1G;
        proxy_pass http://127.0.0.1:$WHISPER_PORT;
        proxy_http_version 1.1;
        proxy_request_buffering off;
        proxy_read_timeout 1h;
        proxy_send_timeout 1h;
    }
EOF
}
