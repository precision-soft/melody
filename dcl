#!/bin/bash

"$(cd -P "$(dirname "$(readlink -f "${BASH_SOURCE[0]}" 2>/dev/null || printf '%s' "${BASH_SOURCE[0]}")")" && pwd)/dc" logs -f --tail="${TAIL:-100}" "$@"
