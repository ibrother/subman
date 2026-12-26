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
      rm -f "${dir}/${checksum_prefix}${ver}.txt" "${dir}/${checksum_prefix}${ver}.txt.asc"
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
cp -f "${DIST_DIR}"/subman-agent_"${VERSION}"_linux_*.tar.gz "${GH_PAGES_DIR}/tar/"
(
  cd "${GH_PAGES_DIR}/tar"
  LC_ALL=C sha256sum subman_"${VERSION}"_linux_*.tar.gz subman-agent_"${VERSION}"_linux_*.tar.gz | sort -k2 > "SHA256SUMS-${VERSION}.txt"
)
gpg_sign detach "${GH_PAGES_DIR}/tar/SHA256SUMS-${VERSION}.txt" "${GH_PAGES_DIR}/tar/SHA256SUMS-${VERSION}.txt.asc"
prune_by_version "${GH_PAGES_DIR}/tar" 'subman_*_linux_*.tar.gz' 's/^subman_(.+)_linux_[^_]+\.tar\.gz$/\1/' 'SHA256SUMS-'
prune_by_version "${GH_PAGES_DIR}/tar" 'subman-agent_*_linux_*.tar.gz' 's/^subman-agent_(.+)_linux_[^_]+\.tar\.gz$/\1/'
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
  cp -f "${DIST_DIR}"/subman-agent_"${VERSION}"-1+"${suffix}"_*.deb "${pool_dir}/"

  prune_by_version "${pool_dir}" 'subman_*_*.deb' 's/^subman_(.+)-1\+[^_]+_[^_]+\.deb$/\1/'
  prune_by_version "${pool_dir}" 'subman-agent_*_*.deb' 's/^subman-agent_(.+)-1\+[^_]+_[^_]+\.deb$/\1/'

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
  cp -f "${DIST_DIR}"/subman-agent-"${VERSION}"-1.fc"${FEDORA_VER}"."${rpm_arch}".rpm "${rpm_dir}/"

  prune_by_version "${rpm_dir}" "subman-[0-9]*-1.fc${FEDORA_VER}.${rpm_arch}.rpm" "s/^subman-([0-9].*)-1\.fc${FEDORA_VER}\.${rpm_arch}\.rpm$/\1/"
  prune_by_version "${rpm_dir}" "subman-agent-[0-9]*-1.fc${FEDORA_VER}.${rpm_arch}.rpm" "s/^subman-agent-([0-9].*)-1\.fc${FEDORA_VER}\.${rpm_arch}\.rpm$/\1/"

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
  -e "s|__GPG_KEY_FPR__|${GPG_KEY_ID}|g" \
  packaging/install.sh > "${GH_PAGES_DIR}/install.sh"
if grep -qE '__[A-Z0-9_]+__' "${GH_PAGES_DIR}/install.sh"; then
  echo "::error::Unrendered template placeholder found in ${GH_PAGES_DIR}/install.sh" >&2
  exit 1
fi
rendered_fpr="$(bash -c 'set -euo pipefail; eval "$(sed "/^usage()/q" "$1" | sed "\$d")"; printf "%s" "${GPG_KEY_FPR}"' _ "${GH_PAGES_DIR}/install.sh")"
if [[ "${rendered_fpr}" != "$(printf '%s' "${GPG_KEY_ID}" | tr '[:lower:]' '[:upper:]')" ]]; then
  echo "::error::Rendered gh-pages install.sh GPG_KEY_FPR mismatch (got '${rendered_fpr}', want '${GPG_KEY_ID}')" >&2
  exit 1
fi
chmod 0755 "${GH_PAGES_DIR}/install.sh"
gpg_sign detach "${GH_PAGES_DIR}/install.sh" "${GH_PAGES_DIR}/install.sh.asc"

