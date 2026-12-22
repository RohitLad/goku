<p align="center">
  <img src="assets/goku-logo.svg" alt="Goku gopher logo" width="220">
</p>

# Goku

**PaaS energy. No Docker tax.**

Goku is the tiniest PaaS you've ever seen for **Laravel for Go** apps. One small Go binary manages your VPS: it clones repositories, builds static Go binaries and Inertia frontends, runs them as systemd services, puts Caddy in front for HTTPS, and fires Laravel's scheduler from cron.

No Dockerfiles. No Compose files. No Kubernetes. No Postgres or Redis you didn't ask for. No separate OS for every little service. Just apps, releases, SQLite files, and one `goku.toml`.

```
 git push / CLI / Web UI
          │
          ▼
   ┌──────────────┐
   │     Goku     │   one binary, root service, tiny API/UI
   └──────┬───────┘
          │ clone ─ build ─ migrate ─ switch
          ▼
  /srv/goku/releases/<app>/<version>/
     app        public/        bootstrap/ssr/
          │ current symlink
          ▼
   systemd units ──── Caddy (TLS) ──── internet
   web · queue · ssr      │
                          └── cron: scheduler
          │
          ▼
   shared/<app>/storage/  (SQLite, uploads, logs)
```

## Why Goku?

You already know your Laravel for Go stack. You don't want to babysit a container runtime on a $5 VPS.

| | **Goku** | Typical container stack |
|---|---|---|
| Process model | systemd units per app role | container per service |
| Deploy artifact | static Go binary + `public/` (+ optional SSR bundle) | image built, pushed, pulled |
| Config | one `/srv/goku/goku.toml` | compose/k8s/helm/Dockerfiles |
| Database | app's SQLite in shared storage (or external if you want) | Postgres container by default |
| Frontend | npm/pnpm/yarn/bun build; optional Inertia SSR process | extra Node container |
| Several apps on one cheap VPS | each app is a binary + a few units | every app pays container/OS overhead |
| Control | CLI + tiny web UI | orchestrator du jour |

Goku is deliberately boring in the best way:

- **Static Go binaries** built on the server with `CGO_ENABLED=0`.
- **Releases, not containers** — build in a new release directory, migrate, then switch the `current` symlink. The old release keeps serving until the new one succeeds; 5 releases are kept.
- **SQLite-friendly** — each app gets `shared/<app>/storage/`, with `DATABASE_URL=sqlite:storage/database.sqlite`, database queue/cache/session defaults, and its own `.env`.
- **Inertia SSR included** — enable the `ssr` service and Goku builds `build:ssr`, ships `bootstrap/ssr/` + `node_modules/`, runs the Node renderer as `goku-app`, and isolates each app's SSR port.
- **Unprivileged builds** — frontend and Go builds run as `goku-app` in a disposable workspace, not as root; final releases are root-owned and read-only for the runtime user.
- **Shared build caches** — Go, npm, and bun caches are shared across apps under `/srv/goku/cache`.
- **One service template** — `goku-app@.service` runs every app role; Caddy config is one small fragment per app.
- **Safe on existing servers** — `goku install` is idempotent and additive; it won't wipe your config, Caddy sites, or firewall.

## How it works

```
/srv/goku/
  goku.toml                    # the only config: server + apps + env
  apps/<app>/                  # git checkout of each app
  releases/<app>/<version>/    # built release (app binary + public/ + SSR when enabled)
  current/<app> -> releases/... # live release symlink
  shared/<app>/
    .env                       # generated from goku.toml
    storage/                   # SQLite database, uploads, logs
  cache/                       # shared Go, npm, and bun caches
  schedule.log                 # output from goku schedule
```

Each app can run any subset of these services:

- `web` — `./app` on `127.0.0.1:<port>`, reverse-proxied by Caddy to its domain
- `queue` — `./app queue:work` as a systemd service
- `scheduler` — `./app schedule:run` every minute from one shared cron entry
- `ssr` — optional `node bootstrap/ssr/app.js` Inertia SSR renderer on `127.0.0.1:<ssr_port>` (default port 13714; opt-in)

## Quick start on a fresh VPS

Log into a fresh Debian/Ubuntu VPS and run:

```shell
curl -fsSL https://raw.githubusercontent.com/RohitLad/goku/main/install.sh | sudo bash
```

If the server has neither curl nor anything else yet:

```shell
apt-get update && apt-get install -y curl ca-certificates
curl -fsSL https://raw.githubusercontent.com/RohitLad/goku/main/install.sh | sudo bash
```

