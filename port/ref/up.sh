#!/usr/bin/env bash
# Builds and starts the Mautic PHP reference environment, then installs Mautic.
# Idempotent: each step checks its own state and does nothing when the state is already correct.
# Set REF_FORCE_DEPS=1 to run composer install and the JS builds again even when their output exists.

source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

log "Build image and start containers"
dc build web
dc up -d --wait db mailpit
dc up -d web
wait_for_web

cd "${REPO_DIR}"

log "Composer dependencies"
# --no-scripts: the post-install chain also builds JS and assets. This script runs those steps
# explicitly below, so that each one is visible and can be skipped when its output exists.
if [[ "${REF_FORCE_DEPS:-0}" == "1" || ! -f vendor/autoload.php || composer.lock -nt vendor/autoload.php ]]; then
    web composer install --no-interaction --no-progress --no-scripts --prefer-dist
    web composer dump-autoload --optimize
else
    echo "vendor/ is up to date."
fi

log "Node dependencies and CKEditor build"
# npm ci uses package-lock.json as is. Its postinstall hook runs `npm run build` (webpack).
# The explicit build afterwards is a no-op in cost terms if webpack's cache is warm.
if [[ "${REF_FORCE_DEPS:-0}" == "1" || ! -d node_modules || package-lock.json -nt node_modules ]]; then
    web npm ci --prefer-offline --no-audit --no-fund
    web npx --no-install patch-package
fi
if [[ "${REF_FORCE_DEPS:-0}" == "1" || ! -f media/libraries/ckeditor/ckeditor.js ]]; then
    web npm run build
else
    echo "media/libraries/ckeditor is built."
fi

log "GrapesJS builder build"
if [[ "${REF_FORCE_DEPS:-0}" == "1" || -z "$(ls -A plugins/GrapesJsBuilderBundle/Assets/library/js/dist 2>/dev/null)" ]]; then
    web npm ci --prefix plugins/GrapesJsBuilderBundle --prefer-offline --no-audit --no-fund
    web npm run build --prefix plugins/GrapesJsBuilderBundle
else
    echo "GrapesJS dist is built."
fi

log "Install Mautic"
# The reference instance uses the checkout's config/local.php. Refuse to rewrite a config
# that points to another database (REF_FORCE_CONFIG=1 overrides). Keep a copy before any rewrite,
# because a reinstall replaces secret_key. The copy goes to snapshots/: git and Apache ignore it.
if [[ -f config/local.php ]]; then
    cfg_host="$(web php -r '$parameters=[]; include "config/local.php"; echo $parameters["db_host"] ?? "";')"
    if [[ -n "${cfg_host}" && "${cfg_host}" != "db" && "${REF_FORCE_CONFIG:-0}" != "1" ]]; then
        die "config/local.php uses db_host '${cfg_host}', not the reference DB 'db'. Set REF_FORCE_CONFIG=1 to replace it."
    fi
    mkdir -p "${SNAPSHOT_DIR}"
    cp -p config/local.php "${SNAPSHOT_DIR}/local.php.bak-$(date -u +%Y%m%dT%H%M%SZ)"
fi
# config/local.php gets the DB, mailer and API settings before install, so the installer uses them.
# The installer adds site_url and secret_key at the end. Both keys mark the install as done.
web php port/ref/docker/set-config.php "$(cat <<JSON
{
  "db_driver": "pdo_mysql",
  "db_host": "db",
  "db_port": 3306,
  "db_name": "${DB_NAME}",
  "db_user": "${DB_USER}",
  "db_password": "${DB_PASS}",
  "db_table_prefix": null,
  "db_backup_tables": false,
  "db_backup_prefix": "bak_",
  "mailer_dsn": "smtp://mailpit:1025",
  "mailer_from_name": "Mautic Reference",
  "mailer_from_email": "${ADMIN_EMAIL}",
  "api_enabled": true,
  "api_enable_basic_auth": true,
  "default_timezone": "UTC",
  "locale": "en_US",
  "create_custom_field_in_background": false
}
JSON
)"

installed_rows="$(db_root -N -e "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='${DB_NAME}' AND table_name='users'")"
has_site_url="$(web php -r '$parameters=[]; include "config/local.php"; echo empty($parameters["site_url"]) ? "no" : "yes";')"

if [[ "${has_site_url}" == "yes" && "${installed_rows}" == "1" ]]; then
    echo "Mautic is already installed."
