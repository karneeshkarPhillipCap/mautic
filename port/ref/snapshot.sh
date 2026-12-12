#!/usr/bin/env bash
# Dumps the Mautic database to port/ref/snapshots/<name>.sql.gz.
# Usage: ./snapshot.sh <name>
# It also stores the uploads (state/files, media/files in the container) as <name>.media.tar.gz when there are any,
# because asset rows in the DB point to those files.

source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

name="${1:-}"
[[ "${name}" =~ ^[A-Za-z0-9._-]+$ ]] || die "usage: $0 <name>  (letters, digits, dot, dash, underscore)"

mkdir -p "${SNAPSHOT_DIR}"
out="${SNAPSHOT_DIR}/${name}.sql.gz"
tmp="${out}.partial"

log "Dump database ${DB_NAME} to ${out}"
# --skip-dump-date keeps the dump byte-stable when the data does not change.
# --routines/--triggers/--events capture all schema objects; per-form results tables are normal tables.
dc exec -T db mariadb-dump -uroot -p"${DB_ROOT_PASS}" \
    --single-transaction --quick --hex-blob \
    --routines --triggers --events \
    --skip-dump-date --default-character-set=utf8mb4 \
    --databases "${DB_NAME}" \
    | gzip -n -9 > "${tmp}"
# A broken pipe in the middle of a dump must not leave a valid-looking file.
gzip -t "${tmp}"
mv "${tmp}" "${out}"

media_out="${SNAPSHOT_DIR}/${name}.media.tar.gz"
if find "${FILES_DIR}" -mindepth 1 ! -name .htaccess -print -quit | grep -q .; then
    tar -C "${FILES_DIR}/.." --exclude=files/.htaccess --sort=name --mtime='1970-01-01' \
        --owner=0 --group=0 --numeric-owner -cf - files | gzip -n -9 > "${media_out}"
    echo "uploads saved to ${media_out}"
else
    rm -f "${media_out}"
fi

ls -l "${out}"
