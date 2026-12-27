# SSH Console（Go + WebView2 版）

Windows 桌面 SSH 客户端。**单个 exe，7.0 MB，双击即用，不需要安装。**
由早先的 Electron 版迁移而来（前端原样复用，之后又加了不少功能：多设备、文件管理、路由跟踪、亮暗主题等），
后端换成 Go，体积从 100 MB 级降到 7 MB 级。

## 为什么换 Go

| 方案 | 分发体积 | 说明 |
| --- | --- | --- |
| Electron（旧版） | zip 约 100 MB | Chromium + Node 本体就 180 MB，已裁剪到极限 |
| **Go + WebView2（本版）** | **exe 7.0 MB** | 复用系统自带的 WebView2 渲染，只打包自己的逻辑（含 SFTP 文件管理） |

## 运行要求

- Windows 10 / Windows 11（x64），不支持 Win7。
- 需要 **Microsoft Edge WebView2 运行时**：Win11 与更新过的 Win10 基本都自带。
  真缺失时程序启动会弹窗提示，点「确定」自动打开微软官方安装页
  （Evergreen Bootstrapper，约 1.5 MB），装完重新打开即可。

## 功能

- SSH 终端：xterm.js，全键位（↑↓ 历史、Tab 补全、Ctrl+A/E/U/K/W/L/R、方向键、Home/End/PgUp/PgDn、F1–F12 …），
  复制 / 粘贴 / 全选 / 清屏，右键菜单，Ctrl+滚轮与 Ctrl+加号减号调字号。
- **全页面右键菜单**：终端以外的任何位置（主机列表、监控卡、抽屉表格、设备信息页、各种输入框和弹窗）
  右键都会出「复制 / 粘贴 / 剪切 / 全选」，作用于当前输入框或选中的文字；终端有自己的菜单（含清屏）。
- **私钥一定会加密备份，连接只认备份**：新增主机时既可选私钥文件、也可以把 PEM 整段贴进多行输入框。
  两种来源保存时都会把私钥正文用 DPAPI 加密写进 `hosts.json`（选文件时读出来存一份），
  **之后每次连接都只用这份加密备份**——原私钥文件删掉、移走、换盘都不影响登录。
  密码同理：只在新增/修改时输入一次，之后每次连接都从 `hosts.json` 解密取用。
  文件读不到会拒绝保存并提示，避免留一条连不上的记录；老配置在下次保存或连接时自动补一份备份。
  备份和文件都没了会提示「密钥验证失败，请重新导入密钥」，服务器拒收这把钥匙时也是这句（带指纹）。
  保存前会用后端同一套代码解析一遍，把**密钥类型 + SHA256 指纹**显示在弹窗底部，方便和服务器
  `~/.ssh/authorized_keys` 对照。
- **连接不卡界面**：拨号在后台 goroutine 里做，结果用 `state` 事件回送（`ready` / `error`），
  连接期间界面照常滚动、能点「断开」取消。
- 全局隐藏所有滚动条（终端、抽屉、服务器信息页、侧栏容量都一样，滚动仍可用滚轮）；「直接粘贴私钥」的框会随内容自动增高（贴着内容长，不出现横向滚动条）。
- 右侧监控卡（每秒刷新，图表统一为**近 15 秒**窗口）：CPU、内存、网速（上下行同一条 + 15 秒双面积图 + 峰值徽标）、
  磁盘（读/写速率、IO 延时、IOPS）、延迟（本机 ping，近 15 秒折线）。
- **多设备同时在线**：可以同时连多台服务器，终端标题右边会出现设备标签栏（连两台以上才显示），
  点标签即切换；CPU / 内存 / 网速 / 延迟 / 磁盘 / 设备信息 / 进程与连接明细全部跟着切到那台服务器。
  连了两台以上时，头部只留标签按钮——会话名称/IP 和右侧的 Linux 信息都收起来，省地方；
  左栏里已登录的主机会有绿点 + 左侧绿条 + 底部绿线，一眼能看出哪些连着。
  顶部不再有主机下拉框（只留「连接 / 断开」两个按钮），选主机就点左栏或设备标签。
