# Shared settings and helpers for the port/ref scripts. Source it, do not run it.

set -euo pipefail

REF_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_DIR="$(cd "${REF_DIR}/../.." && pwd)"
SNAPSHOT_DIR="${REF_DIR}/snapshots"

export REF_UID="${REF_UID:-$(id -u)}"
export REF_GID="${REF_GID:-$(id -g)}"

SITE_URL="http://localhost:18500"
API_URL="${SITE_URL}/api"
MAILPIT_URL="http://localhost:18525"
ADMIN_USER="admin"
ADMIN_PASS='Mautic12345!'
ADMIN_EMAIL="admin@mautic.test"
DB_NAME="mautic"
DB_USER="mautic"
DB_PASS="mautic"
DB_ROOT_PASS="root"

log() { printf '\n==> %s\n' "$*"; }
die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

dc() { docker compose --project-directory "${REF_DIR}" -f "${REF_DIR}/docker-compose.yml" "$@"; }

# Run a command in the web container as the host user, from the repo root.
web() { dc exec -T --user mautic web "$@"; }

console() { web php bin/console --no-interaction "$@"; }

db_root() { dc exec -T db mariadb -uroot -p"${DB_ROOT_PASS}" "$@"; }

wait_for_web() {
    local i
    for i in $(seq 1 60); do
        if curl -fsS -o /dev/null "${SITE_URL}/robots.txt"; then
            return 0
        fi
        sleep 2
    done
    die "web server did not answer at ${SITE_URL}"
}
