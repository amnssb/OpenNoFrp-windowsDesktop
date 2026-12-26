# OpenNoFrp-windowsDesktop

面向 **Windows 10 / 11（`amd64` / `arm64`）** 的 [OpenNoFrp](https://github.com/YearnstudioHorizon/OpenNoFrp) 原生桌面客户端，集**内网穿透隧道管理、Windows 透明真实源 IP 实时诊断、内置临时 VPN 工作台与 Windows 服务分权守护**于一体。

OpenNoFrp Desktop 采用 **Go + Wails v2 + React 19 + TypeScript + Tailwind CSS v4** 纯 Go 架构（`CGO_ENABLED=0`，基于系统 Edge WebView2 渲染，无 Electron 内存开销），与上游 [`YearnstudioHorizon/OpenNoFrp`](https://github.com/YearnstudioHorizon/OpenNoFrp) 的未修改版 **`opennofrp-server` 100% 协议兼容**。

---

## 核心特性

- **30 秒智能引导接入（Smart Onboarding）**
  - 支持直接粘贴面板导出的 `client.toml`、HTTPS 一键安装命令（`/install_client.ps1` / `/install_client.sh`）或手工填写服务端地址与一次性令牌。
  - 自动探测本机已部署的命令行版 `OpenNoFrpClient` 服务与配置目录，一键接管无需重新注册。
  - 内置首次连接 **TOFU（Trust On First Use）** 证书指纹交互确认弹窗，锁定 SHA-256 指纹防范 MITM 劫持。
- **Windows Wintun 透明源 IP 实时诊断**
  - 内置经过签名的 Wintun 驱动组件与 gVisor 用户态协议栈（`10.204.0.2/30`），在管理员 / `LocalSystem` 权限下为监听 `0.0.0.0`、双栈 `[::]` 或 `10.204.0.2` 的 IPv4 TCP 服务保留真实公网客户端 IP。
  - 通过原生 Win32 `GetExtendedTcpTable` 实时探测每条规则对应的本地监听进程与地址绑定，精确识别独占 `127.0.0.1` / `::1`、UDP、IPv6 或未提权导致的回退原因，给出可执行修复建议，并实时统计透明源 IP 命中/回退次数。
  - 支持 `strict_source_ip = true` 严格模式（Fail-Closed）：要求保留源 IP 但不满足条件时直接拒连，避免源 IP 授权绕过。
- **内置临时 VPN 工作台（Temporary VPN）**
  - 直接导入面板导出的 `opennofrp-vpn.json` 租约凭据，无需额外下载命令行 `opennofrp-vpn.exe`。
  - 实时显示租约到期倒计时、虚拟地址（`10.203.0.1`）与可访问目标主机，支持常用端口书签与详细排障日志输出。
- **分权安全架构（Split-Privilege SCM + Named Pipe）**
  - 桌面 GUI 严格以**标准用户权限（`asInvoker`）**运行，确保拖拽文件、WebView2 沙箱隔离与无 UAC 弹窗的登录托盘自启动正常工作。
  - 高权限网络引擎托管在原生 Windows SCM 服务 `OpenNoFrpClient`（`LocalSystem`）中，开机自启且与 UI 解耦；UI 与后台服务仅通过受 SDDL DACL 保护的本地命名管道 `\\.\pipe\opennofrp-desktop-v1` 通信。
  - 同时支持绿色免安装便携模式（Portable Mode），可在无服务安装场景下直接运行客户端。
- **可选面板 `/api/v1/*` 规则管理**
  - 零侵入只读模式：无需面板 API Token 即可实时查看服务端下发的 `RulesSnapshot`、活跃连接与每秒吞吐曲线。
  - 增强管理模式：配置面板地址与 API Token 后，可在桌面端直接新增、编辑、启停转发规则，并查看同面板机器列表与在线状态。
- **实时日志与脱敏导出**
  - 结构化实时日志流，支持按日志级别、模块与关键字过滤，并支持一键脱敏导出诊断日志（自动遮罩令牌、密钥与敏感凭据）。
- **完整非 C 盘支持**
  - 安装程序与服务注册均支持将程序目录与数据目录（默认 `%ProgramData%\OpenNoFrp\client`）自定义到 `D:` / `E:` 等任意非系统盘符，升级保留配置，卸载按白名单清理并询问是否保留凭据与配置。

---

## 系统架构

```mermaid
flowchart TD
    subgraph UserSession["标准用户桌面会话 (asInvoker, 非提权)"]
        UI["OpenNoFrp Desktop GUI (Wails v2 + WebView2 + React)"]
        Tray["Windows 系统托盘与实时状态提示"]
        UI --- Tray
    end

    IPC["本地命名管道 IPC (\\\\.\\pipe\\opennofrp-desktop-v1 / HTTP over Pipe / SDDL: SY+BA+IU)"]

    subgraph ServiceSession["Windows SCM 后台守护服务 (OpenNoFrpClient / LocalSystem)"]
        Daemon["opennofrp-desktop.exe daemon"]
        Tunnel["TLS 1.3 控制隧道与 Yamux 多路复用 (Pinning / TOFU)"]
        Wintun["Wintun (10.204.0.2/30) + gVisor 透明源 IP 协议栈"]
        TempVPN["内置临时 VPN 引擎 (10.203.0.1)"]
        Diag["本地监听端口探测 (GetExtendedTcpTable)"]
        Daemon --> Tunnel
        Daemon --> Wintun
        Daemon --> TempVPN
        Daemon --> Diag
    end

    subgraph HostTargets["本机业务服务"]
        WildcardSvc["监听 0.0.0.0 / [::] / 10.204.0.2 (保留真实公网源 IP)"]
        LoopbackSvc["仅监听 127.0.0.1 / ::1 (普通回退或 Proxy Protocol)"]
    end

    subgraph Cloud["云服务器 (上游 YearnstudioHorizon/OpenNoFrp)"]
        Server["opennofrp-server (未修改原生协议)"]
        PanelAPI["可选 Web 面板 REST API (/api/v1/*)"]
    end

    UI <--> IPC
    IPC <--> Daemon
    Tunnel <-->|"TLS 1.3 + SHA-256 指纹固定"| Server
    TempVPN <-->|"临时租约加密隧道"| Server
    UI -.->|"可选配置 API Token"| PanelAPI
    Wintun -->|"伪造访客源 IPv4"| WildcardSvc
    Tunnel -->|"标准回环转发"| LoopbackSvc
```

---

## 快速开始

### 方式一：Windows 安装程序（推荐）

从 Releases 下载与架构对应的安装程序：

- 64 位 x86_64：`OpenNoFrp-windowsDesktop-<version>-windows-amd64-setup.exe`
- 64 位 ARM64：`OpenNoFrp-windowsDesktop-<version>-windows-arm64-setup.exe`

安装程序特性：

1. 支持简体中文 / English 双语安装界面。
2. 支持自定义**安装目录**（默认 `C:\Program Files\OpenNoFrp Desktop`）与**数据目录**（默认 `%ProgramData%\OpenNoFrp\client`），均可指定到非 C 盘。
3. 自动检查系统是否已安装 **Microsoft Edge WebView2 Evergreen Runtime**，缺失时引导自动在线安装。
4. 安装完成页提供可选项：一键注册并启动 **`OpenNoFrpClient`** Windows 后台服务，并以标准用户权限启动桌面主界面。
5. 卸载采用**白名单机制**，先优雅停止并卸载服务，再仅移除 OpenNoFrp 安装文件，并默认提示保留配置文件与凭据目录。

### 方式二：绿色便携版（Portable ZIP）

下载 `OpenNoFrp-windowsDesktop-<version>-windows-<arch>-portable.zip` 并解压至任意目录（含非 C 盘）：

- 直接双击 `opennofrp-desktop.exe` 即可以便携模式启动 GUI。
- 如需启用透明源 IP 保留与开机后台守护，可在应用内「服务管理」一键安装服务，或在**管理员 PowerShell** 中执行：

```powershell
# 注册 Windows SCM 后台服务（默认数据目录 %ProgramData%\OpenNoFrp\client）
.\opennofrp-desktop.exe service install -name OpenNoFrpClient
.\opennofrp-desktop.exe service start -name OpenNoFrpClient

# 或指定自定义非 C 盘数据目录
.\opennofrp-desktop.exe service install -name OpenNoFrpClient -c "D:\OpenNoFrp\client.toml" -state-dir "D:\OpenNoFrp"
.\opennofrp-desktop.exe service start -name OpenNoFrpClient

# 查看服务状态 / 停止 / 卸载服务
.\opennofrp-desktop.exe service status -name OpenNoFrpClient
.\opennofrp-desktop.exe service stop -name OpenNoFrpClient
.\opennofrp-desktop.exe service uninstall -name OpenNoFrpClient
```

---

## 从源码构建

### 环境要求

- **Go**：`1.27+`（与 [`go.mod`](go.mod) 一致）
- **Node.js**：`22+` 与 `npm`
- **NSIS 3.x**（可选，仅在 Windows 上打包 `setup.exe` 安装程序时需要 `makensis.exe`）

### 1. Windows 原生构建（PowerShell 5.1+ / 7+）

```powershell
# 构建 amd64 可执行文件 + 便携版 zip（若本机已安装 NSIS 则自动生成 setup.exe）+ SHA256SUMS.txt
.\scripts\build-windows.ps1

# 同时构建 amd64 与 arm64，并指定版本号
.\scripts\build-windows.ps1 -Version 0.1.3 -Arch all
```

### 2. Linux / macOS 纯 Go 交叉编译 Windows 产物

由于 Wails v2 在 Windows 上通过纯 Go 系统调用加载 WebView2Loader，全链路无需 CGO，可在 Linux / macOS 上直接交叉编译 `windows/amd64` 与 `windows/arm64` 可执行文件及便携压缩包：

```bash
# 构建 frontend/dist + windows/amd64 & windows/arm64 可执行文件 + portable.zip + dist/SHA256SUMS.txt
./scripts/cross-build-windows.sh

# 仅指定版本号或架构
./scripts/cross-build-windows.sh --version 0.1.3 --archs "amd64 arm64"
```

### 3. 测试与静态检查

```bash
# Go 静态检查与竞态测试
go vet ./...
go test -race -count=1 ./...

# 前端 TypeScript 类型检查与生产构建
cd frontend
npm ci
npx tsc --noEmit
npm run build
```

---

## 目录结构

```text
OpenNoFrp-windowsDesktop/
├── cmd/opennofrp-desktop/      主入口（GUI、daemon 守护进程、service SCM 管理子命令）
├── internal/
│   ├── app/                    桌面应用服务层、配置/多档案管理、智能引导与 Panel API 客户端
│   ├── core/                   OpenNoFrp 客户端协议、TLS 固定、Wintun/gVisor 透明源 IP 与临时 VPN 引擎
│   └── platform/               Windows SCM 服务托管、Named Pipe IPC、托盘与本机监听诊断
├── frontend/                   React 19 + TypeScript + Tailwind CSS v4 桌面界面（go:embed 嵌入）
├── build/
│   ├── appicon.png             512x512 应用图标
│   └── windows/
│       ├── icon.ico            多分辨率 Windows ICO（16/32/48/64/256）
│       ├── info.json           Wails v2 Windows PE 版本资源元数据
│       ├── wails.exe.manifest  Win32 清单（asInvoker、PerMonitorV2 DPI、UTF-8、Win10/11 兼容）
│       └── installer/
│           └── project.nsi     NSIS MUI2 双语安装与白名单卸载脚本
├── scripts/
│   ├── build-windows.ps1       Windows 原生构建与打包脚本
│   └── cross-build-windows.sh  Linux/macOS 纯 Go 交叉编译 Windows 脚本
├── .github/workflows/
│   └── release.yml             GitHub Actions CI 测试与 Tag 自动发布流水线
└── wails.json                  Wails v2 项目配置
```

---

## 安全模型

1. **最小权限与分权隔离**：桌面 UI 清单显式声明 `requestedExecutionLevel level="asInvoker"`，杜绝长期以管理员身份运行浏览器内核（WebView2）；特权操作仅由 `OpenNoFrpClient` 后台服务执行。
2. **命名管道访问控制**：本地 IPC 不监听任何 TCP 端口，仅监听命名管道 `\\.\pipe\opennofrp-desktop-v1`，并强制应用受保护 SDDL DACL `D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;IU)`（仅允许本机 `LocalSystem`、管理员组与交互式登录用户访问，阻断远程/匿名访问）。
3. **凭据目录 NTFS ACL 加固**：数据目录（默认 `%ProgramData%\OpenNoFrp\client`）禁用权限继承，仅授予 `SYSTEM`（`*S-1-5-18`）与 `Administrators`（`*S-1-5-32-544`）完全控制权限，保护 `client_credentials.toml` 与 `server-pin.toml` 免受非特权本地进程窃取。
4. **端到端 TLS 与证书指纹锁定**：与 `opennofrp-server` 的全部控制与转发流量均经 TLS 1.3/1.2 加密，并通过 SHA-256 指纹固定（含交互式 TOFU 确认）防御中间人攻击。
5. **转发边界与日志脱敏**：保留上游客户端对回环/Wintun 目标地址的安全边界限制；所有日志导出与诊断面板自动遮罩认证令牌与敏感凭据。

---

## 许可证与第三方组件声明

- **本项目许可证**：本项目采用 **[MIT + No Capture License (MITNC-1.1)](LICENSE)**（`SPDX-License-Identifier: LicenseRef-MITNC-1.1`，Source-Available 源码可用许可证，条款源自 [`the-shop/mitnc`](https://github.com/the-shop/mitnc)）。
- **Wintun**：本软件嵌入并随发布包分发由 **WireGuard LLC** 提供的预编译 `wintun.dll` 驱动二进制组件（仅通过官方 Permitted API 调用）。Wintun 受其预编译二进制许可证约束，完整许可条款随软件一同分发在 [`internal/core/wintunutil/assets/WINTUN-LICENSE.txt`](internal/core/wintunutil/assets/WINTUN-LICENSE.txt)（安装目录与便携版压缩包根目录均包含 `WINTUN-LICENSE.txt`）。
- **上游协议与客户端核心**：兼容并基于 [`YearnstudioHorizon/OpenNoFrp`](https://github.com/YearnstudioHorizon/OpenNoFrp) 架构设计。
