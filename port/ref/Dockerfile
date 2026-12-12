# Mautic PHP reference image.
# Every base image is pinned by tag and digest, so a rebuild gives the same toolchain.
FROM node:24.22.2-bookworm-slim@sha256:01d566e8d94d8c619591d78652babfccd3c6992a3dffa9ed5ab39e11cf6c70e9 AS node
FROM composer:2.11.1@sha256:8de2184c6de224f4689e8f80ed5f5edaf0030b6b8b7839a22a2bcb6722ac87d0 AS composer
FROM mlocati/php-extension-installer:2.13.2@sha256:4fd45396c16685266d32bf147a24ecd5e81029d3820295895bf4a90131190ac9 AS extinstaller

FROM php:8.4.28-apache-bookworm@sha256:4920870fe522bc33b79781364545992d5a2c7f2a80ae06ff3ac657c486f2b8fb

ARG UID=1000
ARG GID=1000

# Extensions: the ext-* keys of composer.json, app/composer.json and composer.lock,
# plus what the Mautic installer checks (intl, zip, imap, posix) and what the code calls
# (gd and exif for images, pcntl for signal handling, bcmath, sockets, opcache, apcu).
# The base image already has ctype, curl, dom, fileinfo, filter, hash, iconv, json, libxml,
# mbstring, openssl, pcre, pdo, posix, reflection, session, simplexml, sodium, tokenizer,
# xml, xmlreader, xmlwriter and zlib.
COPY --from=extinstaller /usr/bin/install-php-extensions /usr/local/bin/
RUN install-php-extensions \
        apcu \
        bcmath \
        exif \
        gd \
        imap \
        intl \
        mysqli \
        opcache \
        pcntl \
        pdo_mysql \
        sockets \
        zip \
    && apt-get update \
    && apt-get install -y --no-install-recommends git unzip mariadb-client curl ca-certificates \
    && rm -rf /var/lib/apt/lists/*

COPY --from=composer /usr/bin/composer /usr/local/bin/composer
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -s ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
    && ln -s ../lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx

# Run Apache and all CLI work as the host user, so files in the mounted repo stay owned by that user.
RUN groupadd --gid "${GID}" mautic \
    && useradd --uid "${UID}" --gid "${GID}" --create-home --shell /bin/bash mautic \
    && mkdir -p /home/mautic/.composer /home/mautic/.npm \
    && chown -R mautic:mautic /home/mautic

COPY docker/php.ini /usr/local/etc/php/conf.d/zz-mautic-ref.ini
COPY docker/apache.conf /etc/apache2/conf-available/mautic-ref.conf
# Apache listens on 18500 inside the container as well, so site_url (http://localhost:18500)
# resolves to the same server from the host and from inside the container.
RUN a2enmod rewrite headers expires deflate \
    && a2enconf mautic-ref \
    && sed -i 's/^Listen 80$/Listen 18500/' /etc/apache2/ports.conf \
    && sed -i 's/<VirtualHost \*:80>/<VirtualHost *:18500>/' /etc/apache2/sites-available/000-default.conf

ENV APACHE_RUN_USER=mautic \
    APACHE_RUN_GROUP=mautic \
    COMPOSER_HOME=/home/mautic/.composer \
    COMPOSER_MEMORY_LIMIT=-1 \
    npm_config_cache=/home/mautic/.npm \
    TZ=UTC

WORKDIR /var/www/html
EXPOSE 18500
