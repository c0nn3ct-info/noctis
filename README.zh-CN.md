[English](./README.md) · [Русский](./README.ru.md) · [Español](./README.es.md) · [中文](./README.zh-CN.md) · [فارسی](./README.fa.md) · [العربية](./README.ar.md)

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./site/media/logo-dark.png">
    <img alt="Noctis" src="./site/media/logo-light.png" width="120">
  </picture>
</p>

<p align="center"><strong>支持 sing-box、xray-core、mihomo 的代理客户端</strong></p>
<p align="center"><em>把你自己的 VLESS、Trojan、Shadowsocks、WireGuard 服务器用起来——从浏览器里。</em></p>

<p align="center">
  <a href="https://chromewebstore.google.com/detail/noctis/nmhobajopepdpihahepaddpdifdcenpn"><img src="https://img.shields.io/chrome-web-store/v/nmhobajopepdpihahepaddpdifdcenpn?label=Chrome%20Web%20Store&color=4285F4" alt="Chrome Web Store"></a>
  <a href="./site/LICENSE.md"><img src="https://img.shields.io/badge/license-EULA-blue" alt="许可：EULA"></a>
  <a href="https://github.com/c0nn3ct-info/noctis"><img src="https://img.shields.io/badge/helper-MIT-green" alt="Helper: MIT"></a>
  <a href="https://noctis.c0nn3ct.info"><img src="https://img.shields.io/badge/site-noctis.c0nn3ct.info-7c3aed" alt="站点"></a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./site/media/demo-zh-dark.gif">
    <img alt="Noctis demo" src="./site/media/demo-zh-light.gif" width="720">
  </picture>
</p>

> [!IMPORTANT]
> Noctis 只路由它所在的浏览器，而不是整台机器——操作系统的其余部分仍走自己的连接。扩展在专有 EULA 下免费提供；本机组件开源（MIT）。

Noctis 是一款免费的代理客户端，支持 VLESS、VMess、Trojan、Shadowsocks、Hysteria2、TUIC、WireGuard 等协议。它保存你的服务器、订阅和路由规则，并为每台服务器启动所需的引擎。目前以 Chrome 扩展加本机组件的形式发布：扩展是控制面板，组件照看引擎。

## ✨ 功能

- **三个引擎，按服务器选用** — sing-box、xray-core 和 mihomo 一起提供，Noctis 为每台服务器挑选所需的那个：sing-box 能运行它读取的全部协议，xray-core 是唯一能构建 xhttp 的引擎，mihomo 与 sing-box 相同但少了 ShadowTLS。
- **从分享链接、二维码或订阅 URL 添加服务器** — 粘贴 `vless://`、`vmess://`、`trojan://`、`ss://`、`hysteria2://`、`tuic://`、`wireguard://`——或扫描二维码。订阅 URL 会按计划自动刷新。
- **按规则路由** — 按域名、GeoSite 或 GeoIP 匹配。每条规则可路由到代理、直连或拦截。
- **三种路由模式** — 全局模式让所有流量都走代理。规则模式只路由匹配项。直连模式完全绕过代理。
- **健康检查 + 自动故障转移** — 后台探测延迟；每台服务器可一键手动 ping。失效的服务器会自动从活动路由中剔除。
- **置顶服务器快捷列表** — 把三台收藏的服务器固定在弹窗顶部。无需打开完整面板即可切换活动服务器。
- **实时日志流** — 代理引擎的 stdout 和 stderr 直接流入扩展。无需离开浏览器即可诊断连接问题。
- **备份与迁移** — 服务器、订阅、配置和设置可导出为一个 JSON 文件，也能从该文件导入回来。单个路由配置还能单独存成文件，规则集因此可以在浏览器和机器之间搬运，无需重新录入。
- **WebRTC 泄漏防护** — 可选开关，阻止代理之外的 UDP，让 WebRTC 无法暴露你的真实 IP。
- **一条规则拦截广告和追踪器** — `category-ads-all` 系列就在 Geosite 字段的建议里。把它加进 Block 分组，配置就会丢弃广告和追踪流量。

## 🔌 支持的代理协议

`VLESS` · `VLESS Reality` · `VMess` · `Trojan` · `Shadowsocks` · `Hysteria/2` · `TUIC` · `WireGuard` · `AnyTLS` · `ShadowTLS` · `ShadowsocksR` · `AmneziaWG` · `Snell` · `Mieru` · `NaïveProxy` · `OpenVPN` · `SSH`

Noctis 支持 VLESS（包括 VLESS Reality）、VMess、Trojan、Shadowsocks、ShadowsocksR、Hysteria2、TUIC、WireGuard、AmneziaWG、AnyTLS、ShadowTLS、Snell、Mieru、NaïveProxy、SSH 和 OpenVPN（.ovpn 文件）。来自 V2Ray、Xray 和 3X-UI 面板的配置可直接使用——粘贴分享链接或订阅 URL，扩展会自动把它转换成相应引擎的配置。TLS、Reality 和 XTLS vision 流每个引擎都接受；xhttp 只有 xray-core 能构建。

