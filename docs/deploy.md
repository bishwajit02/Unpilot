# Deploying Unpilot for free

This guide puts Unpilot on the internet at no cost, for you and the people you invite. It uses:

| Piece | Free option | Why |
|---|---|---|
| Server | **Oracle Cloud Always Free**, Ampere A1 VM (4 ARM cores, 24 GB RAM, 200 GB disk) | Sandboxes are real Linux containers under gVisor, so they need a real VM. This is the only free tier large enough. |
| Domain | **DuckDNS** (`yourname.duckdns.org`) | One free hostname is enough: the app, the API (`/api`) and the terminal socket (`/gw`) share it. |
| TLS | **Let's Encrypt**, automatic through Caddy | Nothing to configure. |
| Sign-in | **GitHub OAuth app** (Google is optional) | Free, and there are no passwords to store. |

Total: €0. Oracle asks for a card to verify your identity but does not charge Always Free resources. Keep the account on the free tier and don't upgrade to pay-as-you-go unless you mean to.

> **No card?** Any Linux VM with 4 GB+ RAM that lets you install Docker works the same way: a spare PC at home with port forwarding, a university server, or a cheap VPS. Free tiers with 1 GB RAM (GCP e2-micro, AWS t2.micro) can't run the sandbox image.

## What you get

- Sign-in with GitHub (and optionally Google), restricted to the people on your invite list
- One sandbox per user at a time, 6 sandboxes per server by default. Sandboxes with no open tab are stopped after 15 minutes or when someone else needs the slot. Files persist.
- `pip`, `npm`, `apt` and `git clone` work through the egress proxy. AI APIs and every other site are refused.
- A nightly database backup in `backups/`

## 1. Create the server (Oracle Cloud)

1. Sign up at <https://www.oracle.com/cloud/free/>. Pick a **home region** close to your users; Always Free capacity is tied to it.
2. **Compute → Instances → Create instance**
   - Image: **Canonical Ubuntu 24.04**
   - Shape: **Ampere → VM.Standard.A1.Flex**, **4 OCPU, 24 GB**. Smaller works; lower `MAX_SANDBOXES` to match.
   - Networking: create a VCN with a public subnet, **assign a public IPv4 address**
   - Add your SSH public key
   - Boot volume: 100 GB (anything up to 200 GB total is free)

   If you see *"Out of capacity"*, retry later or in another availability domain. A1 capacity comes and goes.
3. **Open ports 80 and 443** in the cloud firewall: Instance → Subnet → Security List → **Add Ingress Rules**:
   - Source `0.0.0.0/0`, TCP, destination port `80`
   - Source `0.0.0.0/0`, TCP, destination port `443`

   (The OS firewall is handled by the install script.)
4. Optional: **Reserved public IP** (Networking → IP Management) keeps the address fixed if you ever recreate the VM.

## 2. Get a hostname (DuckDNS)

1. Sign in at <https://www.duckdns.org>, add a subdomain, e.g. `myunpilot`.
2. Set its **current ip** to your VM's public IP and press *update ip*.

Your site will be `https://myunpilot.duckdns.org`.

## 3. Create the GitHub OAuth app

<https://github.com/settings/developers> → **OAuth Apps → New OAuth App**

| Field | Value |
|---|---|
| Application name | Unpilot |
| Homepage URL | `https://myunpilot.duckdns.org` |
| Authorization callback URL | `https://myunpilot.duckdns.org/api/auth/github/callback` |

Create it, then **Generate a new client secret**. Keep the Client ID and the secret for step 4.

*Google (optional):* in <https://console.cloud.google.com> → APIs & Services → OAuth consent screen (External, add your test users), then Credentials → OAuth client ID → Web application, redirect URI `https://myunpilot.duckdns.org/api/auth/google/callback`.

## 4. Install

```bash
ssh ubuntu@<your-ip>
git clone <your-unpilot-repo-url> unpilot && cd unpilot
sudo bash infra/scripts/install.sh      # installs Docker + gVisor, creates .env, stops
nano .env                               # fill in the settings listed below
sudo bash infra/scripts/install.sh      # builds images (~15-20 min the first time) and starts
```

In `.env`, set at least:

```ini
DOMAIN=myunpilot.duckdns.org
ACME_EMAIL=you@example.com
GITHUB_CLIENT_ID=...
GITHUB_CLIENT_SECRET=...
UNPILOT_ALLOWED_USERS=github:your-username,github:a-friend,@your-university.edu
```

`UNPILOT_ALLOWED_USERS` is your invite list. If you leave it empty, **anyone** with a GitHub account can sign in and use your server's CPU. Entries can be `github:<username>`, an email address, or `@domain.com`.

Open `https://myunpilot.duckdns.org`. The first request takes a few seconds while Caddy gets the certificate.

## Everyday operations

| Task | Command (in the repo directory) |
|---|---|
| See status | `sudo docker compose -f infra/compose/prod.yml ps` |
| Follow logs | `sudo make prod-logs` |
| Invite someone | add them to `UNPILOT_ALLOWED_USERS` in `.env`, then `sudo make prod-up` |
| Upgrade | `git pull && sudo bash infra/scripts/install.sh` |
| Stop everything | `sudo make prod-down` (data is kept) |
| Restore the database | `gunzip -c backups/unpilot-<date>.sql.gz \| sudo docker compose -f infra/compose/prod.yml exec -T postgres psql -U unpilot unpilot` |

**Capacity.** Each sandbox may use up to `SANDBOX_MEM_MB` (2 GB) of RAM. Keep `MAX_SANDBOXES × SANDBOX_MEM_MB` under about 80% of the VM's memory. When the server is full, the stack first stops sandboxes that have no open tab. If none is idle, new sessions get a "server is at capacity" message.

**Backups.** The nightly dump covers accounts and workspace metadata. Workspace *files* live in Docker volumes named `unpilot-ws-*` on the VM's disk. To back them up off-site, copy `/var/lib/docker/volumes/unpilot-ws-*` somewhere else (for example with `rsync` or `restic`). Object-storage snapshots arrive in phase 8.

## Security model, briefly

- Sandboxes run under **gVisor** (`runsc`), so user code doesn't touch the host kernel directly. The install script refuses to continue if gVisor doesn't work.
- Sandboxes sit on an **internal Docker network** with no route out. The egress proxy is the only exit: it forwards to the hosts in `infra/egress/allowlist.txt`, always refuses `infra/egress/ai-blocklist.txt`, and refuses private and cloud-metadata addresses. Host firewall rules (`unpilot-firewall.service`) stop sandboxes from reaching each other or the host.
- The browser can only connect to your own origin (CSP), and dev login is off. The API refuses to start if `UNPILOT_DEV_LOGIN=true` on a public URL.
- The gateway and orchestrator containers mount the Docker socket, which is root-equivalent on the host. Keep the VM single-purpose.

## Known limits of the single-server setup

- **Disk quota per workspace isn't enforced.** One user can fill the disk. The invite list is the mitigation; watch `df -h`.
- **No port-forwarding previews yet** (`*.preview` domains arrive with v0.2). HTML preview inside the IDE works.
- Workspace files aren't in the nightly backup (see above).
- Everything runs on one VM. If it goes down, the site is down. Oracle may reclaim Always Free instances that sit idle for long stretches. A site with regular users is fine.
