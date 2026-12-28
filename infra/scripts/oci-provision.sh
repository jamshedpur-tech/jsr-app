#!/usr/bin/env bash
# Run as root on a clean Oracle Linux 9.8 A1 host. Mirror these ingress
# rules in the OCI VCN/NSG. Preserve the operator's existing SSH policy.
set -euo pipefail
(( EUID == 0 )) || { echo "Run as root" >&2; exit 1; }
# shellcheck source=/dev/null
source /etc/os-release
[[ $ID == ol && $VERSION_ID == 9.* && $(uname -m) == aarch64 ]] ||
    { echo "Expected Oracle Linux 9 on ARM64" >&2; exit 1; }
infra=$(cd "$(dirname "$0")/.." && pwd)

dnf install -y firewalld dnf-plugins-core zstd
systemctl enable --now firewalld
zone=${FIREWALL_ZONE:-$(firewall-cmd --get-default-zone)}
for port in 80/tcp 443/tcp 443/udp; do
    firewall-cmd --permanent --zone="$zone" --add-port="$port"
    firewall-cmd --zone="$zone" --add-port="$port"
done
install -m 0644 "$infra/sysctl/99-jsr-ws.conf" /etc/sysctl.d/99-jsr-ws.conf
sysctl -p /etc/sysctl.d/99-jsr-ws.conf

if ! rpm -q docker-ce >/dev/null; then
    dnf config-manager --add-repo https://download.docker.com/linux/rhel/docker-ce.repo
fi
dnf install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
systemctl enable --now docker
docker compose version

# Deploy a root-owned checkout at /opt/jsr. Keep the age identity off-host.
install -d -m 0700 /etc/jsr
cat > /etc/systemd/system/jsr-backup.service <<'UNIT'
[Unit]
Description=Encrypted PostgreSQL backup to R2
After=docker.service network-online.target
Requires=docker.service
ConditionPathExists=/etc/jsr/backup.env

[Service]
Type=oneshot
EnvironmentFile=/etc/jsr/backup.env
ExecStart=/opt/jsr/infra/scripts/backup-r2.sh
Nice=10
UMask=0077
UNIT
cat > /etc/systemd/system/jsr-backup.timer <<'UNIT'
[Unit]
Description=Nightly JSR backup

[Timer]
OnCalendar=*-*-* 02:15:00 UTC
Persistent=true

[Install]
WantedBy=timers.target
UNIT
systemctl daemon-reload
systemctl enable --now jsr-backup.timer
echo "Before backups can run, install age and AWS CLI v2, deploy /opt/jsr and configure /etc/jsr/backup.env."