- **明细都开独立窗口**：点 CPU / 内存 / 网速 / 延迟卡、以及「设备信息」按钮，都不再在主页面铺一层抽屉，
  而是新开一个窗口（自动居中置前），主界面不会变挤；同一个卡再点一次只是把那个窗口提到最前。
  每个窗口用**各自独立的 WebView2 用户数据目录**（`%LOCALAPPDATA%\SSH Console\webview-panel\<key>`），
  所以关掉其中一个窗口不会把别的窗口一起带走（之前共用一个目录，关一个会连带另一个在几秒后消失）。
  所有窗口都是**普通窗口，绝不置顶**：开窗/置前时都会显式清一次 `WS_EX_TOPMOST`
  （`SetWindowPos(..., HWND_NOTOPMOST /* -2 */, SWP_NOMOVE|SWP_NOSIZE)`），点别的程序就能正常盖住它。
- **CPU 卡和内存卡合并成一个「进程排行」窗口**：两张卡里的表格本来就是同一张进程表，所以点哪个都开同一个窗口
  （只开一个，再点另一张卡不新开、只把它提到最前并按那张卡切排序：CPU 卡 → 按 CPU，内存卡 → 按内存）。
  表头「CPU / 内存占比」也可以直接点着排序，点「结束」发 SIGTERM，Shift+点发 SIGKILL。
  窗口副标题里同时给出总 CPU 占用、核数与内存用量。
- 独立窗口的标题栏和任务栏**用同一个应用图标**（建窗时 `WM_SETICON` 打上内嵌 ico），不会出现 Windows 默认图标。
- 点网速卡 → 当前连接列表（进程名、协议、状态、本地/远程 IP:端口、**位置**、上下行速率与累计，可结束进程）。
  位置列只把没查过的 IP 一次性批量丢给后端（`geo.batch`），查完由后端广播回来就地补上；内网 IP 直接写「内网」，
  查询在后台 goroutine 里跑，慢也不会卡住窗口。
- **新增主机是独立窗口**：顶部「＋ 新增主机」和侧栏「＋」都开一个小窗口（表单铺满窗口），
  保存或取消后窗口自己关掉，主窗口的列表靠后端广播（`hosts` 事件）自动刷新；编辑已有主机仍在主窗口里弹窗。
- **双击主机即连接**：左栏点一下选中，再点一下（420ms 内）就直接连，不用去按顶部「连接」。
- 点延迟卡 → **路由跟踪**：从**本机**用原生 ICMP 逐跳探测（`IcmpSendEcho`，不需要管理员权限），
  第一行是本机出口 IP，随后是路由器、上级网关……一直到目标，最多 30 跳；
  每跳显示 IP、RTT、丢包率，并按顺序补上 **ASN** 和 IP 归属地（内网 IP 直接标「内网」）；
  ASN（如 `AS4812 CHINANET-SH-AP`）夹在 IP 和位置之间，走 Team Cymru 的 **DNS 接口**（UDP 53，
  不额外发 HTTP、不加体积），一批 IP 并发查完通常 1 秒内出结果。
  归属地优先走**百度 opendata 国内接口**（一条十几毫秒、中文地名，30 跳一轮出完），
  查不到再退回 ip-api 兜底——之前一直显示「未知」是因为只用了境外的 ip-api。
  窗口里有「重新探测」按钮。之前这里显示不全（只有 1~2 跳），是因为老实现是在**服务器上**朝服务器自己的公网 IP 发包，注定只有一两跳。
- 连上后「清屏」左侧有 **设备信息** 按钮：一次性拉取并展示操作系统 / 内核 / 架构 / 主机名、
  CPU 型号表（名称、核心数、频率、缓存、BogoMips）、CPU 八项占用（用户/系统/Nice/空闲/IO/硬中断/软中断/实时）、
  内存与交换、各网卡收发总量与实时速率、文件系统表（大小 / 已用 / 占比 / 可用 / 挂载点）。
