#!/usr/bin/env bash
set -euo pipefail

# 供 Xray systemd ExecStartPost 调用，Xray 启动/重启后零延迟触发面板全量回放用户
PANEL_URL="${PANEL_RESYNC_URL:-http://127.0.0.1:8080/internal/resync}"
SECRET="${INTERNAL_RESYNC_SECRET:-}"

# 稍等 Xray gRPC 端口就绪
sleep 1

if [[ -n "${SECRET}" ]]; then
  if [[ "${SECRET}" == *$'\n'* || "${SECRET}" == *$'\r'* ]]; then
    echo "INTERNAL_RESYNC_SECRET must not contain newlines" >&2
    exit 1
  fi
  # Pass secret via curl config stdin (never in process argv) with curl-config escaping and proxy bypass.
  ESCAPED_SECRET="${SECRET//\\/\\\\}"
  ESCAPED_SECRET="${ESCAPED_SECRET//\"/\\\"}"
  printf 'header = "X-Internal-Secret: %s"\n' "${ESCAPED_SECRET}" \
    | curl --noproxy '*' -fsS -m 5 -X POST -K - "${PANEL_URL}" >/dev/null || true
else
  curl --noproxy '*' -fsS -m 5 -X POST "${PANEL_URL}" >/dev/null || true
fi
