# Mautic PHP reference environment

This directory runs the PHP Mautic from this repo in Docker.
Parity tests for the Go port compare their results against this instance.
It needs only Docker with the compose plugin.
It does not use ddev, host PHP or host Composer.

## Stack

| Service | Image | Host address |
| --- | --- | --- |
| web | PHP 8.4.28 + Apache (Debian bookworm), built from `Dockerfile` | http://localhost:18500 |
| db | MariaDB 10.11.19 | 127.0.0.1:13306 |
| mailpit | Mailpit v1.34.0 | UI http://localhost:18525, SMTP 127.0.0.1:11025 |

All ports bind to 127.0.0.1 only.
Each base image is pinned by tag and by digest.
The compose project name is `mautic-ref`, so it does not touch other compose projects.
The repo root is mounted at `/var/www/html` and is the web root.
Apache and all CLI commands run as a user with your host UID and GID, so files in the repo stay yours.
Apache listens on 18500 inside the container too, so `site_url` is the same URL inside and outside.

PHP extensions: apcu, bcmath, exif, gd, imap, intl, mysqli, opcache, pcntl, pdo_mysql, sockets, zip, plus the extensions that the base image has (ctype, curl, dom, fileinfo, iconv, mbstring, openssl, posix, simplexml, sodium, tokenizer, xml, xmlreader, xmlwriter, zlib and others).
This covers every `ext-*` key in `composer.json`, `app/composer.json` and `composer.lock`, and every check of the Mautic installer.
Node 24 and Composer 2 are in the image for the asset builds.

## Credentials

| What | Value |
| --- | --- |
| Mautic admin | `admin` / `Mautic12345!` |
| API | basic auth with the admin credentials, at http://localhost:18500/api |
| DB user | `mautic` / `mautic`, database `mautic` |
| DB root | `root` / `root` |

## Commands

Run all commands from `port/ref/`.

```bash
./up.sh                 # build, start, install dependencies, install Mautic, run each cron job once
./seed.sh               # create the reference data through the REST API (run once on a fresh install)
./snapshot.sh seed-v1   # dump the DB to snapshots/seed-v1.sql.gz (and the uploads to seed-v1.media.tar.gz)
./restore.sh seed-v1    # drop the DB and load snapshots/seed-v1.sql.gz (and the uploads)
```

`up.sh` is idempotent.
A second run skips the steps whose output already exists, and only runs the cron jobs again.
Use `REF_FORCE_DEPS=1 ./up.sh` to run Composer, npm and the asset builds again.

Typical first run:

```bash
./up.sh && ./snapshot.sh fresh-install && ./seed.sh && ./snapshot.sh seed-v1
```

`seed.sh` stops with an error if the seed data already exists.
To seed again, run `./restore.sh fresh-install` first.

Reset to the seeded state before a parity run:

```bash
./restore.sh seed-v1
```

Other useful commands:

```bash
docker compose exec --user mautic web php bin/console <command>   # Mautic console
docker compose exec db mariadb -uroot -proot mautic               # SQL shell
docker compose logs -f web                                         # Apache and PHP errors
docker compose stop                                                # stop, keep data
docker compose down -v                                             # remove containers and the DB volume
```

After `docker compose down -v`, `./up.sh` installs Mautic again into the empty database.
You can also load a snapshot with `./restore.sh <name>` after `./up.sh` has started the containers.

## Seed data

`seed.sh` creates this data:

- 4 categories, 3 tags, 3 stages.
- 2 custom contact fields: `ref_plan` (select) and `ref_score` (number). Each one adds a column to `leads`.
- 2 companies and 50 contacts (`ref.contact01@example.test` to `ref.contact50@example.test`), with company, stage, tags, points, IP address and custom field values.
- 3 segments with filters: a text filter, a select plus number filter, and a tags plus points plus company filter.
- 1 local asset, 1 template email, 1 landing page that embeds the form.
- 1 form with 6 fields and 4 actions (tags, points, segment, email). Public submissions fill its own `form_results_<id>_refcontact` table.
- 3 point actions and 1 point trigger with 2 events.
- 1 campaign on the Berlin segment, with an email action, an "opened email" decision and actions on both decision paths.
- 1 note, a page hit, an asset download, 3 form submissions and sent emails.

These rows fill serialized array columns (filters, properties, canvas settings), the per-form results table and the custom columns.

## Files

| File | Purpose |
| --- | --- |
| `docker-compose.yml` | services, ports, volumes |
| `Dockerfile` | the PHP 8.4 Apache image |
| `docker/php.ini` | PHP settings (memory, timezone UTC, opcache) |
| `docker/apache.conf` | document root options, `Authorization` header for basic auth |
| `docker/set-config.php` | merges settings into `config/local.php` |
| `docker/check-config.php` | checks that the settings that Mautic uses are the reference ones (for the checkout guard) |
| `lib.sh` | shared settings and helpers for the scripts |
| `snapshots/` | DB dumps, ignored by git through `.gitignore` here |
| `state/files/` | the uploads of the reference instance, mounted over `media/files` in the web container, ignored by git |

