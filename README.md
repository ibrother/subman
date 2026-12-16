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
- **纯 gRPC 同步、不碰 Xray 配置文件**：支持 VLESS（含 `flow`）与 VMess；面板 SQLite (WAL) 为唯一真相源，启动全量回放 + 每 15s 自动对账自愈（保留 `config.json` 中非 `u_*` 静态用户）+ `/internal/resync` 仅回环重启钩子；每 60s 原子拉取 `QueryStats(reset=true)` 累加落盘，优雅退出前自动刷盘；管理员页支持实时查看 Xray 在线用户与活跃 IP（优先 `GetUsersStats` 单次批量拉取，逐级降级 `GetAllOnlineUsers` 过滤离线用户 → `GetStatsOnlineIpList` / `GetStatsOnline`）。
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
2. **创建 Service Token（用于 Mihomo 拉取订阅，推荐选 `Non-expiring` 永不过期）**：
   - 在 Cloudflare Zero Trust → **Access → Service Auth → Service Tokens** 创建一个 Token，保存 `Client ID` 和 `Client Secret`。
3. **Access Application #1（保护面板，仅人类白名单，不挂 Service Token）**：
   - **Domain**：`panel.example.com`
   - **Policy**：Action = `Allow`，Include 选择白名单邮箱（建议仅精确邮箱白名单，不放开公共邮箱域）。
   - **Authentication（推荐开启原生 Passkeys + 邮箱 OTP 并存）**：
     - 先在 Cloudflare Zero Trust → **Integrations → Identity providers → Add** 选择 **Passkeys**，勾选 **Automatically prompt on the login page**（`login_page_auto_prompt: true`）并保存；
     - 在本应用的 **Authentication** 同时勾选 `One-time PIN` 与 `Passkeys`；保持 **App Launcher** 可见性关闭且不自定义站点 Logo/标题，维持最高边缘隐蔽性；
     - 用户已登录后可点击面板顶栏「退出登录」或「密钥引导」页的「退出当前会话并前往绑定 Passkey」（跳转 `/cdn-cgi/access/logout`），在登录页点 `Sign in with a passkey` → `Don't have a passkey?`，经一次邮箱 OTP 验证即可绑定 Face ID / Touch ID / Windows Hello 或硬件密钥；
     - **设备遗失吊销**：直接在 Zero Trust 控制台 **User identity / User logs** 删除对应 Passkey，或通过 CLI `cf zero-trust users mfa authenticators delete <USER_ID> <AUTHENTICATOR_ID>` 吊销（无需在 `subman` 存放 Cloudflare API Token）。
   - 复制该 Application 的 **Audience (AUD) Tag** 填入 `cf_access_audience`，Team Domain 填入 `cf_access_team_domain`。
4. **Access Application #2（保护 `/sub/*`，仅挂 Service Token，推荐）**：
   - **Domain**：`panel.example.com`，**Path**：`sub/*`
   - **Policy**：Action = `Service Auth`，Include 选择第 2 步创建的 Service Token。
   - 复制该 Application 的 **Audience (AUD) Tag** 填入 `sub_cf_access_audience`，并将 Service Token 填入 `sub_cf_client_id` 与 `sub_cf_client_secret`。
   - **为什么推荐拆成 2 个 Application（零暴露面）**：
     - 未携带合法 Service Token 的外部请求在 **Cloudflare 边缘直接被拦下（403）**，连源站都碰不到；
     - Service Token 权限被严格锁定在 `/sub/*`：即使 Service Token 泄露，对方也**完全无法触达 `/`（前端静态页面）、`/healthz` 或 `/api/*`**；
     - Cloudflare 边缘会消费 `CF-Access-Client-Secret` 并向源站注入带签名的 `Cf-Access-Jwt-Assertion`（`common_name = Client ID`），`subman` 在 `/sub/{token}` 校验该 Service Token JWT；同时面板 `/api/*` 强制校验人类 `email` 声明，`/internal/resync` 拒绝所有带 `Cf-Ray` / `CF-Connecting-IP` / `X-Forwarded-For` 的代理请求；
     - 面板自动把 `CF-Access-Client-Id` / `CF-Access-Client-Secret` 填进 Mihomo YAML 片段，用户所有已绑定的 `age1pq1...` 设备公钥均可直接解密。
   - *（不配 Service Token 时也兼容 `sub/*` Bypass 模式；若希望单 Application 省事也可留空 `sub_cf_access_audience` 复用面板 AUD。）*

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