- **登录横幅**：连上后先打出和正常 SSH 工具一样的一段欢迎信息（`● 已连接 host（user）`、
  系统版本 / 主机名 / 运行时长、上次登录、以及 `/etc/motd` 内容），然后再把控制权交给终端。
- **亮 / 暗主题**：右上角有纯文字切换按钮（暗色 / 亮色，不带表情符号），选择会同时记进 localStorage
  和主进程，下次启动沿用；切换时**已经打开的独立窗口（CPU / 内存 / 网速 / 延迟 / 路由、服务器信息）会一起跟着变**。
  两套配色都由 CSS 变量统一驱动（`--surface / --card-1 / --text-strong / --faint …`），
  终端区域始终保持深色（和常见 SSH 客户端一致）；顶部那条工具条也是固定深色，所以里面的设备标签
  用一套固定的深色配色（`#1a2330` 底、选中偏蓝），不会在亮色主题下出现「连着的黑、没连的白」的混搭。
- 左侧栏「磁盘容量」：连上时刷一次，之后每 30 秒一次，列出各分区 **可用 / 总量 + 占用百分比 + 占用条**
  （只看真实挂载点，tmpfs / overlay 之类的伪文件系统不占地方；根分区排第一，固定露出 **5 条**，
  更多往上滑鼠标滚轮查看，最多保留 12 条）。
- **文件管理（SFTP）**：磁盘容量标题右边的「文件管理」按钮，单独开一个窗口，走**同一条 SSH 连接上的
  SFTP 子系统**（不额外开端口、不拼 `ls` 命令，二进制安全）。列表带目录/文件/软链图标、大小、权限、
  修改时间、属主；支持双击目录进入、双击文件下载、面包屑路径框直接跳转、上级 / 主目录、
  新建文件夹（支持 `a/b` 多级）、重命名、删除（目录递归，带二次确认）、多选上传、下载到本地指定位置。
  所有远端操作都在后台 goroutine 跑，**列慢盘目录或传大文件时界面不会卡**；
  文件对话框的 owner 取发起请求的那个独立窗口的顶层 HWND，关掉对话框后窗口不会被系统顺手最小化。
  交互照着宝塔那套补齐：
  - **第二条工具条**：上传、新建文件夹、新建文件、下载、复制、剪切、粘贴、权限、压缩、解压、删除，
    按钮跟着选中项自动启用/禁用；右键空白处是另一套菜单（新建文件夹 / 新建文件 / 上传 / 粘贴 / 刷新 / 显示隐藏）。
  - **右键菜单**：编辑或打开、下载到本地、重命名、复制、剪切、修改权限、压缩、删除，
    以及「切换成大图标 / 切换成列表」。
  - **双击**：WebView2 里 `dblclick` 事件不稳，行内自己按「同一行 450ms 内点两下」判双击
    （原 `dblclick` 监听留作兜底），双击目录进入、双击文本文件开编辑器。
  - **两种视图**：右上角「图标 / 列表」一键切换，大图标视图仿资源管理器「中等图标」
    （104×96 方格、30px 图标、名称两行截断），选择记在 `localStorage['woker.fileView']`。
  - **拖拽上传**：把文件或**整个文件夹**拖进窗口，松手即上传到当前目录（遮罩提示目标路径）；
    文件夹先逐级 `mkdir`、按「父目录在前」排序，再按 512 KB 分块 `files.uploaddata` 流式落盘
    （首块 `append:false` 覆盖、后续 `append:true` 续写），底部状态栏显示 `正在上传 n/m` 与百分比。
  - **多选**：Ctrl 点选、Shift 连选、Ctrl+A 全选、Esc 清空；选中几项，表头就显示「选中 N」。
  - **复制 / 剪切 / 粘贴**：同目录粘贴自动改名成「名字 (2)」不覆盖；剪切是真正的 `rename`，
    禁止把目录粘进它自己的子目录。
  - **权限**：弹框预填当前八进制（rwx 自动换算 755 这种），可批量改，只接受 ≤ 777。
  - **压缩 / 解压**：默认 `.tar.gz`（写成 `.zip` 就走 `zip -r`），解压认
    tar.gz / tgz / tar.bz2 / tbz2 / tar.xz / txz / tar / zip / gz，zip 解不开时回退 `python3 -m zipfile`。
  - **在线编辑**：文本文件双击直接进内置编辑器（Ctrl+S 保存，Esc/关闭时有未保存提醒），
    长行自动折行不出现横向滚动条；带 NUL 的二进制文件自动转成下载，不在编辑器里放乱码。
  - **排序**：点「名称 / 大小 / 修改时间」表头切换升降序；点开头的隐藏文件默认就显示，没有开关，
    表头项数按真实条目数显示。
  - 目录不直接下载：先勾选点「压缩」，再把压缩包下载下来（宝塔同款行为）。
