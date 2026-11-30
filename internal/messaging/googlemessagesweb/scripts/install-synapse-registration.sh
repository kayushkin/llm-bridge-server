#!/usr/bin/env bash
# Writes this bridge's appservice registration into Synapse's volume and lists
# it in ~/multichat/synapse/homeserver.yaml, from the tokens in the secrets
# drop-in. Synapse reads registrations only at start, so restart it afterwards:
#   cd ~/multichat && docker compose restart synapse
# That restart drops every bridge for about half a minute.
set -euo pipefail
dropin="$HOME/.config/systemd/user/gmessages-web-bridge.service.d/secrets.conf"
unit="$(dirname "$0")/../gmessages-web-bridge.service"
value() { sed -n "s/^Environment=$1=//p" "$2"; }
as_token="$(value GMESSAGES_WEB_BRIDGE_AS_TOKEN "$dropin")"
hs_token="$(value GMESSAGES_WEB_BRIDGE_HS_TOKEN "$dropin")"
appservice_address="$(value GMESSAGES_WEB_BRIDGE_APPSERVICE_ADDR "$unit")"
domain="$(value GMESSAGES_WEB_BRIDGE_HOMESERVER_DOMAIN "$unit")"
for name in as_token hs_token appservice_address domain; do
  [ -n "${!name}" ] || { echo "no $name found" >&2; exit 1; }
done
escaped_domain="${domain//./\\\\.}"
registration="id: gmessagesweb
url: http://$appservice_address
as_token: \"$as_token\"
hs_token: \"$hs_token\"
sender_localpart: gmessageswebbot
rate_limited: false
namespaces:
  users:
    - regex: \"@gmessagesweb_.*:$escaped_domain\"
      exclusive: true
    - regex: \"@gmessageswebbot:$escaped_domain\"
      exclusive: true
  aliases: []
  rooms: []
"
printf '%s' "$registration" | docker exec -i synapse sh -c 'cat > /data/gmessagesweb-registration.yaml && chmod 644 /data/gmessagesweb-registration.yaml'
homeserver="$HOME/multichat/synapse/homeserver.yaml"
if ! grep -q 'gmessagesweb-registration.yaml' "$homeserver"; then
  sed -i 's|^  - /data/gmessages-registration.yaml$|&\n  - /data/gmessagesweb-registration.yaml|' "$homeserver"
  grep -q 'gmessagesweb-registration.yaml' "$homeserver" || { echo "could not add the registration to $homeserver" >&2; exit 1; }
fi
echo "registration written; restart synapse to load it"
