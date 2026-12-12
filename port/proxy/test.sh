#!/usr/bin/env bash
# End-to-end test of the front proxy.
# Needs Docker and python3, and the PHP reference env (port/ref) running.
# It runs Caddy and a Go stub on test ports, on a temp copy of the config.
# It does not change files in this directory, and it removes what it started.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export MAUTIC_PROXY_NAME="${TEST_PROXY_NAME:-mautic-proxy-test}"
export MAUTIC_PROXY_PORT="${TEST_PROXY_PORT:-18790}"
export MAUTIC_PROXY_ADMIN="127.0.0.1:${TEST_ADMIN_PORT:-18791}"
GO_PORT="${TEST_GO_PORT:-18690}"
export MAUTIC_GO_UPSTREAM="127.0.0.1:${GO_PORT}"
export MAUTIC_PHP_UPSTREAM="${MAUTIC_PHP_UPSTREAM:-127.0.0.1:18500}"
PROXY="http://127.0.0.1:${MAUTIC_PROXY_PORT}"

TMP="$(mktemp -d)"
export MAUTIC_PROXY_CONF_DIR="${TMP}/conf"
mkdir "${MAUTIC_PROXY_CONF_DIR}"
cp "${HERE}/Caddyfile" "${HERE}/routes.caddy" "${MAUTIC_PROXY_CONF_DIR}/"
STUB_PID=""
STARTED=""

cleanup() {
    [[ -n "${STUB_PID}" ]] && kill "${STUB_PID}" 2>/dev/null || true
    # Remove only the container that this run started, by its ID: a name
    # can belong to another container if this run did not create it.
    [[ -n "${STARTED}" ]] && docker rm -f "${STARTED}" >/dev/null 2>&1 || true
    rm -rf "${TMP}"
}
trap cleanup EXIT

pass=0
fail=0
check() { # check <name> <expected> <actual>
    if [[ "$2" == "$3" ]]; then
        echo "PASS  $1"
        pass=$((pass + 1))
    else
        echo "FAIL  $1: expected [$2], got [$3]"
        fail=$((fail + 1))
    fi
}

port_free() { ! (exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null; }
for p in "${MAUTIC_PROXY_PORT}" "${MAUTIC_PROXY_ADMIN##*:}" "${GO_PORT}"; do
    port_free "${p}" || { echo "port ${p} is in use" >&2; exit 1; }
done
if docker container inspect "${MAUTIC_PROXY_NAME}" >/dev/null 2>&1; then
    echo "a container named ${MAUTIC_PROXY_NAME} exists; remove it or set TEST_PROXY_NAME" >&2
    exit 1
fi
curl -fsS -o /dev/null "http://${MAUTIC_PHP_UPSTREAM}/robots.txt" || { echo "PHP is not up at ${MAUTIC_PHP_UPSTREAM}, run port/ref/up.sh" >&2; exit 1; }

# Go stub: sets its own X-Mautic-Backend: go, answers "go-stub",
# answers /_go/echo with the request headers as JSON, and POST with the body size and SHA-256.
cat >"${TMP}/stub.py" <<'EOF'
import hashlib, json, sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

class H(BaseHTTPRequestHandler):
    def send(self, body):
        self.send_response(200)
        self.send_header("Content-Type", "text/plain")
        self.send_header("X-Mautic-Backend", "go")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path.startswith("/_go/echo"):
            self.send(json.dumps({k.lower(): v for k, v in self.headers.items()}).encode())
        else:
            self.send(b"go-stub")

    def do_POST(self):
        n = int(self.headers.get("Content-Length", "0"))
        h, left = hashlib.sha256(), n
        while left:
            chunk = self.rfile.read(min(left, 1 << 20))
            h.update(chunk)
            left -= len(chunk)
        self.send(f"{n} {h.hexdigest()}".encode())

    def log_message(self, *a):
        pass

ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), H).serve_forever()
EOF
python3 -I "${TMP}/stub.py" "${GO_PORT}" &
STUB_PID=$!

# backend_hdr <url>: all X-Mautic-Backend values of the response, joined with ",".
backend_hdr() { curl -s -o /dev/null -D - "$@" | tr -d '\r' | awk -F': ' 'tolower($1)=="x-mautic-backend"{print $2}' | paste -sd, -; }
status() { curl -s -o /dev/null -w '%{http_code}' "$@"; }
reload() { "${HERE}/run.sh" reload 2>&1 | tail -n 1; }
echo_hdr() { curl -s "${@:2}" "${PROXY}/_go/echo" | python3 -I -c "import json,sys; print(json.load(sys.stdin).get('$1',''))"; }

echo "== format and validate"
check "caddy fmt: files are formatted" "" "$("${HERE}/run.sh" fmt 2>&1)"
check "caddy validate" "Valid configuration" "$("${HERE}/run.sh" validate 2>/dev/null | tail -n 1)"

echo "== start"
# docker run -d prints the new container ID last. A failed start (for
# example, the name was taken after the check above) gives no ID.
cid="$("${HERE}/run.sh" start | tail -n 1)" || cid=""
[[ "${cid}" =~ ^[0-9a-f]{64}$ ]] || { echo "proxy did not start" >&2; exit 1; }
STARTED="${cid}"
for _ in $(seq 1 50); do curl -s -o /dev/null "${PROXY}/" && break; sleep 0.1; done