- 主机配置与 Electron 版共用同一份 `%APPDATA%\SSH Console\hosts.json`，密码/私钥口令仍用
  Windows DPAPI 加密（`enc:` 前缀）；从旧版迁过来不需要重新录入。

## 目录结构

```
ssh-go/
├─ main.go                 程序入口：WebView2 窗口、JS 桥、资源释放、连接生命周期
├─ web/                    前端（从 Electron 版 1:1 复制，只多了一个 host.js）
│  ├─ index.html
│  ├─ styles.css
│  ├─ app.js               界面逻辑（与原版完全相同）
│  ├─ host.js              ★ 把 window.hostCall 包装成 window.api，等价于原 preload
│  ├─ files.js             ★ 文件管理窗口的页面逻辑（SFTP 浏览 / 多选 / 右键菜单 / 复制粘贴 / 压缩解压 / 在线编辑）
│  └─ vendor/              xterm.js / addon-fit.js / xterm.css
├─ files_ops.go            ★ 文件管理的后端分支（异步执行 + 按 req 号、sid 广播结果）
├─ internal/
│  ├─ sshx/                SSH 会话（golang.org/x/crypto/ssh，pty、resize、Exec）
│  ├─ files/               ★ SFTP 封装（列目录 / 建目录 / 建空文件 / 改名 / 递归删除 / 递归复制 / chmod / 上下传）
│  ├─ mon/                 远端 /proc 采集（CPU、内存、磁盘、网卡、ss/netstat 连接差分）+ 设备信息快照
│  ├─ ltrace/              本机 ICMP 逐跳探测（iphlpapi 的 IcmpSendEcho，路由跟踪走这里）
│  ├─ geo/                 IP 归属地 + ASN（百度 opendata 优先，ip-api / Team Cymru 兜底）
│  ├─ latency/             本机延迟探测（原生 ICMP，失败退化为 TCP 连接计时）
│  ├─ store/              hosts.json 读写（DPAPI 加解密，格式与旧版一致）
│  └─ winx/                剪贴板、文件选择框（打开/多选/另存为）、DPAPI、消息框、WebView2 运行时检测、拖放
├─ tools/                  图标生成脚本
├─ assets/
│  ├─ mytx.png             原始图标素材
│  └─ app.ico              多尺寸图标（16/24/32/48/64/128/256）
├─ rsrc_windows_amd64.syso exe 图标资源（由 rsrc 生成，构建时自动链接）
└─ dist/SSH-Console.exe    产物
```

## 图标

素材是 `assets/mytx.png`（192×192，白色圆角卡片 + 浅灰剪影，四角透明）。

**图标完全按原图生成**：不做任何裁切、不垫底板、不描边，原图自己的圆角与透明区就是最终轮廓，
每一档尺寸（16/24/32/48/64/128/256）都带 alpha 通道，放在任意底色上都不会出现额外边框。

重新生成（换素材时）：

