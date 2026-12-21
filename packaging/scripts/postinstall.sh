#!/bin/sh
set -eu

if ! getent group subman >/dev/null 2>&1; then
  groupadd --system subman 2>/dev/null \
    || groupadd -r subman 2>/dev/null \
    || true
fi
if ! id -u subman >/dev/null 2>&1; then
  useradd --system --no-create-home --home-dir /var/lib/subman --shell /usr/sbin/nologin -g subman subman 2>/dev/null \
    || useradd -r -d /var/lib/subman -s /sbin/nologin -g subman subman 2>/dev/null \
    || true
fi

mkdir -p /var/lib/subman /etc/subman
chown -hR subman:subman /var/lib/subman
chmod 0750 /var/lib/subman

chown -h root:subman /etc/subman
chmod 0750 /etc/subman
if [ -f /etc/subman/config.yaml ] && [ ! -L /etc/subman/config.yaml ]; then
  chown -h root:subman /etc/subman/config.yaml
  chmod 0640 /etc/subman/config.yaml
fi

if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl daemon-reload || true
  if systemctl is-active --quiet subman.service 2>/dev/null; then
    systemctl restart subman.service || true
  fi
fi

cat <<'EOF'
subman installed.
1. Edit /etc/subman/config.yaml (set cf_access_team_domain, cf_access_audience, admin_emails)
2. Start service: sudo systemctl enable --now subman
EOF
