#!/bin/sh
# cf-purge.sh <domain>: clear Cloudflare's cache for <domain> after a Pages deploy.
# Needs CLOUDFLARE_API_TOKEN (Zone Read + Cache Purge on the account only).
# The zone is looked up by name. A missing zone, or one that is not active yet
# (it stays pending until the nameserver switch), is a notice and exit 0, so
# deploys keep working before DNS moves. An API error, a failed curl or
# success:false on the purge fails the job.
# The token goes to curl on stdin (curl -K -), never on a command line or into a log.
set -eu

DOMAIN="${1:?usage: cf-purge.sh <domain>}"
API="https://api.cloudflare.com/client/v4"

if [ -z "${CLOUDFLARE_API_TOKEN:-}" ]; then
  echo "cf-purge: CLOUDFLARE_API_TOKEN is not set" >&2
  exit 1
fi

# cf METHOD URL [BODY]: print the response body; fail when curl fails.
cf() {
  method="$1"
  url="$2"
  body="${3:-}"
  {
    printf 'header = "Authorization: Bearer %s"\n' "$CLOUDFLARE_API_TOKEN"
    printf 'header = "Content-Type: application/json"\n'
  } | if [ -n "$body" ]; then
    curl -sS -K - -X "$method" "$url" --data "$body"
  else
    curl -sS -K - -X "$method" "$url"
  fi
}

# api_ok JSON: succeed when the response says success:true; otherwise print its errors.
# A body that is not JSON (a 502 HTML page) prints its first 200 bytes instead.
api_ok() {
  if ! printf '%s' "$1" | jq -e . >/dev/null 2>&1; then
    printf 'cf-purge: Cloudflare returned a non-JSON response: %s\n' "$(printf '%s' "$1" | head -c 200)" >&2
    return 1
  fi
  [ "$(printf '%s' "$1" | jq -r '.success')" = "true" ] && return 0
  printf 'cf-purge: Cloudflare API error: %s\n' "$(printf '%s' "$1" | jq -c '.errors // .')" >&2
  return 1
}

zones="$(cf GET "$API/zones?name=$DOMAIN")" || { echo "cf-purge: zone lookup request failed" >&2; exit 1; }
api_ok "$zones" || exit 1

id="$(printf '%s' "$zones" | jq -r '.result[0].id // empty')"
status="$(printf '%s' "$zones" | jq -r '.result[0].status // empty')"

if [ -z "$id" ]; then
  echo "::notice::cf-purge: no Cloudflare zone for $DOMAIN yet; skipping the cache purge"
  exit 0
fi
if [ "$status" != "active" ]; then
  echo "::notice::cf-purge: the $DOMAIN zone is $status, not active; skipping the cache purge"
  exit 0
fi

resp="$(cf POST "$API/zones/$id/purge_cache" '{"purge_everything":true}')" || { echo "cf-purge: purge request failed" >&2; exit 1; }
api_ok "$resp" || exit 1
echo "cf-purge: purged the Cloudflare cache for $DOMAIN"