## 🧩 工作原理

浏览器自己无法运行代理引擎。三个部分把工作分摊到沙箱边界两侧——而跨越边界的那个箭头是消息流动的唯一通道。

```
  Browser                                    你的机器
  ┌──────────────────┐  native messaging   ┌──────────────────┐
  │ Noctis 扩展      │ ◀─────────────────▶ │  noctis-host     │
  │ popup · panel    │   事件 · 日志       │ (本机组件)       │
  │ options          │                     └────────┬─────────┘
  └────────┬─────────┘                              │ 启动 · 配置
           │                                        ▼
           │                                ┌──────────────────┐
           │  Chrome proxy → SOCKS/HTTP     │   代理引擎       │
           └───────────────────────────────▶│                  │
                                            └────────┬─────────┘
                                                     │ 加密通道
                                                     ▼
                                            ┌──────────────────┐
                                            │   代理服务器     │
                                            └──────────────────┘
```

Noctis 同时提供 sing-box、xray-core 和 mihomo。一个小的本机组件在你的机器上照看引擎，Noctis 为每台服务器挑选所需的那个：sing-box 能运行 Noctis 读取的全部协议，xray-core 是唯一能构建 xhttp 的引擎，mihomo 与 sing-box 相同但少了 ShadowTLS。扩展只发送路由决策，从不发送原始流量。

## 🧭 路由规则

一个路由配置由三组规则和它们的检查顺序组成。配置页面的 **Evaluation order** 芯片显示当前顺序，可以拖动调整。

| 分组 | 命中后的行为 |
| --- | --- |
| **Direct** | 走本机真实连接，绕过代理。 |
| **Proxy** | 走当前生效的服务器。 |
| **Block** | 请求被丢弃。Noctis 显示自己的拦截页面，并写出命中的规则。 |

先命中先生效，因此顺序决定冲突的结果。默认顺序 `Direct → Proxy → Block` 下，同时出现在 Direct 和 Block 的主机走直连。

每个分组接受三类条目：**Domains**（`example.com`、`*.example.com`）、**Geosite**（类别名，例如 `youtube` 或 `ads`）、**Geoip**（国家代码，例如 `cn`，或 CIDR 网段）。

没有命中任何分组的流量走直连。分组只在 Rules 模式下生效：Global 让全部流量走代理，Direct 完全不使用代理。

### 什么时候往 Block 里加东西

Block 丢弃流量，而不是转发流量：广告和跟踪域名、遥测上报地址、不希望在这个浏览器里打开的站点。新建的配置是空的，Noctis 不会自己加规则。想拦掉广告，把 `category-ads-all` 系列加进 Block，Geosite 字段会把它列在建议里。如果某个页面被意外拦截，拦截页面会写出配置名和规则，并可以直接删除它。

## 📥 安装

Noctis 扩展需要在你的机器上运行一个小型本机组件。该本机组件负责管理代理引擎——sing-box、xray 或 mihomo——也就是真正执行代理的引擎。

### 开始之前

- 基于 Chromium 的浏览器，版本 120 或更新（Chrome、Chromium、Edge、Brave、Arc、Vivaldi、Opera、Yandex Browser、Helium）。
- 约 100 MB 的可用磁盘空间，用于本机组件和各代理引擎。
- 无需管理员 / root 权限——一切都安装到你的用户账户中。

### 安装扩展

