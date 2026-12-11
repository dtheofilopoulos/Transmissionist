#!/bin/sh
# Passes the settings window's requests (DSM main menu → Transmissionist) on
# to Transmissionist on this NAS. DSM's own sign-in check runs here, where
# the whole request is at hand; Transmissionist then checks that the user is
# a DSM administrator. The reply always has status 200 and wraps the real
# one, because DSM's web server replaces CGI error pages with its own.
DIR=$(dirname "$0")
PORT=$(cat "$DIR/port.txt" 2>/dev/null | tr -cd '0-9')
[ -n "$PORT" ] || PORT=9092

reply() { printf 'Status: 200 OK\r\nContent-Type: application/json\r\nCache-Control: no-store\r\n\r\n{"status":%s,"body":%s}' "$1" "$2"; exit 0; }
NOSIGN='{"error":"dsm","why":"DSM didn'"'"'t confirm the sign-in. Close this window and open it again from the main menu."}'

P=$(printf '%s' "$QUERY_STRING" | sed -n 's/^.*p=\([^&]*\).*$/\1/p' | sed 's/%2F/\//g; s/%2f/\//g')
case "$P" in
    transmissionist/api/[a-z]*) ;;
    *) reply 404 '{"error":"not found"}' ;;
esac
case "$P" in *..*|*[!a-z/-]*) reply 404 '{"error":"not found"}' ;; esac

# Only from the settings page itself: DSM's token in a custom header (other
# sites can't send one), a JSON body, and the same site.
TOKEN=$HTTP_X_SYNO_TOKEN
case "$TOKEN" in ""|*[!A-Za-z0-9._-]*) reply 403 "$NOSIGN" ;; esac
case "$HTTP_SEC_FETCH_SITE" in ""|same-origin) ;; *) reply 403 '{"error":"bad_request"}' ;; esac
if [ "$REQUEST_METHOD" = "POST" ]; then
    case "$CONTENT_TYPE" in application/json*) ;; *) reply 400 '{"error":"bad_request"}' ;; esac
fi

AUTH=/usr/syno/synoman/webman/modules/authenticate.cgi
DSM_USER=""
if [ -x "$AUTH" ]; then
    DSM_USER=$(QUERY_STRING="SynoToken=$TOKEN" REQUEST_METHOD=GET "$AUTH" </dev/null 2>/dev/null | head -n 1)
fi
[ -n "$DSM_USER" ] || reply 403 "$NOSIGN"
case "$DSM_USER" in
    *[!A-Za-z0-9._@\\-]*|-*) reply 403 '{"error":"dsm","why":"This DSM user name has characters the settings window doesn'"'"'t take. Use the settings on port '"$PORT"' instead."}' ;;
esac
KEY=$(cat /var/packages/Transmissionist/var/cgi.key 2>/dev/null)
[ -n "$KEY" ] || reply 503 '{"error":"Transmissionist isn'"'"'t running."}'

OUT=$(mktemp /tmp/transmissionist-cgi.XXXXXX) || reply 500 '{"error":"no temp file"}'
HDR=$(mktemp /tmp/transmissionist-hdr.XXXXXX) || { rm -f "$OUT"; reply 500 '{"error":"no temp file"}'; }
trap 'rm -f "$OUT" "$HDR"' EXIT
# The key goes in a file only this user can read, not on curl's command line.
chmod 600 "$HDR"
printf 'X-Dsm-User: %s\nX-Tm-Key: %s\n' "$DSM_USER" "$KEY" > "$HDR"
if [ "$REQUEST_METHOD" = "POST" ]; then
    CODE=$(head -c "${CONTENT_LENGTH:-0}" | curl -s -m 60 -o "$OUT" -w '%{http_code}' -X POST \
        -H 'Content-Type: application/json' --data-binary @- -H @"$HDR" "http://127.0.0.1:$PORT/$P"); RC=$?
else
    CODE=$(curl -s -m 30 -o "$OUT" -w '%{http_code}' -H @"$HDR" "http://127.0.0.1:$PORT/$P"); RC=$?
fi
[ "$RC" = "28" ] && reply 504 '{"error":"That took too long. It may still finish; check again in a minute."}'
if [ "$CODE" = "000" ] || [ ! -s "$OUT" ]; then
    reply 503 '{"error":"Transmissionist isn'"'"'t running."}'
fi
case "$(head -c 1 "$OUT")" in
    "{"|"[") reply "$CODE" "$(cat "$OUT")" ;;
    *) reply 502 '{"error":"Something else answers on port '"$PORT"'."}' ;;
esac
