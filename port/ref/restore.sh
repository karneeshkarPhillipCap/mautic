#!/usr/bin/env bash
# Restores port/ref/snapshots/<name>.sql.gz into the Mautic database.
# Usage: ./restore.sh <name>
# The current database and media/files are cleared first. media/files is restored from <name>.media.tar.gz when it exists.

source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

name="${1:-}"
[[ "${name}" =~ ^[A-Za-z0-9._-]+$ ]] || die "usage: $0 <name>"
in="${SNAPSHOT_DIR}/${name}.sql.gz"
[[ -f "${in}" ]] || die "snapshot not found: ${in}"
gzip -t "${in}"
media_in="${SNAPSHOT_DIR}/${name}.media.tar.gz"
[[ ! -f "${media_in}" ]] || tar -tzf "${media_in}" >/dev/null

dc up -d --wait web
# The restore deletes media/files of the checkout. Stop if it belongs to another setup.
require_ref_checkout

log "Drop and recreate database ${DB_NAME}"
db_root -e "DROP DATABASE IF EXISTS \`${DB_NAME}\`; CREATE DATABASE \`${DB_NAME}\` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci; GRANT ALL ON \`${DB_NAME}\`.* TO '${DB_USER}'@'%'; FLUSH PRIVILEGES;"

log "Load ${in}"
gunzip -c "${in}" | db_root

log "Clear media/files"
find "${REPO_DIR}/media/files" -mindepth 1 ! -name .htaccess -delete
if [[ -f "${media_in}" ]]; then
    log "Restore media/files from ${media_in}"
    tar -C "${REPO_DIR}/media" -xzf "${media_in}"
fi

# Cached entity data and segment counts must not outlive the data they came from.
log "Clear Mautic cache"
console cache:clear

echo "Restored ${name}."