`install.sh` downloads the Goku source, installs Go for the server architecture if needed, builds `goku` on the server, installs `/usr/local/bin/goku`, and runs `goku install`. To install a specific branch or tag, pass `GOKU_REF`:

```shell
curl -fsSL https://raw.githubusercontent.com/RohitLad/goku/main/install.sh \
  | sudo env GOKU_REF=v0.2.0 bash
```

`goku install` then:

- apt-installs git, curl, openssh-client, Caddy, cron, tar, xz, unzip, sqlite3, and CA certificates
- downloads and installs Go and Node if missing, and tries to install bun (optional)
- creates `/srv/goku` and `/srv/goku/goku.toml`; on first install it prompts for an optional admin UI domain and admin password. Leave the domain blank to keep the UI loopback-only; leave the password blank to generate one (printed once). Non-interactive installs skip the prompts and use those defaults
- creates the unprivileged `goku-app` runtime user
- installs `/usr/local/bin/goku`, `goku.service` (web UI/API), `goku-app@.service` (app processes), `/etc/cron.d/goku` (scheduler), and the Caddy import line
- prepares Goku's own SSH identity in `/srv/goku/ssh` and adds GitHub's published host keys there
- starts cron, Caddy, and Goku

Nothing else needs to be installed on the VPS manually.

The web UI listens on `127.0.0.1:9090` by default. If you left the admin domain blank during first install, access it over an SSH tunnel:

```shell
ssh -L 9090:127.0.0.1:9090 root@your-server
# then open http://127.0.0.1:9090
```

To expose it through Caddy on a domain (e.g. `admin.example.com`), point the domain's DNS at the VPS and run:

```shell
goku domain admin.example.com    # sets top-level domain and reloads Caddy
goku domain                      # show the current admin domain
goku domain --clear              # go back to loopback-only
```

You can also set `domain` in `goku.toml` and run `goku install`. An `admin_password` is required whenever `domain` is set or `listen` is non-loopback — Goku refuses to validate/expose an unauthenticated admin UI. Change or generate it with `goku password [new-password]`.

On Linux, CLI commands that manage the server (`install`, `update`, `add`, `list`, `deploy`, `restart`, `logs`, `remove`, `env`, `exec`, `password`, `ssh-key`, `serve`, and `<app>` shortcuts) automatically re-run themselves through `sudo` when invoked as a non-root user, so you don't need to prefix every command with `sudo` (you may still be prompted for your sudo password). Internal entrypoints `goku run` and `goku schedule` never elevate.

## Private repositories (SSH key)

Goku owns exactly one SSH identity, kept root-only under `/srv/goku/ssh/`:

- `/srv/goku/ssh/id_ed25519` — private key
- `/srv/goku/ssh/known_hosts` — Goku's host keys (seeded with GitHub's)

Run:

```shell
goku ssh-key
```

It shows Goku's key (or generates it during install) and prints the public key. Add that key to GitHub — either as an account SSH key or as the repository's **Deploy key**. No root `~/.ssh`, SSH agent forwarding, or per-app keys are needed.

Goku clones/fetches as root using that key explicitly, then copies the checkout to an unprivileged build workspace owned by `goku-app`. Git falls back to `StrictHostKeyChecking=accept-new` while still pinning `known_hosts` to `/srv/goku/ssh/known_hosts`.

## Adding an app

Use the web UI (via your admin domain or an SSH tunnel; see Quick start) and click **Add app**, or use the CLI:

```shell
goku add my-app \
  --repo git@github.com:you/my-app.git \
  --branch main \
  --domain app.example.com \
  --services web,queue,scheduler,ssr \
  --env-file .env
```

Useful flags:

- `--port 8101` — otherwise the next free port from 8100 is assigned
- `--ssr-port 13715` — otherwise the next free SSR port from 13714 is assigned
- `--services web,queue,scheduler,ssr` — omit `ssr` if the app doesn't use Inertia SSR
- `--env-file <path>` — import a dotenv file (repeatable; `-` reads stdin)
- `--env KEY=VALUE` — overrides values from `--env-file`
- `--webhook-secret ...` — enables GitHub push auto-deploy

`--env-file` is a path **on the server**. You can pipe your laptop's `.env` over SSH without leaving a copy:

```shell
ssh root@your-server 'goku add my-app --repo ... --domain app.example.com --services web,queue,scheduler,ssr --env-file -' < .env
```

