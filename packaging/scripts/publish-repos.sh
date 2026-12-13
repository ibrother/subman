#!/usr/bin/env bash
set -euo pipefail

# Publishes APT (Debian 13 trixie, Ubuntu 24.04 noble, Ubuntu 26.04 resolute),
# RPM (Fedora 45), tarballs, GPG public keys, and install.sh into GH_PAGES_DIR,
# retaining strictly the latest KEEP_VERSIONS (default: 2) versions per repo.

GH_PAGES_DIR="${GH_PAGES_DIR:?GH_PAGES_DIR is required}"
DIST_DIR="${DIST_DIR:?DIST_DIR is required}"
VERSION="${VERSION:?VERSION is required}"
PAGES_BASE_URL="${PAGES_BASE_URL:?PAGES_BASE_URL is required}"
REPO_SLUG="${REPO_SLUG:-ibrother/subman}"
FEDORA_VER="${FEDORA_VER:-45}"
KEEP_VERSIONS="${KEEP_VERSIONS:-2}"
GPG_KEY_ID="${GPG_KEY_ID:?GPG_KEY_ID is required}"
GPG_PASSPHRASE="${GPG_PASSPHRASE:-}"

PAGES_BASE_URL="${PAGES_BASE_URL%/}"

gpg_sign() {
  local mode="$1"
  local input="$2"
  local output="$3"
  local args=(--batch --yes --pinentry-mode loopback --digest-algo SHA256 --local-user "${GPG_KEY_ID}")
  if [[ "${mode}" == "detach" ]]; then
    args+=(--armor --detach-sign)
  elif [[ "${mode}" == "clearsign" ]]; then
    args+=(--clearsign)
  else
    echo "unsupported gpg_sign mode: ${mode}" >&2
    exit 1
  fi
  if [[ -n "${GPG_PASSPHRASE}" ]]; then
    printf '%s' "${GPG_PASSPHRASE}" | gpg "${args[@]}" --passphrase-fd 0 --output "${output}" "${input}"
  else
    gpg "${args[@]}" --output "${output}" "${input}"
  fi
}

# Keep only the latest KEEP_VERSIONS semantic versions in a directory.
# Args: <dir> <glob_pattern> <sed_version_extractor> [extra_prefix_for_checksum_files]
prune_by_version() {
  local dir="$1"
  local pattern="$2"
  local sed_expr="$3"
  local checksum_prefix="${4:-}"

  [[ -d "${dir}" ]] || return 0

  mapfile -t all_versions < <(
    find "${dir}" -maxdepth 1 -type f -name "${pattern}" -printf '%f\n' \
      | sed -E "${sed_expr}" \
      | sort -uV
  )

  local total="${#all_versions[@]}"
  if (( total <= KEEP_VERSIONS )); then
    return 0
  fi

  local remove_count=$(( total - KEEP_VERSIONS ))
  local i ver
  for (( i = 0; i < remove_count; i++ )); do
    ver="${all_versions[$i]}"
    echo "Pruning old version ${ver} from ${dir}"
    find "${dir}" -maxdepth 1 -type f -name "${pattern}" -printf '%f\n' | while IFS= read -r fname; do
      local fver
      fver="$(printf '%s\n' "${fname}" | sed -E "${sed_expr}")"
      if [[ "${fver}" == "${ver}" ]]; then
        rm -f "${dir}/${fname}"
      fi
    done
    if [[ -n "${checksum_prefix}" ]]; then
      rm -f "${dir}/${checksum_prefix}${ver}.txt"
    fi
  done
}

mkdir -p "${GH_PAGES_DIR}"
touch "${GH_PAGES_DIR}/.nojekyll"

# 1. Export GPG public keys (ASCII armor + binary keyring for Debian/Ubuntu Signed-By)
gpg --batch --yes --armor --export "${GPG_KEY_ID}" > "${GH_PAGES_DIR}/gpg.asc"
gpg --batch --yes --export "${GPG_KEY_ID}" > "${GH_PAGES_DIR}/subman-archive-keyring.gpg"

