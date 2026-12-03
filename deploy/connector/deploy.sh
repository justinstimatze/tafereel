#!/bin/bash
# Build the connector for a linux/amd64 host and swap it in, keeping the
# previous binary as connector.prev to roll back to. Then check that /mcp
# asks for a token and points at its protected-resource document.
#
#   HOST=ubuntu@203.0.113.7 KEY=~/.ssh/connector ISSUER=https://mcp.example.org deploy/connector/deploy.sh
set -eu
: "${HOST:?user@host to deploy to}" "${KEY:?ssh key for it}" "${ISSUER:?the https URL of the connector}"
out=$(mktemp -d "${TMPDIR:-$HOME/.cache}/connector-build.XXXXXX")
trap 'rm -rf "$out"' EXIT
cd "$(dirname "$0")/../../connector"
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o "$out/connector" .
ssh -i "$KEY" -o ConnectTimeout=10 -o BatchMode=yes "$HOST" '
  set -e
  sudo install -m 755 /dev/stdin /opt/tafereel/connector.new
  sudo cp -p /opt/tafereel/connector /opt/tafereel/connector.prev 2>/dev/null || true
  sudo mv /opt/tafereel/connector.new /opt/tafereel/connector
  sudo systemctl restart tafereel-connector
  sleep 5
  systemctl is-active tafereel-connector' < "$out/connector"
code=$(curl -s -o /dev/null -w '%{http_code}' "$ISSUER/mcp")
hdr=$(curl -s -D - -o /dev/null "$ISSUER/mcp" | grep -i '^www-authenticate:' || true)
case "$code $hdr" in
  401*resource_metadata=*) echo "ok: $ISSUER/mcp answers 401 with its resource metadata" ;;
  *) echo "check $ISSUER/mcp: got $code, $hdr" >&2; exit 1 ;;
esac
