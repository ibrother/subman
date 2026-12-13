<div align="center">

# subman

**面向 Xray-core 与 Mihomo 的后量子 `age`（`mlkem768-x25519`）加密节点管理后台**

[![CI](https://github.com/ibrother/subman/actions/workflows/ci.yml/badge.svg)](https://github.com/ibrother/subman/actions/workflows/ci.yml)
[![Release](https://github.com/ibrother/subman/actions/workflows/release.yml/badge.svg)](https://github.com/ibrother/subman/actions/workflows/release.yml)
[![Latest Release](https://img.shields.io/github/v/release/ibrother/subman?label=release&color=0ea5e9)](https://github.com/ibrother/subman/releases/latest)
[![Go](https://img.shields.io/github/go-mod/go-version/ibrother/subman?logo=go&logoColor=white&color=00add8)](go.mod)
[![License](https://img.shields.io/github/license/ibrother/subman?color=64748b)](LICENSE)

[![Debian 13](https://img.shields.io/badge/Debian-13%20(trixie)-A81D33?logo=debian&logoColor=white)](https://ibrother.github.io/subman/)
[![Ubuntu 24.04](https://img.shields.io/badge/Ubuntu-24.04%20LTS%20(noble)-E95420?logo=ubuntu&logoColor=white)](https://ibrother.github.io/subman/)
[![Ubuntu 26.04](https://img.shields.io/badge/Ubuntu-26.04%20LTS%20(resolute)-E95420?logo=ubuntu&logoColor=white)](https://ibrother.github.io/subman/)
[![Fedora 45](https://img.shields.io/badge/Fedora-45%20(fc45)-51A2DA?logo=fedora&logoColor=white)](https://ibrother.github.io/subman/)
[![Linux Tarball](https://img.shields.io/badge/Linux-tar.gz-334155?logo=linux&logoColor=white)](https://github.com/ibrother/subman/releases/latest)

[![amd64](https://img.shields.io/badge/Arch-amd64%20(x86__64)-0f172a?logo=intel&logoColor=white)](https://github.com/ibrother/subman/releases/latest)
[![arm64](https://img.shields.io/badge/Arch-arm64%20(aarch64)-0f172a?logo=arm&logoColor=white)](https://github.com/ibrother/subman/releases/latest)
[![Crypto](https://img.shields.io/badge/age-mlkem768--x25519%20(age1pq1)-059669?logo=letsencrypt&logoColor=white)](#核心特性与安全边界)
[![Auth](https://img.shields.io/badge/Auth-Cloudflare%20Access%20JWT-F38020?logo=cloudflare&logoColor=white)](#2-cloudflare-tunnel--access-配置清单)

[一键安装](#安装方式支持-amd64--arm64) · [在线软件源](https://ibrother.github.io/subman/) · [Releases](https://github.com/ibrother/subman/releases) · [Xray 配置](#1-xray-core-服务端配置要求) · [CF Access 配置](#2-cloudflare-tunnel--access-配置清单)

</div>

---

将服务端 **Xray-core** 节点按用户动态注入 UUID，并使用用户本地生成的 **后量子 `age`（`mlkem768-x25519`，`age1pq1...`）多设备公钥** 加密为 Mihomo `proxy-providers` 节点列表的轻量单二进制管理后台。

## 核心特性与安全边界

- **强制后量子加密（`mlkem768-x25519`）**：使用与 Mihomo 同源的 `filippo.io/age` 官方实现，仅接受 `age1pq1...` 公钥；支持单用户绑定多台设备公钥（Multi-Recipient）；前后端双层拦截误粘贴的 `AGE-SECRET-KEY-*` 私钥，不落库不记日志。
- **零泄露订阅端点 `/sub/{token}`**：仅输出 ASCII Armor 密文 `proxies:` 节点列表，绝不信任客户端 `X-Age-Public-Key` 请求头，不返回明文 `Subscription-Userinfo` 响应头；Token 无效、用户被禁用或未绑定任何公钥时统一返回空 `404`；访问日志自动脱敏为 `/sub/[redacted]`。
- **Cloudflare Access + Tunnel 边缘隐身**：面板仅监听 `127.0.0.1:8080`，后端拉取 CF JWKS 强验签 `Cf-Access-Jwt-Assertion` JWT；管理员由 `ADMIN_EMAILS` 种子超管指定（不可被降级或禁用），并支持后台提权协管员；首次通过 CF Access 白名单登录自动 JIT 开号并实时同步进 Xray。
- **纯 gRPC 同步、不碰 Xray 配置文件**：支持 VLESS（含 `flow`）与 VMess；面板 SQLite (WAL) 为唯一真相源，启动全量回放 + 每 15s 自动对账自愈（保留 `config.json` 中非 `u_*` 静态用户）+ `/internal/resync` 仅回环重启钩子；每 60s 原子拉取 `QueryStats(reset=true)` 累加落盘，优雅退出前自动刷盘；管理员页支持实时查看 Xray 在线用户与活跃 IP（`GetStatsOnlineIpList`）。
- **单二进制零依赖部署**：Go + 纯 Go SQLite（`CGO_ENABLED=0`）+ `embed.FS` 内嵌 React/Tailwind 前端，支持多 VPS `servers` 扩展。

---

## 安装方式（支持 `amd64` / `arm64`）

### 方式 1：一键安装脚本（推荐）

自动识别 **Debian 13 (`trixie`)**、**Ubuntu 24.04 LTS (`noble`)**、**Ubuntu 26.04 LTS (`resolute`)**、**Fedora 45** 并配置 GPG 签名官方源安装；其他发行版自动回退到 SHA-256 校验的 Tar 包安装：

```bash
curl -fsSL https://ibrother.github.io/subman/install.sh | sudo bash
```

强制使用 Tar 包安装（支持指定历史版本）：

```bash
curl -fsSL https://ibrother.github.io/subman/install.sh | sudo bash -s -- --method tar
# 指定版本：
curl -fsSL https://ibrother.github.io/subman/install.sh | sudo bash -s -- --method tar --version 0.1.0
```

### 方式 2：手动配置 APT 源（Debian 13 / Ubuntu 24.04 / Ubuntu 26.04）

```bash
# 1. 导入 GPG 公钥
curl -fsSL https://ibrother.github.io/subman/subman-archive-keyring.gpg \
  | sudo tee /usr/share/keyrings/subman-archive-keyring.gpg >/dev/null

# 2. 写入 DEB822 源（SUITE 按系统选 trixie / noble / resolute）
SUITE="$(. /etc/os-release && echo "${VERSION_CODENAME}")"
sudo tee /etc/apt/sources.list.d/subman.sources >/dev/null <<EOF
Types: deb
URIs: https://ibrother.github.io/subman/apt
Suites: ${SUITE}
Components: main
Signed-By: /usr/share/keyrings/subman-archive-keyring.gpg
EOF

# 3. 安装
sudo apt-get update && sudo apt-get install -y subman
```

### 方式 3：手动配置 DNF 源（Fedora 45）

```bash
sudo rpm --import https://ibrother.github.io/subman/gpg.asc
sudo curl -fsSL https://ibrother.github.io/subman/subman.repo -o /etc/yum.repos.d/subman.repo
sudo dnf install -y subman
```

### 方式 4：手动下载 Tar 包安装

从 [在线 Tar 源](https://ibrother.github.io/subman/tar/) 或 [GitHub Releases](https://github.com/ibrother/subman/releases) 下载对应架构的 `subman_<version>_linux_<amd64|arm64>.tar.gz` 并校验 `SHA256SUMS.txt` 后，将 `subman` 放入 `/usr/bin/subman`、`subman.service` 放入 `/usr/lib/systemd/system/`、`config.example.yaml` 放入 `/etc/subman/config.yaml` 即可。

---

## 快速构建（从源码）

```bash
make build
# 产物：bin/subman
```

### 本地开发调试（免 Cloudflare Access）

```bash
export DEV_AUTH_EMAIL="you@example.com"
export ADMIN_EMAILS="you@example.com"
export LISTEN_ADDR="127.0.0.1:8080"
export DB_PATH="./data/dev.db"
./bin/subman
```

> 本地开发模式下可通过请求头 `X-Dev-User-Email: friend@example.com` 模拟普通用户；非回环监听地址将自动拒绝启动 `DEV_AUTH_EMAIL` 模式。

---

## 1. Xray-core 服务端配置要求

只需在现有 Xray `config.json` 中开启 `stats`、`policy` 与本机 `127.0.0.1:10085` 的 `api` 入站（业务入站的 `clients` 可留空，由面板启动时自动回放）：

```json
{
  "stats": {},
  "api": {
    "tag": "api",
    "listen": "127.0.0.1:10085",
    "services": ["HandlerService", "StatsService"]
  },
  "policy": {
    "levels": {
      "0": {
        "statsUserUplink": true,
        "statsUserDownlink": true,
        "statsUserOnline": true
      }
    },
    "system": {
      "statsInboundUplink": true,
      "statsInboundDownlink": true
    }
  }
}
```

## 2. Cloudflare Tunnel + Access 配置清单

1. **Cloudflare Tunnel**：将公网域名（例如 `panel.example.com`）指向本机 `http://127.0.0.1:8080`。
2. **Access Application #1（保护面板）**：
   - Domain：`panel.example.com`
   - Policy Action：`Allow`，Include 选择白名单邮箱（Email OTP）或 GitHub 登录邮箱。
   - 复制该 Application 的 **Audience (AUD) Tag** 填入 `cf_access_audience`，Team Domain 填入 `cf_access_team_domain`。
3. **Access Application #2（放行 Mihomo 加密订阅拉取）**：
   - Domain：`panel.example.com`，Path：`sub/*`
   - Policy Action：`Bypass` → Include：`Everyone`
   - 说明：`/sub/{token}` 采用**双重鉴权 + 单设备定向加密**——必须同时满足合法 URL Token、允许的 `User-Agent` 前缀（默认 `mihomo` / `clash`）以及该设备专属 `Authorization: Bearer smk_...` 凭据（数据库仅存 SHA-256 哈希），仅用匹配到的那 1 把 `age1pq1...` 公钥加密下发，任意不匹配一律返回空 `404`。
4. **Cloudflare WAF Custom Rule（强烈推荐 · 边缘直接拦截无效订阅请求）**：
   - 在 Cloudflare Dashboard → **Security → WAF → Custom rules** 新增 1 条免费规则，将缺少设备凭据或非预期 UA 的 `/sub/*` 请求在边缘直接丢弃，不触达源站 VPS：
   - **Expression**：
     ```text
     (starts_with(http.request.uri.path, "/sub/") and (not any(lower(http.request.headers["authorization"][*]) starts_with "bearer smk_") or (not starts_with(lower(http.user_agent), "mihomo") and not starts_with(lower(http.user_agent), "clash"))))
     ```
   - **Action**：`Block`（付费计划可选 Custom Response `404` 空响应体）

## 3. systemd 部署（源码手工安装）

```bash
sudo useradd -r -s /usr/sbin/nologin subman
sudo mkdir -p /etc/subman /var/lib/subman
sudo chown subman:subman /var/lib/subman

sudo install -m 0755 bin/subman /usr/bin/subman
sudo install -m 0640 -o root -g subman deploy/config.example.yaml /etc/subman/config.yaml
# 编辑 /etc/subman/config.yaml 填入 CF Access 与 ADMIN_EMAILS

sudo install -m 0644 deploy/systemd/subman.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now subman

# 可选：配置 Xray 重启零延迟回放钩子
sudo install -m 0755 deploy/systemd/xray-resync-hook.sh /usr/share/subman/xray-resync-hook.sh
sudo mkdir -p /etc/systemd/system/xray.service.d
sudo install -m 0644 deploy/systemd/xray-resync-dropin.conf /etc/systemd/system/xray.service.d/resync-panel.conf
sudo systemctl daemon-reload
```

## 4. Docker 部署

```bash
docker build -f deploy/Dockerfile -t subman:latest .
docker run -d --name subman \
  --network host \
  -v /var/lib/subman:/data \
  -e LISTEN_ADDR=127.0.0.1:8080 \
  -e BASE_URL=https://panel.example.com \
  -e ADMIN_EMAILS=you@example.com \
  -e CF_ACCESS_TEAM_DOMAIN=your-team.cloudflareaccess.com \
  -e CF_ACCESS_AUDIENCE=your-aud-tag \
  -e DEFAULT_XRAY_GRPC_ADDR=127.0.0.1:10085 \
  subman:latest
```
