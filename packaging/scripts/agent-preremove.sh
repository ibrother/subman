#!/bin/sh
set -eu

if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  case "${1:-}" in
    remove|0)
      systemctl stop subman-agent.service 2>/dev/null || true
      systemctl disable subman-agent.service 2>/dev/null || true
      ;;
  esac
fi
