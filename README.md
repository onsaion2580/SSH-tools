# SSH Console

轻量级 Windows 桌面 SSH 客户端（Go + WebView2），单 exe 免安装运行，集成多节点终端、实时性能监控、路由跟踪、SFTP 文件管理与代码编辑器。

![version](https://img.shields.io/badge/version-v2.1-4C9AFF)
![platform](https://img.shields.io/badge/platform-Windows%2010%20%2F%2011%20x64-0078D6)
![size](https://img.shields.io/badge/size-~10%20MB-2EA043)
![license](https://img.shields.io/badge/license-MIT%20%28%E9%A1%BB%E6%A0%87%E6%98%8E%E4%BD%9C%E8%80%85%29-orange)

---

## ✨ 功能特性

### 连接与终端
- **多节点并发**：支持多台服务器同时在线，顶栏小按钮 / 会话条一键切换，互不干扰。
- **完整终端体验**：基于 xterm.js，完整支持方向键、历史命令、Ctrl/Tab 快捷键与右键复制粘贴；断开后自动清理残留会话文字。
- **灵活登录方式**：支持账号密码与私钥登录；私钥可直接粘贴文本或浏览选择文件，窗口随内容自适应。

### 监控与诊断
- **实时指标卡片**：CPU、内存、网络（上下行与峰值）、磁盘读写与 IO 延时、本机 ping 延迟每秒更新，图表仅保留最近 15 秒，清爽直观。
- **独立详情窗口**：点击交互卡片弹出独立窗口（设备信息、CPU/内存进程排行、网络连接信息、路由跟踪等），异步加载不卡主界面、不强制置顶。
- **进程管理**：进程排行按资源占用排序，支持查看详情与结束异常进程。
- **原生路由跟踪**：本机原生 ICMP 逐跳探测（最多 30 跳），自动补全 ASN 与国内中文 IP 归属地。

### SFTP 文件管理与代码编辑器
- **SFTP 文件管理**：复用 SSH 通道，默认显示根目录 `/` 与隐藏文件，提供列表 / 中等图标两种视图（重启保留选择），界面图标参考宝塔面板彩色风格。
- **批量与拖拽操作**：支持文件/文件夹拖入上传、鼠标左键拖动框选多选、压缩解压、权限修改与右键菜单；「主目录」按钮一键回到 `/`。
- **独立代码编辑器**：双击文本/代码文件弹出独立「编辑器」窗口（文件管理窗口保留），内置离线 CodeMirror 语法高亮、行号与代码折叠、右侧滚动条、查找替换与 `Ctrl+S` 保存，可同时打开多个文件。

### 界面与个性化
- **亮暗双主题**：默认亮色，一键切换亮/暗色并同步所有窗口，重启保留偏好。
- **设置中心**：集中管理亮暗主题、自定义密钥存放目录（自动迁移数据）以及作者与开源仓库信息。
- **圆角 Logo 直达**：左上角圆角图标点击即可在系统默认浏览器打开项目 GitHub 主页。

---

## 📸 界面预览

**主界面（多节点终端 + 实时性能监控）**

![主界面](docs/screenshots/main-light.png)

| 文件管理（SFTP） | 独立代码编辑器 |
| --- | --- |
| ![文件管理](docs/screenshots/files.png) | ![代码编辑器](docs/screenshots/editor.png) |

| 进程排行 | 网络连接信息 |
| --- | --- |
| ![进程排行](docs/screenshots/processes.png) | ![连接信息](docs/screenshots/connections.png) |

| 路由跟踪 | 设置中心 |
| --- | --- |
| ![路由跟踪](docs/screenshots/traceroute.png) | ![设置中心](docs/screenshots/settings.png) |

---

## 📥 下载与运行

1. 前往 [Releases 页面](https://github.com/onsaion2580/SSH-tools/releases) 下载最新版（当前推荐 **[v2.1](https://github.com/onsaion2580/SSH-tools/releases/tag/v2.1)**）压缩包。
2. 解压后直接双击 `SSH-Console.exe` 运行，无需安装。

### 运行环境与 WebView2 自动处理

- **系统要求**：Windows 10 / 11 x64（不支持 Win7），需具备 Microsoft Edge WebView2 运行时（Win10/11 一般已自带）。
- 启动时会通过官方 `WebView2Loader` 接口真实检测运行时，按检测结果自动分流：

| 检测结果 | 程序行为 |
| --- | --- |
| 运行时已正常安装 | 直接进入主界面 |
| 本地运行时文件存在，但注册表异常（如部分 Windows 沙盒环境） | **自动原地修复**注册表指向后直接打开，无需下载安装 |
| 系统确实未安装运行时 | 弹窗询问：点「确定」自动下载安装微软官方运行时（带签名校验与 3 分钟超时保护）；点「取消」直接退出程序 |

---

## 🔐 数据与凭据安全

- **配置位置**：默认保存在 `%APPDATA%\SSH Console\` 下（`hosts.json` 与 `settings.json`），可在「设置 → 密钥存放目录」中更改并自动迁移。
- **加密存储**：密码、私钥口令与私钥正文在首次录入后，统一通过 Windows DPAPI 加密写入本地配置；后续连接只读取加密备份，不再依赖源私钥文件路径。
- **私钥源文件可删**：确认连接成功后，源私钥文件可自行删除或移动；若加密备份与源文件同时丢失，程序会提示重新导入。
- **本机绑定**：DPAPI 加密与当前 Windows 用户绑定，加密配置仅在原电脑原账户下可解密；迁移到新电脑时请重新录入密码或私钥。

---

## ⌨️ 常用操作速查

| 场景 | 操作方式 |
| --- | --- |
| 连接主机 | 双击左侧主机列表项，或选中节点后点左上角「连接」 |
| 断开 / 重连 | 右键主机列表节点或顶栏会话按钮；连接按钮状态按当前选中节点自动互斥切换 |
| 取消列表选中框 | 点击主机列表空白区域 |
| 查看监控详情 | 点击右侧对应指标卡片（设备信息、CPU/内存、网络、延迟路由跟踪等） |
| 上传文件 | 直接将本地文件或文件夹拖入文件管理窗口 |
| 返回根目录 `/` | 点击文件管理工具栏「主目录」按钮 |
| 编辑远程文件 | 双击文件打开独立「编辑器」，修改后按 `Ctrl+S` 保存 |
| 切换主题 | 右上角「设置」→ 亮暗选择 |

---

## 🛠 从源码构建

- **依赖环境**：Go 1.26 及以上（仅支持在 Windows 上构建运行）。
- **一键构建**：直接运行 `build.ps1`（自动从 PATH 或标准安装目录查找 Go，使用国内模块镜像源，输出到 `dist\SSH-Console.exe`）：

```powershell
.\build.ps1
```

- **手动构建与测试**：

```powershell
$env:GOPROXY = "https://goproxy.cn,direct"
$env:GOSUMDB = "sum.golang.google.cn"
go test -count=1 ./...
go build -trimpath -ldflags="-H windowsgui -s -w" -o dist\SSH-Console.exe .
```

> 仓库已包含 `rsrc_windows_amd64.syso` 图标资源文件，直接 `go build` 即可生成带程序图标的 exe。

---

## 📂 项目结构

```text
├─ main.go                  入口、窗口管理、WebView2 运行时自检与 JS 桥、连接生命周期
├─ files_ops.go             文件管理后端操作（异步执行、按窗口隔离回包）
├─ build.ps1                本地一键构建脚本
├─ web/                     前端界面与逻辑（原生 HTML/JS/CSS）
│  └─ vendor/               xterm.js、CodeMirror、宝塔风格文件图标（全部离线内嵌）
├─ internal/
│  ├─ sshx/                 SSH 会话、连接与主机密钥处理
│  ├─ files/                SFTP 文件传输封装
│  ├─ mon/                  远端指标采集与进程管理
│  ├─ ltrace/               本机原生 ICMP 路由跟踪
│  ├─ latency/              本机网络延迟探测
│  ├─ geo/                  IP 归属地与 ASN 查询
│  ├─ store/                配置存储、DPAPI 加密与密钥目录迁移
│  └─ winx/                 Windows 原生能力封装（DPAPI、WebView2 检测与自愈、窗口与对话框等）
├─ tools/                   应用图标生成脚本
├─ docs/screenshots/        README 界面预览截图
└─ assets/                  应用图标素材
```

## ⚠️ 已知限制

- 仅支持 Windows 10 / 11 x64，不支持 Windows 7。
- 首次运行若系统完全缺失 WebView2 运行时，需联网下载安装一次；已联网正常使用的电脑不受影响。
- 本地加密凭据绑定当前 Windows 用户，跨机器复制 `hosts.json` 无法直接解密登录。

## 🙏 第三方组件

本项目在本地离线内嵌了以下优秀开源组件与素材参考，在此致谢：

- [xterm.js](https://github.com/xtermjs/xterm.js)（MIT License）—— 终端模拟与渲染
- [CodeMirror](https://github.com/codemirror/CodeMirror)（MIT License）—— 代码编辑器与语法高亮
- [go-webview2](https://github.com/jchv/go-webview2)（MIT License）—— Go 语言 WebView2 绑定
- 文件类型图标样式参考宝塔面板文件管理器设计

## 👤 作者与开源地址

作者：**onsaion2580**

- GitHub：<https://github.com/onsaion2580/SSH-tools>
- Gitee：<https://gitee.com/datao2233/SSH-tools>

## 📄 许可与使用条款

本项目基于 MIT 许可证修改发布（详见 [LICENSE](LICENSE)）：

- **可随意使用**：你可以自由下载、运行、复制、修改、二次开发、商用或再分发给他人。
- **必须标明原作者**：无论以何种形式使用、修改或二次分发，都必须保留原作者署名 **onsaion2580**、本许可声明以及原项目地址（<https://github.com/onsaion2580/SSH-tools>）。