else
    if [[ "${has_site_url}" == "yes" ]]; then
        # Config says installed but the DB has no schema (for example after `docker compose down -v`).
        # Remove the install markers so the installer runs again against the empty DB.
        web php -r '$parameters=[]; include "config/local.php"; unset($parameters["site_url"], $parameters["secret_key"]); ksort($parameters); file_put_contents("config/local.php", "<?php\n\$parameters = ".var_export($parameters, true).";\n");'
    fi
    web rm -rf var/cache/prod var/cache/dev
    console mautic:install "${SITE_URL}" \
        --force \
        --admin_username="${ADMIN_USER}" \
        --admin_password="${ADMIN_PASS}" \
        --admin_email="${ADMIN_EMAIL}" \
        --admin_firstname=Admin \
        --admin_lastname=Reference
fi

log "Dart Sass binary"
# symfonycasts/sass-bundle downloads this file itself, with no retry and no checksum.
# A failed download leaves var/dart-sass-*.tar.gz, which the repo .gitignore does not cover.
# Fetch it here with retries and a pinned SHA-256 into the path the bundle expects (var/dart-sass/sass).
DART_SASS_VERSION=1.69.7
DART_SASS_SHA256=bfc2fad7e2eef7f1e5f64956becb8482665e777b9e74b946a6e9224a4aab52dc
web rm -f "var/dart-sass-${DART_SASS_VERSION}-linux-x64.tar.gz"
if ! web test -x var/dart-sass/sass; then
    web sh -euc '
        tmp=$(mktemp -d)
        trap "rm -rf \"$tmp\"" EXIT
        curl -fsSL --retry 5 --retry-all-errors --connect-timeout 20 --max-time 300 \
            -o "$tmp/sass.tgz" \
            "https://github.com/sass/dart-sass/releases/download/$1/dart-sass-$1-linux-x64.tar.gz"
        echo "$2  $tmp/sass.tgz" | sha256sum -c -
        rm -rf var/dart-sass
        mkdir -p var
        tar -xzf "$tmp/sass.tgz" -C var
        test -x var/dart-sass/sass
    ' sh "${DART_SASS_VERSION}" "${DART_SASS_SHA256}"
fi
web var/dart-sass/sass --version

log "Production assets"
if [[ "${REF_FORCE_DEPS:-0}" == "1" || ! -f media/js/app.js || ! -f media/css/app.css ]]; then
    console mautic:assets:generate
    console assets:install --symlink --relative ./
else
    echo "media/js/app.js and media/css/app.css exist."
fi

log "Plugins and cache"
console mautic:plugins:reload
console cache:clear
console cache:warmup

log "Cron jobs (one pass each)"
run_cron() {
    printf -- '--- %s\n' "$*"
    if ! console "$@"; then
        echo "WARN: '$*' failed. See the output above."
        CRON_FAILURES+=("$*")
    fi
}
CRON_FAILURES=()
run_cron mautic:segments:update
# Upstream bug at the pinned commit: with no --campaign-id the option is null, and
# ModeratedCommand::checkRunStatus() (string $moderationKey, commit 6a9c8bda1e) throws a TypeError.
# --campaign-id=0 is falsy in UpdateLeadCampaignsCommand, so it still rebuilds all campaigns.
run_cron mautic:campaigns:update --campaign-id=0
run_cron mautic:campaigns:trigger
run_cron mautic:messages:send
run_cron mautic:broadcasts:send
run_cron mautic:email:sendwinner
run_cron mautic:import
run_cron mautic:webhooks:process
run_cron mautic:reports:scheduler
run_cron mautic:email:fetch
run_cron mautic:maintenance:cleanup --days-old=365 --dry-run
run_cron mautic:unusedip:delete

log "Done"
cat <<EOF
Mautic:  ${SITE_URL}/s/login  (${ADMIN_USER} / ${ADMIN_PASS})
API:     ${API_URL}  (basic auth, same credentials)
Mailpit: ${MAILPIT_URL}  (SMTP on localhost:11025)
DB:      127.0.0.1:13306  (${DB_USER} / ${DB_PASS}, root / ${DB_ROOT_PASS}, database ${DB_NAME})
EOF
if ((${#CRON_FAILURES[@]})); then
    echo "Cron jobs that failed: ${CRON_FAILURES[*]}"
    exit 1
fi
