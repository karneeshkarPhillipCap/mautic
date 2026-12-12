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

# require_ref_checkout stops a script that would overwrite or delete the
# state of another local setup (for example DDEV) in the same checkout.
# The reference env shares config/local.php and media/files with the
# checkout, and Symfony also loads the .env.*local override files.
# REF_FORCE_CONFIG=1 skips the check. Needs the web container.
require_ref_checkout() {
    [[ "${REF_FORCE_CONFIG:-0}" != "1" ]] || return 0
    local f cfg
    for f in "${REPO_DIR}"/.env.local "${REPO_DIR}"/.env.local.php "${REPO_DIR}"/.env.*.local; do
        [[ ! -e "${f}" ]] || die "${f#"${REPO_DIR}"/} exists and would change the reference env. Move it away or set REF_FORCE_CONFIG=1."
    done
    [[ -f "${REPO_DIR}/config/local.php" ]] || return 0
    cfg="$(web php -r '$parameters=[]; include "config/local.php"; foreach (["db_host", "db_name", "db_user"] as $k) { echo $parameters[$k] ?? "", "\n"; }')"
    if [[ -n "${cfg}" && "${cfg}" != "db"$'\n'"${DB_NAME}"$'\n'"${DB_USER}" ]]; then
        die "config/local.php is not the reference config (db_host/db_name/db_user: $(tr '\n' ' ' <<<"${cfg}")). It may belong to another setup. Set REF_FORCE_CONFIG=1 to replace it."
    fi
}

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