## Files that the install writes in the repo

`up.sh` writes these paths in the repo.
Git already ignores all of them through the repo `.gitignore`: `vendor/`, `node_modules/`, `plugins/GrapesJsBuilderBundle/node_modules/`, `plugins/GrapesJsBuilderBundle/Assets/library/js/dist/`, `config/local.php`, `var/cache/`, `var/logs/`, `var/tmp/`, `var/sass/`, `var/dart-sass/`, `media/images/*`, `media/libraries/ckeditor/`, `media/js/app.js`, `media/css/app.css`, `media/css/libraries.css`, `assets/build/`, `bundles/`, `app/bundles/CoreBundle/Assets/pictograms/`.
See `.gitignore` in this directory for paths that the repo `.gitignore` does not cover.

## Notes

- `site_url` is `http://localhost:18500`, so Mautic sets cookies without the `Secure` flag and the login works over plain HTTP.
- The installer warns that the site does not use HTTPS. `up.sh` passes `--force` to accept that warning.
- Mail goes to Mailpit through `smtp://mailpit:1025`. Messenger uses the default `sync://` transport, so mail is sent at once.
- The DB and the PHP process both use UTC.
- `up.sh` downloads the Dart Sass binary itself, with retries and a pinned SHA-256, into `var/dart-sass/`. The bundle's own download has no retry and failed on a GitHub idle timeout.
- The first `GET /s/dashboard` after install answers 302 to itself while Mautic creates the default widgets. The next request answers 200.
- Uploads go to `state/files/`, which `docker-compose.yml` mounts over `media/files`.
  `restore.sh` clears and fills only `state/files/` and the DB volume, so it never deletes the uploads of the checkout.
  `make run-ref` in `port/backend` points the Go backend at the same dir.
  On the first run, `lib.sh` copies the uploads of `media/files` into `state/files/`, because older versions of this env wrote them there.
  It copies into a temp dir first and writes `state/.files-copied` last, so an interrupted copy runs again.
  It keeps a file that is already in `state/files/`, unless that file is a truncated copy of the checkout file.
- The scripts run `docker compose -p mautic-ref`, so a `COMPOSE_PROJECT_NAME` in the shell does not send them to another project.
- The env shares `config/local.php` and the `.env*` files with the checkout.
  `up.sh` stops before it writes `config/local.php` when a `.env.local`, `.env.local.php` or `.env.*.local` file exists, for example from DDEV.
  `up.sh` and `restore.sh` (which clears the Mautic cache) also stop when `docker/check-config.php` finds a config of another setup: a `paths_local.php`, a legacy `app/config/local.php`, a `parameters_local.php`, a symlinked `config/` or `config/local.php`, or a setting in `REF_IDENTITY` (`lib.sh`: DB host, port, name, user and table prefix, and the upload, cache, log and tmp paths) with another value.
  The check resolves values the way Mautic does: the local config, `MAUTIC_CONFIG_PARAMETERS`, `getenv(NAME)` values and `MAUTIC_*` variables.
  It also checks the dirs the kernel uses: the kernel cache and log dirs and the Twig cache dir, after symlinks, and the table prefix with `MAUTIC_TABLE_PREFIX`.
  The kernel reads those from the local config before the env steps.
  The check reads the config without a kernel boot, so a broken cache or a wrong DB password does not stop it.
  `docker/set-config.php` also refuses to write through a symlink.
  `REF_FORCE_CONFIG=1` skips this check.
- Snapshots are deterministic. A dump taken right after `./restore.sh seed-v1` is byte-identical to `seed-v1.sql.gz`.

## Upstream bugs at the pinned commit

These are bugs in the Mautic code, not in this environment.
The scripts work around them and do not change the Mautic code.

- `mautic:campaigns:update` with no `--campaign-id` fails with `TypeError: ModeratedCommand::checkRunStatus(): Argument #3 ($moderationKey) must be of type string, null given`. The scripts pass `--campaign-id=0`, which still rebuilds all campaigns.
- `POST /api/contacts/new` and `/api/contacts/batch/new` with `"companies": [id]` fail with HTTP 500 (`ORMInvalidArgumentException: A new entity was found through the relationship CompanyLead#lead`). `seed.sh` sends the company name in `company` instead.
- `POST /api/points/new` drops `properties`, because the form adds that field only for a known point type. `seed.sh` creates the point, then sets `properties` with `PATCH /api/points/{id}/edit`.
