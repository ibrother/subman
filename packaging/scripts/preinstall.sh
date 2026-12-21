#!/bin/sh
set -eu

# Ensure the subman service account exists BEFORE package unpack so dpkg/rpm can
# apply subman ownership on /var/lib/subman and /etc/subman without transient
# root:root permission resets during live upgrades.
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
