#!/bin/sh
set -eu

# Stop and disable service only on full removal (not upgrade).
# DEB passes "remove" or "purge"; RPM passes "$1 = 0" on uninstall ($1 >= 1 on upgrade).
is_uninstall=0
case "${1:-}" in
  remove|purge|0) is_uninstall=1 ;;
esac

if [ "$is_uninstall" -eq 1 ] && command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl stop subman.service 2>/dev/null || true
  systemctl disable subman.service 2>/dev/null || true
fi