```powershell
# 1) 原图 → 多尺寸 app.ico（默认≈原样；加 -plate 会垫一层深色圆角底板，仅当原图在浅色底上实在看不清时用）
.\tools\make-icon.ps1 -src assets\mytx.png
# 2) ico → exe 资源（先装一次：go install github.com/akavel/rsrc@latest）
$env:GOPROXY = "https://goproxy.cn,direct"
rsrc -ico assets\app.ico -o rsrc_windows_amd64.syso -arch amd64
# 3) 重新 build 即可
```

运行时窗口/标题栏图标由 `winx.SetWindowIcon` 单独设置（`assets/app.ico` 内嵌进 exe 后释放到
`%LOCALAPPDATA%\SSH Console\app.ico` 再 `LoadImageW` 加载）。

## 构建

需要 Go 1.26+（已装好并把 `go` 放进 PATH；国内可走清华镜像下载）。

```powershell
$env:GOPROXY = "https://goproxy.cn,direct"      # 国内镜像
$env:GOSUMDB = "sum.golang.google.cn"
go build -trimpath -ldflags="-H windowsgui -s -w" -o dist\SSH-Console.exe .
```

或直接跑 `.\build.ps1`。

- `-H windowsgui` 去掉控制台黑框（否则一启动会弹一个命令行窗口）。
- `-s -w` 去符号表和调试信息；`-trimpath` 去掉本机路径。
- 前端资源用 `//go:embed web` 打进 exe，运行时会释放到
  `%LOCALAPPDATA%\SSH Console\ui\`（每次启动覆盖，保证界面与程序版本一致）。

## 实现要点

- **JS 桥**：Go 侧 `webview2.Bind("hostCall", ...)` 只暴露一个函数，
  `web/host.js` 把它包装成 `window.api`（`hosts.*`、`ssh.*`、`monitor.onEvent`、`kill`、`clip.*`），
  `app.js` 基本原样复用（只在图表窗口、静态卡不可点等处做了小改动）。
- **终端数据**：SSH 输出先按 6 ms 合并成批，再 base64 编码经 `Eval("__hostEmit(...)")` 推给前端，
  JS 侧还原成字节写进 xterm，多字节中文不会被截断；键盘输入同样按 UTF-8 字节 base64 回传。
- **页面 CSP**：`script-src` 必须含 `'unsafe-inline'`，否则 WebView2 注入的桥接脚本会被拦掉，
  表现是界面能显示但所有调用都没反应。
- **延迟**：优先 `iphlpapi!IcmpSendEcho`（不需要管理员、无子进程），拿不到 IPv4 或创建句柄失败时
  退化成 TCP 连接计时，卡片上仍然有数字。
- **图表窗口**：后端 CPU/内存/网速/磁盘每秒采一次（`mon.Start` 里 `tickBase` 间隔 1000 ms），
  前端保留最近 15 个采样点并用固定 15 秒的横轴（点数不足时靠右对齐、随时间向左生长），
  延迟同样是每秒一个点、保留 15 个 —— 三张图的时间跨度一致。
- **磁盘容量**：`df -Pkl`（`-P` 固定列、`-k` 用 1K 块、`-l` 只看本地文件系统，避免卡在失联的 NFS 上），
  在独立的 exec 通道里跑，跟终端互不干扰；解析后丢掉伪文件系统、同挂载点去重、根分区排最前、最多 12 条，
  连上时跑一次，之后每 30 秒一次（`tickVol`）。侧栏每条固定 54px、容器 270px 正好露出 5 条，
  超出靠滚轮滚。解析逻辑有单测：`go test ./internal/mon`。
- **路由跟踪**：完全在**本机**发起 ICMP 逐跳探测（`internal/ltrace`，`IcmpSendEcho` 递增 TTL），
  第 0 跳是本机出口 IP，之后每一跳回来就立刻推给前端（事件 `route/phase=hop`），
  全跑完发 `phase=done`。不依赖远端装没装 traceroute/mtr，也不占用 SSH 通道。
- **IP 归属地 + ASN**：归属地先走百度 opendata（国内机房、中文地名、RTT 十几毫秒），
  查不到再退回 `ip-api.com` 批量接口（一次最多 100 个 IP，只要一趟往返）；
  ASN 走 Team Cymru 的 DNS 接口（纯 UDP 53，经 223.5.5.5 / 119.29.29.29 解析）。
  请求/解析是手写的几十行 HTTP/1.1（换成 `net/http` 会让 exe 从 6.6MB 涨到 8.7MB）。
  从国内访问境外接口单次往返就有 0.5~3 秒，所以既不能逐跳串行查、也不能等跟踪跑完再查：
  每跳进来就丢进 `geoPump`，攒够 500ms 没有新跳就发一批、查完立刻推 `phase=geo` 把「位置」列补上，
  于是归属地基本跟跟踪同时到。内网与回环直接返回「内网」不走网络；结果进程内缓存 512 条；
  批量接口失败（限流/超时）时回退成逐条 4 路并发补，仍然比串行快一个数量级。
- **设备信息**：一条复合命令一次往返取全量 —— `@@OSREL/@@SYSNAME/@@KERNEL/@@ARCH/@@HOST/@@NPROC/@@CPUINFO/@@STAT1/@@MEM/@@NET1`
  + `sleep 1` + `@@STAT2/@@NET2/@@DF`，靠 `@@标记` 切段；CPU 分项与网卡速率由两次 `/proc/stat`、`/proc/net/dev`
  的差值算出，CPU 型号按型号合并同型核心（避免一核一行）。
- **文件选择框（两次踩坑，现已修好）**：`OPENFILENAMEW` 在 x64 下是 **152 字节**，字段顺序为
  `lpstrFile(48) → nMaxFile(56) → [4 字节空洞] → lpstrFileTitle(64) → nMaxFileTitle(72) → [4 字节空洞] → lpstrInitialDir(80) …`。
  第一版把指针写在 DWORD 之前 → `Flags` 错位读到垃圾值，`OFN_ENABLEHOOK` 位被误点亮就去调野指针，表现为「点浏览就闪退」；
  第二版把 `nMaxFileTitle` 直接接在 `nMaxFile` 后面、结构体压成 144 字节 → Windows 按自己的偏移读到的 `Flags` 是 0，
  `GetOpenFileNameW` 立刻返回失败（`CommDlgExtendedError=0x1`），表现为「点浏览没反应」。
  现在两个空洞都显式写成 `_ uint32`，`internal/winx/openfile_test.go` 用反射把每个字段偏移和总大小 152 钉死；
  `pickFileModal` 里还有一层兜底：结构体大小不是 152 就直接放弃并写日志，不会再静默失败。
  对话框跑在一条 `runtime.LockOSThread` 的独立 goroutine 上（先 `CoInitializeEx` 成 STA），
  用 `PickFileAsync` 异步返回，选完以 `keyfile` 事件把路径推给前端 —— 不占 WebView2 的回调线程；
  `owner` 传主窗口句柄，所以对话框是应用模态的。失败时如果 `CommDlgExtendedError` 非 0，会写进调试日志（`SSHCONSOLE_DEBUG=1` 时）。
- **为什么还有一层「异步回包」**：`sys.detail`（一条条跑远端命令）和 `proc.kill`（`conn.Exec`）以前虽然不在
  `files.*` 分支里，但在 `hostCall` 回调线程里同步执行，点开「设备信息」或结束进程时窗口一样会僵住。
  现在桥调用统一支持挂起：请求体带自增 `N`，`asyncTo(src, N, fn)` 立刻回 `{__pending:true}`，
  后台跑完用 `emitTo(src, …)` 只推给**发起请求的那个窗口**（`Dispatch`+`Eval`，`recover` 兜住已关闭的窗口），
  前端 `host.js` 用 `waiters` Map 按 `N` 认领 Promise（180 秒超时提示「请求超时（服务器没回应）」）。
- **独立窗口冷启动也不能卡主窗口**：`panel.open` 统一走 `asyncTo`。设备信息、CPU/内存进程排行、
  网络连接、延迟路由跟踪和文件管理虽然各自有 WebView2 初始化与 ready 等待，但这段等待只发生在后台 goroutine；
  主窗口的桥回调立即归还，慢的只有正在创建的独立窗口。
- **文件管理为什么全异步**：`files.*`（home / list / mkdir / newfile / rename / remove / paste / chmod / compress / extract / read / write / upload / uploadpaths / uploaddata / download）
  在 `handleCall` 里只做参数解析，立刻返回 `{ok:true,pending:true}`，真正的 SFTP 动作丢给 goroutine，
  做完用 `{type:'files', sid, req, op, ok, …}` 广播回窗口，前端先按 `sid` 认领、再按自增 `req` 号对上 Promise。
  这样列一个慢盘目录、传几百兆文件时，WebView2 回调线程一直是空的，界面不会假死。
  SFTP 走 `github.com/pkg/sftp`（只多了 240 KB），复用同一条 SSH 连接的子系统通道，不额外开端口，
  上传/下载都是流式拷贝，二进制安全；家目录用 `sftp.Getwd()` 拿，路径统一 `Clean`，`..` 不会翻出根。
- **文件对话框的 owner**：必须传**发起请求的那个独立窗口的顶层 HWND**（`panelOwner(kind, sid)`）。
  早先图省事用 `currentWin()`（WebView2 控件句柄）当 owner，对话框关掉之后宿主窗口会被系统顺手最小化，
  看起来就像「点完上传窗口没了」；现在选完还会 `RestoreIfMinimized(owner)` 兜一层。
- **侧栏「文件管理」按钮点不动过一次**：`.vol-panel` 是 flex 列且 `max-height:46%`，
  加进来的按钮比原来那行小字高，`.vol-head` 被 flex 压缩，按钮视觉上盖在 `vol-list` 上、
  实际点击落到第一行容量上（点击探针打出来的 `e.target` 是 `vol-row`）。
  修法是 `.vol-head { flex: 0 0 auto }` + 把按钮高度钉到 22px，并让 `.file-tools .btn` 不参与收缩。
- **建立连接为什么异步**：`ssh.connect` 以前在 `hostCall` 回调里同步拨号，WebView2 的回调线程被占住，  拨号期间所有 JS 调用排队、整个窗口卡死（连不上时最长要等 12 秒超时）。
  现在 `ssh.connect` 立刻返回 `{ok:true,pending:true}`，真正的拨号在 goroutine 里做，
  结果用 `state` 事件回送（`ready` 带主机名、`error` 带原因）；`connGen` 给每次连接编号，
  拨号期间用户点断开或换主机，迟到的连接会自己关掉，不会“诈尸”接管界面。
- **为什么不会再整窗闪退**：以前 `ss -tinap` 的部分套接字只有 `bytes_sent`、没有 `bytes_received`（刚建连或半关闭），
  `diffConns` 只判了其中两个指针就去解引用，于是 `tickConns` 在连上 1~2 秒后让整个进程 panic 退出
  （go 版没有崩溃弹窗，用户看到的就是“连上就闪退”）。现在上下行各自独立判空，缺一边只留空值；
  `Monitor.loop` 每一拍都包了 `recover`，桥方法 `handleCall` 有顶层 `recover` 并写日志，
  `ssh.connect` 的拨号 goroutine、路由跟踪也都各自兜住 —— 单个采集/命令出错只丢一拍数据，不会再带走进程。
  `internal/mon/conns_test.go` 里用「只有 `bytes_sent` 的 ESTAB」把这条回归钉死。

## 调试

```powershell
$env:SSHCONSOLE_DEBUG = "1"   # 打开后：前端 JS 错误写入 %TEMP%\sshconsole.log，库日志写入 %TEMP%\sshconsole-lib.log
.\dist\SSH-Console.exe
```