从 [Chrome Web Store](https://chromewebstore.google.com/detail/noctis/nmhobajopepdpihahepaddpdifdcenpn) 安装 Noctis。安装后打开扩展——它会检测到本机组件缺失，并显示一个安装对话框，其中已为你的机器预填好一行命令。

### 运行本机组件安装程序

从扩展的本机组件设置窗口复制命令并粘贴到终端。扩展 ID 已自动填入，无需另行查找。命令如下：

本机组件源代码：<https://github.com/c0nn3ct-info/noctis>

**macOS**
```bash
curl -fsSL https://noctis.c0nn3ct.info/macos.sh | bash -s -- nmhobajopepdpihahepaddpdifdcenpn
```

**Linux**
```bash
curl -fsSL https://noctis.c0nn3ct.info/linux.sh | bash -s -- nmhobajopepdpihahepaddpdifdcenpn
```

**Windows (PowerShell)**
```powershell
$env:NOCTIS_EXT_ID='nmhobajopepdpihahepaddpdifdcenpn'; iwr -useb https://noctis.c0nn3ct.info/windows.ps1 | iex
```

安装程序会把 noctis-host 和各代理引擎（sing-box、xray、mihomo）下载到你的用户数据目录，并为每个受支持的浏览器写入 native-messaging 清单。

扩展第一次与本机组件通信时，你的浏览器可能会显示一次性的 native-messaging 提示——请批准它。

### 首次运行

打开扩展的弹窗，粘贴一条 `vless://`、`ss://` 或 `trojan://` 分享链接（或一个订阅 URL），然后切换活动服务器。一旦引擎开始接受流量，状态徽标就会变绿。

### 更新

重新运行适用于你操作系统的那行命令——脚本是幂等的，会替换现有的二进制文件。

### 卸载

1. 通过 `chrome://extensions` 移除扩展。
2. 删除 Noctis 数据目录：
   - macOS / Linux：`~/.local/share/noctis`
   - Windows：`%LOCALAPPDATA%\Noctis`

## ❓ FAQ

**什么是 VLESS，为什么要在浏览器里用它？**
VLESS 是 V2Ray/Xray 家族中一种轻量级代理协议。它本身不做加密——加密由 TLS 负责——因此速度快，且容易伪装成普通的 HTTPS。通过浏览器扩展使用 VLESS，意味着只有浏览器流量被代理；操作系统的其余部分仍走你的真实连接。

**浏览器代理扩展和 VPN 有什么区别？**
VPN 把系统上的每个应用都通过一条连接隧道化，通常还需要管理员权限。像 Noctis 这样的浏览器代理扩展只路由浏览器，无需 root 或管理员权限，让你可以同时把 Zoom、Steam、Telegram 桌面端和 BT 下载保留在真实网络上。

**Noctis 支持 VLESS Reality 吗？**
支持。Noctis 会把 Reality 参数（Server Name、Fingerprint、SNI、Dest、public key、short ID）原样传给本机组件，并在支持它的引擎上运行该服务器——xray 提供完整的 XTLS-vision 流。粘贴一条 `vless://...flow=xtls-rprx-vision&security=reality` 分享链接，扩展会导入其中每个字段。

**Noctis 支持哪些代理协议？**
VLESS、VMess、Trojan、Shadowsocks、ShadowsocksR、Hysteria/2、TUIC、WireGuard、AmneziaWG、AnyTLS、ShadowTLS、Snell、Mieru、NaïveProxy、OpenVPN、SSH、SOCKS 和 HTTP —— 可走 tcp、ws、grpc、httpupgrade、http、xhttp、mKCP 或 QUIC，并配合 TLS、Reality 或 XTLS vision 流。V2Ray 和 Xray 的分享链接可直接使用。

**Chrome 代理扩展用起来安全吗？**
比大多数更安全。Noctis 不向开发者发送任何东西——没有分析、没有遥测、没有远程配置。服务器配置保存在浏览器存储中。本机组件无需管理员权限即可运行。完整的权限清单和说明在[隐私政策](./site/PRIVACY.md)中。

**Noctis 能在 Windows、macOS 和 Linux 上运行吗？**
可以——Windows、macOS 和 Linux 上基于 Chromium 的浏览器（Chrome、Edge、Brave、Arc、Vivaldi、Opera、Yandex Browser、Helium）。本机组件为每个平台都提供了一行命令的安装脚本。

**我能用订阅 URL 来自动更新服务器吗？**
可以。只需粘贴一次订阅 URL，Noctis 就会按计划刷新它。服务器列表会自动更新；置顶和活动选择会在刷新后保留。

**Noctis 能帮我绕过网站封锁吗？**
Noctis 本身只是一个代理客户端——它把你的浏览器路由到你提供的任意服务器。如果你的服务器位于某个能访问目标站点的地区，Noctis 就会把你路由到那里。它不提供服务器；服务器由你自备。

**Noctis 会阻止 WebRTC 泄漏吗？**
会。一个可选开关会阻止代理之外的 UDP，让 WebRTC 在代理处于活动状态时无法暴露你的真实 IP。

**Noctis 收费吗？**
免费。扩展在 Chrome Web Store 上免费，本机组件在 MIT 许可下开源。你只需为自己选用的代理服务器付费。

**路由配置里的 Block 分组是做什么的？**
Block 丢弃命中的请求，而不是把它们发往任何地方：既不走代理，也不走直连。Noctis 显示自己的拦截页面，并写出命中的规则。完整链路见[路由规则](#-路由规则)。

## 🙏 致谢

- **[sing-box](https://github.com/SagerNet/sing-box)**（GPL-3.0）、**[xray-core](https://github.com/XTLS/Xray-core)**（MPL-2.0）和 **[mihomo](https://github.com/MetaCubeX/mihomo)**（GPL-3.0）— 负责所有上游路由和加密的代理引擎。Noctis 是控制层；真正的工作由引擎完成，Noctis 会为每台服务器自动挑选合适的引擎。
- **[V2Ray](https://github.com/v2fly/v2ray-core)** 和 **[Xray](https://github.com/XTLS/Xray-core)** — 上游的协议设计（VLESS、VMess、Reality），Noctis 使用它们。

## ⚖️ 法律信息

- 许可 — 专有 EULA：见 [LICENSE](./site/LICENSE.md) 或 <https://noctis.c0nn3ct.info/zh-CN/license/>。
- 隐私 — 见 [PRIVACY](./site/PRIVACY.md) 或 <https://noctis.c0nn3ct.info/zh-CN/privacy/>。
- 本机组件 — MIT 许可：见 <https://github.com/c0nn3ct-info/noctis>。
- 代理引擎 — sing-box（GPL-3.0）、xray-core（MPL-2.0）和 mihomo（GPL-3.0），各自在其上游许可下重新分发。
