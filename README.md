# SSH Console

轻量级 Windows 桌面 SSH 客户端（Go + WebView2），单 exe 运行，免安装。集成多节点终端、实时监控、路由跟踪、SFTP 文件管理与代码编辑器。

![version](https://img.shields.io/badge/version-2.0-4C9AFF)
![platform](https://img.shields.io/badge/platform-Windows%2010%20%2F%2011%20x64-0078D6)
![size](https://img.shields.io/badge/size-~8%20MB-2EA043)
![license](https://img.shields.io/badge/license-MIT-2EA043)

## 功能特性

- **多节点终端**：xterm.js 完整按键支持，多节点小按钮切换，节点右键连接/断开，顶栏节点按钮右键断开；密码或私钥登录。
- **实时监控**：CPU、内存、网络、磁盘、延迟卡片实时曲线，点开弹出独立详情窗口；设备信息含已开机时间；窗口间互不阻塞、永不置顶。
- **路由跟踪**：本机原生 ICMP 逐跳探测，自动补全 ASN 与国内中文 IP 归属地。
- **SFTP 文件管理**：复用同一 SSH 通道传输；接入宝塔原版彩色图标；支持拖拽上传、批量操作、压缩解压、权限修改与右键菜单；「主目录」直达 `/`。
- **独立代码编辑器**：双击文本文件弹出独立「编辑器」窗口，内置 CodeMirror 离线语法高亮、行号折叠、右侧滚动条、查找替换与 `Ctrl+S` 保存，可同时编辑多个文件。
- **设置中心**：默认亮色主题，一键切换亮/暗色（全部窗口同步）；自定义密钥存放目录并自动迁移数据；作者信息与开源仓库直达链接。
- **凭据安全存储**：密码、私钥口令与私钥正文首次录入后统一通过 Windows DPAPI 加密备份进本地配置，后续连接只读加密备份；源私钥文件删除或移动后依然可登录。

## 下载与运行

1. 在 [Releases](https://github.com/onsaion2580/SSH-tools/releases) 下载最新压缩包，解压运行 `SSH-Console.exe`。
2. 运行环境：Windows 10 / 11 x64，系统需具备 Edge WebView2 运行时（一般系统已自带；本地运行时文件存在但注册表异常时会先自动原地修复，真正缺失时提示是否自动下载安装，确认后自动安装并继续打开，取消则退出程序）。

## 从源码构建

需要 Go 1.26+：

```powershell
$env:GOPROXY = "https://goproxy.cn,direct"
$env:GOSUMDB = "sum.golang.google.cn"
go build -trimpath -ldflags="-H windowsgui -s -w" -o dist\SSH-Console.exe .
```

运行测试：

```powershell
go test ./...
```

## 项目结构

```text
├─ main.go                  入口、窗口管理、WebView2 JS 桥与连接生命周期
├─ files_ops.go             文件管理后端操作（异步执行、按窗口隔离回包）
├─ build.ps1                本地一键构建脚本
├─ web/                     前端界面与逻辑（原生 HTML/JS/CSS）
│  └─ vendor/               xterm.js、CodeMirror、宝塔文件图标雪碧图（全部离线内嵌）
├─ internal/
│  ├─ sshx/                 SSH 会话与连接管理
│  ├─ files/                SFTP 封装
│  ├─ mon/                  远端指标采集与进程管理
│  ├─ ltrace/               本机路由跟踪
│  ├─ latency/              本机延迟探测
│  ├─ geo/                  IP 归属地与 ASN
│  ├─ store/                配置存储、DPAPI 加密与密钥目录迁移
│  └─ winx/                 Windows 原生能力封装（DPAPI、对话框、图标、窗口等）
├─ tools/                   图标生成脚本
└─ assets/                  应用图标素材
```

## 作者与开源地址

作者：**onsaion2580**

- GitHub：<https://github.com/onsaion2580/SSH-tools>
- Gitee：<https://gitee.com/datao2233/SSH-tools>

## 许可与使用条款

本项目采用宽松的自由使用许可（见 [LICENSE](LICENSE)）：

- **可随意使用**：你可以自由下载、运行、复制、修改、二次开发、商用或再分发给他人。
- **必须标明原作者**：无论你如何使用或修改分发，都必须在软件或相关说明中保留原作者署名 **onsaion2580**、本许可声明及原项目地址（<https://github.com/onsaion2580/SSH-tools>）。

