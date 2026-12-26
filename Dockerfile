# The server is one static binary, as its SQLite is pure Go. It runs on Alpine for its CA certificates. The keyset
# tools are built beside it, so a server needs no Go to make keys, and try_migrate_or_delete, which the staging
# server opens its databases with before it starts. Fly.io builds and runs the staging and flyio targets below, and
# checks the server's health as their fly.toml says, so the image has no HEALTHCHECK of its own.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
# The modules of the repository (modules/), which go.mod replaces by their folders: go mod download reads their go.mod
COPY modules/statemachine/go.mod modules/statemachine/go.sum modules/statemachine/
COPY modules/workflow/go.mod modules/workflow/go.sum modules/workflow/
COPY modules/flow/go.mod modules/flow/go.sum modules/flow/
COPY modules/socketio/go.mod modules/socketio/go.sum modules/socketio/
COPY modules/sugarql/go.mod modules/sugarql/go.sum modules/sugarql/
COPY modules/levels/go.mod modules/levels/go.sum modules/levels/
RUN go mod download
COPY . .
# The release the image is built from, such as its tag or commit, which the server's /ready answers
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X nighttroop.t1d.nz/utils/consts.Version=${VERSION}" -o /out/nighttroop main.go && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/create_keysets cmd/keysets/create_keysets.go && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/try_migrate_or_delete ./cmd/try_migrate_or_delete

# DB-IP's free IP to City Lite (CC BY 4.0), this month's or last month's, for the city each sign in is from. If it
# cannot be downloaded the image is still built, and the server knows only countries, from its built in database.
FROM alpine:3.24 AS geoip
ARG DBIP_URL=https://download.db-ip.com/free
RUN mkdir /out && cd /out && \
    for month in $(date -u +%Y-%m) $(date -u -d "@$(( $(date -u +%s) - $(date -u +%-d) * 86400 ))" +%Y-%m); do \
      wget -q -O city.mmdb.gz "$DBIP_URL/dbip-city-lite-$month.mmdb.gz" && gunzip city.mmdb.gz && \
        mv city.mmdb dbip-city-lite.mmdb && echo "DB-IP IP to City Lite $month" && break; \
      rm -f city.mmdb.gz city.mmdb; \
    done; true

FROM alpine:3.24 AS server
RUN adduser -D -H -u 10001 nighttroop && \
    mkdir /app /data && chown nighttroop:nighttroop /data
COPY --from=build /out/ /usr/local/bin/
COPY --from=geoip /out/ /usr/local/share/nighttroop/
# The databases and their local backups live in /data; /app is empty, so no stray .env is read
ENV MODE=production DATA_DIR=/data HOST_PORT=3000 GEOIP_DB_PATH=/usr/local/share/nighttroop/dbip-city-lite.mmdb
WORKDIR /app
USER nighttroop
EXPOSE 3000
VOLUME /data
ENTRYPOINT ["nighttroop"]

# The staging server on Fly.io (docs/deploy/staging_flyio), built with --build-target staging. It starts as root to take over its
# volume and delete its databases when one can no longer be migrated, then runs the server as nighttroop.
FROM server AS staging
USER root
RUN apk add --no-cache su-exec
COPY cmd/try_migrate_or_delete/staging_start.sh /usr/local/bin/staging_start
ENTRYPOINT ["staging_start"]

# The production server on Fly.io (docs/deploy/prod_flyio), built with --build-target flyio. Fly mounts the volume owned
# by root, so it starts as root only to give the volume to the server's user, then runs the server as that user. It
# never deletes a database: it has no try_migrate_or_delete, and a database that cannot be migrated is kept as it is.
FROM server AS flyio
USER root
RUN apk add --no-cache su-exec && rm /usr/local/bin/try_migrate_or_delete
ENTRYPOINT ["/bin/sh", "-c", "chown nighttroop:nighttroop \"${DATA_DIR:-/data}\" && exec su-exec nighttroop nighttroop \"$@\"", "nighttroop"]

# The server, the image built with no target, so that a build that names none is never staging's
FROM server
