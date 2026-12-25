<div align="center">

<img src="assets/app.png" alt="XChat" width="96" />

# XChat

**面向 Windows 的无服务器局域网通信桌面程序**

用 Go + QUIC + lxn/walk 构建：无需账号、无需云端服务器、无需联网，同一局域网内直接加密聊天与传文件。

[![Release](https://img.shields.io/github/v/release/huidafa/XChat?include_prereleases&label=release)](https://github.com/huidafa/XChat/releases)
[![Windows](https://img.shields.io/badge/platform-Windows%2010%2F11%20x64-0078D4)](#系统要求)
[![Go](https://img.shields.io/badge/Go-1.26%2B-00ADD8)](https://go.dev/)
[![License](https://img.shields.io/badge/license-未指定-lightgrey)](#许可证)

</div>

## 简介

XChat 是一个单文件便携的 Windows 局域网即时通信工具。两台位于同一局域网（或路由可达）的电脑只需运行 XChat 即可自动发现彼此，直接建立 QUIC（TLS 1.3）点对点连接，完成文字消息、文件传输和屏幕截图发送。所有身份、聊天记录与配置都保存在本机，不依赖任何中心服务器或账号体系。

项目原名 **QingChat（轻聊）**。为避免破坏已有局域网节点互通，线上协议标识继续保持 `qingchat/1`，界面与可执行文件已更名为 XChat。

> 可选的「飞秋 / IPMsg 兼容」模块允许 XChat 与局域网中正在运行的飞秋客户端互发文字和文件；默认关闭，详见 [docs/FEIQ_COMPAT.md](docs/FEIQ_COMPAT.md)。

## 功能特性

- **无服务器点对点通信**：自签 Ed25519 身份 + QUIC/TLS 1.3 双向认证；不注册账号、不接入云端、无遥测。
- **局域网自动发现**：UDP 广播发现同网段在线设备；支持按 IP / IPv4 网段添加好友并自动探测，也支持通过在线好友的 PEX 线索发现更多节点。
- **即时消息**：文字聊天、送达/已读回执、离线消息本机排队（对方上线后送达）、消息撤回、按会话删除聊天记录与清空历史。
- **文件传输**：多选文件发送、接收自动保存到下载目录、同名不覆盖、SHA-256 校验、`.part` 分片断点续传、失败重试、一键在资源管理器中定位文件；支持「自动接收文件」开关与手动接收。
- **屏幕截图与标注**：`Alt+A` / `Ctrl+Alt+A` 或输入栏「截图」按钮冻结屏幕框选，支持矩形、椭圆、箭头、画笔、马赛克与中文文字标注，可保存、复制或直接发送给当前会话。
- **联系人管理**：通讯录与消息列表分离（消息列表只展示有聊天记录的会话）；同一设备以公钥派生 NodeID 识别，自动去重；可删除离线好友。
- **桌面体验**：深色 / 浅色双主题、系统托盘、未读角标与托盘图标红点闪烁提醒（对标微信）、Windows 托盘通知、最小化到任务栏 / 关闭到托盘、单实例（再次打开只唤回已有窗口）、开机启动（`HKCU\...\Run`）、首次启动昵称引导、个人资料与头像浮层。
- **可选飞秋兼容**：共用「好友与网段」IP 列表与本机子网探测，支持与飞秋/IPMsg 对端互发文字、普通文件，并接收飞秋发来的图片/截图；默认关闭，启动时会询问是否开启（可「不再提示」）。
- **本地数据可控**：支持清空聊天记录、恢复出厂设置（清空配置/好友/历史/身份，保留下载文件）。

## 界面预览

| 消息与欢迎页 | 聊天与文件卡片 |
| --- | --- |
| ![欢迎页](docs/screenshots/welcome.png) | ![聊天](docs/screenshots/chat-sender.png) |
| **浅色主题** | **设置** |
| ![浅色主题](docs/screenshots/theme-light-chat.png) | ![设置](docs/screenshots/settings-general.png) |

| 飞秋兼容设置 | 飞秋端口冲突提示 |
| --- | --- |
| ![飞秋兼容](docs/screenshots/feiq-compat-dialog.png) | ![飞秋兼容端口冲突](docs/screenshots/feiq-compat-dialog-error.png) |

<details>
<summary>更多截图</summary>

- 接收文件与图片卡片：`docs/screenshots/chat-receiver.png`
- 首次启动昵称设置：`docs/screenshots/first-run-nickname.png`

</details>

## 下载与运行

### 系统要求

- Windows 10 / 11 x64（项目仅面向 Windows，界面使用原生 Win32 自绘）
- 首次启动若出现 Windows 防火墙提示，请允许**专用网络**；如使用自定义连接端口，请同步放行对应 UDP 端口
- 程序暂未进行代码签名，Windows SmartScreen 可能提示“未知发布者”，选择“仍要运行”即可

### 获取可执行文件

前往 [Releases](https://github.com/huidafa/XChat/releases) 下载最新版本（初始版本 `v0.1.0` 提供单文件 `XChat.exe` 及 SHA-256 校验值）。下载后直接运行，无需安装，也无需管理员权限。

也可以从源码构建：

```powershell
# 要求 Go 1.26+（开发环境为 Go 1.27.x），无需 CGO / gcc
go mod download
go test ./...
.\build.ps1 -Version 0.1.0
# 产物：dist\XChat.exe
```

> `build.ps1` 会注入版本号与构建时间并生成 `dist\XChat.exe`；`rsrc.syso`（图标与 manifest）已随仓库提供。若需重新生成资源，可使用 `tools\gen_icon.py` 与 `rsrc`（见脚本内说明）。

## 快速开始

1. 运行 `XChat.exe`。首次启动会弹出昵称设置窗，输入昵称后点击「开始使用」（也可点击「稍后再说」跳过，下次启动会再次提醒）。
2. 同一局域网（二层互通）中的其他 XChat 用户会自动出现在「通讯录」。
3. 点击「通讯录」中的好友即可开始聊天；未聊过天的好友只出现在通讯录，发出或收到第一条消息后会出现在「消息」列表。
4. 不同网段或无法广播发现时，点击列表顶部 **＋** 或设置 →「好友与网段」，添加单个 `IP:端口` 或 IPv4 网段，XChat 会自动探测连接。
5. 发送文件：点击输入栏「发送文件」或直接拖入文件；接收文件默认自动保存到设置的下载目录（默认 `%USERPROFILE%\Downloads\XChat`），可在「设置 → 文件接收」中关闭自动接收并修改保存位置。
6. 截图：点击输入栏「截图」或按 `Alt+A` / `Ctrl+Alt+A` 进入屏幕框选与标注，回车发送给当前会话。

### 飞秋 / IPMsg 兼容

在「设置 → 通用 → 飞秋兼容 → 配置…」中启用，默认端口为 `1425`（与飞秋客户端一致）。启用前请**完全退出本机正在运行的飞秋客户端（包括托盘图标）**，否则会因端口被占用而绑定失败；关闭飞秋后 XChat 会自动重试，无需重启。配置、扫描范围与协议细节见 [docs/FEIQ_COMPAT.md](docs/FEIQ_COMPAT.md)。

> 飞秋 / IPMsg 协议本身为明文，无加密与身份认证；建议仅在受信局域网或受控测试环境启用。

## 配置与数据位置

默认数据目录为 `%APPDATA%\XChat`（可用 `-data <目录>` 覆盖）：

| 路径 | 说明 |
| --- | --- |
| `config.json` | 昵称、端口、主题、开机启动、下载目录、好友与网段（seeds）等 |
| `contacts.json` | 已保存的好友列表与公钥 |
| `history.jsonl` | 本机聊天记录（JSON Lines） |
| `identity.json` | 本机 Ed25519 身份密钥（请勿泄露或随意删除，否则 NodeID 会变化） |
| `xchat.log` | 运行日志（自动轮转） |
| `feiq-compat/` | 可选飞秋兼容模块的配置、历史与临时分片 |
| `screenshots/` | 截图临时保存目录 |

- **清空聊天记录**：设置 →「聊天记录」清空本机历史，保留好友与下载文件。
- **恢复出厂设置**：设置 →「重置」清空配置、好友、聊天记录与身份并自动重启；已下载文件保留，飞秋兼容设置会被清空，飞秋历史保留。
- 默认数据目录用于保存状态；旧版 `%APPDATA%\QingChat` 在首次启动时会自动迁移到 `%APPDATA%\XChat`。

### 命令行参数

| 参数 | 说明 |
| --- | --- |
| `-data <目录>` | 指定数据目录（默认 `%APPDATA%\XChat`） |
| `-port <端口>` | 本次启动覆盖 QUIC 连接端口（默认 `24256`） |
| `-discovery-port <端口>` | 本次启动覆盖局域网发现端口（默认 `24255`） |
| `-no-discovery` | 关闭局域网自动发现，仅连接已添加的好友地址 |
| `-autostart` | 隐藏到通知区域启动（开机启动项使用；托盘不可用时回退显示窗口） |
| `-debug` | 同时把日志输出到标准错误 |
| `-version` | 打印版本号后退出 |

## 安全与隐私

- **端到端加密**：XChat 间使用 QUIC + TLS 1.3，自签 Ed25519 证书，双向校验；首次见到某 NodeID 时记录其公钥（TOFU），之后公钥变化会被拒绝。
- **本地存储**：无账号、无云端同步、无遥测；聊天记录与身份文件仅保存在本机数据目录，历史与配置未做磁盘加密（如需更强保护请依赖系统磁盘加密）。
- **局域网发现**：发现报文带签名校验，可抵抗伪造与篡改；自动发现依赖 UDP 广播，跨网段需手动添加地址或网段。
- **飞秋兼容**：明文 IPMsg 协议，无认证与加密，仅建议在受信网络使用；对端来源受「好友与网段」候选集合限制，不向候选外地址发包。
- **截图通知与剪贴板**：仅在本机处理，不发起外部网络请求。

## 项目结构

```text
.
├── main.go                  # 入口、命令行参数、单实例与组装
├── build.ps1                # 构建脚本（生成 dist/XChat.exe）
├── assets/                  # 应用图标
├── docs/
│   ├── PROTOCOL.md          # XChat QUIC 协议与实现说明
│   ├── FEIQ_COMPAT.md       # 飞秋 / IPMsg 兼容模块说明
│   └── screenshots/         # README 截图
├── internal/
│   ├── core/                # QUIC 服务、发现、PEX、消息/文件传输、历史、网段扫描
│   ├── store/               # 配置、联系人、历史持久化与恢复出厂
│   ├── identity/            # 本机 Ed25519 身份
│   ├── protocol/            # 线上帧与版本常量
│   ├── model/               # 数据模型
│   ├── feiq/                # 可选飞秋/IPMsg 兼容引擎（独立包）
│   └── ui/                  # walk 自绘界面、弹窗、设置、截图标注、托盘通知
└── tools/
    ├── feiqcheck/           # 飞秋兼容调试小工具（不编入主程序）
    └── gen_icon.py          # 图标生成脚本
```

## 文档

- [协议与实现说明（docs/PROTOCOL.md）](docs/PROTOCOL.md)
- [飞秋 / IPMsg 兼容说明（docs/FEIQ_COMPAT.md）](docs/FEIQ_COMPAT.md)

## 开发与测试

```powershell
go test ./... -count=1
go vet ./...
.\build.ps1 -Version 0.1.0
```

- `internal/core` 集成测试会在回环地址启动多个真实 QUIC 节点，覆盖发现、PEX、文字、离线消息、文件直传/续传、撤回、并发与持久化等。
- `internal/feiq` 使用回环 mock 对端测试协议解析、多对端路由、文件/图片接收、绑定重试与工厂重置，不访问真实局域网。
- `internal/ui` 覆盖自绘弹窗几何、文案与设置状态机；界面与截图流程也可通过构建内置的自动化脚本环境变量进行冒烟验证（仅开发测试使用，正常启动不受影响）。

## 已知限制

- 仅支持 Windows；界面地址编辑器仅接受 IPv4 与数字端口，不支持 IPv6、CIDR 斜杠输入或新建主机名。
- 不提供账号/好友申请/群聊/语音视频/文件夹传输；消息输入框为单行原生 EDIT，不支持消息编辑、单条删除或历史加密。
- 无离线服务器：离线消息只在本机排队，需对方上线且本机在线时补发；双方同时离线无法投递。
- 首次信任为 TOFU，暂无二维码/指纹带外核验界面；数据面依赖 UDP（默认连接端口 `24256`，发现端口 `24255`），跨网段或受限网络需手动添加地址并放行端口。
- 飞秋兼容为明文协议，不支持群聊、共享目录、远程协助、文件夹传输或内联图片渲染；飞秋私有 LZW 图片容器原样保存为 `.lzw` 暂不解码；详细限制见 [docs/FEIQ_COMPAT.md](docs/FEIQ_COMPAT.md)。
- 截图遮罩在 Windows 10 / Server 2022 上的显示效果未做完整实机矩阵验证；多显示器与高 DPI 仅提供代码路径支持，未逐项人工验收。
- 程序未签名，发布包为单文件便携 exe，不包含自动更新。

## 许可证

当前仓库暂未指定开源许可证。如需使用、分发或二次开发，请先联系仓库维护者。
