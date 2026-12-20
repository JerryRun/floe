# Floe — Server File Workspace for Windows

<p align="center">
  <strong>Move and manage files across servers—from one Windows workspace.</strong>
</p>

<p align="center">
  Windows 上的多服务器文件工作台。<br>
  在一个窗口中管理本地与远程文件，从服务器 A 向服务器 B 传输文件，编辑和预览远程内容，打开 SSH Terminal，并用 Ctrl+K 随时查找服务器命令与操作说明。
</p>

<p align="center">
  <a href="https://github.com/JerryRun/floe/releases/latest/download/Floe.exe"><strong>Download Floe for Windows</strong></a>
  ·
  <a href="https://github.com/JerryRun/floe/releases/latest">Release Notes</a>
  ·
  <a href="#quick-start">Quick Start</a>
</p>

<p align="center">
  <a href="https://awesomemygo.dev/apps/floe">
    <img src="https://awesomemygo.dev/badge.svg" alt="Listed on Awesome MyGo">
  </a>
</p>

<p align="center">
  Windows x64 · Portable · No installation required · Open source
</p>

Floe 面向在 Windows 上管理 Linux 服务器、支持 SFTP/FTP 的 NAS 和远程文件的开发者与运维人员。左右两侧可以分别打开本地目录或不同服务器，在同一个工作流中完成浏览、传输、校验、编辑、预览和 SSH 操作，并把常用命令、地址、账号说明和故障处理步骤保存在随时可搜索的速查知识库中。

![使用 Floe 在 Build Server 和 Production Server 之间传输并校验文件](docs/demo/floe-server-to-server.gif)

> 从服务器 A 到服务器 B，一次完成，无需手动先下载到本地再重新上传。传输由 Windows 上运行的 Floe 协调和执行。

## Why Floe?

### Server → Server

在左右面板中打开两台服务器，拖动文件或目录即可创建跨服务器传输任务。传输过程统一显示源端读取速度、目标端写入速度、进度、校验进度和预计剩余时间。

### Remote File Workspace

同时管理本地目录、SFTP 和 FTP 会话。远程文件可以直接打开、查找、编辑和预览，不需要每次先下载、修改后再上传。

### SSH + File Management

从当前 SFTP 会话一键打开 Windows Terminal。可以选择新标签、右侧窗格或下方窗格，让文件操作和服务器命令保持在同一工作流中。

### Ctrl+K Server Quick Reference

按 `Ctrl+K` 随时搜索或记录部署命令、服务器地址、账号说明、配置文件位置和故障处理步骤。速查内容保存在本机 SQLite 知识库中，让服务器文件、SSH 操作和运维知识留在同一个工作区。

## Built for reliable transfers

- **完成前校验**：写入完成后使用远端 SHA-256 或回读校验，确认内容一致后完成任务。
- **暂停与恢复**：传输队列支持暂停、恢复、删除和分类查看历史任务。
- **冲突处理**：支持覆盖、跳过、仅源文件更新时覆盖、自动重命名或逐个询问。
- **主机指纹确认**：首次连接 SFTP 服务器时显示并确认 SHA-256 主机指纹，已记录主机的密钥变化会被拒绝。
- **本地凭据加密**：会话密码使用本机随机 AES-GCM 密钥加密保存，不写入明文。
- **可追踪错误**：操作日志记录连接、目录读取、传输、编辑和媒体播放错误的具体原因。

## Product preview

### 双面板文件工作区

本地目录和远程服务器可以自由放置在左右面板。支持多个本地或远程标签、目录书签、多文件选择和双向拖放。

![Floe 双面板文件工作区与传输队列](docs/screenshots/floe-main.png)

### 可重复执行的发布任务

将来源、目标、过滤规则、目录结构、并发、校验和冲突策略保存为模板，重复执行常用发布或备份流程。模板不包含密码或私钥。

![Floe 发布任务模板](docs/screenshots/floe-publish.png)

### 明确的文件冲突处理

目标文件已存在时，先比较来源和目标信息，再选择覆盖、跳过、仅更新时覆盖或自动重命名，也可以将选择应用到本批次后续冲突。

![Floe 文件冲突处理](docs/screenshots/floe-conflict.png)

### Ctrl+K 运维速查

