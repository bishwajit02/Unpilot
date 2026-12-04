#!/usr/bin/env bash
# One-shot installer for a single Unpilot server (docs/deploy.md).
# Tested target: Ubuntu 22.04/24.04, x86_64 or arm64 (Oracle Cloud Always
# Free Ampere A1). Run from the repo root:
#
#   sudo infra/scripts/install.sh
#
# First run: installs Docker + gVisor, writes .env with fresh secrets, and
# stops so you can fill in DOMAIN, ACME_EMAIL and the GitHub OAuth app.
# Second run: builds the images and starts the stack. Re-run after a
# `git pull` to upgrade; it is idempotent.
set -euo pipefail

cd "$(dirname "$0")/../.."
ROOT=$(pwd)
[ "$(id -u)" -eq 0 ] || { echo "run with sudo"; exit 1; }
[ -f infra/compose/prod.yml ] || { echo "run from an Unpilot checkout"; exit 1; }

log() { printf '\n\033[1;32m==> %s\033[0m\n' "$*"; }

# ---- Docker (official repo: needs BuildKit + compose plugin) ----
if ! command -v docker >/dev/null || ! docker compose version >/dev/null 2>&1; then
	log "Installing Docker"
	apt-get update
	apt-get install -y ca-certificates curl gnupg
	install -m 0755 -d /etc/apt/keyrings
	curl -fsSL https://download.docker.com/linux/ubuntu/gpg | gpg --dearmor --yes -o /etc/apt/keyrings/docker.gpg
	. /etc/os-release
	echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.gpg] https://download.docker.com/linux/ubuntu ${VERSION_CODENAME} stable" \
		>/etc/apt/sources.list.d/docker.list
	apt-get update
	apt-get install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
	systemctl enable --now docker
fi

# ---- gVisor: the sandbox isolation boundary ----
if ! docker info --format '{{json .Runtimes}}' | grep -q runsc; then
	log "Installing gVisor (runsc)"
	curl -fsSL https://gvisor.dev/archive.key | gpg --dearmor --yes -o /usr/share/keyrings/gvisor-archive-keyring.gpg
	echo "deb [arch=$(dpkg --print-architecture) signed-by=/usr/share/keyrings/gvisor-archive-keyring.gpg] https://storage.googleapis.com/gvisor/releases release main" \
		>/etc/apt/sources.list.d/gvisor.list
	apt-get update
	apt-get install -y runsc
	runsc install
	systemctl restart docker
fi
docker run --rm --runtime=runsc hello-world >/dev/null && echo "gVisor works"

# ---- .env ----
if [ ! -f .env ]; then
	log "Creating .env"
	cp infra/env.prod.example .env
	sed -i "s|^UNPILOT_SECRET=.*|UNPILOT_SECRET=$(openssl rand -hex 32)|" .env
	sed -i "s|^POSTGRES_PASSWORD=.*|POSTGRES_PASSWORD=$(openssl rand -hex 24)|" .env
	chmod 600 .env
	cat <<EOF

.env created with fresh secrets. Now edit it:

  nano $ROOT/.env

  - DOMAIN, ACME_EMAIL
  - GITHUB_CLIENT_ID / GITHUB_CLIENT_SECRET (see the comments in the file)
  - UNPILOT_ALLOWED_USERS (who may sign in)

then run this script again.
EOF
	exit 0
fi
set -a; . ./.env; set +a
for v in DOMAIN ACME_EMAIL UNPILOT_SECRET POSTGRES_PASSWORD; do
	[ -n "${!v:-}" ] || { echo ".env: $v is empty"; exit 1; }
done
if [ "$DOMAIN" = "yourname.duckdns.org" ]; then echo ".env: set DOMAIN"; exit 1; fi
if [ -z "${GITHUB_CLIENT_ID:-}${GOOGLE_CLIENT_ID:-}" ]; then
	echo ".env: configure GitHub (or Google) sign-in, or nobody can log in"; exit 1
fi

# ---- host firewall ----
log "Opening ports 80 and 443"
# Oracle's Ubuntu images ship iptables rules that reject everything but SSH.
for p in 80 443; do
	iptables -C INPUT -p tcp --dport $p -j ACCEPT 2>/dev/null || iptables -I INPUT -p tcp --dport $p -j ACCEPT
done
iptables -C INPUT -p udp --dport 443 -j ACCEPT 2>/dev/null || iptables -I INPUT -p udp --dport 443 -j ACCEPT
if command -v netfilter-persistent >/dev/null; then netfilter-persistent save; fi

log "Installing sandbox firewall service"
install -m 0755 infra/scripts/sandbox-firewall.sh /usr/local/sbin/unpilot-sandbox-firewall
cat >/etc/systemd/system/unpilot-firewall.service <<'EOF'
[Unit]
Description=Unpilot sandbox network firewall
After=docker.service netfilter-persistent.service
Requires=docker.service

[Service]
Type=oneshot
ExecStart=/usr/local/sbin/unpilot-sandbox-firewall
RemainAfterExit=yes

[Install]
WantedBy=multi-user.target
EOF
systemctl daemon-reload
systemctl enable unpilot-firewall.service

# ---- build + start ----
log "Building the sandbox image (first build takes 10-20 minutes)"
docker build -f images/base/Dockerfile -t "${SANDBOX_IMAGE:-unpilot/sandbox:latest}" .

log "Building and starting the stack"
mkdir -p backups
docker compose --env-file .env -f infra/compose/prod.yml up -d --build --remove-orphans
systemctl restart unpilot-firewall.service

log "Waiting for the API"
for _ in $(seq 60); do
	if docker compose --env-file .env -f infra/compose/prod.yml exec -T caddy wget -qO- http://api:8080/healthz >/dev/null 2>&1; then
		break
	fi
	sleep 2
done
docker compose --env-file .env -f infra/compose/prod.yml ps

cat <<EOF

Unpilot is starting at https://$DOMAIN
(Caddy fetches the TLS certificate on the first request; give it a minute.)

OAuth callback URLs to register:
  GitHub: https://$DOMAIN/api/auth/github/callback
  Google: https://$DOMAIN/api/auth/google/callback

Logs:     docker compose -f infra/compose/prod.yml logs -f
Upgrade:  git pull && sudo infra/scripts/install.sh
Backups:  $ROOT/backups (nightly pg_dump)
EOF
