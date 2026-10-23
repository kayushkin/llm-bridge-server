#!/usr/bin/env bash
# Sends one text the operator typed, by having a computer-use agent on the Mac
# open the conversation in Messages for web, type it and click Send with the
# Mac's real mouse and keyboard. It is for one send the operator asked for and
# watches; nothing calls it on its own.
#
#   CONVERSATION_NAME=Deandre MESSAGE_TEXT='hi' MAC_INSTANCE_ID=inst_… \
#     scripts/send-one-text-with-computer-use.sh
#
# The extension is paused while the agent works, so it does not move the tab,
# and resumed when this script ends, however it ends.
set -euo pipefail
: "${CONVERSATION_NAME:?set CONVERSATION_NAME to the conversation's name in the Messages list}"
: "${MESSAGE_TEXT:?set MESSAGE_TEXT to the text to send}"
: "${MAC_INSTANCE_ID:?set MAC_INSTANCE_ID to the Mac's Claude Code instance id}"

repo_dir="$(cd "$(dirname "$0")/.." && pwd)"
dropin="$HOME/.config/systemd/user/gmessages-web-bridge.service.d/secrets.conf"
extension_token="$(sed -n 's/^Environment=GMESSAGES_WEB_BRIDGE_EXTENSION_TOKEN=//p' "$dropin")"
extension_address="$(sed -n 's/^Environment=GMESSAGES_WEB_BRIDGE_EXTENSION_ADDR=//p' "$repo_dir/gmessages-web-bridge.service")"
[ -n "$extension_token" ] && [ -n "$extension_address" ] || { echo "cannot read the extension token or address" >&2; exit 1; }

pause() {
  curl -sfS -X PUT "http://$extension_address/extension/pause" \
    -H "Authorization: Bearer $extension_token" -H 'Content-Type: application/json' \
    -d "{\"seconds\":$1}" >/dev/null
}
pause 600
trap 'pause 0 && echo "extension resumed"' EXIT
echo "extension paused; waiting for a pass already under way to finish"
sleep 10

bridge-agent -principal principal_000001 -instance "$MAC_INSTANCE_ID" -computer-use -timeout 9m <<PROMPT
The operator asked, from dash just now, to send ONE text message and is watching. You are on their MacBook; Chrome has a messages.google.com tab, signed in and paired. Its bridge extension is paused for 10 minutes so it will not move the tab.

Send exactly this text, to the conversation named "$CONVERSATION_NAME" and no one else:
-----BEGIN TEXT-----
$MESSAGE_TEXT
-----END TEXT-----

Steps:
1. Bring the messages.google.com tab to the front and take a screenshot.
2. In the conversation list, click the conversation whose name is exactly "$CONVERSATION_NAME". Check the header shows that name. If you cannot find it, or more than one matches, stop without sending and say so.
3. Click in the message box at the bottom. If it already holds text, select all (Cmd+A) and delete it.
4. Put the text in exactly: write it to the clipboard from the shell with printf '%s' and pbcopy (so emoji and line breaks survive), then paste with Cmd+V. Take a screenshot and check the box shows exactly the text above.
5. Click the Send button once. Never press Send twice.
6. Wait 10 seconds, take a screenshot, and report whether the message appears as your newest message and what status shows under it (Sending, Sent, Delivered, Read, or an error).
7. Click the "Messages" title at top left to go back to the list.
If a dialog, a different conversation or anything unexpected appears before step 5, stop without sending and describe it.
PROMPT