# 6. Generate dual-theme gh-pages landing page (Light: Quartz & Deep Emerald / Dark: Obsidian & Emerald)
kept_tars="$(find "${GH_PAGES_DIR}/tar" -maxdepth 1 -type f \( -name 'subman_*_linux_*.tar.gz' -o -name 'subman-agent_*_linux_*.tar.gz' \) -printf '%f\n' | sort -V)"
tar_links=""
while IFS= read -r fname; do
  [[ -z "${fname}" ]] && continue
  tar_links="${tar_links}<li><a href=\"${PAGES_BASE_URL}/tar/${fname}\"><code>${fname}</code></a></li>"
done <<< "${kept_tars}"

cat > "${GH_PAGES_DIR}/index.html" <<EOF
<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width,initial-scale=1" />
  <title>subman · Package Repository</title>
  <script>
    (function () {
      try {
        var saved = localStorage.getItem('subman-theme');
        var dark = saved ? saved === 'dark' : window.matchMedia('(prefers-color-scheme: dark)').matches;
        document.documentElement.classList.toggle('dark', dark);
      } catch (e) {}
    })();
  </script>
  <style>
    :root {
      --bg: #f6f8f7;
      --surface: #ffffff;
      --subtle: #fafcfb;
      --border: #e2e8e5;
      --text: #0f172a;
      --muted: #64748b;
      --accent: #047857;
      --accent-soft: rgba(4, 120, 87, 0.09);
      --accent-border: rgba(4, 120, 87, 0.24);
      --ok: #059669;
      --ok-soft: rgba(5, 150, 105, 0.1);
      --shadow: 0 1px 2px rgba(15, 23, 42, 0.05);
      /* GitHub Light syntax tokens */
      --gh-fg: #24292f;
      --gh-kw: #cf222e;
      --gh-cmd: #953800;
      --gh-flag: #0550ae;
      --gh-str: #0a3069;
    }
    .dark {
      --bg: #09090b;
      --surface: #121215;
      --subtle: #18181c;
      --border: #27272a;
      --text: #fafafa;
      --muted: #a1a1aa;
      --accent: #10b981;
      --accent-soft: rgba(16, 185, 129, 0.13);
      --accent-border: rgba(16, 185, 129, 0.32);
      --ok: #34d399;
      --ok-soft: rgba(16, 185, 129, 0.13);
      --shadow: 0 1px 3px rgba(0, 0, 0, 0.45);
      /* GitHub Dark syntax tokens */
      --gh-fg: #c9d1d9;
      --gh-kw: #ff7b72;
      --gh-cmd: #ffa657;
      --gh-flag: #79c0ff;
      --gh-str: #a5d6ff;
    }
    * { box-sizing: border-box; }
    html { scrollbar-gutter: stable; overflow-x: clip; }
    body {
      margin: 0;
      overflow-x: clip;
      background: var(--bg);
      color: var(--text);
      font-family: ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
      line-height: 1.6;
      transition: background-color 150ms ease, color 150ms ease;
    }
    .wrap { max-width: 920px; margin: 0 auto; padding: 36px 20px 64px; }
    header {
      display: flex;
      flex-wrap: wrap;
      align-items: center;
      justify-content: space-between;
      gap: 16px;
      margin-bottom: 28px;
      padding-bottom: 20px;
      border-bottom: 1px solid var(--border);
    }
    .brand { display: flex; align-items: center; gap: 12px; }
    .logo {
      width: 40px; height: 40px; border-radius: 10px;
      background: var(--accent-soft); border: 1px solid var(--accent-border);
      color: var(--accent); display: grid; place-items: center; font-weight: 800; font-size: 18px;
    }
    h1 { margin: 0; font-size: 22px; letter-spacing: -0.02em; }
    .subtitle { margin: 2px 0 0; font-size: 13px; color: var(--muted); }
    .pills { display: flex; flex-wrap: wrap; gap: 6px; margin-top: 10px; }
    .pill {
      display: inline-flex; align-items: center; gap: 4px;
      padding: 2px 9px; border-radius: 999px; font-size: 11px; font-weight: 600;
      background: var(--subtle); border: 1px solid var(--border); color: var(--muted);
    }
    .pill.accent { background: var(--accent-soft); border-color: var(--accent-border); color: var(--accent); }
    .pill.ok { background: var(--ok-soft); border-color: transparent; color: var(--ok); }
    .actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
    .btn {
      display: inline-flex; align-items: center; gap: 6px;
      padding: 7px 12px; border-radius: 8px; font-size: 12px; font-weight: 500;
      background: var(--surface); border: 1px solid var(--border); color: var(--text);
      text-decoration: none; cursor: pointer; transition: border-color 120ms ease;
    }
    .btn:hover { border-color: var(--accent); }
    .grid { display: grid; gap: 16px; grid-template-columns: repeat(auto-fit, minmax(min(100%, 280px), 1fr)); }
    .card {
      background: var(--surface); border: 1px solid var(--border);
      border-radius: 12px; padding: 20px; box-shadow: var(--shadow);
      margin-bottom: 16px; min-width: 0;
    }
    @media (max-width: 640px) {
      .wrap { padding: 20px 14px 48px; }
      .card { padding: 16px; }
      h1 { font-size: 19px; }
      pre { font-size: 11px; padding: 12px 62px 12px 12px; }
    }
    .card h2 { margin: 0 0 6px; font-size: 15px; }
    .card p { margin: 0 0 12px; font-size: 13px; color: var(--muted); }
    .code-wrap { position: relative; }
    pre {
      margin: 0; padding: 14px 72px 14px 14px; border-radius: 8px;
      background: var(--subtle); border: 1px solid var(--border);
      overflow-x: auto; font-size: 12px; color: var(--gh-fg);
    }
    .tok-cmd { color: var(--gh-cmd); }
    .tok-flag { color: var(--gh-flag); }
    .tok-str { color: var(--gh-str); }
    .tok-kw { color: var(--gh-kw); }
    code { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; }
    .copy-btn {
      position: absolute; top: 8px; right: 8px;
      padding: 4px 10px; font-size: 11px; border-radius: 6px;
      background: var(--surface); border: 1px solid var(--border); color: var(--text);
      cursor: pointer;
    }
    .copy-btn:hover { border-color: var(--accent); color: var(--accent); }
    ul { margin: 0; padding-left: 18px; font-size: 13px; }
    li { margin: 6px 0; }
    a { color: var(--accent); text-decoration: none; }
    a:hover { text-decoration: underline; }
    footer { margin-top: 28px; font-size: 12px; color: var(--muted); text-align: center; }
  </style>
