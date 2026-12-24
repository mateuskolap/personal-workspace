#!/usr/bin/env bash
# Instala o ambiente do zero em uma máquina virtual limpa e confere o
# resultado. Usa QEMU/KVM, sem sudo. O disco é apagado no fim; a imagem baixada
# fica em ~/.cache/ws-vm.
#
#   test/vm.sh 26.04 [módulo...]
set -euo pipefail
repo=$(cd "$(dirname "$0")/.." && pwd)
version=${1:-26.04}
shift || true
mods=${*:-terminal git php node sites docker db postman}
case $version in
    24.04) name=noble ;;
    26.04) name=resolute ;;
    *) echo "versão sem imagem conhecida: $version" >&2; exit 1 ;;
esac

cache=$HOME/.cache/ws-vm
work=$(mktemp -d "${TMPDIR:-/tmp}/ws-vm.XXXXXX")
mkdir -p "$cache"
disk=$(mktemp "$cache/disk.XXXXXX")
qemu_pid='' http_pid=''
cleanup() {
    [ -z "$qemu_pid" ] || kill "$qemu_pid" 2>/dev/null || true
    [ -z "$http_pid" ] || kill "$http_pid" 2>/dev/null || true
    wait 2>/dev/null || true
    rm -rf "$work" "$disk"
}
trap cleanup EXIT

file=$name-server-cloudimg-amd64.img
url=https://cloud-images.ubuntu.com/$name/current
image=$cache/$file
if [ ! -f "$image" ]; then
    echo "baixando $file"
    curl -fsSL -o "$image.part" "$url/$file"
    sum=$(curl -fsSL "$url/SHA256SUMS" | awk -v f="*$file" '$2 == f { print $1 }')
    echo "$sum  $image.part" | sha256sum -c --quiet -
    mv "$image.part" "$image"
fi
qemu-img create -q -f qcow2 -F qcow2 -b "$image" "$disk" 30G

ssh-keygen -q -t ed25519 -N '' -f "$work/key"
mkdir "$work/seed"
cat >"$work/seed/user-data" <<YAML
#cloud-config
users:
  - name: dev
    shell: /bin/bash
    sudo: ALL=(ALL) NOPASSWD:ALL
    ssh_authorized_keys: ["$(cat "$work/key.pub")"]
YAML
echo 'instance-id: ws' >"$work/seed/meta-data"
: >"$work/seed/vendor-data"

free_port() { python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'; }
seed_port=$(free_port)
ssh_port=$(free_port)
python3 -m http.server --bind 127.0.0.1 --directory "$work/seed" "$seed_port" >/dev/null 2>&1 &
http_pid=$!
qemu-system-x86_64 -enable-kvm -cpu host -smp 4 -m 4096 -display none -serial "file:$work/console" \
    -drive "file=$disk,if=virtio,format=qcow2,discard=unmap" \
    -nic "user,model=virtio-net-pci,hostfwd=tcp:127.0.0.1:$ssh_port-:22" \
    -smbios "type=1,serial=ds=nocloud;s=http://10.0.2.2:$seed_port/" &
qemu_pid=$!

vm() {
    ssh -q -i "$work/key" -p "$ssh_port" -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
        -o ConnectTimeout=5 -o ServerAliveInterval=15 dev@127.0.0.1 "$@"
}
for i in $(seq 60); do
    vm true 2>/dev/null && break
    [ "$i" -lt 60 ] || { echo "a máquina não ligou"; tail -n 30 "$work/console"; exit 1; }
    sleep 3
done
vm cloud-init status --wait >/dev/null || true
tar -C "$repo" --exclude=.git -cf - . | vm 'mkdir -p personal-workspace && tar -C personal-workspace -xf -'
vm "LC_ALL=C.UTF-8 MODS='$mods' bash personal-workspace/test/check.sh"
