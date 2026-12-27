# SSH Console

一个单文件运行的 Windows SSH 客户端：终端、实时监控、路由跟踪、SFTP 文件管理全在一个 exe 里。

![version](https://img.shields.io/badge/version-1.2-4C9AFF)
![platform](https://img.shields.io/badge/platform-Windows%2010%20%2F%2011%20x64-0078D6)
![size](https://img.shields.io/badge/size-~7%20MB-2EA043)
![go](https://img.shields.io/badge/Go-1.26%2B-00ADD8)
![license](https://img.shields.io/badge/license-MIT-2EA043)

界面用 WebView2 渲染，逻辑与网络层是 Go；前端资源用 `//go:embed` 打进 exe，双击即用，不需要安装。
早期版本基于 Electron（zip 约 100 MB），迁移到 Go 后体积降到 **约 7 MB**。

---

## 特性

### 终端

- 基于 xterm.js，键位完整：↑↓ 历史、Tab 补全、Ctrl+A/E/U/K/W/L/R、方向键、Home/End/PgUp/PgDn、F1–F12。
- 复制 / 粘贴 / 全选 / 清屏，右键菜单，Ctrl+滚轮与 Ctrl+±  调字号。
- 连接在后台拨号，拨号期间界面照常可用，可随时点「断开」取消。
- 连上后打出登录横幅（系统版本、运行时长、上次登录、`/etc/motd`），和常见 SSH 工具一致。

### 多设备

可以同时连多台服务器，终端上方的节点标签一键切换，CPU / 内存 / 网络 / 磁盘 / 延迟 / 设备信息 / 文件管理全部跟着切到当前节点。左栏已连接的主机会有绿点标识。

### 实时监控

右侧五张卡片，每秒刷新，图表统一为**最近 15 秒**窗口：

| 卡片 | 内容 |
| --- | --- |
| CPU | 总占用曲线、分项占比 |
| 内存 | 内存 / 交换占用曲线 |
| 网络 | 上下行速率、双面积图、峰值标记 |
| 磁盘 | 读写速率、IO 延时、IOPS |
| 延迟 | 本机 ICMP 往返曲线 |

左栏另有「磁盘容量」列表，列出各真实分区的可用 / 总量与占用条。

### 点开看详情：独立窗口

点 CPU、内存、网络、延迟卡或「设备信息」，都不在主界面铺抽屉，而是**另开一个独立窗口**：

- **进程排行**（CPU 卡与内存卡合并为同一个窗口）：按 CPU 或按内存排序，可结束进程（Shift+结束发 SIGKILL）。
- **网络连接**：进程名、协议、状态、本地 / 远程 IP:端口、位置、上下行速率，可结束进程。
- **路由跟踪**：见下文。
- **设备信息**：系统、内核、架构、主机名、CPU 型号与八项占用、内存与交换、网卡收发、文件系统。
- **文件管理**：见下文。

每个窗口使用独立的 WebView2 用户数据目录，关掉其中一个不会连带其他窗口；窗口一律**普通窗口、绝不置顶**，图标与主窗口一致。窗口初始化与数据读取全在后台线程，冷启动慢时只卡那个窗口，主界面不受影响。

### 路由跟踪

从**本机**用原生 ICMP 逐跳探测（`IcmpSendEcho` 递增 TTL，不需要管理员权限），最多 30 跳。每跳显示 IP、RTT、丢包率，并按顺序补上 **ASN** 与 IP 归属地：

```
1  192.168.1.1      1 ms    内网
2  100.64.0.1      4 ms    内网
3  61.152.x.x      6 ms    AS4812 CHINANET-SH-AP    上海市 电信
```

- ASN 走 Team Cymru 的 DNS 接口（UDP 53），一批 IP 并发查，通常 1 秒内返回。
- 归属地优先百度 opendata（国内中文地名，十几毫秒），查不到再退 ip-api 兜底。
- 查询与逐跳探测并行，结果随跳数实时补齐，不用等整轮跑完。

### 文件管理（SFTP）

侧栏「文件管理」按钮打开独立窗口，复用**同一条 SSH 连接上的 SFTP 子系统**（不额外开端口，二进制安全）。交互参照宝塔面板：

- 列表带目录 / 文件 / 软链图标、大小、权限、修改时间、属主；点表头排序；面包屑直达路径；隐藏文件默认显示。
- 第二条工具条：上传、新建文件夹、新建文件、下载、复制、剪切、粘贴、权限、压缩、解压、删除，随选中项自动启停。
- 右键菜单、Ctrl / Shift 多选、左键拖动框选、Ctrl+A 全选、Esc 清空。
- **把文件或整个文件夹拖进窗口**，松手即上传到当前目录并保留目录结构；分块流式落盘，右上角「上传情况」查看每个文件的进度。
- 图标 / 列表两种视图切换，大图标视图仿资源管理器「中等图标」。
- 文本文件双击进内置编辑器（Ctrl+S 保存，关闭前提醒未保存）；带 NUL 的二进制自动转为下载。
- 复制 / 剪切 / 粘贴不覆盖同名文件（自动改名为 `名字 (2)`），剪切是真正的 `rename`，禁止把目录粘进自身子目录。
- 压缩默认 `.tar.gz`（写 `.zip` 则走 `zip -r`）；解压支持 tar / gz / bz2 / xz / zip。目录下载先压缩再下载。

### 主题

右上角一键切换亮色 / 暗色，已打开的独立窗口会同步切换。终端区域始终深色，和常见 SSH 客户端一致。

---

## 下载

到 [Releases](https://github.com/onsaion2580/SSH-tools/releases) 下载最新 `SSH-Console-vX.Y-win64.zip`，解压后双击 `SSH-Console.exe`。

## 运行要求

- Windows 10 / Windows 11，64 位（不支持 Win7）。
- Microsoft Edge WebView2 运行时：Win11 和更新过的 Win10 一般自带。缺失时程序会弹窗提示并给出微软官方安装页，装完重开即可。

## 数据与凭据

配置在 `%APPDATA%\SSH Console\hosts.json`，`known_hosts` 在同目录。

- 密码、私钥口令、私钥正文全部用 Windows DPAPI 加密（`enc:` 前缀），只有当前 Windows 用户能解密。
- **私钥一律加密备份**：无论是粘贴 PEM 内容还是选择私钥文件，正文都会加密写进 `hosts.json`；之后所有连接只用这份备份，原来的私钥文件删掉、移走都不影响登录。
- 粘贴私钥或密码只在你录入那一次用到；再次编辑主机时密码框留空即沿用已存的值。
- 备份与原文件都不存在时才会提示「密钥验证失败，请重新导入密钥」。
- 主机列表接口不回传明文密码与私钥。

## 常用操作

| 想做的事 | 怎么做 |
| --- | --- |
| 连接主机 | 左栏双击主机，或选中后点顶部「连接」 |
| 新增主机 | 顶部「＋ 新增主机」或侧栏「＋」，弹出独立窗口 |
| 看进程排行 | 点 CPU 或内存卡 |
| 看连接明细 | 点网络卡 |
| 路由跟踪 | 点延迟卡 |
| 服务器信息 | 清屏左侧「设备信息」 |
| 传文件 | 侧栏「文件管理」，或直接把文件拖进窗口 |

---

## 从源码构建

需要 Go 1.26+（`go` 在 PATH 中；国内可用镜像）。

```powershell
$env:GOPROXY = "https://goproxy.cn,direct"
$env:GOSUMDB = "sum.golang.google.cn"
go build -trimpath -ldflags="-H windowsgui -s -w" -o dist\SSH-Console.exe .
```

或直接运行 `.\build.ps1`（会自动查找 Go 工具链并输出到 `dist\`）。

- `-H windowsgui` 去掉控制台黑框，`-s -w` 去符号表，`-trimpath` 去本机路径。
- 前端资源释放到 `%LOCALAPPDATA%\SSH Console\ui\`，每次启动覆盖，保证界面与程序版本一致。
- exe 图标由 `rsrc_windows_amd64.syso` 链接；换图标素材时用 `.\tools\make-icon.ps1` 重新生成 ico，再用 `rsrc` 生成 syso。

调试：设 `$env:SSHCONSOLE_DEBUG = "1"`，前端 JS 错误写入 `%TEMP%\sshconsole.log`。

## 项目结构

```
.
├─ main.go                入口：WebView2 窗口、JS 桥、连接生命周期
├─ files_ops.go           文件管理的后端分支（异步 + 按 req 号回包）
├─ web/                   前端（index.html / styles.css / app.js / host.js / files.js）
│  └─ vendor/             xterm.js、addon-fit、xterm.css
├─ internal/
│  ├─ sshx/               SSH 会话（pty、resize、exec、host key 校验）
│  ├─ files/              SFTP 封装（列目录、改名、递归删除与复制、chmod、上下传）
│  ├─ mon/                远端 /proc 采集（CPU、内存、磁盘、网卡、连接差分）与设备信息
│  ├─ ltrace/             本机 ICMP 逐跳探测
│  ├─ latency/            本机延迟探测
│  ├─ geo/                IP 归属地与 ASN
│  ├─ store/              hosts.json 读写（DPAPI）
│  └─ winx/               剪贴板、文件对话框、DPAPI、消息框、WebView2 检测、拖放
├─ tools/                 图标生成脚本
├─ assets/                mytx.png（图标素材）、app.ico
└─ rsrc_windows_amd64.syso
```

## 技术要点

- **单窗口单 exe**：前端 `//go:embed` 内嵌，运行时释放到本地目录；图标经 `rsrc` 编进 exe 资源。
- **桥调用全异步**：`hostCall` 里只做参数解析，立刻返回 `{pending:true}`，耗时操作丢给 goroutine，完成后按请求号推回**发起请求的那个窗口**，WebView2 回调线程始终空闲。
- **独立窗口互不影响**：每个面板一个 WebView2 用户数据目录，建窗与置前时显式清 `WS_EX_TOPMOST`。
- **延迟与路由在本机做**：原生 `IcmpSendEcho`，不依赖远端是否装了 traceroute / mtr，也不占用 SSH 通道。
- **配置只在本机**：所有敏感字段 DPAPI 加密，密文与当前 Windows 用户绑定。

## 第三方

[xterm.js](https://xtermjs.org/) 与 `@xterm/addon-fit`（终端）、[pkg/sftp](https://github.com/pkg/sftp)、[golang.org/x/crypto/ssh](https://pkg.go.dev/golang.org/x/crypto/ssh)、[WebView2](https://developer.microsoft.com/microsoft-edge/webview2/)（系统运行时）、百度 opendata 与 [ip-api](https://ip-api.com/)（IP 归属地）、Team Cymru（ASN 查询）。

## 已知限制

- 不支持 Win7；需要 WebView2 运行时。
- `hosts.json` 使用 DPAPI 加密，换机器或换 Windows 账户需要重新录入密码 / 私钥。
- 目录不支持直接下载，需先压缩再下载。

## 许可

[MIT](LICENSE) © 2026 onsaion2580

第三方组件的许可归各自作者所有（xterm.js 为 MIT，pkg/sftp 与 golang.org/x/crypto 为 BSD 风格许可）。
