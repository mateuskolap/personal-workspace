#!/usr/bin/env bash
# Instala o ambiente do zero em um contêiner limpo e confere o resultado.
# Docker, bancos, sites e Postman precisam de systemd: para eles, use test/vm.sh.
#
#   test/container.sh 24.04 [módulo...]
set -euo pipefail
repo=$(cd "$(dirname "$0")/.." && pwd)
version=${1:-24.04}
shift || true
mods=${*:-terminal git php node laravel python go rust vscode claude limux dbeaver font tools}

docker run --rm -i -v "$repo":/src:ro -e MODS="$mods" "ubuntu:$version" bash -s <<'ROOT'
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq && apt-get install -y -qq sudo >/dev/null 2>&1
useradd -m -s /bin/bash dev
echo 'dev ALL=(ALL) NOPASSWD:ALL' >/etc/sudoers.d/dev
cp -r /src /home/dev/personal-workspace
cp /src/test/check.sh /home/dev/check.sh
chown -R dev: /home/dev
exec sudo -iu dev env MODS="$MODS" bash /home/dev/check.sh
ROOT
