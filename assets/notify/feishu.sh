#!/bin/bash
# feishu custom-bot channel: the text arrives on stdin; fill in the webhook
set -eu
TEXT=$(cat)
WEBHOOK="https://open.feishu.cn/open-apis/bot/v2/hook/XXXX"
jq -nc --arg text "$TEXT" '{msg_type:"text",content:{text:$text}}' \
	| curl -sf -X POST -H "Content-Type: application/json" -d @- "$WEBHOOK" > /dev/null
