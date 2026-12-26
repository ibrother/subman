#!/bin/sh
set -eu

if ! getent group subman-agent >/dev/null 2>&1; then
  groupadd --system subman-agent 2>/dev/null \
    || groupadd -r subman-agent 2>/dev/null \
    || true
fi
if ! id -u subman-agent >/dev/null 2>&1; then
  useradd --system --no-create-home --home-dir /var/lib/subman-agent --shell /usr/sbin/nologin -g subman-agent subman-agent 2>/dev/null \
    || useradd -r -d /var/lib/subman-agent -s /usr/sbin/nologin -g subman-agent subman-agent 2>/dev/null \
    || true
fi

mkdir -p /var/lib/subman-agent
chown -hR subman-agent:subman-agent /var/lib/subman-agent
chmod 0700 /var/lib/subman-agent
if [ -f /var/lib/subman-agent/identity.json ] && [ ! -L /var/lib/subman-agent/identity.json ]; then
  chown -h subman-agent:subman-agent /var/lib/subman-agent/identity.json
  chmod 0600 /var/lib/subman-agent/identity.json
fi

if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl daemon-reload || true
  if systemctl is-active --quiet subman-agent.service 2>/dev/null; then
    systemctl restart subman-agent.service || true
  fi
fi

cat <<'EOF'
subman-agent installed.
1. Enroll with one-time Pairing Bundle (input hidden):
   sudo -u subman-agent subman-agent enroll
2. Start service:
   sudo systemctl enable --now subman-agent
EOF
