#!/usr/bin/env bash
set -euo pipefail

# Universal subman installer
# - Auto-detects Debian 13 (trixie), Ubuntu 24.04 (noble), Ubuntu 26.04 (resolute) -> GPG-signed APT repo
# - Auto-detects Fedora __FEDORA_VER__ -> GPG-signed DNF repo
# - Falls back (or with --method tar) to SHA-256 verified tarball install + systemd service

PAGES_BASE_URL="${SUBMAN_PAGES_URL:-__PAGES_BASE_URL__}"
REPO_SLUG="${SUBMAN_REPO_SLUG:-__REPO_SLUG__}"
FEDORA_VER="__FEDORA_VER__"
METHOD="auto"
VERSION=""

# Fallback defaults when executed directly from source tree before template rendering
if [[ "${PAGES_BASE_URL}" == "__PAGES_BASE_URL__" ]]; then
  PAGES_BASE_URL="https://ibrother.github.io/subman"
fi
if [[ "${REPO_SLUG}" == "__REPO_SLUG__" ]]; then
  REPO_SLUG="ibrother/subman"
fi
if [[ "${FEDORA_VER}" == "__FEDORA_VER__" ]]; then
  FEDORA_VER="45"
fi
PAGES_BASE_URL="${PAGES_BASE_URL%/}"

usage() {
  cat <<EOF
Usage: install.sh [OPTIONS]

Options:
  --method auto|repo|tar   Install mode (default: auto)
  --version <ver>          Specific version for tar install (e.g. 0.1.0; default: latest)
  -h, --help               Show this help message
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --method)
      METHOD="${2:-}"
      shift 2
      ;;
    --version)
      VERSION="${2:-}"
      VERSION="${VERSION#v}"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "Unknown option: $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

if [[ "${EUID}" -ne 0 ]]; then
  echo "请使用 root 或 sudo 运行此安装脚本。" >&2
  exit 1
fi

detect_arch() {
  case "$(uname -m)" in
    x86_64|amd64) echo "amd64" ;;
    aarch64|arm64) echo "arm64" ;;
    *)
      echo "不支持的 CPU 架构: $(uname -m)（仅支持 amd64 / arm64）" >&2
      exit 1
      ;;
  esac
}

install_apt_repo() {
  local codename="$1"
  echo "==> 配置 subman APT 源 (${codename})..."
  install -d -m 0755 /usr/share/keyrings /etc/apt/sources.list.d
  curl -fsSL "${PAGES_BASE_URL}/subman-archive-keyring.gpg" -o /usr/share/keyrings/subman-archive-keyring.gpg
  chmod 0644 /usr/share/keyrings/subman-archive-keyring.gpg

  cat > /etc/apt/sources.list.d/subman.sources <<EOF
Types: deb
URIs: ${PAGES_BASE_URL}/apt
Suites: ${codename}
Components: main
Signed-By: /usr/share/keyrings/subman-archive-keyring.gpg
EOF

  apt-get update
  apt-get install -y subman
}

install_fedora_repo() {
  echo "==> 配置 subman DNF 源 (Fedora ${FEDORA_VER})..."
  rpm --import "${PAGES_BASE_URL}/gpg.asc"
  curl -fsSL "${PAGES_BASE_URL}/subman.repo" -o /etc/yum.repos.d/subman.repo
  chmod 0644 /etc/yum.repos.d/subman.repo
  dnf install -y subman
}

