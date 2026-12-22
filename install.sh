#!/usr/bin/env bash
# One-command Goku installer for a fresh Debian/Ubuntu VPS.
#
#   curl -fsSL https://raw.githubusercontent.com/RohitLad/goku/main/install.sh | sudo bash
#
# To install a specific branch or tag:
#
#   curl -fsSL https://raw.githubusercontent.com/RohitLad/goku/main/install.sh \
#     | sudo env GOKU_REF=v0.2.0 bash
#
# Installs build prerequisites, downloads and builds Goku on the server for its
# own CPU architecture, then runs `goku install` (which installs Caddy, Go, Node,
# systemd units, and cron).
set -euo pipefail

if [ "$(id -u)" -ne 0 ]; then
    echo "install: run as root (curl ... | sudo bash)" >&2
    exit 1
fi

if [ "$(uname -s)" != "Linux" ]; then
    echo "install: Goku only supports Linux servers" >&2
    exit 1
fi

case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) echo "install: unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

if ! command -v curl >/dev/null 2>&1 || ! command -v tar >/dev/null 2>&1; then
    if command -v apt-get >/dev/null 2>&1; then
        echo "Installing curl and tar..."
        apt-get update </dev/null
        DEBIAN_FRONTEND=noninteractive apt-get install -y curl ca-certificates tar </dev/null
    else
        echo "install: curl and tar are required (install them and rerun)" >&2
        exit 1
    fi
fi

ref="${GOKU_REF:-main}"
case "$ref" in
    *[!A-Za-z0-9._/-]*|*..*|/*)
        echo "install: invalid GOKU_REF: ${ref}" >&2
        exit 1
        ;;
esac

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "Downloading Goku source (${ref})..."
if ! curl -fsSL "https://github.com/RohitLad/goku/archive/refs/heads/${ref}.tar.gz" -o "${tmp}/goku.tar.gz"; then
    echo "Branch ${ref} not found; trying tag..."
    curl -fsSL "https://github.com/RohitLad/goku/archive/refs/tags/${ref}.tar.gz" -o "${tmp}/goku.tar.gz"
fi
tar -xzf "${tmp}/goku.tar.gz" -C "${tmp}"
src=$(find "${tmp}" -mindepth 1 -maxdepth 1 -type d | head -n 1)
if [ -z "$src" ] || [ ! -f "${src}/go.mod" ]; then
    echo "install: extracted source is missing go.mod" >&2
    exit 1
fi

if ! command -v go >/dev/null 2>&1 && [ ! -x /usr/local/go/bin/go ]; then
    version=$(sed -n 's/.*DefaultGoVersion = "\([^"]*\)".*/\1/p' "${src}/internal/config/config.go" | head -n 1)
    if [ -z "$version" ]; then
        version=$(sed -n 's/^toolchain go//p' "${src}/go.mod" | head -n 1)
    fi
    if [ -z "$version" ]; then
        version=$(sed -n 's/^go //p' "${src}/go.mod" | head -n 1)
    fi
    [ -n "$version" ] || version="1.27.4"
    echo "Installing Go ${version} (${arch})..."
    curl -fsSL "https://go.dev/dl/go${version}.linux-${arch}.tar.gz" -o "${tmp}/go.tar.gz"
    rm -rf /usr/local/go
    tar -C /usr/local -xzf "${tmp}/go.tar.gz"
    ln -sf /usr/local/go/bin/go /usr/local/bin/go
    ln -sf /usr/local/go/bin/gofmt /usr/local/bin/gofmt
fi
export PATH="/usr/local/go/bin:${PATH}"

echo "Building Goku for linux/${arch}..."
(cd "${src}" && CGO_ENABLED=0 GOOS=linux GOARCH="${arch}" go build -trimpath -ldflags="-s -w" -o "${tmp}/goku" .)

install -m 755 "${tmp}/goku" /usr/local/bin/goku
echo "Installing server components..."
/usr/local/bin/goku install
