#!/bin/bash
# ntfy channel: point at your server + topic (iOS instant delivery needs the
# upstream-base-url relay on the server)
set -eu
TEXT=$(cat)
SERVER=""    # your ntfy server, e.g. https://ntfy.sh (self-hosted preferred)
TOPIC=""     # REQUIRED — on shared servers pick an unguessable private topic
: "${SERVER:?edit $0: set SERVER}" "${TOPIC:?edit $0: set TOPIC}"
curl -sf -d "$TEXT" "$SERVER/$TOPIC" > /dev/null
