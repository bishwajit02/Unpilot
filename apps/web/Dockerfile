# syntax=docker/dockerfile:1.7
# Unpilot edge: the built web app served by Caddy, which also terminates
# TLS and proxies /api and /gw. Build from the repo root:
#   docker build -f apps/web/Dockerfile -t unpilot/web .

FROM node:22-bookworm-slim AS build
WORKDIR /src
ENV COREPACK_ENABLE_DOWNLOAD_PROMPT=0
RUN corepack enable
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
COPY apps/web/package.json apps/web/
COPY packages/protocol/ts/package.json packages/protocol/ts/
RUN pnpm install --frozen-lockfile
COPY apps/web/ apps/web/
COPY packages/protocol/ts/ packages/protocol/ts/
RUN pnpm --filter @unpilot/web build

FROM caddy:2-alpine
COPY --from=build /src/apps/web/dist/ /srv/web/
COPY infra/caddy/Caddyfile /etc/caddy/Caddyfile
