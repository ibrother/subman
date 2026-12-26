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
