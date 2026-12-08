#!/bin/bash
# telegram channel: the text arrives on stdin; fill in bot + chat id
set -eu
TEXT=$(cat)
BOT_TOKEN="0000000000:AAAA"   # from @BotFather
CHAT_ID="000000000"           # your chat id
curl -sf "https://api.telegram.org/bot${BOT_TOKEN}/sendMessage" \
	--data-urlencode "chat_id=${CHAT_ID}" \
	--data-urlencode "text=${TEXT}" > /dev/null