Later, update env from the CLI or the web UI (the add/edit form has a `.env` file picker):

```shell
goku env import my-app .env
goku env set my-app KEY=VALUE OTHER=VALUE
goku env show my-app
```

`goku add` fills production defaults into `goku.toml`: `APP_ENV=production`, `APP_DEBUG=false`, `INERTIA_SSR=false` unless `ssr` is selected, SQLite `DATABASE_URL`, database queue/cache/session, `SERVER_HOST=127.0.0.1`, `SERVER_PORT`, `APP_URL`, and a generated `APP_KEY` if missing. When `ssr` is selected, deploy forces `INERTIA_SSR=true` and `INERTIA_SSR_URL=http://127.0.0.1:<ssr_port>`. Edit everything in `goku.toml` or the UI; it is the single source of truth.

## Deploying

```shell
goku deploy my-app
```

A deploy:

1. Clones or fetches the configured branch into root-owned `apps/<app>`
2. Copies the checkout into a disposable build workspace under `cache/build/` owned by `goku-app`
3. Builds the frontend as `goku-app` if `package.json` exists — detects `bun.lock`, `pnpm-lock.yaml`, `yarn.lock`, or `package-lock.json` and runs `build` (`build:ssr` when `ssr` is enabled; fails if `bootstrap/ssr/app.js` is missing)
4. Builds the static Go binary as `goku-app` (`CGO_ENABLED=0 go build -trimpath -ldflags="-s -w"`) using shared caches under `cache/`
5. Copies the app binary and `public/` into a new release directory, plus `bootstrap/ssr/` and `node_modules/` when `ssr` is enabled
6. Generates `shared/<app>/.env` from `goku.toml` and links `.env` + `storage/`
7. Seals the release as root-owned, read/execute-only for `goku-app`
8. Runs `./app migrate --force` as `goku-app`
9. Switches `current/<app>`, enables/restarts the selected systemd services (including `ssr`), updates Caddy, and keeps the 5 newest releases

For `ssr`, Goku runs `node bootstrap/ssr/app.js` in `current/<app>` as `goku-app`. A small preload shim binds the renderer to `127.0.0.1` and the app's `ssr_port` (Laravel Go's default Vite setup otherwise hardcodes `0.0.0.0:13714`), so multiple apps can run SSR on one VPS. The renderer reads its port from `shared/<app>/.env`, so it never needs access to root-only `goku.toml`.

Builds are serialized so two deploys don't fight over RAM on a small VPS. The old release keeps serving until the new build and migrations succeed.

## Running app commands

Run any command from your app binary as `goku-app` in the current release (with `shared/<app>/.env` and `storage/` linked).

Short form:

```shell
goku my-app some:command --option=value
goku my-app migrate --force
goku my-app command arg1 arg2
```

Explicit form (useful when the app name matches a Goku command such as `list` or `logs`, or in scripts):

```shell
goku exec my-app -- some:command --option=value
goku exec my-app -- migrate --force
goku exec list -- queue:work --once
```

Arguments after the app name (or after `--`) go straight to `./app`. Stdin is not forwarded, so interactive prompts won't work; pass flags and arguments instead.

## Logs

```shell
goku logs my-app                 # web logs (default)
goku logs my-app queue 300
goku logs my-app ssr
goku logs my-app scheduler
```

In the web UI, **Logs** shows service logs with tabs and a **Clear** button. Clearing `web`/`queue`/`ssr` logs records a timestamp so older journal entries are hidden while new logs still appear; clearing `scheduler` removes only that app's lines from the shared `schedule.log`.

## GitHub auto-deploy

In the app's edit form, set a webhook secret. Add a GitHub webhook to the repository:

- Payload URL: `https://<app-domain>/hooks/github/<app>`
- Content type: `application/json` (**required**; `application/x-www-form-urlencoded` is not supported)
- Secret: the same webhook secret
- Event: push (SSL verification enabled)

Caddy proxies `/hooks/github/*` on the app domain to Goku — your app does not need that route. GitHub's `ping` should return `200 {"ok":true}`; pushes to the configured branch trigger `goku deploy <app>` in the background, while other branches/events return `200 {"ignored":true}`. The signature is verified with HMAC-SHA256.

## Updating Goku

```shell
goku version
goku update            # rebuild and update from main
goku update <tag>      # or a release tag
```

