#!/usr/bin/env bash
# Usage: ./scripts/gpu-memory.sh [--dry-run]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$SCRIPT_DIR/lib/common.sh"

DRY_RUN=0
[[ "${1:-}" == "--dry-run" ]] && DRY_RUN=1

# shellcheck disable=SC2310
load_config || exit 1
# shellcheck disable=SC2310
test_ssh || { echo -e "${RED}Cannot reach target${NC}" >&2; exit 1; }

GPU_LIMIT_GIB=112
PAGE_BYTES=4096
PAGES_LIMIT="ttm.pages_limit=$((GPU_LIMIT_GIB * 1024 * 1024 * 1024 / PAGE_BYTES))"
LOCKUP_TIMEOUT="amdgpu.lockup_timeout=10000"
args=$(remote_exec_sudo "grubby --info=DEFAULT" | sed -n 's/^args="\(.*\)"$/\1/p')
echo "default kernel args: $args"

if [[ " $args " == *" $PAGES_LIMIT "* && " $args " == *" $LOCKUP_TIMEOUT "* && "$args" != *amd_iommu=off* && "$args" != *amdgpu.gttsize* ]]; then
    echo -e "${GREEN}already set${NC}"
    exit 0
fi

CMD="grubby --update-kernel=ALL --remove-args='amd_iommu amdgpu.gttsize ttm.pages_limit amdgpu.lockup_timeout' --args='$PAGES_LIMIT $LOCKUP_TIMEOUT'"
if ((DRY_RUN)); then
    echo -e "${YELLOW}DRY RUN — would run:${NC} $CMD"
    exit 0
fi
remote_exec_sudo "$CMD"
# shellcheck disable=SC2310
echo -e "${GREEN}set${NC}: $(remote_exec_sudo "grubby --info=DEFAULT" | sed -n 's/^args=//p' || true)"
echo "Next: set the BIOS UMA frame buffer to its minimum, reboot, then make verify"