echo "== routing"
check "GET /_go/health body" "go-stub" "$(curl -s "${PROXY}/_go/health")"
check "GET /_go/health X-Mautic-Backend (one value)" "go" "$(backend_hdr "${PROXY}/_go/health")"
check "GET / X-Mautic-Backend" "php" "$(backend_hdr "${PROXY}/")"
check "GET / Location (PHP redirect)" "/s/dashboard" "$(curl -s -o /dev/null -w '%{redirect_url}' "${PROXY}/" | sed "s#^${PROXY}##")"
check "GET /s/login X-Mautic-Backend" "php" "$(backend_hdr "${PROXY}/s/login")"
check "GET /s/login status" "200" "$(status "${PROXY}/s/login")"
check "GET /s/login is the PHP login page" "1" "$(curl -s "${PROXY}/s/login" | grep -c 'name="_username"' || true)"
check "GET /s/dashboard Location (no session)" "/s/login" "$(curl -s -o /dev/null -D - "${PROXY}/s/dashboard" | tr -d '\r' | awk -F': ' 'tolower($1)=="location"{print $2}')"
check "GET /api/contacts X-Mautic-Backend" "php" "$(backend_hdr "${PROXY}/api/contacts")"
check "GET /api/contacts status (no auth)" "401" "$(status "${PROXY}/api/contacts")"
check "GET /_go (no slash) goes to PHP" "php" "$(backend_hdr "${PROXY}/_go")"

echo "== request headers at the upstream"
check "Host is unchanged" "127.0.0.1:${MAUTIC_PROXY_PORT}" "$(echo_hdr host)"
check "X-Forwarded-For is the client, spoofed value dropped" "127.0.0.1" "$(echo_hdr x-forwarded-for -H 'X-Forwarded-For: 6.6.6.6')"
check "X-Forwarded-Proto" "http" "$(echo_hdr x-forwarded-proto)"
check "X-Forwarded-Host" "127.0.0.1:${MAUTIC_PROXY_PORT}" "$(echo_hdr x-forwarded-host -H 'X-Forwarded-Host: evil.test')"
check "Client-IP is removed" "" "$(echo_hdr client-ip -H 'Client-IP: 6.6.6.6')"
check "Forwarded is removed" "" "$(echo_hdr forwarded -H 'Forwarded: for=6.6.6.6')"
rid="$(echo_hdr x-request-id)"
check "X-Request-Id is generated (UUID)" "1" "$(grep -cE '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' <<<"${rid}" || true)"
check "X-Request-Id valid incoming is kept" "client-req-0001" "$(echo_hdr x-request-id -H 'X-Request-Id: client-req-0001')"
bad="$(echo_hdr x-request-id -H 'X-Request-Id: bad id <script>')"
check "X-Request-Id malformed is replaced" "1" "$(grep -cE '^[0-9a-f-]{36}$' <<<"${bad}" || true)"
two="$(echo_hdr x-request-id -H 'X-Request-Id: aaaaaaaa1' -H 'X-Request-Id: bbbbbbbb2')"
check "X-Request-Id repeated is replaced" "1" "$(grep -cE '^[0-9a-f-]{36}$' <<<"${two}" || true)"

echo "== request body"
head -c $((80 * 1024 * 1024)) /dev/urandom >"${TMP}/body.bin"
want="$(( 80 * 1024 * 1024 )) $(sha256sum "${TMP}/body.bin" | cut -d' ' -f1)"
check "80 MiB POST reaches Go unchanged" "${want}" "$(curl -s --data-binary "@${TMP}/body.bin" -H 'Content-Type: application/octet-stream' "${PROXY}/_go/upload")"

echo "== rollback"
routes="${MAUTIC_PROXY_CONF_DIR}/routes.caddy"
cp "${routes}" "${TMP}/routes.orig"
sed -i '\#^import go_route /_go/\*$#d' "${routes}"
check "reload after line delete" "" "$(reload | grep -i error || true)"
check "GET /_go/health X-Mautic-Backend after rollback" "php" "$(backend_hdr "${PROXY}/_go/health")"
cp "${TMP}/routes.orig" "${routes}"
reload >/dev/null
check "GET /_go/health X-Mautic-Backend after restore" "go" "$(backend_hdr "${PROXY}/_go/health")"

echo "== empty routes.caddy"
: >"${routes}"
check "empty routes.caddy validates" "Valid configuration" "$("${HERE}/run.sh" validate 2>/dev/null | tail -n 1)"
reload >/dev/null
check "empty: GET /_go/health X-Mautic-Backend" "php" "$(backend_hdr "${PROXY}/_go/health")"
check "empty: GET / X-Mautic-Backend" "php" "$(backend_hdr "${PROXY}/")"

echo "== bad routes.caddy keeps the running config"
printf 'import go_route /_go/*\nimport go_route /_go/*\n' >"${routes}"
check "reload with a duplicate line fails" "1" "$("${HERE}/run.sh" reload >/dev/null 2>&1 && echo 0 || echo 1)"
check "old config still serves (empty list: php)" "php" "$(backend_hdr "${PROXY}/_go/health")"
cp "${TMP}/routes.orig" "${routes}"
reload >/dev/null

echo "== Go upstream down"
kill "${STUB_PID}"
wait "${STUB_PID}" 2>/dev/null || true
STUB_PID=""
check "GET /_go/health status" "502" "$(status "${PROXY}/_go/health")"
check "GET /_go/health X-Mautic-Backend" "go" "$(backend_hdr "${PROXY}/_go/health")"
check "GET / still served by PHP" "php" "$(backend_hdr "${PROXY}/")"

echo
echo "${pass} passed, ${fail} failed"
[[ "${fail}" == 0 ]]