# 2. Copy tarballs & prune to latest KEEP_VERSIONS
mkdir -p "${GH_PAGES_DIR}/tar"
cp -f "${DIST_DIR}"/subman_"${VERSION}"_linux_*.tar.gz "${GH_PAGES_DIR}/tar/"
(
  cd "${GH_PAGES_DIR}/tar"
  sha256sum subman_"${VERSION}"_linux_*.tar.gz > "SHA256SUMS-${VERSION}.txt"
)
prune_by_version "${GH_PAGES_DIR}/tar" 'subman_*_linux_*.tar.gz' 's/^subman_(.+)_linux_[^_]+\.tar\.gz$/\1/' 'SHA256SUMS-'
printf '%s\n' "${VERSION}" > "${GH_PAGES_DIR}/tar/latest.txt"

# 3. Copy .deb packages into per-distro APT pools, prune to KEEP_VERSIONS, rebuild signed metadata
declare -A SUITE_SUFFIX=(
  [trixie]="deb13"
  [noble]="ubuntu24.04"
  [resolute]="ubuntu26.04"
)

for suite in trixie noble resolute; do
  suffix="${SUITE_SUFFIX[$suite]}"
  pool_dir="${GH_PAGES_DIR}/apt/pool/${suite}/main/s/subman"
  mkdir -p "${pool_dir}"
  cp -f "${DIST_DIR}"/subman_"${VERSION}"-1+"${suffix}"_*.deb "${pool_dir}/"

  prune_by_version "${pool_dir}" 'subman_*_*.deb' 's/^subman_([^-]+)-.*$/\1/'

  for arch in amd64 arm64; do
    bin_dir="${GH_PAGES_DIR}/apt/dists/${suite}/main/binary-${arch}"
    mkdir -p "${bin_dir}"
    (
      cd "${GH_PAGES_DIR}/apt"
      dpkg-scanpackages --multiversion --arch "${arch}" "pool/${suite}/main/s/subman" > "dists/${suite}/main/binary-${arch}/Packages"
      gzip -9nc "dists/${suite}/main/binary-${arch}/Packages" > "dists/${suite}/main/binary-${arch}/Packages.gz"
    )
  done

  dist_dir="${GH_PAGES_DIR}/apt/dists/${suite}"
  rm -f "${dist_dir}/Release" "${dist_dir}/Release.gpg" "${dist_dir}/InRelease"
  (
    cd "${GH_PAGES_DIR}/apt"
    apt-ftparchive \
      -o APT::FTPArchive::Release::Origin="subman" \
      -o APT::FTPArchive::Release::Label="subman" \
      -o APT::FTPArchive::Release::Suite="${suite}" \
      -o APT::FTPArchive::Release::Codename="${suite}" \
      -o APT::FTPArchive::Release::Architectures="amd64 arm64" \
      -o APT::FTPArchive::Release::Components="main" \
      -o APT::FTPArchive::Release::Description="subman APT repository (${suite})" \
      release "dists/${suite}" > "dists/${suite}/Release"
  )
  gpg_sign detach "${dist_dir}/Release" "${dist_dir}/Release.gpg"
  gpg_sign clearsign "${dist_dir}/Release" "${dist_dir}/InRelease"
done

# 4. Copy .rpm packages for Fedora, prune to KEEP_VERSIONS, rebuild signed repodata
for rpm_arch in x86_64 aarch64; do
  rpm_dir="${GH_PAGES_DIR}/rpm/fedora/${FEDORA_VER}/${rpm_arch}"
  mkdir -p "${rpm_dir}"
  cp -f "${DIST_DIR}"/subman-"${VERSION}"-1.fc"${FEDORA_VER}"."${rpm_arch}".rpm "${rpm_dir}/"

  prune_by_version "${rpm_dir}" "subman-*-1.fc${FEDORA_VER}.${rpm_arch}.rpm" "s/^subman-([^-]+)-1\.fc${FEDORA_VER}\.${rpm_arch}\.rpm$/\1/"

  rm -rf "${rpm_dir}/repodata"
  createrepo_c --no-database "${rpm_dir}"
  gpg_sign detach "${rpm_dir}/repodata/repomd.xml" "${rpm_dir}/repodata/repomd.xml.asc"
