# syntax=docker/dockerfile:1.7
# Unpilot control plane: api, gateway, orchestrator and egress in one image
# (pick the binary with the command). Build from the repo root:
#   docker build -f services/Dockerfile -t unpilot/services .

FROM golang:1.26-alpine AS build
WORKDIR /src
ENV GOWORK=off CGO_ENABLED=0
COPY packages/protocol/go/ packages/protocol/go/
COPY services/go.mod services/go.sum services/
RUN cd services && go mod download
COPY services/ services/
ARG VERSION=dev
RUN cd services && go build -trimpath -ldflags "-s -w" -o /out/ \
      ./cmd/api ./cmd/gateway ./cmd/orchestrator ./cmd/egress

# The gateway and orchestrator drive sandboxes through the Docker CLI
# (docker run / docker exec, ADR-009), so the runtime image ships it.
FROM docker:27-cli
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S unpilot && adduser -S -G unpilot unpilot
COPY --from=build /out/ /usr/local/bin/
COPY infra/egress/ /etc/unpilot/egress/
ENV EGRESS_ALLOWLIST=/etc/unpilot/egress/allowlist.txt \
    EGRESS_AI_BLOCKLIST=/etc/unpilot/egress/ai-blocklist.txt
# api and egress run as "unpilot"; gateway and orchestrator run as root in
# compose because they need the Docker socket.
USER unpilot
ENTRYPOINT []
CMD ["api"]
