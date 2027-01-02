#!/usr/bin/env bash
set -euo pipefail

# Universal subman installer
# - Auto-detects Debian 13 (trixie), Ubuntu 24.04 (noble), Ubuntu 26.04 (resolute) -> GPG-signed APT repo
# - Auto-detects Fedora 45 -> GPG-signed DNF repo
# - Falls back (or with --method tar) to SHA-256 verified tarball install + systemd service

PAGES_BASE_URL="${SUBMAN_PAGES_URL:-https://ibrother.github.io/subman}"
REPO_SLUG="${SUBMAN_REPO_SLUG:-ibrother/subman}"
FEDORA_VER="45"
GPG_KEY_FPR="${SUBMAN_GPG_KEY_FPR:-08196FE84E1B731181A3A4B4CF76D37BB970702A}"
METHOD="auto"
VERSION=""
ALLOW_UNSIGNED=0
TAR_TMPDIR=""

cleanup_tar_tmpdir() {
  if [[ -n "${TAR_TMPDIR}" ]]; then
    rm -rf "${TAR_TMPDIR}"
  fi
}
trap cleanup_tar_tmpdir EXIT

# Fallback defaults when executed directly from source tree before template rendering.
# Uses glob matching (__*__) rather than literal placeholder names so global sed
# replacement during release rendering never turns these guards into tautologies.
case "${PAGES_BASE_URL}" in
  __*__) PAGES_BASE_URL="https://ibrother.github.io/subman" ;;
esac
case "${REPO_SLUG}" in
  __*__) REPO_SLUG="ibrother/subman" ;;
esac
case "${FEDORA_VER}" in
  __*__) FEDORA_VER="45" ;;
esac
case "${GPG_KEY_FPR}" in
  __*__) GPG_KEY_FPR="" ;;
esac
GPG_KEY_FPR="$(printf '%s' "${GPG_KEY_FPR}" | tr '[:lower:]' '[:upper:]' | tr -d '[:space:]')"
PAGES_BASE_URL="${PAGES_BASE_URL%/}"

