#!/bin/bash
# ntfy channel: point at your server + topic (iOS instant delivery needs the
# upstream-base-url relay on the server)
set -eu
TEXT=$(cat)
SERVER="https://ntfy.sh"
TOPIC="herdgate"
curl -sf -d "$TEXT" "$SERVER/$TOPIC" > /dev/null
