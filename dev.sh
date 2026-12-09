#!/bin/sh
# dev.sh — build CPAMI and run it against the gateway already in homelab.
#
#   ./dev.sh                 # public gateway name
#   CPAMI_GATEWAY_URL=http://127.0.0.1:18317 ./dev.sh   # through an ssh tunnel
#   PORT=8098 ./dev.sh
#
# The management key is read from Trove, so nothing secret lives in this repo or
# the shell. OpenRouter and OpenScale need no key here: the gateway reads them.
# Every request except /healthz needs "Authorization: Bearer $CPAMI_MANAGEMENT_KEY"
# (a read from the loopback interface is exempt, so the browser page needs none).
set -eu
cd "$(dirname "$0")"
PORT=${PORT:-8099}
export CPAMI_ADDR="127.0.0.1:$PORT"
export CPAMI_GATEWAY_URL=${CPAMI_GATEWAY_URL:-https://ai.homelab.antimatter-studios.com}

if [ -z "${CPAMI_MANAGEMENT_KEY:-}" ]; then
  session=$(trove unlock "$HOME/Library/CloudStorage/DiskJockey-homelab/docs/christhomas.kdbx" --env 2>/dev/null |
    sed -n 's/^export TROVE_SESSION=//p')
  value=$(TROVE_SESSION="$session" trove show --attr management --show-protected homelab/cliproxyapi 2>/dev/null | tr -d '\n')
  unset session
  CPAMI_MANAGEMENT_KEY=${value#management:}
  export CPAMI_MANAGEMENT_KEY
fi

PATH="$HOME/go/bin:$PATH"
export PATH
printf 'cpami on http://%s  ->  %s\n' "$CPAMI_ADDR" "$CPAMI_GATEWAY_URL"
if command -v air >/dev/null 2>&1; then
  exec air -c .air.toml
fi
go build -trimpath -o /tmp/cpami .
exec /tmp/cpami