不离开文件工作区即可查找与当前服务器相关的命令和说明。速查支持智能短语、双引号精确搜索、统一上下文、敏感字段隐藏、全文编辑，以及文本或 Markdown 文件导入。

```text
Ctrl + K

nginx production
├─ 配置文件：/etc/nginx/nginx.conf
├─ 检查配置：nginx -t
├─ 重新加载：systemctl reload nginx
└─ 发布说明：先检查 upstream，再执行健康检查
```

截图使用匿名演示数据，不包含真实服务器、账号或用户文件。

<a id="quick-start"></a>

## 5 分钟快速开始

### 1. 下载

下载最新的 Windows x64 便携版：

**[Download Floe.exe](https://github.com/JerryRun/floe/releases/latest/download/Floe.exe)**

无需安装，也不要求 Windows 主机预先安装 Go。你可以同时下载 **[SHA256SUMS.txt](https://github.com/JerryRun/floe/releases/latest/download/SHA256SUMS.txt)** 校验文件完整性。

### 2. 启动工作区

双击 `Floe.exe`。Floe Core 会在本机启动，并自动打开文件工作区。关闭工作区页面不会停止 Core，可以通过系统托盘重新打开或退出 Floe。

双击 Windows 系统托盘图标，或在托盘菜单中选择「打开桌面窗口」，即可使用采用 MyGo 原生控件的桌面工作区。原生窗口依照 Web UI 的会话侧栏、双面板文件区和底部任务区排列，并连接同一个 Floe Core。托盘里的「在浏览器中打开」提供浏览器入口。关闭任一窗口后，Floe 继续在托盘运行。

Windows 桌面版默认打开原生窗口。可运行 `Floe.exe --gui=false --no-open` 启动后台服务和托盘，再从托盘选择在浏览器中打开。双击 `.html` 或 `.htm` 文件后，点击编辑器右下方的「预览」即可分屏查看渲染结果。桌面版通过 Microsoft Edge WebView2 复用网页版的 HTML 编辑和预览界面。

### 3. 添加服务器

点击左侧服务器区域的 `+`，填写会话名称、协议、地址、端口和登录信息。首次连接 SFTP 主机时，请通过服务器控制台或管理员提供的信息核对 SHA-256 主机指纹。

**通过 FRP 访问内网 SSH**：访问端只需 Floe.exe，不用另外安装 frpc。设备端仍须运行 frpc 并注册代理，公网侧仍需 frps。普通 TCP 映射继续使用「直接连接」。

1. 在桌面版或 Web 版搜索框旁点击「管理 FRP 节点」，填写 frps 地址、控制端口、Token 和可选的 FRP 用户。建议启用 TLS；使用受信证书的节点可在高级设置中开启系统 CA 校验。测试节点只验证登录，不验证设备是否在线。
2. 在 SFTP 会话中选择节点和连接方式。**STCP** 通过节点中转；**XTCP** 仅尝试 P2P；**FRP 自动** 默认先等待 3 秒建立 XTCP，失败再尝试 STCP。自动模式要求设备端分别注册两个不同名称的代理，且指向同一个 SSH 服务。FTP 只支持直接连接。
3. 代理名称填写设备端的 `name`，访问密钥填写对应的 `secretKey`，不是节点 Token 或 SSH 密码。跨用户访问时在高级设置填写代理所属用户，并请管理员确认访问权限。需要时可配置 STUN 地址、QUIC/KCP、压缩和本机回环端口。
4. 填写 SSH 登录信息，点「测试连接」或「保存并连接」。首次连接请独立核对主机指纹。不同线路共用同一 SSH 身份；密钥变化不会自动放行。点击面板底部的 P2P 或中转状态可查看实际代理。回退发生在单次建连时，不会迁移已建立的 SSH 连接。

Floe 在进程内运行 Visitor，SFTP 使用内存流，外部 SSH 终端通过 `127.0.0.1` 连接。默认由系统分配端口。已打开的面板、预览和传输任务会持有会话；闲置约 2 分钟后释放 SFTP，最后一条连接关闭约 1 分钟后释放 Visitor。退出 Floe Core 会关闭隧道。修改节点在下次新建连接时生效。请仅使用可信节点，妥善保护数据目录中的 `frp_nodes.json`、`sessions.json` 和 `session.key`。

### 4. 打开第二个位置

在另一侧打开本地目录、另一台服务器或支持 SFTP/FTP 的 NAS。左右两侧可以是以下任意组合：

```text
Local   ↔ Server
Server  ↔ Server
Server  ↔ NAS
```

### 5. 开始传输

选择文件或目录并拖动到另一侧，或使用面板工具栏中的上传/下载按钮。Floe 会创建传输任务，并显示读取、写入和校验进度。

### 6. 记录常用命令和说明

按 `Ctrl+K` 打开速查，记录服务器命令、地址、账号说明、配置位置或操作步骤。以后无需离开 Floe，即可通过关键词或双引号精确搜索快速找回。

## What you can do

### 管理多台服务器

- 使用分组会话树保存和整理 SFTP、FTP 与本地位置。
- 在左右两侧创建多个本地或远程标签。
- 使用目录书签快速返回服务器上的常用路径。
- 修改已保存会话；已连接会话会安全断开，并在下次打开时使用新配置。
- 右击会话即可复制 IP 或主机地址。

### 传输文件和目录

- 在本地、SFTP 和 FTP Provider 之间传输文件或目录。
- 使用自适应分块、请求流水线和 Provider 能力控制并发。
- 分别显示源端读取速度和目标端写入速度，重试产生的实际 I/O 也计入统计。
- 保存传输模板，用于重复执行发布、备份和同步任务。
- 任务恢复根据保存的来源与目标会话自动连接，不依赖文件面板当前是否打开会话。

### 编辑和预览远程文件

- 预览和编辑 UTF-8 文本，支持语法高亮、行号、查找替换和行列跳转。
- 保持 UTF-8 BOM、LF/CRLF，保存前检测远端冲突并使用原子写入。
- 使用源码与渲染结果分屏预览 Markdown。
- 实时渲染 HTML，并调整预览设备尺寸。
- 查看 PNG、JPEG、GIF 等图片，支持缩放、前后切换和缩略图。
- 播放 MP4，并使用内置 hls.js 播放同一 Provider 中的 M3U8/HLS 内容。
- 预览 PDF，支持翻页、跳转、缩放和适应宽度。
- 刷新预览以重新读取文件；文本有未保存修改时先确认。

### 连接 SSH Terminal

- 在 Windows Terminal 新标签、右侧窗格或下方窗格打开当前 SFTP 会话。
- 使用一次性、短时有效的 AskPass 令牌输入已保存密码。
- 密码不会出现在 PowerShell 命令或进程参数中。
- Core 确认主机指纹后，Windows OpenSSH 使用 `accept-new` 记录首次出现的主机密钥。

### 开发工具箱

- JWT 解析，以及 HS256/384/512 生成与验签。
- UTF-8 Base64 / Base64URL、URL 参数值和表单编码解码。
- 日期时间转换：秒与毫秒时间戳、ISO、RFC、UTC、Mongo ObjectID 时间前缀及 Excel 1900 日期序列；可选择本地时区或 UTC。
- 日期输入留空时按浏览器绘制帧实时刷新，毫秒时间戳与 Excel 日期小数同步变化；输入具体日期后保持固定。
- JSON 格式化、压缩、键排序、缩进调整和转义字符串解析，保留大整数精度。
- 使用 jq 表达式过滤 JSON，例如 `.items[] | select(.active == true) | .name`。输入与计算留在本机；jq 最多执行 5 秒，结果最多 5000 项、共 4 MiB。
- JSON 结构比较按路径标记新增、删除和修改，支持只显示差异和复制结果；对象键顺序不影响比较，数组按索引比较。

### Ctrl+K 速查服务器知识

- 使用 `Ctrl+K` 搜索或记录命令、地址、账号和操作说明。
- 支持智能短语、双引号精确搜索、按命中位置加载统一上下文、敏感字段隐藏和全文编辑。
- 支持选中文字快速复制、长内容全屏阅读，以及文本或 Markdown 文件导入。
- 速查内容使用本机 SQLite FTS5 索引搜索，并可将知识库移动到自定义目录。

### 使用命令行

GUI 与 `floe ctl` 共用同一个 `Floe.exe`。CLI 可以在浏览器工作区未打开时管理会话、读取目录和文本、查看日志，以及执行本地或跨服务器传输。

```powershell
.\Floe.exe ctl version
.\Floe.exe ctl help
.\Floe.exe ctl sessions
.\Floe.exe ctl session show <会话ID>
.\Floe.exe ctl frp-nodes  # 列出已配置的节点 ID（不输出令牌）
.\Floe.exe ctl session add --name build --host 192.0.2.10 --user root --password-stdin
.\Floe.exe ctl session update <会话ID> --keepalive --alive-interval 60 --alive-count 3
.\Floe.exe ctl session delete <会话ID>

# 服务器下载到本地
.\Floe.exe ctl get -j 4 <会话ID> /remote/file.bin C:\Downloads\file.bin

# 本地上传到服务器
.\Floe.exe ctl put -j 4 C:\build\file.bin <会话ID> /release/file.bin

# 在两个服务器之间创建一次传输工作流
.\Floe.exe ctl get -j 4 <源会话ID> /remote/file.bin <目标会话ID> /remote/copy/file.bin
.\Floe.exe ctl put -j 4 <源会话ID> /release/source.bin <目标会话ID> /release/file.bin

.\Floe.exe ctl logs --limit 100
.\Floe.exe ctl logs clear
```

首次通过 CLI 连接尚未信任的 SFTP 主机时，Floe 会显示 SHA-256 主机指纹并要求确认。`get` 和 `put` 复用 GUI 的传输引擎，完成前逐块回读并核对 SHA-256。如果已把 Floe 所在目录加入 `PATH`，命令可简写为 `floe ctl ...`。

## Security and local data

Floe 的工作区由本机 Core 提供，运行数据默认保存在 `%LOCALAPPDATA%\Floe`，不要求注册账号或连接 Floe 云服务。

| 文件 | 内容 |
| --- | --- |
| `sessions.json` | 已保存的服务器会话和加密的 FRP 访问密钥 |
| `frp_nodes.json` | 可复用的 FRP 节点与加密的 Token |
| `session.key` | 会话凭据的本地加密密钥 |
| `tasks.json` | 传输任务与恢复信息 |
| `activity.json` | 最多 1000 条操作日志 |
| `transfer-templates.json` | 发布和传输模板 |
| `settings.json` | 启动和知识库位置设置 |
| `memories.db` | 速查内容、元数据及 SQLite FTS5 搜索索引 |

速查知识库可以移动到自定义目录。Floe 支持复制当前知识库后切换，也可以直接打开目标目录中已有的知识库。升级后首次启动会自动将旧的 `memories.json` 与 `memory.key` 导入 `memories.db`，旧文件保留作为迁移备份。

当前 `memories.db` 未启用数据库页级加密，请不要在速查中长期保存明文密码、私钥等高敏感凭据。界面仍会隐藏常见密码字段，并禁止通过密码值搜索。

## Current limitations

Floe 仍处于早期版本，当前边界包括：

- 当前提供 Windows x86_64 构建，产品界面以中文为主。
- 单次目录任务最多递归 2000 个文件。
- SFTP 上传、下载和 FTP 下载支持多路并发；为兼容不同服务器，SFTP 上传限制为一个写入槽，但单文件仍使用内部请求流水线。
- 标准 FTP 不保证对同一文件进行随机并发写入，因此 FTP 上传使用单条顺序数据流。
- FTP 控制连接每 15 秒发送保活命令；连接失效后，下一次目录、状态或写入操作会自动重新登录并安全重试一次。
- 单次网络读写空闲超过 20 秒会结束并返回明确错误，避免任务永久卡住。
- 私钥口令可以保存在会话中或通过 CLI 的 `--password-stdin` 提供，但尚未接入 Windows Credential Manager。
- SFTP 目标优先在远端计算分块 SHA-256；服务器不支持远程哈希时，Floe 会回读分块完成校验。
- PNG、JPEG 和 GIF 可以生成缩略图，其他图片格式显示标准图片图标。
- M3U8 中同一 Provider 的相对资源由 Floe 读取；外部 HTTP 地址仍可能受到来源服务器 CORS 和 Floe 安全策略限制。

更完整的协议对比、故障模型、验收指标和基准命令见 [`docs/transfer-review.md`](docs/transfer-review.md)。Windows Terminal 集成说明见 [`docs/terminal-integration-review.md`](docs/terminal-integration-review.md)。

## Optional: install as an Edge app

Floe 启动后在本机提供工作区。需要独立窗口和任务栏图标时，可以在 Microsoft Edge 中打开 Floe，然后选择“应用”→“将此站点作为应用安装”。

安装完成后，可以在 Floe 托盘菜单中关闭“启动时打开浏览器”，以后通过 Edge 应用快捷方式打开界面。需要时仍可从托盘菜单重新打开工作区、打开 PowerShell 或退出程序。

## Build from source

### 本地运行

```bash
cd floe
GOPATH="$PWD/.cache/gopath" GOCACHE="$PWD/.cache/go-build" \
  go run ./cmd/floe
```

如果当前环境无法自动打开浏览器：

```bash
GOPATH="$PWD/.cache/gopath" GOCACHE="$PWD/.cache/go-build" \
  go run ./cmd/floe --no-open
```

终端会输出一次性登录地址，将其复制到 Windows 浏览器即可。

### 构建 Windows x86_64

```bash
chmod +x build-windows.sh
./build-windows.sh
```

产物位于 `dist/Floe.exe`。Windows 版本使用 GUI 子系统，不会显示 CMD 窗口，也不会生成 `Floe-new.exe`。

修改 `assets/floe-source.png` 后，可以重新生成 Windows 资源并构建：

```bash
./generate-resources.sh
./build-windows.sh
```

### 重新生成 README 演示素材

演示素材来自真实 Floe Web UI。需要 Windows、Microsoft Edge、PowerShell 和 WSL 中的 `ffmpeg`：

```bash
GOCACHE="$PWD/.cache/go-build" GOPATH="$PWD/.cache/gopath" \
  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -buildvcs=false -trimpath \
  -o .cache/floe-readme-demo-server.exe ./tools/readme-demo-server

powershell.exe -NoProfile -ExecutionPolicy Bypass \
  -File "$(wslpath -w "$PWD/tools/start-readme-demo.ps1")" \
  -ServerExecutable "$(wslpath -w "$PWD/.cache/floe-readme-demo-server.exe")"

powershell.exe -NoProfile -ExecutionPolicy Bypass \
  -File "$(wslpath -w "$PWD/tools/capture-readme-demo.ps1")" \
  -BootstrapURL "http://localhost:7581/"

./tools/build-readme-demo.sh
```

### FRP 命令行与开发验证

`ctl session add` 和 `ctl session update` 支持 `--frp-stdin`，从标准输入读取配置对象，不把密钥放入命令行。示例结构（请通过安全输入提供真实值）：

```json
{"node_id":"frp-节点ID","mode":"auto","xtcp_name":"device-x","stcp_name":"device-s","xtcp_key":"示例密钥","shared":true,"timeout_ms":3000}
```

`--frp-stdin` 不与 `--password-stdin` 共用；可先创建使用密钥文件的会话，或另一次 `session update` 设置 SSH 密码。普通更新保留 FRP 配置。用 `--direct --host HOST --port PORT` 改回直接连接。

可选集成测试使用本机的官方 frps/frpc 二进制作为测试服务器和设备端（验证版本 v0.72.1），自动建立临时回环 SSH、SFTP、STUN 服务，无需真实凭据。二进制仅供测试，不随 Floe 分发：

```bash
FLOE_TEST_FRPS=/path/to/frps FLOE_TEST_FRPC=/path/to/frpc go test ./internal/app -run '^TestLocalFRP$' -count=1 -v
```

## Feedback

Floe 现在最需要的不是更多功能，而是真实服务器工作流中的反馈。如果你遇到连接失败、传输异常、兼容性问题，或者 Floe 没有解决你的日常任务，请在 [GitHub Issues](https://github.com/JerryRun/floe/issues) 中告诉我们：

- 你通常管理什么类型的服务器或 NAS？
- 你想在什么位置之间传输文件？
- 哪一步让你无法继续使用？
- 你现在使用什么工具完成这项工作？

## License

Floe 使用 [Apache License 2.0](LICENSE) 发布。第三方依赖与内嵌资源的许可证清单见 [`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md)。