done

# 5. Publish DNF .repo file and install.sh
cat > "${GH_PAGES_DIR}/subman.repo" <<EOF
[subman]
name=subman repository for Fedora ${FEDORA_VER} (\$basearch)
baseurl=${PAGES_BASE_URL}/rpm/fedora/${FEDORA_VER}/\$basearch/
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=${PAGES_BASE_URL}/gpg.asc
EOF

sed \
  -e "s|__PAGES_BASE_URL__|${PAGES_BASE_URL}|g" \
  -e "s|__REPO_SLUG__|${REPO_SLUG}|g" \
  -e "s|__FEDORA_VER__|${FEDORA_VER}|g" \
  packaging/install.sh > "${GH_PAGES_DIR}/install.sh"
chmod 0755 "${GH_PAGES_DIR}/install.sh"

# 6. Generate clean gh-pages landing page
kept_tars="$(find "${GH_PAGES_DIR}/tar" -maxdepth 1 -type f -name 'subman_*_linux_*.tar.gz' -printf '%f\n' | sort -V)"
cat > "${GH_PAGES_DIR}/index.html" <<EOF
<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width,initial-scale=1" />
  <title>subman Package Repository</title>
  <style>
    body{font-family:ui-sans-serif,system-ui,sans-serif;max-width:860px;margin:40px auto;padding:0 20px;background:#0f172a;color:#e2e8f0;line-height:1.6}
    h1,h2{color:#38bdf8}
    pre{background:#020617;border:1px solid #1e293b;border-radius:8px;padding:14px;overflow:auto;color:#a5f3fc}
    code{font-family:ui-monospace,monospace}
    a{color:#38bdf8}
    .badge{display:inline-block;padding:2px 8px;border-radius:999px;background:#1e293b;font-size:12px;margin-left:8px}
  </style>
</head>
<body>
  <h1>subman 软件包与安装源 <span class="badge">Latest: v${VERSION}</span></h1>
  <p>自动保留最近 <strong>${KEEP_VERSIONS}</strong> 个版本 · 支持 <code>amd64</code> / <code>arm64</code> · 仓库：<a href="https://github.com/${REPO_SLUG}">${REPO_SLUG}</a></p>

  <h2>一键安装（自动识别 Debian 13 / Ubuntu 24.04 / Ubuntu 26.04 / Fedora ${FEDORA_VER} 或 Tar 包）</h2>
  <pre><code>curl -fsSL ${PAGES_BASE_URL}/install.sh | sudo bash</code></pre>

  <h2>强制使用 Tar 包安装</h2>
  <pre><code>curl -fsSL ${PAGES_BASE_URL}/install.sh | sudo bash -s -- --method tar</code></pre>

  <h2>GPG 公钥</h2>
  <ul>
    <li>ASCII Armor: <a href="${PAGES_BASE_URL}/gpg.asc">${PAGES_BASE_URL}/gpg.asc</a></li>
    <li>Binary Keyring (APT Signed-By): <a href="${PAGES_BASE_URL}/subman-archive-keyring.gpg">${PAGES_BASE_URL}/subman-archive-keyring.gpg</a></li>
  </ul>

  <h2>当前源内 Tar 包（最近 ${KEEP_VERSIONS} 版）</h2>
  <pre><code>${kept_tars}</code></pre>
</body>
</html>
EOF

echo "Published subman v${VERSION} to ${GH_PAGES_DIR} (retaining latest ${KEEP_VERSIONS} versions)"
