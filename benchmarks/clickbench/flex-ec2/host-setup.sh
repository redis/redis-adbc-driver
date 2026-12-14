#!/usr/bin/env bash
# Prepares a dedicated Ubuntu 24.04 EC2 host with NVMe instance storage for the
# ClickBench Redis Software Flex run. Run as root once, before anything starts
# Docker: container storage and the Flex flash directory go on local NVMe, not
# the root EBS volume. Docker 29 keeps container filesystems in
# /var/lib/containerd, so both Docker stores are moved.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "Run as root" >&2; exit 1; }
nvme_root=${CLICKBENCH_NVME_ROOT:-/mnt/nvme}
go_version=${CLICKBENCH_GO_VERSION:-1.27.4}

if ! mountpoint -q "$nvme_root"; then
    device=${CLICKBENCH_NVME_DEVICE:-$(lsblk -dpno NAME,MODEL | awk '/Instance Storage/ {print $1; exit}')}
    [ -b "$device" ] || { echo "No NVMe instance-store device found" >&2; exit 1; }
    if lsblk -no MOUNTPOINT "$device" | grep -q .; then
        echo "$device is already mounted; set CLICKBENCH_NVME_DEVICE to an unused device" >&2
        exit 1
    fi
    apt-get update -q
    DEBIAN_FRONTEND=noninteractive apt-get install -yq xfsprogs
    mkfs.xfs -f -q "$device"
    mkdir -p "$nvme_root"
    mount -o noatime "$device" "$nvme_root"
fi
for store in containerd docker; do
    mkdir -p "$nvme_root/$store" "/var/lib/$store"
    mountpoint -q "/var/lib/$store" || mount --bind "$nvme_root/$store" "/var/lib/$store"
done
mkdir -p "$nvme_root/work" "$nvme_root/flash" "$nvme_root/backup"

# The Software container uses host networking, and its DNS needs port 53:
# turn off the systemd-resolved stub listener before Docker starts, so the
# daemon only ever sees the upstream resolvers.
if [ ! -s /etc/systemd/resolved.conf.d/clickbench-no-stub.conf ]; then
    mkdir -p /etc/systemd/resolved.conf.d
    printf '[Resolve]\nDNSStubListener=no\n' > /etc/systemd/resolved.conf.d/clickbench-no-stub.conf
    ln -sf /run/systemd/resolve/resolv.conf /etc/resolv.conf
    systemctl restart systemd-resolved
    if systemctl is-active -q docker; then systemctl restart docker; fi
fi

apt-get update -q
DEBIAN_FRONTEND=noninteractive apt-get install -yq docker.io docker-compose-v2 build-essential \
    git jq curl openssl python3 sysstat
systemctl enable --now docker

arch=$(dpkg --print-architecture)
if ! /usr/local/go/bin/go version 2>/dev/null | grep -q "go$go_version "; then
    curl -fsSL "https://go.dev/dl/go${go_version}.linux-${arch}.tar.gz" -o /tmp/go.tar.gz
    rm -rf /usr/local/go
    tar -C /usr/local -xzf /tmp/go.tar.gz
    rm /tmp/go.tar.gz
fi
if ! command -v uv >/dev/null; then
    curl -LsSf https://astral.sh/uv/install.sh | env UV_INSTALL_DIR=/usr/local/bin sh
fi
df -h "$nvme_root" /var/lib/containerd /var/lib/docker
echo "Host ready: Docker stores and flash on $nvme_root"
