#!/usr/bin/env bash
# Restores port/ref/snapshots/<name>.sql.gz into the Mautic database.
# Usage: ./restore.sh <name>
# The current database and the uploads (state/files) are cleared first. The uploads are restored from <name>.media.tar.gz when it exists.
# It changes the DB volume and state/files, which the reference env owns, and clears the Mautic cache
# with the checkout config, so it stops first when that config belongs to another setup.

source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

name="${1:-}"
[[ "${name}" =~ ^[A-Za-z0-9._-]+$ ]] || die "usage: $0 <name>"
in="${SNAPSHOT_DIR}/${name}.sql.gz"
[[ -f "${in}" ]] || die "snapshot not found: ${in}"
gzip -t "${in}"
media_in="${SNAPSHOT_DIR}/${name}.media.tar.gz"
[[ ! -f "${media_in}" ]] || tar -tzf "${media_in}" >/dev/null

dc up -d --wait web
require_ref_checkout

log "Drop and recreate database ${DB_NAME}"
db_root -e "DROP DATABASE IF EXISTS \`${DB_NAME}\`; CREATE DATABASE \`${DB_NAME}\` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci; GRANT ALL ON \`${DB_NAME}\`.* TO '${DB_USER}'@'%'; FLUSH PRIVILEGES;"

log "Load ${in}"
gunzip -c "${in}" | db_root

log "Clear ${FILES_DIR}"
find "${FILES_DIR}" -mindepth 1 ! -name .htaccess -delete
if [[ -f "${media_in}" ]]; then
    # The archive holds files/<name>, as media/files in the container.
    log "Restore ${FILES_DIR} from ${media_in}"
    tar -C "${FILES_DIR}/.." -xzf "${media_in}"
fi

# Cached entity data and segment counts must not outlive the data they came from.
log "Clear Mautic cache"
console cache:clear

echo "Restored ${name}."