`goku update` downloads the source on the server, rebuilds the binary, replaces `/usr/local/bin/goku` (keeping `.prev`), and runs the idempotent `goku install` to sync systemd units and restart Goku. Re-running `install.sh` also works for a fresh install.

## Security and existing servers

`goku install` is safe to re-run and does not reset an existing server:

- packages, Go, Node, bun, and the app user are only installed/created when missing
- an existing `goku.toml` is never overwritten (the admin password is only generated on first install)
- the Caddy import line is only appended once; existing Caddy sites are untouched
- firewall changes are additive: if UFW or firewalld is already active, Goku only ensures ports 80/443 are allowed; if no local firewall is active, it installs UFW, allows the detected SSH port(s) plus 80/443, and enables it
- set `manage_firewall = false` in `goku.toml` to leave firewall management to the provider

Goku deliberately does **not** create SSH users, edit `sshd_config`, or disable root/password login — those can lock you out and are likely already handled by your VPS provider or existing setup.

Goku uses exactly two OS identities:

- `root` — the control plane (`goku.service`, CLI, systemd, Caddy, firewall, git clone/fetch with the root-only SSH key)
- `goku-app` — one unprivileged, non-login system user that runs every app role and every build

App processes run as `goku-app` with their own release, storage, SQLite database, port, environment file, and systemd instances. Releases are root-owned and read-only for `goku-app`; only `shared/<app>/` (`.env`, `storage/`) is writable. `goku-app` cannot read `goku.toml` or `/srv/goku/ssh/`.

Tradeoff: because all apps share `goku-app`, apps on the same VPS can read each other's `.env` and `storage/`/SQLite data. That's intentional for a single-admin, single-tenant VPS; per-app users or containers would be the next step only for untrusted multi-tenant apps.

The `goku` API binds to `127.0.0.1` by default. When exposed via Caddy or a non-loopback `listen`, `admin_password` is mandatory, login is rate-limited (5 failures / 15 minutes / IP), the session cookie is `HttpOnly`, `Secure` on HTTPS, `SameSite=Lax`, and expires after 7 days.

Systemd app units are hardened with `NoNewPrivileges`, `PrivateTmp`, `ProtectSystem=full`, `ProtectHome`, `ProtectKernelTunables`, `ProtectKernelModules`, `ProtectControlGroups`, and `RestrictSUIDSGID`.

## CLI reference

```shell
goku install                          # prepare this VPS
goku serve                            # run the web UI and API
goku add <name> --repo <url> [flags]  # add an app
goku list                             # list apps
goku deploy <name>                    # pull, build, migrate, activate
goku restart <name>                   # restart web, queue, and SSR services
goku logs <name> [web|queue|scheduler|ssr] [lines]
goku env import <app> <file|->
goku env set <app> KEY=VALUE...
goku env show <app>
goku <app> <command> [args...]        # run a console command as goku-app
goku exec <app> -- <command...>
goku remove <app>                     # keeps shared/<app>/storage and SQLite data
goku password [new-password]          # set/generate admin password
goku domain [domain|--clear]          # show/set/clear admin UI domain
goku ssh-key
goku schedule                         # cron entrypoint for scheduler apps
goku version
goku update [ref]
```

## Configuration reference

```toml
root = "/srv/goku"
listen = "127.0.0.1:9090"
domain = "admin.example.com"       # optional: expose the UI via Caddy (goku domain <domain>)
admin_password = "..."             # required when domain is set or listen is non-loopback (auto-generated if blank at first install)
go_version = "1.27.4"              # used by goku install if Go is missing
node_major = "24"                  # used by goku install if Node is missing
manage_firewall = true             # false leaves firewall setup to the provider

[apps.my-app]
repo = "git@github.com:you/my-app.git"
branch = "main"
domain = "app.example.com"
port = 8100
ssr_port = 13714                   # only when "ssr" is in services
services = ["web", "queue", "scheduler"] # add "ssr" for Inertia SSR
webhook_secret = ""

[apps.my-app.env]
APP_ENV = "production"
APP_DEBUG = "false"
APP_KEY = "base64:..."
DATABASE_URL = "sqlite:storage/database.sqlite"
SOME_TOKEN = "..."
```

## Local development

```shell
go test ./...
go run . -c /tmp/goku.toml add demo --repo /path/to/repo --domain demo.example.com
GOKU_CONFIG=/tmp/goku.toml go run . serve
```

`goku install`, systemd, and Caddy operations require Linux and root. Building and the web UI work on macOS for development, though deploys there will differ in paths and service activation.