if [[ ! "${PAGES_BASE_URL}" =~ ^https:// ]]; then
  echo "安全限制：PAGES_BASE_URL 必须使用 https://（当前值：${PAGES_BASE_URL}）" >&2
  exit 1
fi
if [[ -n "${GPG_KEY_FPR}" && ! "${GPG_KEY_FPR}" =~ ^[0-9A-F]{40}$ ]]; then
  echo "无效的 GPG_KEY_FPR 指纹格式（应为 40 位十六进制字符）。" >&2
  exit 1
fi

curl_https() {
  curl --proto '=https' --proto-redir '=https' --tlsv1.2 -fsSL "$@"
}

usage() {
  cat <<EOF
Usage: install.sh [OPTIONS]

Options:
  --method auto|repo|tar   Install mode (default: auto)
  --version <ver>          Specific version for tar install (e.g. 0.2.25; default: latest)
  --allow-unsigned         Allow install without GPG fingerprint/signature verification (for minimal hosts without gpg or legacy <0.2.23 releases)
  -h, --help               Show this help message
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --method)
      if [[ $# -lt 2 || -z "${2:-}" ]]; then
        echo "错误：--method 需要提供参数值（auto | repo | tar）。" >&2
        exit 1
      fi
      METHOD="$2"
      shift 2
      ;;
    --version)
      if [[ $# -lt 2 || -z "${2:-}" ]]; then
        echo "错误：--version 需要提供版本号参数。" >&2
        exit 1
      fi
      VERSION="${2#v}"
      shift 2
      ;;
    --allow-unsigned)
      ALLOW_UNSIGNED=1
      shift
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

case "${METHOD}" in
  auto|repo|tar) ;;
  *)
    echo "无效的 --method 参数: ${METHOD}（仅支持 auto | repo | tar）" >&2
    exit 1
    ;;
esac

if [[ -n "${VERSION}" && ! "${VERSION}" =~ ^[0-9]+\.[0-9]+\.[0-9]+([.-][0-9A-Za-z.-]+)?$ ]]; then
  echo "无效的版本号格式: ${VERSION}" >&2
  exit 1
fi

if [[ -z "${GPG_KEY_FPR}" && "${ALLOW_UNSIGNED}" -ne 1 ]]; then
  echo "安全校验失败：当前脚本未内置官方 GPG 公钥指纹（可能直接运行了源码树未渲染版本）。" >&2
  echo "请改用已发布脚本（${PAGES_BASE_URL}/install.sh）、通过 SUBMAN_GPG_KEY_FPR 指定官方 40 位指纹，或显式追加 --allow-unsigned。" >&2
  exit 1
fi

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

# Import a downloaded GPG public key into an isolated GNUPGHOME, verify that
# strictly one primary key is present and matches GPG_KEY_FPR (preventing
# multi-key keyring poisoning), and optionally export ONLY that pinned key.
verify_gpg_key_fingerprint() {
  local key_file="$1"
  local gnupghome="$2"
  local out_file="${3:-}"
  local armor_flag="${4:-}"

  GNUPGHOME="${gnupghome}" gpg --batch --quiet --import "${key_file}"
  if [[ -n "${GPG_KEY_FPR}" ]]; then
    local primary_fprs
    primary_fprs="$(GNUPGHOME="${gnupghome}" gpg --batch --with-colons --fingerprint \
      | awk -F: '$1=="pub"{want=1; next} want && $1=="fpr"{print toupper($10); want=0}')"
    local key_count
    key_count="$(printf '%s\n' "${primary_fprs}" | sed '/^$/d' | wc -l | tr -d '[:space:]')"
    if [[ "${key_count}" -ne 1 || "${primary_fprs}" != "${GPG_KEY_FPR}" ]]; then
      echo "安全校验失败：下载的 GPG 公钥环不唯一或指纹与钉扎指纹不匹配（期望唯一 ${GPG_KEY_FPR}，实得 ${key_count} 把）！" >&2
      exit 1
    fi
    if [[ -n "${out_file}" ]]; then
      if [[ "${armor_flag}" == "armor" ]]; then
        GNUPGHOME="${gnupghome}" gpg --batch --yes --armor --export "${GPG_KEY_FPR}" > "${out_file}"
      else
        GNUPGHOME="${gnupghome}" gpg --batch --yes --export "${GPG_KEY_FPR}" > "${out_file}"
      fi
    fi
  elif [[ -n "${out_file}" ]]; then
    cp "${key_file}" "${out_file}"
  fi
}

install_apt_repo() {
  local codename="$1"
  echo "==> 配置 subman APT 源 (${codename})..."
  install -d -m 0755 /usr/share/keyrings /etc/apt/sources.list.d
  TAR_TMPDIR="$(mktemp -d)"
  curl_https "${PAGES_BASE_URL}/subman-archive-keyring.gpg" -o "${TAR_TMPDIR}/raw-keyring.gpg"

  local final_keyring="${TAR_TMPDIR}/raw-keyring.gpg"
  if [[ -n "${GPG_KEY_FPR}" ]]; then
    if command -v gpg >/dev/null 2>&1; then
      local gnupghome="${TAR_TMPDIR}/gnupg"
      mkdir -p "${gnupghome}"
      chmod 700 "${gnupghome}"
      final_keyring="${TAR_TMPDIR}/verified-keyring.gpg"
      verify_gpg_key_fingerprint "${TAR_TMPDIR}/raw-keyring.gpg" "${gnupghome}" "${final_keyring}" "binary"
    elif [[ "${ALLOW_UNSIGNED}" -eq 1 ]]; then
      echo "==> 警告：未检测到 gpg 且已启用 --allow-unsigned，跳过 APT 公钥指纹校验..." >&2
    else
      echo "安全校验失败：未检测到 gpg 命令，无法验证 APT 仓库公钥指纹（${GPG_KEY_FPR}）。" >&2
      echo "请先安装 gnupg，或显式添加 --allow-unsigned 跳过指纹校验。" >&2
      exit 1
    fi
  fi
  install -m 0644 "${final_keyring}" /usr/share/keyrings/subman-archive-keyring.gpg

  cat > /etc/apt/sources.list.d/subman.sources <<EOF
Types: deb
URIs: ${PAGES_BASE_URL}/apt
Suites: ${codename}
Components: main
Signed-By: /usr/share/keyrings/subman-archive-keyring.gpg
EOF
  chmod 0644 /etc/apt/sources.list.d/subman.sources

  apt-get update
  apt-get install -y subman
}

install_fedora_repo() {
  echo "==> 配置 subman DNF 源 (Fedora ${FEDORA_VER})..."
  TAR_TMPDIR="$(mktemp -d)"
  curl_https "${PAGES_BASE_URL}/gpg.asc" -o "${TAR_TMPDIR}/raw-gpg.asc"

  local final_key="${TAR_TMPDIR}/raw-gpg.asc"
  if [[ -n "${GPG_KEY_FPR}" ]]; then
    if command -v gpg >/dev/null 2>&1; then
      local gnupghome="${TAR_TMPDIR}/gnupg"
      mkdir -p "${gnupghome}"
      chmod 700 "${gnupghome}"
      final_key="${TAR_TMPDIR}/verified-gpg.asc"
      verify_gpg_key_fingerprint "${TAR_TMPDIR}/raw-gpg.asc" "${gnupghome}" "${final_key}" "armor"
    elif [[ "${ALLOW_UNSIGNED}" -eq 1 ]]; then
      echo "==> 警告：未检测到 gpg 且已启用 --allow-unsigned，跳过 DNF 公钥指纹校验..." >&2
    else
      echo "安全校验失败：未检测到 gpg 命令，无法验证 DNF 仓库公钥指纹（${GPG_KEY_FPR}）。" >&2
      echo "请先安装 gnupg2，或显式添加 --allow-unsigned 跳过指纹校验。" >&2
      exit 1
    fi
  fi

  install -D -m 0644 "${final_key}" /etc/pki/rpm-gpg/RPM-GPG-KEY-subman
  rpm --import /etc/pki/rpm-gpg/RPM-GPG-KEY-subman

  install -d -m 0755 /etc/yum.repos.d
  cat > /etc/yum.repos.d/subman.repo <<EOF
[subman]
name=subman repository for Fedora ${FEDORA_VER} (\$basearch)
baseurl=${PAGES_BASE_URL}/rpm/fedora/${FEDORA_VER}/\$basearch/
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=file:///etc/pki/rpm-gpg/RPM-GPG-KEY-subman
EOF
  chmod 0644 /etc/yum.repos.d/subman.repo
  dnf install -y subman
}

install_tarball() {
  local arch
  arch="$(detect_arch)"

  if [[ -z "${VERSION}" ]]; then
    VERSION="$(curl_https "${PAGES_BASE_URL}/tar/latest.txt" | tr -d '[:space:]')"
    VERSION="${VERSION#v}"
  fi
  if [[ -z "${VERSION}" || ! "${VERSION}" =~ ^[0-9]+\.[0-9]+\.[0-9]+([.-][0-9A-Za-z.-]+)?$ ]]; then
    echo "无法解析有效版本号，请通过 --version <ver> 手动指定。" >&2
    exit 1
  fi

  local tarball="subman_${VERSION}_linux_${arch}.tar.gz"
  TAR_TMPDIR="$(mktemp -d)"

  echo "==> 下载并校验 ${tarball} ..."
  local has_sig=0
  if ! curl_https "${PAGES_BASE_URL}/tar/${tarball}" -o "${TAR_TMPDIR}/${tarball}"; then
    echo "==> gh-pages 源中未找到 ${VERSION}（仅保留最近 2 版），回退到 GitHub Release 下载..."
    curl_https "https://github.com/${REPO_SLUG}/releases/download/v${VERSION}/${tarball}" -o "${TAR_TMPDIR}/${tarball}"
    curl_https "https://github.com/${REPO_SLUG}/releases/download/v${VERSION}/SHA256SUMS.txt" -o "${TAR_TMPDIR}/SHA256SUMS.txt"
    if curl_https "https://github.com/${REPO_SLUG}/releases/download/v${VERSION}/SHA256SUMS.txt.asc" -o "${TAR_TMPDIR}/SHA256SUMS.txt.asc" 2>/dev/null; then
      has_sig=1
    fi
  else
    curl_https "${PAGES_BASE_URL}/tar/SHA256SUMS-${VERSION}.txt" -o "${TAR_TMPDIR}/SHA256SUMS.txt"
    if curl_https "${PAGES_BASE_URL}/tar/SHA256SUMS-${VERSION}.txt.asc" -o "${TAR_TMPDIR}/SHA256SUMS.txt.asc" 2>/dev/null; then
      has_sig=1
    fi
  fi

  if [[ "${has_sig}" -eq 1 ]] && command -v gpg >/dev/null 2>&1; then
    echo "==> 使用官方 GPG 公钥验签 SHA256SUMS.txt ..."
    local gnupghome="${TAR_TMPDIR}/gnupg"
    mkdir -p "${gnupghome}"
    chmod 700 "${gnupghome}"
    if ! curl_https "${PAGES_BASE_URL}/gpg.asc" -o "${TAR_TMPDIR}/gpg.asc" 2>/dev/null; then
      curl_https "https://github.com/${REPO_SLUG}/releases/download/v${VERSION}/gpg.asc" -o "${TAR_TMPDIR}/gpg.asc"
    fi
    verify_gpg_key_fingerprint "${TAR_TMPDIR}/gpg.asc" "${gnupghome}"
    local status_out
    status_out="$(GNUPGHOME="${gnupghome}" gpg --batch --status-fd=1 --verify "${TAR_TMPDIR}/SHA256SUMS.txt.asc" "${TAR_TMPDIR}/SHA256SUMS.txt")"
    if [[ -n "${GPG_KEY_FPR}" ]]; then
      if ! printf '%s\n' "${status_out}" | awk -v fpr="${GPG_KEY_FPR}" '$1=="[GNUPG:]" && $2=="VALIDSIG" && (toupper($3)==fpr || toupper($12)==fpr) {found=1} END{exit !found}'; then
        echo "安全校验失败：SHA256SUMS.txt.asc 签名者与钉扎 GPG 指纹不匹配（期望 ${GPG_KEY_FPR}）！" >&2
        exit 1
      fi
    fi
  elif [[ "${ALLOW_UNSIGNED}" -eq 1 ]]; then
    echo "==> 警告：已启用 --allow-unsigned，跳过 GPG 签名校验（仅执行 SHA-256 校验）..." >&2
  elif [[ "${has_sig}" -ne 1 ]]; then
    echo "安全校验失败：未找到 v${VERSION} 的 SHA256SUMS.txt.asc 签名文件（防降级拦截）。" >&2
    echo "如需安装 v0.2.22 及更早历史版本，请显式添加 --allow-unsigned 参数。" >&2
    exit 1
  else
    echo "安全校验失败：未检测到 gpg 命令，拒绝跳过签名校验。" >&2
    echo "请先安装 gnupg（如 apt install gnupg / dnf install gnupg2），或显式添加 --allow-unsigned 仅校验 SHA-256。" >&2
    exit 1
  fi

  (
    cd "${TAR_TMPDIR}"
    local sum_line
    sum_line="$(awk -v f="${tarball}" '$2 == f' SHA256SUMS.txt)"
    if [[ -z "${sum_line}" ]]; then
      echo "安全校验失败：SHA256SUMS.txt 中未找到 ${tarball} 的精确哈希记录。" >&2
      exit 1
    fi
    printf '%s\n' "${sum_line}" | sha256sum -c -
  )

  tar --no-same-owner -xzf "${TAR_TMPDIR}/${tarball}" -C "${TAR_TMPDIR}"

  if ! getent group subman >/dev/null 2>&1; then
    groupadd --system subman 2>/dev/null || groupadd -r subman
  fi
  if ! id -u subman >/dev/null 2>&1; then
    useradd --system --no-create-home --home-dir /var/lib/subman --shell /usr/sbin/nologin -g subman subman 2>/dev/null \
      || useradd -r -d /var/lib/subman -s /sbin/nologin -g subman subman
  fi

  install -d -m 0750 -o root -g subman /etc/subman
  install -d -m 0750 -o subman -g subman /var/lib/subman
  install -d -m 0755 /usr/share/subman

  install -m 0755 "${TAR_TMPDIR}/subman" /usr/bin/subman
  install -D -m 0644 "${TAR_TMPDIR}/subman.service" /usr/lib/systemd/system/subman.service
  install -m 0755 "${TAR_TMPDIR}/xray-resync-hook.sh" /usr/share/subman/xray-resync-hook.sh
  install -m 0644 "${TAR_TMPDIR}/xray-resync-dropin.conf" /usr/share/subman/xray-resync-dropin.conf

  if [[ ! -f /etc/subman/config.yaml ]]; then
    install -m 0640 -o root -g subman "${TAR_TMPDIR}/config.example.yaml" /etc/subman/config.yaml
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