install_tarball() {
  local arch
  arch="$(detect_arch)"

  if [[ -z "${VERSION}" ]]; then
    VERSION="$(curl -fsSL "${PAGES_BASE_URL}/tar/latest.txt" | tr -d '[:space:]')"
    VERSION="${VERSION#v}"
  fi
  if [[ -z "${VERSION}" ]]; then
    echo "无法解析最新版本号，请通过 --version <ver> 手动指定。" >&2
    exit 1
  fi

  local tarball="subman_${VERSION}_linux_${arch}.tar.gz"
  local tmpdir
  tmpdir="$(mktemp -d)"
  trap 'rm -rf "${tmpdir}"' EXIT

  echo "==> 下载并校验 ${tarball} ..."
  local has_sig=0
  if ! curl -fsSL "${PAGES_BASE_URL}/tar/${tarball}" -o "${tmpdir}/${tarball}"; then
    echo "==> gh-pages 源中未找到 ${VERSION}（仅保留最近 2 版），回退到 GitHub Release 下载..."
    curl -fsSL "https://github.com/${REPO_SLUG}/releases/download/v${VERSION}/${tarball}" -o "${tmpdir}/${tarball}"
    curl -fsSL "https://github.com/${REPO_SLUG}/releases/download/v${VERSION}/SHA256SUMS.txt" -o "${tmpdir}/SHA256SUMS.txt"
    if curl -fsSL "https://github.com/${REPO_SLUG}/releases/download/v${VERSION}/SHA256SUMS.txt.asc" -o "${tmpdir}/SHA256SUMS.txt.asc" 2>/dev/null; then
      has_sig=1
    fi
  else
    curl -fsSL "${PAGES_BASE_URL}/tar/SHA256SUMS-${VERSION}.txt" -o "${tmpdir}/SHA256SUMS.txt"
    if curl -fsSL "${PAGES_BASE_URL}/tar/SHA256SUMS-${VERSION}.txt.asc" -o "${tmpdir}/SHA256SUMS.txt.asc" 2>/dev/null; then
      has_sig=1
    fi
  fi

  if [[ "${has_sig}" -eq 1 ]] && command -v gpg >/dev/null 2>&1; then
    echo "==> 使用官方 GPG 公钥验签 SHA256SUMS.txt ..."
    local gnupghome="${tmpdir}/gnupg"
    mkdir -p "${gnupghome}"
    chmod 700 "${gnupghome}"
    if ! curl -fsSL "${PAGES_BASE_URL}/gpg.asc" -o "${tmpdir}/gpg.asc" 2>/dev/null; then
      curl -fsSL "https://github.com/${REPO_SLUG}/releases/download/v${VERSION}/gpg.asc" -o "${tmpdir}/gpg.asc"
    fi
    GNUPGHOME="${gnupghome}" gpg --batch --quiet --import "${tmpdir}/gpg.asc"
    GNUPGHOME="${gnupghome}" gpg --batch --verify "${tmpdir}/SHA256SUMS.txt.asc" "${tmpdir}/SHA256SUMS.txt"
  elif [[ "${has_sig}" -eq 1 ]]; then
    echo "==> 未检测到 gpg 命令，跳过校验文件 GPG 验签（继续执行 SHA-256 校验）"
  else
    echo "==> 该版本未提供 SHA256SUMS.txt.asc（历史旧版），执行 SHA-256 校验..."
  fi

  (
    cd "${tmpdir}"
    grep -F "  ${tarball}" SHA256SUMS.txt | sha256sum -c -
  )

  tar -xzf "${tmpdir}/${tarball}" -C "${tmpdir}"

  if ! id -u subman >/dev/null 2>&1; then
    useradd --system --no-create-home --home-dir /var/lib/subman --shell /usr/sbin/nologin subman 2>/dev/null \
      || useradd -r -d /var/lib/subman -s /sbin/nologin subman
  fi

  install -d -m 0750 -o root -g subman /etc/subman
  install -d -m 0750 -o subman -g subman /var/lib/subman
  install -d -m 0755 /usr/share/subman

  install -m 0755 "${tmpdir}/subman" /usr/bin/subman
  install -m 0644 "${tmpdir}/subman.service" /usr/lib/systemd/system/subman.service
  install -m 0755 "${tmpdir}/xray-resync-hook.sh" /usr/share/subman/xray-resync-hook.sh
  install -m 0644 "${tmpdir}/xray-resync-dropin.conf" /usr/share/subman/xray-resync-dropin.conf

  if [[ ! -f /etc/subman/config.yaml ]]; then
    install -m 0640 -o root -g subman "${tmpdir}/config.example.yaml" /etc/subman/config.yaml
  else
    echo "==> 保留已有配置文件 /etc/subman/config.yaml"
  fi

  if command -v systemctl >/dev/null 2>&1 && [[ -d /run/systemd/system ]]; then
    systemctl daemon-reload
    if systemctl is-active --quiet subman.service; then
      systemctl restart subman.service
      echo "==> 已平滑重启 subman.service"
    fi
  fi

  echo ""
  echo "subman v${VERSION} (${arch}) 已通过 tar 包安装完成！"
  echo "1. 编辑配置：sudo nano /etc/subman/config.yaml"
  echo "2. 启动服务：sudo systemctl enable --now subman"
}

if [[ "${METHOD}" == "tar" ]]; then
  install_tarball
  exit 0
fi

OS_ID=""
OS_VERSION_ID=""
OS_CODENAME=""
if [[ -f /etc/os-release ]]; then
  # shellcheck disable=SC1091
  . /etc/os-release
  OS_ID="${ID:-}"
  OS_VERSION_ID="${VERSION_ID:-}"
  OS_CODENAME="${VERSION_CODENAME:-}"
fi

case "${OS_ID}" in
  debian)
    if [[ "${OS_CODENAME}" == "trixie" || "${OS_VERSION_ID}" == "13" ]]; then
      install_apt_repo "trixie"
      exit 0
    fi
    ;;
  ubuntu)
    if [[ "${OS_CODENAME}" == "noble" || "${OS_VERSION_ID}" == "24.04" ]]; then
      install_apt_repo "noble"
      exit 0
    fi
    if [[ "${OS_CODENAME}" == "resolute" || "${OS_VERSION_ID}" == "26.04" ]]; then
      install_apt_repo "resolute"
      exit 0
    fi
    ;;
  fedora)
    if [[ "${OS_VERSION_ID}" == "${FEDORA_VER}" ]]; then
      install_fedora_repo
      exit 0
    fi
    ;;
esac

if [[ "${METHOD}" == "repo" ]]; then
  echo "当前系统 (${OS_ID} ${OS_VERSION_ID} ${OS_CODENAME}) 未匹配受支持的 APT/DNF 源（支持 Debian 13、Ubuntu 24.04/26.04、Fedora ${FEDORA_VER}）。" >&2
  echo "请改用 tar 包方式：curl -fsSL ${PAGES_BASE_URL}/install.sh | sudo bash -s -- --method tar" >&2
  exit 1
fi

echo "==> 当前系统 (${OS_ID:-unknown} ${OS_VERSION_ID:-}) 未匹配专用源，自动使用 tar 包安装..."
install_tarball
