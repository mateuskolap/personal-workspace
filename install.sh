#!/usr/bin/env bash
# Prepara um computador novo: instala o Go, compila o ws e abre a interface.
# Pode ser executado de novo a qualquer momento para recompilar.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
bin=$HOME/.local/bin/ws

say() { printf '\033[1;35m==>\033[0m %s\n' "$*"; }
die() { printf '\033[1;31merro:\033[0m %s\n' "$*" >&2; exit 1; }
as_root() { if [ "$(id -u)" -eq 0 ]; then "$@"; else sudo "$@"; fi; }

[ -z "${SUDO_USER:-}" ] || [ "$(id -u)" -ne 0 ] || die "rode sem sudo; a senha é pedida quando for preciso"
[ "$(uname -s)" = Linux ] || die "por enquanto, só Linux"
. /etc/os-release
if [ "${ID:-}" != ubuntu ] || [ "$(printf '%s\n' 24.04 "${VERSION_ID:-0}" | sort -V | head -n1)" != 24.04 ]; then
    say "Aviso: o ws foi feito para o Ubuntu 24.04 ou mais novo; aqui é ${PRETTY_NAME:-desconhecido}"
fi

missing=()
command -v curl >/dev/null || missing+=(curl ca-certificates)
command -v git >/dev/null || missing+=(git)
if [ ${#missing[@]} -gt 0 ]; then
    say "Instalando ${missing[*]}"
    as_root apt-get update -qq
    as_root env DEBIAN_FRONTEND=noninteractive apt-get install -y -qq "${missing[@]}"
fi

export PATH=/usr/local/go/bin:$PATH
need=$(sed -n 's/^go //p' "$repo/go.mod")
have=$(go env GOVERSION 2>/dev/null | sed 's/^go//' || true)
if [ -z "$have" ] || [ "$(printf '%s\n' "$need" "$have" | sort -V | head -n1)" != "$need" ]; then
    case $(uname -m) in
        x86_64) arch=amd64 ;;
        aarch64) arch=arm64 ;;
        *) die "arquitetura sem suporte: $(uname -m)" ;;
    esac
    version=$(curl -fsSL 'https://go.dev/VERSION?m=text' | head -n1)
    file=$version.linux-$arch.tar.gz
    say "Instalando o $version"
    tmp=$(mktemp -d)
    trap 'rm -rf "$tmp"' EXIT
    curl -fsSL -o "$tmp/$file" "https://dl.google.com/go/$file"
    sum=$(curl -fsSL "https://dl.google.com/go/$file.sha256")
    echo "$sum  $tmp/$file" | sha256sum -c --quiet - || die "o arquivo do Go veio corrompido"
    as_root rm -rf /usr/local/go
    as_root tar -C /usr/local -xzf "$tmp/$file"
fi

say "Compilando o ws"
mkdir -p "$(dirname "$bin")" "$HOME/.config/ws"
(cd "$repo" && go build -trimpath -ldflags "-s -w -X github.com/mateuskolap/personal-workspace/internal/core.RepoDir=$repo" -o "$bin" ./cmd/ws)
printf '%s\n' "$repo" >"$HOME/.config/ws/repo"

if [ $# -gt 0 ]; then
    exec "$bin" "$@"
elif [ -t 0 ] && [ -t 1 ]; then
    exec "$bin"
fi
say "Pronto. Rode: $bin"
