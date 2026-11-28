# syntax=docker/dockerfile:1
# Panda Chat Pro v3 — React/Vite SPA embedded into a single Go binary (SQLite).
#
#   docker build -t panda-chat .
#   docker run -p 3000:3000 -v panda-data:/data -e APP_SECRET=$(openssl rand -hex 32) panda-chat
#
# On Railway: attach a Volume mounted at /data (DATA_DIR) — the database,
# avatars and uploaded files live there and survive redeploys.

# ---- 1. web: build the SPA into server/public ----------------------------------
FROM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
# vite.config.ts writes to ../server/public (= /src/server/public)
RUN npm run build

# ---- 2. server: compile Go (cgo for go-sqlite3) with the SPA embedded -----------
FROM golang:1.24-bookworm AS server
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
COPY --from=web /src/server/public ./public
RUN CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /out/pandachat . \
 && mkdir -p /out/data

# ---- 3. runtime ------------------------------------------------------------------
FROM debian:bookworm-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates tzdata \
 && rm -rf /var/lib/apt/lists/*
COPY --from=server /out/pandachat /usr/local/bin/pandachat
COPY --from=server /out/data /data
# GOMEMLIMIT is a *soft* cap: the Go GC works harder as RSS approaches it,
# keeping the container small on Railway (billed per GB-minute). Measured:
# ~11 MB idle, ~55 MB with 1000 open WebSockets, ~95 MB under chat load.
ENV DATA_DIR=/data \
    PORT=3000 \
    APP_ENV=production \
    GOMEMLIMIT=200MiB
EXPOSE 3000
# Runs as root on purpose: Railway volumes are mounted root-owned.
CMD ["pandachat"]
