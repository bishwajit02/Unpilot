# syntax=docker/dockerfile:1.7
# Unpilot base sandbox image (ARCHITECTURE.md §4.2).
# Build from the repo root:  docker build -f images/base/Dockerfile -t unpilot/sandbox:dev .

# ---- agent ----
FROM golang:1.23-bookworm AS agent
WORKDIR /src
COPY packages/protocol/go/ packages/protocol/go/
COPY agent/go.mod agent/go.sum agent/
RUN cd agent && go mod download
COPY agent/ agent/
ARG VERSION=dev
RUN cd agent && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
      -o /out/unpilot-agent ./cmd/unpilot-agent

# ---- runtimes pulled from official images ----
FROM node:22-bookworm-slim AS node
FROM ghcr.io/astral-sh/uv:0.5.11 AS uv

# ---- sandbox ----
# Debian 13 (trixie) ships Python 3.13, GCC 14 and Clang 19 as the defaults.
FROM debian:trixie-slim
ENV DEBIAN_FRONTEND=noninteractive LANG=C.UTF-8 LC_ALL=C.UTF-8

RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates tini sudo locales \
      bash zsh tmux vim nano less htop procps psmisc util-linux file \
      git openssh-client curl wget jq unzip zip xz-utils make \
      ripgrep fd-find tree \
      python3 python3-venv python3-pip python3-dev python3-docutils \
      gcc g++ gdb valgrind cmake ninja-build mold ccache pkg-config \
      clang clangd clang-format \
    && ln -s /usr/bin/fdfind /usr/local/bin/fd \
    && rm -rf /var/lib/apt/lists/*

# Node 22 LTS (+ corepack for pnpm/yarn) from the official image.
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -s ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
 && ln -s ../lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx \
 && ln -s ../lib/node_modules/corepack/dist/corepack.js /usr/local/bin/corepack \
 && corepack enable \
 && npm install -g --no-fund --no-audit tsx typescript prettier eslint \
      typescript-language-server vscode-langservers-extracted basedpyright \
 && npm cache clean --force

COPY --from=uv /uv /uvx /usr/local/bin/
RUN pip install --no-cache-dir --break-system-packages ruff black pytest

# Non-root user with passwordless sudo: root *inside* the sandbox only.
RUN useradd -m -u 1000 -s /bin/bash coder \
 && echo 'coder ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/coder && chmod 0440 /etc/sudoers.d/coder \
 && echo 'Defaults env_keep += "HTTP_PROXY HTTPS_PROXY NO_PROXY http_proxy https_proxy no_proxy"' > /etc/sudoers.d/proxy \
 && chmod 0440 /etc/sudoers.d/proxy \
 && mkdir -p /workspace /var/cache/unpilot/bin /var/cache/unpilot/ccache /run/unpilot \
 && chown -R coder:coder /workspace /var/cache/unpilot /run/unpilot

COPY images/base/rootfs/ /
COPY --from=agent /out/unpilot-agent /usr/local/bin/unpilot-agent

USER coder
WORKDIR /workspace
ENV UNPILOT_WORKSPACE=/workspace UNPILOT_CACHE_DIR=/var/cache/unpilot \
    CCACHE_DIR=/var/cache/unpilot/ccache PIP_DISABLE_PIP_VERSION_CHECK=1 \
    NPM_CONFIG_UPDATE_NOTIFIER=false
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/unpilot-agent"]
