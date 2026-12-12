# Shared settings and helpers for the port/ref scripts. Source it, do not run it.

set -euo pipefail

REF_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_DIR="$(cd "${REF_DIR}/../.." && pwd)"
SNAPSHOT_DIR="${REF_DIR}/snapshots"
# The uploads of the reference instance. docker-compose.yml mounts this dir
# over media/files in the web container, so the env never writes or deletes
# the media/files of the checkout. Create it before compose does (compose
# would create it as root), with the deny-all .htaccess of media/files.
FILES_DIR="${REF_DIR}/state/files"
mkdir -p "${FILES_DIR}"
[[ -f "${FILES_DIR}/.htaccess" ]] || cp "${REPO_DIR}/media/files/.htaccess" "${FILES_DIR}/.htaccess"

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

# require_ref_checkout stops a script that would overwrite config/local.php
# of another local setup (for example DDEV) in the same checkout. The
# reference env shares config/ and the .env files with the checkout.
# docker/check-config.php reads the settings that Mautic uses, without a
# kernel boot, so a broken cache or a wrong DB password does not stop it.
# REF_FORCE_CONFIG=1 skips the check. Needs the web container.
require_ref_checkout() {
    [[ "${REF_FORCE_CONFIG:-0}" != "1" ]] || return 0
    local f
    for f in "${REPO_DIR}"/.env.local "${REPO_DIR}"/.env.local.php "${REPO_DIR}"/.env.*.local; do
        [[ ! -e "${f}" ]] || die "${f#"${REPO_DIR}"/} exists and would change the reference env. Move it away or set REF_FORCE_CONFIG=1."
    done
    web php port/ref/docker/check-config.php "${DB_NAME}" "${DB_USER}" \
        || die "the checkout config is not the reference config (see above). It may belong to another setup. Set REF_FORCE_CONFIG=1 to replace it."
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