</head>
<body>
  <div class="wrap">
    <header>
      <div>
        <div class="brand">
          <div class="logo">S</div>
          <div>
            <h1>subman 软件源</h1>
            <p class="subtitle">Xray-core 后量子 age (mlkem768-x25519) 加密节点管理后台 · 自动保留最近 ${KEEP_VERSIONS} 版</p>
          </div>
        </div>
        <div class="pills">
          <span class="pill accent">Latest v${VERSION}</span>
          <span class="pill ok">GPG Signed</span>
          <span class="pill ok">SLSA Provenance</span>
          <span class="pill">Debian 13 (trixie)</span>
          <span class="pill">Ubuntu 24.04 / 26.04 LTS</span>
          <span class="pill">Fedora ${FEDORA_VER}</span>
          <span class="pill">amd64 &amp; arm64</span>
        </div>
      </div>
      <div class="actions">
        <a class="btn" href="https://github.com/${REPO_SLUG}" target="_blank" rel="noreferrer">GitHub 仓库</a>
        <a class="btn" href="https://github.com/${REPO_SLUG}/releases" target="_blank" rel="noreferrer">Releases</a>
        <button class="btn" id="themeBtn" type="button">切换主题</button>
      </div>
    </header>

    <div class="card">
      <h2>一键安装（推荐）</h2>
      <p>自动识别 Debian 13、Ubuntu 24.04 / 26.04 LTS、Fedora ${FEDORA_VER} 并配置 GPG 签名源，其他 Linux 自动使用 SHA-256 校验的 Tar 包安装。</p>
      <div class="code-wrap">
        <pre><code id="cmd-auto"><span class="tok-cmd">curl</span> <span class="tok-flag">-fsSL</span> <span class="tok-str">${PAGES_BASE_URL}/install.sh</span> <span class="tok-kw">|</span> <span class="tok-cmd">sudo</span> <span class="tok-cmd">bash</span></code></pre>
        <button class="copy-btn" data-copy="cmd-auto" type="button">复制</button>
      </div>
    </div>

    <div class="card">
      <h2>强制使用 Tar 包安装</h2>
      <p>适用于任意 Linux（amd64 / arm64），自动校验 SHA-256 并配置 systemd 服务，不覆盖已有 <code>/etc/subman/config.yaml</code>。</p>
      <div class="code-wrap">
        <pre><code id="cmd-tar"><span class="tok-cmd">curl</span> <span class="tok-flag">-fsSL</span> <span class="tok-str">${PAGES_BASE_URL}/install.sh</span> <span class="tok-kw">|</span> <span class="tok-cmd">sudo</span> <span class="tok-cmd">bash</span> <span class="tok-flag">-s</span> <span class="tok-kw">--</span> <span class="tok-flag">--method</span> <span class="tok-str">tar</span></code></pre>
        <button class="copy-btn" data-copy="cmd-tar" type="button">复制</button>
      </div>
    </div>

    <div class="grid">
      <div class="card">
        <h2>GPG 公钥与源配置</h2>
        <ul>
          <li>ASCII Armor 公钥：<a href="${PAGES_BASE_URL}/gpg.asc"><code>gpg.asc</code></a></li>
          <li>APT Binary Keyring：<a href="${PAGES_BASE_URL}/subman-archive-keyring.gpg"><code>subman-archive-keyring.gpg</code></a></li>
          <li>Fedora ${FEDORA_VER} DNF Repo：<a href="${PAGES_BASE_URL}/subman.repo"><code>subman.repo</code></a></li>
          <li>安装脚本源码：<a href="${PAGES_BASE_URL}/install.sh"><code>install.sh</code></a> · <a href="${PAGES_BASE_URL}/install.sh.asc"><code>install.sh.asc</code></a></li>
        </ul>
      </div>

      <div class="card">
        <h2>当前源内 Tar 包（最近 ${KEEP_VERSIONS} 版）</h2>
        <ul>${tar_links}</ul>
      </div>
    </div>

    <footer>subman · Quartz &amp; Deep Emerald (Light) / Obsidian &amp; Emerald (Dark)</footer>
  </div>

  <script>
    (function () {
      var btn = document.getElementById('themeBtn');
      function syncLabel() {
        btn.textContent = document.documentElement.classList.contains('dark') ? '☀ 浅色主题' : '☾ 暗色主题';
      }
      syncLabel();
      btn.addEventListener('click', function () {
        var dark = !document.documentElement.classList.contains('dark');
        document.documentElement.classList.toggle('dark', dark);
        try { localStorage.setItem('subman-theme', dark ? 'dark' : 'light'); } catch (e) {}
        syncLabel();
      });
      document.querySelectorAll('[data-copy]').forEach(function (el) {
        el.addEventListener('click', function () {
          var target = document.getElementById(el.getAttribute('data-copy'));
          if (!target) return;
          navigator.clipboard.writeText(target.textContent || '').then(function () {
            el.textContent = '已复制';
            setTimeout(function () { el.textContent = '复制'; }, 1600);
          });
        });
      });
    })();
  </script>
</body>
</html>
EOF

echo "Published subman v${VERSION} to ${GH_PAGES_DIR} (retaining latest ${KEEP_VERSIONS} versions)"
