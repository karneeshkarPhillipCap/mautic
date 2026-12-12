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
# Before this dir existed, the env wrote its uploads to media/files of the
# checkout, and the reference DB can point to them. Copy them (never move) one
# time, so those assets keep working. Copy into a temp dir first, then hard-link
# each file into place (a link is atomic). A file that is already there is kept,
# because the env wrote it, unless it is a truncated copy of the checkout file
# (an interrupted copy of an older version of this script). The marker is
# written last, so an interrupted copy runs again.
FILES_MARK="${REF_DIR}/state/.files-copied"
if [[ ! -f "${FILES_MARK}" ]]; then
    if find "${REPO_DIR}/media/files" -mindepth 1 ! -name .htaccess -print -quit | grep -q .; then
        rm -rf "${FILES_DIR}.partial"
        mkdir "${FILES_DIR}.partial"
        cp -a "${REPO_DIR}/media/files/." "${FILES_DIR}.partial/"
        (cd "${FILES_DIR}.partial" && find . -mindepth 1 | while IFS= read -r f; do
            dst="${FILES_DIR}/${f}"
            if [[ -d "${f}" ]]; then
                mkdir -p "${dst}"
            elif [[ ! -e "${dst}" ]]; then
                ln "${f}" "${dst}"
            elif [[ -f "${dst}" ]] && ! cmp -s "${f}" "${dst}" \
                && (( $(stat -c %s "${dst}") < $(stat -c %s "${f}") )) \
                && cmp -s -n "$(stat -c %s "${dst}")" "${f}" "${dst}"; then
                ln "${f}" "${dst}.copy.$$"
                mv -f "${dst}.copy.$$" "${dst}"
            fi
        done)
        rm -rf "${FILES_DIR}.partial"
        printf 'Copied media/files of the checkout to %s (one time).\n' "${FILES_DIR}" >&2
    fi
    touch "${FILES_MARK}"
fi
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

# The settings that make a config the reference config. require_ref_checkout
# refuses a config that sets one of them to another value. up.sh writes the
# DB values; the paths are the Mautic defaults. The DB password is not on the
# list, so up.sh can repair a wrong password in the reference config.
REF_IDENTITY="$(cat <<JSON
{
  "db_host": "db",
  "db_port": 3306,
  "db_name": "${DB_NAME}",
  "db_user": "${DB_USER}",
  "db_table_prefix": "",
  "upload_dir": "/var/www/html/media/files",
  "cache_path": "/var/www/html/var/cache",
  "log_path": "/var/www/html/var/logs",
  "tmp_path": "/var/www/html/var/tmp"
}
JSON
)"

log() { printf '\n==> %s\n' "$*"; }
die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

# -p wins over COMPOSE_PROJECT_NAME in the shell, so the scripts always act on this project and its DB volume.
dc() { docker compose -p mautic-ref --project-directory "${REF_DIR}" -f "${REF_DIR}/docker-compose.yml" "$@"; }

# Run a command in the web container as the host user, from the repo root.
web() { dc exec -T --user mautic web "$@"; }

console() { web php bin/console --no-interaction "$@"; }

db_root() { dc exec -T db mariadb -uroot -p"${DB_ROOT_PASS}" "$@"; }

# require_ref_checkout stops a script that would overwrite config/local.php,
# or clear the cache, of another local setup (for example DDEV) in the same
# checkout. The reference env shares config/, var/ and the .env files with
# the checkout.
# docker/check-config.php reads the settings that Mautic uses, without a
# kernel boot, so a broken cache or a wrong DB password does not stop it.
# REF_FORCE_CONFIG=1 skips the check. Needs the web container.
require_ref_checkout() {
    [[ "${REF_FORCE_CONFIG:-0}" != "1" ]] || return 0
    local f
    for f in "${REPO_DIR}"/.env.local "${REPO_DIR}"/.env.local.php "${REPO_DIR}"/.env.*.local; do
        [[ ! -e "${f}" ]] || die "${f#"${REPO_DIR}"/} exists and would change the reference env. Move it away or set REF_FORCE_CONFIG=1."
    done
    web php port/ref/docker/check-config.php "${REF_IDENTITY}" \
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
