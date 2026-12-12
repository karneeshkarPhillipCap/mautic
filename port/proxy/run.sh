#!/usr/bin/env bash
# Run the Mautic front proxy (Caddy) in Docker.
# Usage: ./run.sh start|reload|validate|fmt|logs|stop
set -euo pipefail

# Caddy v2.11.9, alpine variant. Tag and digest are pinned.
CADDY_IMAGE="${CADDY_IMAGE:-caddy:2.11.9-alpine@sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0}"
NAME="${MAUTIC_PROXY_NAME:-mautic-proxy}"
# Optional. start writes the new container ID to this file (it must not
# exist). Docker writes it when it creates the container, so the ID is known
# also when the container then fails to start.
CIDFILE="${MAUTIC_PROXY_CIDFILE:-}"
# The directory that has Caddyfile and routes.caddy. test.sh points it at a temp copy.
CONF_DIR="${MAUTIC_PROXY_CONF_DIR:-$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)}"
CONFIG=/etc/caddy/Caddyfile

# Pass only the variables that are set, so the Caddyfile defaults apply to the others.
env_args=()
for v in MAUTIC_PROXY_BIND MAUTIC_PROXY_PORT MAUTIC_PROXY_ADMIN MAUTIC_PHP_UPSTREAM MAUTIC_GO_UPSTREAM; do
    if [[ -n "${!v:-}" ]]; then
        env_args+=(-e "${v}=${!v}")
    fi
done

# A throwaway container for commands that only read the config.
oneshot() {
    docker run --rm --network host "${env_args[@]}" -v "${CONF_DIR}:/etc/caddy:ro" "${CADDY_IMAGE}" "$@"
}

case "${1:-}" in
    start)
        oneshot caddy validate --config "${CONFIG}" --adapter caddyfile
        cid_args=()
        [[ -n "${CIDFILE}" ]] && cid_args=(--cidfile "${CIDFILE}")
        docker run -d --name "${NAME}" "${cid_args[@]}" --network host "${env_args[@]}" \
            -v "${CONF_DIR}:/etc/caddy:ro" "${CADDY_IMAGE}" \
            caddy run --config "${CONFIG}" --adapter caddyfile
        ;;
    reload)
        # Reload reads the files again. The environment stays as it was at start.
        docker exec "${NAME}" caddy reload --config "${CONFIG}" --adapter caddyfile
        ;;
    validate)
        oneshot caddy validate --config "${CONFIG}" --adapter caddyfile
        ;;
    fmt)
        # Compare each file with its formatted form. No output and exit 0 means formatted.
        for f in Caddyfile routes.caddy; do
            oneshot caddy fmt "/etc/caddy/${f}" | diff -u --label "${f}" --label "${f} (caddy fmt)" "${CONF_DIR}/${f}" -
        done
        ;;
    logs)
        docker logs -f "${NAME}"
        ;;
    stop)
        docker rm -f "${NAME}" >/dev/null
        ;;
    *)
        echo "usage: $0 start|reload|validate|fmt|logs|stop" >&2
        exit 2
        ;;
esac
