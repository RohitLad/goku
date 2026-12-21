```
   ██████╗  ██████╗ ██╗  ██╗██╗   ██╗
  ██╔════╝ ██╔═══██╗██║ ██╔╝██║   ██║
  ██║  ███╗██║   ██║█████╔╝ ██║   ██║
  ██║   ██║██║   ██║██╔═██╗ ██║   ██║
  ╚██████╔╝╚██████╔╝██║  ██╗╚██████╔╝
   ╚═════╝  ╚═════╝ ╚═╝  ╚═╝ ╚═════╝
```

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
- **Inertia SSR included** — enable the `ssr` service and Goku builds `build:ssr`, ships `bootstrap/ssr/` + `node_modules/`, runs the Node renderer as `app_user`, and isolates each app's SSR port.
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

`install.sh` downloads the Goku source, installs Go for the server architecture if needed, builds `goku` on the server, installs `/usr/local/bin/goku`, and runs `goku install`.

`goku install` then:

- apt-installs git, curl, openssh-client, Caddy, cron, tar, xz, unzip, sqlite3, and CA certificates
- downloads and installs Go and Node if missing, and tries to install bun (optional)
- creates `/srv/goku` and a default `/srv/goku/goku.toml` with a random admin password (printed once)
- installs `/usr/local/bin/goku`, `goku.service` (web UI/API), `goku-app@.service` (app processes), `/etc/cron.d/goku` (scheduler), and the Caddy import line
- adds GitHub's published SSH host keys to `/root/.ssh/known_hosts`
- starts cron, Caddy, and Goku

Nothing else needs to be installed on the VPS manually.

The web UI listens on `127.0.0.1:9090` by default. Access it over an SSH tunnel:

```shell
ssh -L 9090:127.0.0.1:9090 root@your-server
# then open http://127.0.0.1:9090
```

Or set `domain` in `goku.toml` (e.g. `admin.example.com`) and run `goku install` to expose it through Caddy.

On Linux, CLI commands that manage the server (`install`, `update`, `add`, `list`, `deploy`, `restart`, `logs`, `remove`, `env`, `exec`, `password`, `ssh-key`, `serve`, and `<app>` shortcuts) automatically re-run themselves through `sudo` when invoked as a non-root user, so you don't need to prefix every command with `sudo` (you may still be prompted for your sudo password). Internal entrypoints `goku run` and `goku schedule` never elevate.

## Private repositories (SSH keys)

Goku clones and builds as `root`. Run:

```shell
goku ssh-key
```

It shows your root key (or generates `/root/.ssh/id_ed25519`) and prints the public key. Add that key to GitHub — either as an account SSH key or as the repository's **Deploy key**.

You can also set a per-app key path:

```shell
goku add my-app --repo git@github.com:you/my-app.git --ssh-key /root/.ssh/my-app-key
```

or `ssh_key = "/root/.ssh/my-app-key"` in `goku.toml` / the UI. Goku seeds GitHub host keys during install/deploy and falls back to `StrictHostKeyChecking=accept-new`.

## Adding an app

Use the web UI at `http://your-server:9090` and click **Add app**, or use the CLI:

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
- `--ssh-key <path>` — private key for SSH clones (optional)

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

1. Clones or fetches the configured branch into `apps/<app>`
2. Builds the frontend if `package.json` exists — detects `bun.lock`, `pnpm-lock.yaml`, `yarn.lock`, or `package-lock.json` and runs `build` (`build:ssr` when `ssr` is enabled; fails if `bootstrap/ssr/app.js` is missing)
3. Builds the static Go binary (`CGO_ENABLED=0 go build -trimpath -ldflags="-s -w"`) using a shared Go cache
4. Copies `public/` into a new release directory, plus `bootstrap/ssr/` and `node_modules/` when `ssr` is enabled
5. Generates `shared/<app>/.env` from `goku.toml` and links `.env` + `storage/`
6. Runs `./app migrate --force` as `app_user`
7. Switches `current/<app>`, enables/restarts the selected systemd services (including `ssr`), updates Caddy, and keeps the 5 newest releases

For `ssr`, Goku runs `node bootstrap/ssr/app.js` in `current/<app>` as `app_user`. A small preload shim binds the renderer to `127.0.0.1` and the app's `ssr_port` (Laravel Go's default Vite setup otherwise hardcodes `0.0.0.0:13714`), so multiple apps can run SSR on one VPS. The renderer reads its port from `shared/<app>/.env`, so it never needs access to root-only `goku.toml`.

Builds are serialized so two deploys don't fight over RAM on a small VPS. The old release keeps serving until the new build and migrations succeed.

## Running app commands

Run any command from your app binary as `app_user` in the current release (with `shared/<app>/.env` and `storage/` linked).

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
- Content type: `application/json`
- Secret: the same webhook secret
- Event: push

Pushes to the configured branch trigger `goku deploy <app>` in the background. The signature is verified with HMAC-SHA256.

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

App processes run as `app_user` (default `www-data`) with their own release, storage, SQLite database, port, environment file, and systemd instances. The `goku` service itself runs as root because it manages systemd, Caddy, and `/srv/goku`; its API binds to `127.0.0.1` by default and requires the admin password when exposed through Caddy.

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
goku <app> <command> [args...]        # run a console command as app_user
goku exec <app> -- <command...>
goku remove <app>                     # keeps shared/<app>/storage and SQLite data
goku password [new-password]
goku ssh-key [path]
goku schedule                         # cron entrypoint for scheduler apps
goku version
goku update [ref]
```

## Configuration reference

```toml
root = "/srv/goku"
listen = "127.0.0.1:9090"
domain = "admin.example.com"       # optional: expose the UI via Caddy
admin_password = "..."             # 0600 file; empty disables login
app_user = "www-data"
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
ssh_key = ""                       # optional: private key path for SSH clones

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
