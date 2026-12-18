# kbx 设计方案

> 状态：v0.2（2026-12-18），M1–M10 已实现（插件系统见 docs/plugins.md）
> 一句话：像 dbx 管数据库那样管 Kubernetes 集群——桌面客户端保存连接与加密凭据，可直连，也可仿照 VS Code Remote-SSH 在跳板机上放一个 agent 远程访问集群；附带一个受权限约束的 MCP server，让 AI 按连接名安全地查集群。
>
> v0.2 变更：去掉通用隧道链（SOCKS5 / HTTP CONNECT / direct-tcpip 串联），改为 `direct` / `ssh-remote` / `tsh-remote` 三种连接模式；补充跨平台。
>
> 2026-12-18 变更：加入 `ssh-tunnel`（SSH 端口转发），去掉 `tsh-remote`（Teleport）。

---

## 0. 项目名称

**推荐：`kbx`**（Kube + box，与 dbx 对称）

| 用途 | 名称 |
|---|---|
| 桌面应用 | `kbx`（macOS 下为 `KBX.app`；界面上的应用名是 KBX） |
| MCP server | `kbx-mcp`，安装到 `~/.kbx/bin/kbx-mcp`（Windows 加 `.exe`） |
| 远端 agent | `kbx-agent`，安装到远端 `~/.kbx-agent/<版本>/kbx-agent` |
| MCP 工具前缀 | `kbx_`（如 `kbx_get`、`kbx_logs`） |
| 数据目录 | `os.UserConfigDir()/kbx`（各平台路径见 §5.1），可用 `KBX_DATA_DIR` 覆盖 |
| 系统密钥库服务名 | `kbx.secret-store.v1` |
| Go module | `github.com/fqix/kbx` |

撞名核查（2026-12-17，`gh search repos --match name`、`brew info`）：
- `kbx`：GitHub 同名项目都与 K8s 无关（ESP32 红外等），Homebrew 无同名 formula。
- 备选 `kubox`：已有 JS 状态管理库 `UpperCod/kubox`、`sciencebox/kuboxed`，容易混淆。
- 不建议 `kubedeck`：已有 `KubeDeckio/KubeDeck` 和一个 Tauri 写的 K8s 桌面客户端 `cardoso010/kubedeck`。

---

## 1. 目标与非目标

**目标（v1）**
1. 管理多个集群连接，三种模式：
   - `direct`：本机直连 API server，凭据由 kbx 加密保管（可选 client-go 自带的 `proxy-url`）。
   - `ssh-tunnel`：同 `direct`，但经 SSH 主机的端口转发访问 API server，主机上不运行任何程序（§6.6）。
   - `ssh-remote`：用本机 `ssh` 命令登录远端主机，启动 `kbx-agent`，由它在远端访问集群。
2. 远端模式下的集群凭据两种来源：远端已有的 kubeconfig；或 kbx 保管的凭据，经 SSH 会话传给 agent，只在内存里。
3. 桌面 GUI：连接管理、资源浏览（含 CRD）、YAML、事件、日志、MCP 权限设置。
4. `kbx-mcp`：只读查询工具，默认最严权限，结果截断与打码。
5. 本地端支持 macOS / Windows / Linux。

**非目标（v1 不做）**
- 远端 agent 支持 Linux 以外的系统。
- 多用户、服务端部署、Web 版；导出 kubeconfig 给 kubectl 用。

---

## 2. 总体架构

```
┌──────────────────── KBX.app（Wails v3）────────────────────┐   ┌──── kbx-mcp（stdio）────┐
│ React + TS 前端 ⇄ Go service                               │   │ 工具 → 策略 → 净化       │
└──────────────────────────────┬─────────────────────────────┘   └────────────┬───────────┘
                               └──────────── 共用 internal/* ─────────────────┘
                                                 │
                    ┌────────────────────────────┼─────────────────────────────┐
                    ▼ direct / ssh-tunnel        ▼ ssh-remote                   │
            client-go ──TLS──▶ API server   client-go ──h2c──▶ 本地 ssh 进程的 stdin/stdout
                                                                  │（一个远端主机一条会话）
                                                                  ▼
                                                   远端：kbx-agent serve --stdio
                                                     ├─ /k8s/<context>/… 反向代理到 API server
                                                     │   （client-go transport：TLS、token、exec 插件）
                                                     └─ 只读 context 只放行读请求（第二道防线）
```

- GUI 和 `kbx-mcp` 是两个独立进程，各自起自己的 ssh 会话，不互相通信；共享的只有数据目录。GUI 是唯一写方。
- 远端模式下本地仍是完整的 client-go：资源发现、服务端 Table、watch、日志流都和直连一样，只是 `rest.Config.Host` 指向 agent 的路径前缀，`Transport` 换成跑在会话上的 HTTP/2。

---

## 3. 目录结构

以 Wails v3 模板生成的结构为准，业务代码统一放 `internal/`：

```
kbx/
├── main.go 等              # Wails v3 模板入口（M3）
├── frontend/               # React + TS + Vite（M3）
├── cmd/kbx-mcp/            # MCP server（M2）
├── cmd/kbx-agent/          # 远端 agent
├── internal/
│   ├── model/              # Connection 等共享类型
│   ├── secret/             # 主密钥（KeyStore 接口）与 AES-GCM
│   ├── store/              # 配置与密文的读写
│   ├── kubeimport/         # 解析 kubeconfig
│   ├── remote/             # 本地侧：launcher（ssh）、引导、h2 传输、重连、端口转发隧道
│   ├── agent/              # 远端侧：引导脚本、反向代理、只读过滤
│   ├── cluster/            # 连接 → rest.Config → clients
│   ├── policy/  sanitize/  mcpserver/  service/   # M2 / M3
│   ├── chat/               # AI 对话：模型服务 API 与本机 AI CLI（M12）
├── test/integration/       # build tag: integration
└── docs/design.md
```

---

## 4. 数据模型

### 4.1 存储布局

```
$KBX_DATA_DIR/
├── config.json    # 连接、MCP 策略；不含任何明文密钥
└── secrets.json   # { secret_id: base64(nonce|ciphertext) }，AES-256-GCM
```

- 写入：先写临时文件再 `rename`，保证 `kbx-mcp` 读到的总是完整文件（Windows 见 §5.1）。
- 配置带 `schema_version`，升级时迁移。
- SSH 主机密钥、SSH 凭据都交给系统 ssh 管，kbx 不存。

### 4.2 结构草图

```go
type Connection struct {
    ID, Name, Note string
    Env            string // dev / test / staging / prod，仅用于分组展示
    Production     bool   // 生产标记：MCP 强制只读，agent 也只放行读请求
    Mode           string // direct | ssh-tunnel | ssh-remote
    DefaultNamespace string

    Cluster *ClusterAccess // direct、ssh-tunnel 必填；远端模式下 CredSource=kbx 时使用
    SSH     *SSHTarget     // Mode=ssh-tunnel、ssh-remote
    Remote  *RemoteKube    // ssh-remote 必填
}

// kbx 保管的集群访问信息
type ClusterAccess struct {
    Server          string
    CAData          []byte // CA 不是密钥，明文存
    TLSServerName   string
    InsecureSkipTLS bool
    ProxyURL        string // 仅 direct：交给 client-go 原生 Proxy，支持 http/https/socks5
    UseEnvProxy     bool   // 仅 direct：是否尊重 HTTPS_PROXY 等环境变量，默认 false
    Auth            AuthConfig
}

type AuthConfig struct {
    Type     string      // token | client_cert | exec
    TokenRef SecretRef
    CertData []byte
    KeyRef   SecretRef
    Exec     *ExecConfig // 仅 direct、ssh-tunnel：command/args/env/apiVersion/interactiveMode
}

type SSHTarget struct {
    Host        string   // ~/.ssh/config 里的别名，或 user@host
    Port        int      // 0 表示由 ssh 配置决定
    ProxyCommand string  // 空表示由 ssh 配置决定；单独成字段，因为 ExtraArgs 在界面上按空格切分
    ExtraArgs   []string // 例如 -J jump；GUI 里高级选项
}

type RemoteKube struct {
    CredSource     string // remote_kubeconfig | kbx
    Context        string // remote_kubeconfig：远端 kubeconfig 的 context，空表示 current-context
    KubeconfigPath string // remote_kubeconfig：远端路径，空表示 $KUBECONFIG 或 ~/.kube/config
}
```

多个连接指向同一个远端主机（相同 `SSHTarget`）时，共用一条会话和一个 agent 进程。

---

## 5. 凭据与加密

- 主密钥：首次启动生成 32 字节随机数，base64 后存入系统密钥库（服务名 `kbx.secret-store.v1`，账号 `master-key`）。`kbx-mcp` 只读取，不创建。
- 每个密文独立 nonce，AES-256-GCM，附加数据（AAD）绑定 `secret_id`，防止密文互换。
- 读不到密钥库时报 `KBX_KEYRING_ACCESS_FAILED`，不降级为明文。
- 导入 kubeconfig（direct，或远端 `CredSource=kbx`）：
  - 用 `clientcmd` 解析，每个 context 生成一个候选连接，用户挑选。
  - 一个文件里用 `---` 拼接的多份 kubeconfig 逐份解析，各用各的 clusters / users；后面的 context 重名时按出现顺序加编号，如 `name (2)`。kubeconfig 同步时重名的 context 按 server 地址对应已有连接，文件里增删或调换顺序不会让生产标记和权限转到别的集群。
  - `certificate-authority`、`client-key` 等文件引用读入后内联；token、私钥进加密存储。
  - 原 kubeconfig 只读，不修改。
  - `exec` 插件原样保存；`auth-provider`、用户名密码认证提示不支持。
  - kubeconfig 里有 `proxy-url` 时照搬到 `ClusterAccess.ProxyURL`。
- 日志、错误、MCP 输出中一律不出现密钥；类型提供 `Redacted()` 用于调试输出。

### 5.1 跨平台

本地端目标：macOS（arm64 / amd64）、Windows（amd64 / arm64）、Linux（amd64 / arm64）。远端 agent：Linux amd64 / arm64。

| 项 | macOS | Windows | Linux |
|---|---|---|---|
| 数据目录（`os.UserConfigDir()/kbx`） | `~/Library/Application Support/kbx` | `%AppData%\kbx` | `$XDG_CONFIG_HOME/kbx`，默认 `~/.config/kbx` |
| `kbx-mcp` 安装位置 | `~/.kbx/bin/kbx-mcp` | `%USERPROFILE%\.kbx\bin\kbx-mcp.exe` | `~/.kbx/bin/kbx-mcp` |
| 主密钥（go-keyring） | 钥匙串，经 `/usr/bin/security` 读写 | 凭据管理器（wincred） | Secret Service（D-Bus） |
| 文件权限 | 0600 / 0700 | 继承用户目录 ACL | 0600 / 0700 |
| 原子替换配置 | `rename` | `rename`（MoveFileEx 替换）；目标被读方短暂占用时重试 | `rename` |
| ssh | 系统 OpenSSH | 系统自带 OpenSSH（`ssh.exe`） | 系统 OpenSSH |

其他约定：
- 路径一律用 `filepath`、`os.UserHomeDir()`、`os.UserConfigDir()`，不手拼 `/`。
- 启动 ssh 直接 `exec`，参数逐个传，不经过 `sh -c` / `cmd /c`。例外：macOS / Linux 上的端口转发隧道由一段固定的 `sh` 脚本看管（§6.6），ssh 的参数仍作为位置参数逐个传。
- 🔍 go-keyring 在 macOS 上通过 `/usr/bin/security` 子进程读写（`keyring_darwin.go`），条目的访问控制挂在 `security` 工具上：不会弹授权框，但同一用户下的其他进程也能用 `security find-generic-password` 读到主密钥，隔离性弱于原生 API。主密钥读写封装在 `secret.KeyStore` 接口后，见 D13。
- Linux 无桌面环境（服务器、WSL、容器）时通常没有 Secret Service，见 D11。
- Windows 凭据管理器单条上限 2560 字节（go-keyring 源码注释），主密钥 base64 后 44 字节，不受影响。
- 📝 未核实：Windows 自带 OpenSSH 的版本是否支持 `SSH_ASKPASS_REQUIRE`（OpenSSH 8.4 引入），M3 做 GUI 认证弹框时验证。

---

## 6. SSH 模式（ssh-remote / ssh-tunnel）

### 6.1 Launcher

「怎么启动远端命令」抽象成：

```go
type Launcher interface {
    // 返回执行远端命令的本地进程；stdin/stdout 是与远端命令之间的字节流
    Command(ctx context.Context, remoteCmd string, interactive bool) (*exec.Cmd, error)
    Key() string // 会话复用的键，如 "ssh:prod-jump"
}
```

| | ssh-remote |
|---|---|
| 命令 | `ssh -T -o RequestTTY=no -o RemoteCommand=none -o ServerAliveInterval=15 -o ServerAliveCountMax=3 [ExtraArgs] <host> <remoteCmd>` |
| 非交互（kbx-mcp） | 加 `-o BatchMode=yes`：要输密码 / OTP / 确认主机密钥时直接失败 |
| 交互（GUI） | `SSH_ASKPASS=<kbx> askpass`、`SSH_ASKPASS_REQUIRE=force`，密码、OTP、主机密钥确认都弹到 GUI |
| 复用已有配置 | `~/.ssh/config` 的 ProxyJump、ProxyCommand（含 `autoflow proxy`）、ControlMaster、agent、known_hosts |
| 失败错误码 | `KBX_SSH_FAILED`（附 ssh 的 stderr 末尾几行） |

### 6.2 引导与安装（一条会话完成）

仿照 VS Code Remote-SSH：整个过程只开一个 ssh 进程，只过一次 MFA。

远端命令为 `sh -c '<引导脚本>'`（脚本作为参数传入，stdin 留给上传和数据通道）。引导脚本：

1. `uname -sm` 判断平台；不是 Linux amd64 / arm64 时输出 `KBX_UNSUPPORTED <平台>` 退出。
2. 检查 `~/.kbx-agent/<版本>/kbx-agent` 是否存在且 sha256 与本地期望值一致。
3. 不存在时，用 `curl` 或 `wget` 从 GitHub Release 下载 `kbx-agent-<版本>-linux-<arch>.gz`，解压、校验 sha256。
4. 下载失败（远端不通外网、没有 curl/wget、Release 不存在）时输出 `KBX_NEED_UPLOAD <arch>`，然后从 stdin 读取指定字节数写入临时文件；本地收到这行后：
   - 正式版：本地先下载同一文件（本机缓存 `~/.kbx/cache/agent/`），校验 sha256 后经 stdin 发送。
   - 开发版：直接发送本地构建产物（`KBX_AGENT_DIR` 指定目录）。
5. 校验通过后 `chmod +x`、`mv` 到最终位置，清理同目录下其他版本（保留最近 2 个）。
6. `exec kbx-agent serve --stdio`。agent 在 stdin 读取一行 JSON 会话配置（见 §6.4），然后输出 `KBX_AGENT_READY <协议版本>`，之后这条字节流切换为 HTTP/2（h2c）。

- 期望的 sha256 编译进本地 kbx（每个版本的发布流程生成），远端下载的文件也用它校验。
- 引导阶段的所有输出逐行带 `KBX_` 前缀，本地只认这些行；远端登录横幅等杂项输出（stderr）只记录到日志。
- 每一步打印进度（检测平台 / 下载 / 上传 / 启动），GUI 显示，`kbx-mcp` 写日志。

### 6.3 数据通道

- 本地：`golang.org/x/net/http2` 的 `Transport.NewClientConn` 建在会话的 stdin/stdout 上，包装成 `http.RoundTripper`；会话断开时下一次请求自动重建（GUI 可能再次弹认证框，`kbx-mcp` 失败即报错）。
- `rest.Config`：`Host = "http://kbx-agent/k8s/<连接ID>"`、`Transport = 上述 RoundTripper`、TLS 与认证字段留空。client-go 支持 Host 带路径前缀（依据：`client-go/rest/config.go:57-60`「the (optional) Path of that URL represents a prefix」）。
- 远端：agent 用 `http2.Server.ServeConn` 服务 stdin/stdout；`/k8s/<连接ID>/...` 去掉前缀后用 `httputil.ReverseProxy` 转发，下游 transport 由 `rest.TransportFor(restConfig)` 生成（TLS、token、证书、exec 插件、token 刷新都由 client-go 处理）。
- watch、日志 follow 是普通的流式响应，HTTP/2 上没有问题。exec / port-forward 需要协议升级（WebSocket 或 SPDY），不能经 HTTP/2 反向代理；client-go 的升级路径也不接受自定义 Dial（`transport/websocket/roundtripper.go` 自建 gorilla Dialer），所以不走 `/k8s/` 代理，而由凭据所在的一端执行：
  - `internal/kstream` 用 client-go 执行 exec（先 WebSocket v5，失败回退 SPDY）和单连接 port-forward（先 SPDY over WebSocket，失败回退 SPDY）。direct 模式在本地调用；远端模式由 agent 调用。
  - 协议版本 2 新增两个 agent 端点，均为全双工 HTTP/2 流：`POST /kbx/v1/exec/<连接ID>`，请求体和响应体都是帧（1 字节类型 + 4 字节长度 + 负载；客户端发 options / stdin / stdin EOF / resize，agent 回 stdout / stderr / exit）；`POST /kbx/v1/portforward/<连接ID>?namespace&pod&port`，请求体和响应体就是端口上的原始字节，中途出错用 trailer `Kbx-Error` 带回。
  - 每条转发连接单独建一次到 API server 的流；agent 的 stdin 写入走独立 goroutine，命令没读输入时不会挡住后面的 resize。
  - attach（M9）走同一个端点：ExecOptions.Attach 为真时改用 attach 子资源。`/proxy` 子资源仍不经 agent 转发，只有 Prometheus 查询例外（见 §6.5）。
- 只读连接（生产连接、MCP 设为只读的连接）的 agent 直接拒绝 exec / port-forward 端点（403 `KbxReadOnly`）。
- agent 在 stdin 关闭（会话断开）时退出，不在远端留常驻进程。

### 6.4 会话配置与凭据

agent 启动后从 stdin 读取一行 JSON：

```json
{
  "protocol": 1,
  "contexts": [
    {"id": "c1", "source": "remote_kubeconfig", "context": "prod-a", "kubeconfig": "", "read_only": true},
    {"id": "c2", "source": "kbx", "server": "https://10.0.0.10:6443", "ca": "...", "token": "...", "read_only": true}
  ]
}
```

- `remote_kubeconfig`：agent 用 `clientcmd` 按远端的 `$KUBECONFIG` / `~/.kube/config`（或指定路径）加载，凭据不离开远端；exec 插件也在远端执行。
- `kbx`：凭据随会话配置经 SSH 会话加密传输，agent 只放在内存，不落远端磁盘；这种来源不支持 exec 插件（插件要在哪一端运行有歧义）。
- GUI 选择远端 context 时，用同一套引导启动一次 `kbx-agent contexts`，列出远端 kubeconfig 的 context 名、server、namespace（不含凭据）。

### 6.5 agent 的只读过滤（第二道防线）

本地 `kbx-mcp` 的策略（§9）是第一道防线；agent 对 `read_only: true` 的 context 再做一次：
- 只放行 `GET` / `HEAD`。
- 拒绝带 `Upgrade` / `Connection: upgrade` 头的请求，以及路径中含 `/exec`、`/attach`、`/portforward`、`/proxy` 子资源的请求（WebSocket exec 用的也是 GET）；`/kbx/v1/exec`、`/kbx/v1/portforward` 端点对只读连接也直接拒绝。
- 例外（M9）：放行 `POST /apis/authorization.k8s.io/v1/selfsubjectaccessreviews`、`selfsubjectrulesreviews`（只问授权、不改状态，用来隐藏无权限的资源类型）；放行 `GET /api/v1/namespaces/<ns>/services/<svc>/proxy[/<前缀>]/api/v1/query` 和 `query_range`（画 Prometheus 曲线；路径段不能以点开头，防 `..`）。其他 proxy 请求仍拒绝。
- 被拒时返回 `403` 与 K8s 风格的 `Status`，`reason: KbxReadOnly`。

### 6.6 端口转发隧道（ssh-tunnel）

远端主机只当跳板机：不装、不运行任何东西，凭据（包括 exec 插件）都在本机，其余与 direct 相同。实现在 `internal/remote/tunnel.go`。

- 命令：`ssh -N -T -o ControlMaster=no -o ExitOnForwardFailure=no … -L <本地>:<API server 主机>:<端口> <host>`。API server 的名字由 SSH 主机解析。本地端是 0700 临时目录里的 unix socket；Windows 的 OpenSSH 没有这个功能，用 127.0.0.1 的空闲端口。
- 客户端怎么进隧道：本进程在 127.0.0.1 上起一个 HTTP CONNECT 代理，带随机密码，写进 `rest.Config.Proxy`。不用 `rest.Config.Dial`，因为 client-go 的 WebSocket 传输不支持它（`transport/websocket/roundtripper.go`），而 HTTP、WebSocket、SPDY 三种传输都支持带密码的代理；地址、TLS 名和 Host 头也都不变。只承载 TLS，所以 API server 必须是 `https://`。
- ControlMaster：已有主连接时直接用它，不再登录；这时 ssh 把转发交给主连接后以 0 退出，所以关闭时用 `ssh -O cancel` 收回。`ControlMaster=no` 保证隧道自己不会变成主连接而留在后台。
- 生命周期：第一个请求时启动，ssh 断开后下一个请求重新启动；关闭连接、退出时结束。连接被编辑后旧隧道保留到没有连接且空闲 2 分钟，已打开的终端不中断。
- 随 kbx 退出：`ssh -N` 不读 stdin，kbx 被强杀时它会留下。macOS / Linux 上由一段 `sh` 脚本看着与 kbx 相连的管道，管道关闭就结束 ssh；Windows 上没有这层保护。
- 生产只读没有 agent 这道防线，和 direct 一样靠 kbx 自己的检查和 RBAC。

---

## 7. 集群访问（cluster 包）

- `cluster.Factory` 按连接 ID 缓存 `rest.Config`、`kubernetes.Interface`、`dynamic.Interface`、缓存型 discovery client；连接配置变更（按内容哈希）时重建。远端会话按 `Launcher.Key()` 复用。
- direct 模式：
  - `Proxy` **必须显式设置**：有 `ProxyURL` 时用它，`UseEnvProxy` 为 true 时用 `http.ProxyFromEnvironment`，否则返回 `nil`。client-go 注释写明 Proxy 为 nil 时会用 `http.ProxyFromEnvironment`（依据：`client-go/rest/config.go:165-170`），不显式设置的话继承的 `HTTPS_PROXY` 会让请求悄悄绕到别处。
  - SOCKS5 代理（`ProxyURL` 为 `socks5://`）下 exec、attach、port-forward 也可用：client-go v0.38 的 WebSocket 和 SPDY 传输都支持它（kubeconfig 注释里「不支持」的说法已过时），集成测试覆盖。集群域名由代理解析。代理地址里的密码和 kubeconfig 的 `proxy-url` 一样明文存在 `config.json`（0600），界面上打码。
- 资源列表用服务端 Table（`Accept: application/json;as=Table;v=v1;g=meta.k8s.io`），列与 `kubectl get` 一致。
- GUI 列表刷新用 list + watch（每个视图一个 watch，离开即停），不用 informer。
- 「测试连接」：direct 请求 `/version`；远端模式逐步显示引导进度（会话建立 → 平台 → 安装 / 复用 agent → 就绪）再请求 `/version`。

---

## 8. MCP server（kbx-mcp）

### 8.1 运行方式

- stdio 传输，`github.com/modelcontextprotocol/go-sdk`。
- 每次工具调用都重新读取 `config.json` 中的策略。
- 工具列表按策略过滤：只读模式下写工具不注册；变更白名单后需在客户端重连 MCP。
- 每次调用默认超时 15s，可通过参数调大，上限 60s；远端会话首次建立（含安装 agent）不计入。
- 远端模式下 ssh 用 `BatchMode=yes`，不会卡在交互提示上。
- 实现要点（M2）：
  - 环境变量：`KBX_DATA_DIR`（数据目录）、`KBX_AGENT_DIR`（agent 包目录，默认 `~/.kbx/agent`）、`KBX_AGENT_VERSION`（默认同 kbx-mcp 版本）。找不到 agent 包时只有 direct 连接可用。
  - 主密钥按需读取：只有用到 kbx 保管的凭据时才访问系统密钥库；还没有主密钥时报 `KBX_KEYRING_ACCESS_FAILED` 并提示先打开一次 kbx。
  - 连接配置了 `MCPAuth` 时，kbx-mcp 用它代替 `Auth`（D2）。
  - namespace 参数为空时用连接的默认 namespace，再没有就用 `default`；`all_namespaces=true` 才跨全部 namespace。
  - direct 模式没有 agent 这道防线，只读只靠工具本身都是只读的，以及 RBAC。
  - 代码中的注释和字符串（报错、工具描述、进度提示）一律英文。

### 8.2 工具（v1，全部只读）

| 工具 | 说明 | 关键参数 / 限制 |
|---|---|---|
| `kbx_list_connections` | 列出允许的连接：名字、备注、环境、是否生产、模式（远端模式只给主机别名 / 节点名） | — |
| `kbx_api_resources` | 按关键字搜资源类型（含 CRD） | `keyword` |
| `kbx_get` | 列表或单个对象 | `resource` `namespace` `name` `label_selector` `field_selector` `output=table\|yaml`；默认 100 条，上限 1000 |
| `kbx_describe` | 对象（净化后 YAML）+ 相关事件 | — |
| `kbx_events` | 事件 | `namespace` `involved_object` `type` `since`；默认 100 条 |
| `kbx_logs` | 容器日志 | `pod` `container` `previous` `since`；`tail` 默认 200，上限 2000；不支持 follow |
| `kbx_top` | 节点 / Pod 资源用量 | 需要 metrics-server，没有时明确报错 |
| `kbx_explain` | 字段说明（OpenAPI v3） | `resource` `field_path` |
| `kbx_helm_releases`（M10） | Helm release 列表；指定 `name` 时给历史版本和安装的对象 | 读的是 Helm 存在 Secret 里的记录，所以连接必须允许读 secrets（含 namespace 限制）；values 和 notes 可能含机密，只在连接开了「显示 Secret 值」时给出 |
| `kbx_metrics`（M10） | Prometheus 里 Pod、namespace、节点或整个集群的 CPU、内存、网络历史，每项给最新值和区间内最小、平均、最大 | `kind` `namespace` `name` `minutes`（默认 60，上限 7 天）；Prometheus 按连接设置或自动查找；Pod / namespace 按 pods 资源、节点 / 集群按 nodes 资源校验权限 |

### 8.2.1 写工具（M6）

默认不开放；在「Settings → Tools」里勾选，并把全局模式改为 read_write 后才生效。只对非生产、未设只读的连接执行，按策略直接执行，不再二次确认；都支持 `dry_run`（服务端 dry-run，不落库）。

| 工具 | 说明 | 关键参数 / 限制 |
|---|---|---|
| `kbx_apply` | server-side apply（field manager `kbx-mcp`），多文档；逐个对象检查策略，返回每个对象的 created / configured / unchanged 和 diff（Secret 打码） | `manifest` `namespace` `dry_run` `force_conflicts` |
| `kbx_scale` | 经 scale 子资源设置副本数 | `resource`（默认 deployments） `name` `replicas` |
| `kbx_rollout_restart` | 改 pod 模板注解 `kubectl.kubernetes.io/restartedAt`，仅 Deployment / StatefulSet / DaemonSet | `resource` `name` |
| `kbx_delete` | 按名字删除一个对象，后台级联 | `resource` `name`；不支持选择器批量删除 |

- 只读判断在连接集群之前做：生产 / 只读连接直接返回 `KBX_READ_ONLY`，不会为了拒绝而建立远端会话。
- 连接限定了 namespace 时，不能写集群级资源（读时默认放行的 namespaces、nodes 等也不能写）。
- 多文档 apply 中途被拒或失败时，已写入的对象会在错误里列出。

GUI 写操作（M6）：对象页的 Edit（只把与打开时 YAML 的差异作为 JSON merge patch 发出，类似 `kubectl edit`，不会因 status 更新冲突，也保留隐藏的 managedFields / last-applied 注解；先 Preview 看 diff 再 Apply）、Scale、Restart、Delete，资源列表页的 Apply YAML。生产连接在 GUI 里同样只读（远端模式下 agent 本来就拒绝）。Secret 必须先显示值才能编辑，带打码值的 YAML 会被拒绝写回。

### 8.3 输出净化

- 去掉 `metadata.managedFields` 和 `kubectl.kubernetes.io/last-applied-configuration` 注解。
- Secret：默认只返回名字、类型、key 列表，值替换为 `***(N bytes)`。
- 截断：条数、日志行数达到上限或单次响应超过 64 KiB 时，末尾附一行明确的截断说明。

### 8.4 错误码

| 错误码 | 含义 |
|---|---|
| `KBX_POLICY_DENIED` | 连接 / namespace / 资源类型不在允许范围 |
| `KBX_READ_ONLY` | 只读模式下请求写操作（本地策略或 agent 拒绝） |
| `KBX_SSH_FAILED` | ssh 会话失败（认证、主机密钥、网络），附 stderr 末尾 |
| `KBX_AGENT_INSTALL_FAILED` | 远端平台不支持、下载与上传都失败、校验不通过 |
| `KBX_KEYRING_ACCESS_FAILED` | 读不到系统密钥库 |
| `KBX_CLUSTER_ERROR` | API server 返回的错误（附 status reason） |

---

## 9. 权限模型

### 9.1 默认值（与 dbx 相反，默认最严）

dbx 从未配置过 MCP 权限时默认可写、所有连接与工具开放（dbx-core `persistence/storage.rs`）。kbx 的默认值：

| 项 | 默认 |
|---|---|
| 模式 | `read_only` |
| 允许的连接 | 空 = **一个都不允许**；新建连接不会自动开放 |
| 工具白名单 | §8.2 的只读工具 |
| namespace | 每个连接可配白名单，空 = 全部 |
| 资源类型 | 每个连接可配拒绝列表；Secret 默认「仅名字」 |
| 集群级资源 | namespace 受限时只允许读 `namespaces` `nodes` `storageclasses` `ingressclasses` `customresourcedefinitions`，可配置 |

### 9.2 判定顺序

```
连接在允许列表? ──否──▶ DENIED
工具在白名单?   ──否──▶ DENIED
写工具 且 (全局只读 或 连接只读 或 Production) ──▶ READ_ONLY
namespace / 资源类型命中限制 ──▶ DENIED
其余放行
```

生产标记与连接级只读是上限，任何全局设置都不能放宽。远端模式下，只读还会下发到 agent（§6.5）。

### 9.3 RBAC 才是硬防线

工具层与 agent 的限制只能约束经过 kbx 的请求。对开放给 MCP 的连接，推荐给 `kbx-mcp` 单独配一个只读 ServiceAccount 凭据（D2）。

---

## 10. GUI

技术：Wails v3（2026-10-26 发布 v3.0.0，当前 Latest 为 v3.1.0）+ React + TS + Vite；界面布局与风格复刻 DBX（Apache-2.0）：shadcn/ui 同款技术栈（Tailwind v4、Radix、lucide-react、Geist 字体、neutral 配色），只借鉴布局和视觉，不拷贝 DBX 代码与品牌元素。

布局（M3 实现）：顶部工具栏（macOS 上与标题栏合一）→ 左侧按环境分组的连接树（搜索、状态点、悬停菜单）→ 中间为欢迎页（统计、Quick Start、Shortcuts、MCP 注册命令）或连接详情页 → 底部状态栏。连接对话框为 Basic / Access / Cluster & TLS / MCP credentials 标签页，底部 Test Connection 可测试未保存的草稿；MCP 权限在设置对话框里。

资源浏览（M4 实现）：侧栏展开连接后按 Workloads / Network / Config / Storage / Access / Cluster / Other / Custom Resources 分类列出可 list 的资源类型；点类型在主区以标签页打开服务端 Table（namespace 选择、label selector、按名过滤，watch 实时刷新，单次最多 2000 行）；点行打开对象详情（M7 起改为右侧抽屉，见下）：YAML（隐藏 managedFields，Secret 默认打码、二次确认后显示）、事件、Pod 日志（容器切换、previous、实时跟随，每 100ms 批量推送）。GUI 与 kbx-mcp 共用 `internal/kube` 的资源解析与 Table 请求。

资源详情与概览（M7 实现，交互参考 Lens）：
- 详情抽屉：在列表或概览页上从右侧滑出，可拖动调宽（宽度记在 localStorage），Esc 关闭；标签为 Overview / YAML / Events / Logs（Pod）。抽屉内的链接（所属对象、节点、Service、PVC、ConfigMap、Secret、关联对象等）压栈打开，Back 返回上一个。列表 watch 有变化时抽屉的 Overview 一并刷新。
- Overview 按 kind 展示：通用的 metadata（创建时间、Controlled by、labels、annotations、finalizers）+ 专用详情：Pod（状态、节点、IP、QoS、容器的状态 / 镜像 / 端口 / requests / limits / 探针 / 挂载 / 环境变量来源、卷、容忍）、Deployment / StatefulSet / DaemonSet / ReplicaSet / ReplicationController / Job / CronJob（副本或完成情况、策略、selector、conditions、Pod 模板）、Service（类型、IP、端口、selector）、Ingress（规则、TLS）、ConfigMap（键值）、Secret（键与打码长度）、Node（地址、系统信息、capacity / allocatable、taints、conditions、镜像）、Namespace、PVC、PV；其他 kind 只显示 metadata 与 conditions。数据来自 `BrowseService.Object`（净化后的对象）。
- 关联对象（`BrowseService.Related`，复用服务端 Table）：Deployment → 它拥有的 ReplicaSet + selector 匹配的 Pod；ReplicaSet / StatefulSet / DaemonSet / Job / ReplicationController → selector 匹配且 ownerReference 指向它的 Pod；CronJob → 它拥有的 Job；Service → selector 匹配的 Pod；Node → `spec.nodeName` 为它的 Pod；PVC → 挂载它的 Pod（含通用临时卷）。
- 概览页（侧栏每个连接下的 Overview，`BrowseService.Overview`）：全集群或单个 namespace；节点 Ready / 总数 / 已 cordon；CPU、内存的 requests、limits 占 allocatable 的比例（按调度器口径计算：app 容器与 sidecar 相加，取与 init 容器的较大值，加 overhead，不计还没调度到节点（没有 `spec.nodeName`）和已结束的 Pod；不是实时用量，实时用量需要 metrics-server，未做）；Pod / Deployment / StatefulSet / DaemonSet / ReplicaSet / Job / CronJob 按状态计数的环形图；最近 50 条 Warning 事件，可点开对象。每类最多统计 20000 个对象，超出时提示；连接无权读取的部分单独报错，其余照常显示；页面每 30 秒刷新一次。图表用 recharts。
- 列表着色：Status / Phase 列按状态着色（Running 绿、Pending 黄、CrashLoopBackOff 等红），Ready / Completions 的 `a/b` 未满时为黄色，Restarts 非 0 为黄色。

完善（M8 实现）：
- 详情补齐：HPA、NetworkPolicy、Endpoints、EndpointSlice、IngressClass、ResourceQuota、LimitRange、PDB、PriorityClass、ServiceAccount、Role / ClusterRole、RoleBinding / ClusterRoleBinding、StorageClass、CRD；没有专用详情的 kind（主要是自定义资源）把 spec 和 status 展开成键值树。关联对象新增 PDB / NetworkPolicy → selector 选中的 Pod（PDB 没有 selector 时不列）。
- 列表交互：点表头排序（数字感知，Age 按时长，CPU / 内存按数值），三态切换；namespace 可多选（每个 namespace 各请求一次、各开一个 watch 再合并）；行右键菜单（详情、日志、Shell、YAML、事件、复制名称、扩缩容、重启、删除）；勾选多行批量删除（逐个删除并显示每项结果）。
- 实时用量（metrics-server，`BrowseService.Usage` / `ContainerUsage`）：Pod、Node 列表加 CPU / 内存列（Node 带占 allocatable 的比例），Pod 详情显示整体和每个容器的用量，Node 详情显示占 allocatable 的比例，概览页加「Usage」环。读不到 metrics API（没装 metrics-server、无权限）时 `available=false`，界面隐藏这些内容，不算错误。每 30 秒刷新，列表变化时最多 10 秒刷新一次。
- exec 终端：Pod 抽屉的 Shell 标签（xterm.js），可选容器；默认命令先找 bash，没有就用 sh；输出每 20ms 合并成一个事件（base64）推给前端；切换标签不断开，Reconnect 重建。生产连接禁用。
- port-forward：Pod / Service 抽屉的 Forward 按钮，只监听 127.0.0.1，本地端口可留空自动分配；Service 每条新连接都重新选一个 ready 的 Pod，并解析具名 targetPort；状态栏显示正在运行的转发，可打开、复制、停止。生产连接禁用；退出 kbx 时全部关闭。
- Helm（只读）：侧栏每个连接下的「Helm releases」。直接读 Helm 3 存在集群里的 release 记录（`owner=helm` 的 `helm.sh/release.v1` Secret，以及 ConfigMap 驱动），解 base64 + gzip + JSON，不引入 Helm SDK，远端模式同样可用。列表显示每个 release 的最新版本；抽屉显示状态、chart、notes、manifest 里的资源（可点开）、hooks、用户 values 与 chart 默认 values、渲染后的 manifest（其中 Secret 的值默认打码，二次确认后显示）、历史版本，以及任意两个版本的 values + manifest diff。卸载、回滚、升级不做。

对齐 Lens（M9 实现）：
- 运维动作：Node 抽屉的 Cordon / Uncordon、Drain（先 cordon，再用 Eviction API 逐个驱逐以遵守 PDB，被 PDB 挡住时每 5 秒重试直到超时；跳过 DaemonSet 和静态 Pod；无控制器的 Pod、带 emptyDir 的 Pod 需要勾选对应选项；逐步进度显示在对话框）、Node Shell（在该节点建一个特权 Pod，hostPID / hostNetwork / hostIPC、容忍所有污点，再 `nsenter -t 1` 进宿主机；会话结束删除 Pod，Pod 本身 6 小时后自动结束；镜像在设置里可改，默认 alpine）。Pod Shell 标签可切换 Attach。CronJob 抽屉有 Run now（按模板建 Job，ownerReference 指向 CronJob，标注 `cronjob.kubernetes.io/instantiate=manual`）和 Suspend / Resume。生产连接全部禁用。
- 日志：全部容器（每行前缀 `[容器名]`）、时间戳、自动折行开关（默认开，记在 localStorage）、搜索（只显示匹配行并高亮）、保存完整日志到文件（系统保存对话框，不只是当前视图）。
- 按权限隐藏：ResourceTypes 发一次 SelfSubjectRulesReview（连接的默认 namespace，没有就用 default；ClusterRoleBinding 的规则在任何 namespace 都生效），本地匹配每个类型的 list 权限；没权限的类型在侧栏折叠，可展开。审查失败或结果不完整（某些授权器列不出规则）时视为有权限。逐个类型发 SelfSubjectAccessReview 会被 client-go 默认 5 QPS 限流，85 个类型要十几秒，所以不用。
- 侧栏菜单对齐 Lens（`frontend/src/utils/sidebarMenu.ts`）：连接展开后依次为 Cluster（概览页）、Nodes、Workloads（Overview / Pods / Deployments / Daemon Sets / Stateful Sets / Replica Sets / Replication Controllers / Jobs / Cron Jobs）、Config、Network、Storage、Namespaces、Events、Helm（Charts / Releases）、Access Control、Custom Resources（Definitions，其余 CRD 按 API group 分子目录）；顺序和显示名固定，连接没有的类型不显示。Lens 菜单里没有的内置类型（EndpointSlices、CSI、APIServices、VolumeAttachments、FlowSchemas 等）不在侧栏出现，只能从命令面板打开。内置 API group 用明确清单判断，`gateway.networking.k8s.io`、`snapshot.storage.k8s.io` 这类 `*.k8s.io` 的 CRD 归入 Custom Resources。
- 环境：连接的 `env` 字段决定它在侧栏的分组；`config.json` 顶层的 `environments` 另存用户新建的环境，没有连接时也显示；没设环境的连接归在 `default` 下，这个名字保留，不能新建、重命名或删除。侧栏空白处右键新建环境；环境上右键可在其中新建连接、重命名（其中的连接一起改）、删除（仅限没有连接的环境）。
- 别名：连接可以另设 `alias`，导入 kubeconfig 时可逐个填写，之后在编辑对话框里改；侧栏、标签页、命令面板等界面位置优先显示别名，连接页和 MCP / AI 对话权限列表同时显示原名称，侧栏搜索两者都匹配。`name` 不变，`kbx-mcp`、AI 对话的工具和本地终端的 context 仍用它；kubeconfig 同步不改别名。
- 连接 / 关闭连接（侧栏右键菜单和连接页，`BrowseService.Disconnect`）：连接即加载资源类型。关闭时取消该连接的 watch、日志和终端，停掉端口转发和本地代理，等 Node Shell 的 Pod 删除（最多 5 秒）后关闭全部 TCP 连接和远端会话（同一主机上还有别的连接在用时保留会话），AI 对话持有的连接一并关闭；前端关闭它的资源标签页和终端，保留连接页和 Create resource 编辑器。之后再使用会自动重新连接。独立进程 `kbx-mcp` 不受影响。
- 系统托盘（`cmd/kbx/tray*.go`）：菜单只有 Open KBX 和 Quit KBX；macOS 点图标弹菜单，Windows / Linux 左键直接打开窗口、右键弹菜单。关闭窗口（含 Cmd+W）只是隐藏到托盘，端口转发、终端和 kubeconfig 同步继续运行；真正退出用托盘的 Quit 或 Cmd+Q。macOS 点 Dock 图标也能重新打开，全屏时先退出全屏再隐藏。隐藏期间 ssh 要密码、OTP 时自动把窗口显示出来。Linux 桌面没有托盘服务（D-Bus 上没有 `org.kde.StatusNotifierWatcher`，例如没装扩展的 GNOME）时，关窗仍直接退出，否则窗口找不回来。Windows / Linux 上按数据目录只运行一个实例，再次启动会显示已有窗口，版本不同（刚用包管理器升级过）时提示先退出旧版；开发版不限制。Windows 的安装和卸载程序发现 kbx 还在运行时，会要求先从托盘退出。
- 命令面板：Cmd/Ctrl+K，搜索连接、概览、Helm、终端、资源类型和应用命令（子序列模糊匹配）。
- 文本选择：界面默认不可选，只有输入框和带 `selectable` 类的只读文本（日志、ConfigMap / Secret 的值、Helm notes、diff、详情字段、报错等）可选。Cmd/Ctrl+A 由 `App.tsx` 统一接管：只选中最后点进去的那块 `selectable` 文本，没点进任何一块时什么都不选；输入框、Monaco 编辑器、xterm 终端保留各自的全选。右键菜单用 Wails 默认行为：开发版（debug）始终显示 WebView 菜单，正式构建只在选中文本和输入框上显示系统菜单。
- 资源模板：Apply YAML 可从 Deployment、Service、Ingress、ConfigMap、Secret、Job、CronJob、PVC、Namespace、ServiceAccount+Role+Binding、HPA 模板开始。
- kubeconfig 同步：设置 → General 里列文件或目录；启动时和每 30 秒同步一次，也可手动 Sync now。新 context 自动建连接（记录 `synced` 来源和内容哈希），内容变了就更新集群设置（名称、环境、生产标记、MCP 设置保留），context 消失则删除连接；文件读不到时保留它的连接；不碰用户自己建的连接。
- Prometheus 曲线：经 API server 的 service proxy 访问集群里的 Prometheus（自动找 prometheus-operated、prometheus-k8s、kube-prometheus-stack-prometheus、prometheus-server 等；连接设置里可指定 `namespace/service:port` 和路径前缀，或关闭）。用 cAdvisor 指标画 CPU、内存、网络收发曲线（1h / 6h / 24h / 7d，约 240 个点，每分钟刷新）：Pod、工作负载（它的 Pod）、Node（`node` 或 `instance` 标签）、Namespace、整个集群。读不到时显示原因，不报错。
- 本地认证代理：每个连接按需在 127.0.0.1 随机端口起一个 HTTPS 反向代理（证书由本进程自签，CA 写进 kubeconfig；client-go 只在 TLS 下发送凭据，见 `clientcmd/client_config.go` 的 `IsConfigTransportTLS`），只认随机 token；给本地工具的临时 kubeconfig（权限 0600，退出时删除）里只有这个 token，不落真实凭据。请求经连接自己的客户端转发，三种模式都能用；生产连接按 agent 同一套只读规则过滤；远端模式下协议升级（kubectl exec / port-forward）无法经 agent，返回 501 并提示改用 kbx 的 Shell / Forward。direct 模式的升级请求改用只走 HTTP/1.1 的 transport 转发。
- Helm 写操作：调用本机 helm（PATH 或 /opt/homebrew/bin、/usr/local/bin 等常见目录）指向本地代理：升级（选仓库里的 chart 和版本，编辑 values，可先 Preview 即 `--dry-run=server`）、按历史版本回滚、卸载（可保留历史）、从仓库搜索 chart 并安装（默认 values 取自 `helm show values`）、管理 helm 自己的仓库（列出、添加、删除、更新）。生产连接拒绝。
- 本地终端：连接菜单或命令面板「Open terminal」，用 go-pty 起用户的登录 shell（Windows 为 PowerShell），`KUBECONFIG` 指向本地代理，kubectl、helm 等工具直接可用；切换标签不断开。
- 主题：Light、Dark（样式表自带配色）以及 Nord、Dracula、Solarized Light / Dark、GitHub Dark、Tokyo Night。主题覆盖 CSS 变量（背景、文字、边框、侧栏、主色、状态色），并给终端和日志视图提供背景、前景和 16 色 ANSI 配色；图表用 CSS 变量所以跟着变。设置 → General 里用色块预览选择，命令面板也能切换，立即生效并记住；工具栏按钮仍是亮 / 暗快速切换。

分发（M5 实现）：
- macOS：`scripts/package-macos.sh` 生成通用二进制（arm64 + x86_64）的 KBX.app 与 dmg，`Contents/Resources` 内置 kbx-mcp 与 agent 包；只做 ad-hoc 签名，没有 Developer ID 签名和公证。
- GUI「设置 → About → Install kbx-mcp」把内置的 kbx-mcp 复制到 `~/.kbx/bin`、agent 包复制到 `~/.kbx/agent`（临时文件 + 改名，清理旧版本的包）；注册到 AI agent 的方法只展示，由用户执行：可选 Claude Code、Codex、VS Code、GitHub Copilot CLI、Gemini CLI、opencode、Qwen Code（给一条命令，用户级生效；Windows 上 VS Code 改给 `mcp.json` 的内容，因为 PowerShell 和 cmd 对 JSON 的引号规则不同），Cursor 和其他 agent（给 `mcpServers` JSON）；列表在 `internal/service/mcpclients.go`，欢迎页和设置页共用。
- Windows：`scripts/package-windows.sh` 交叉编译 amd64 / arm64（Wails 在 Windows 上不需要 cgo），每个架构出 NSIS 安装包（`-setup.exe`）、zip、更新包和单独的 kbx-mcp。安装包按用户安装到 `%LOCALAPPDATA%\Programs\kbx`，不需要管理员，目录可写，应用内更新照常工作；建开始菜单快捷方式，在「应用和功能」里登记卸载项（HKCU），卸载不删数据目录和 `~/.kbx`。arm64 安装包在非 ARM 的 Windows 上拒绝安装。NSIS 在 Linux 上直接用 `makensis`，其他系统在 podman 的 Ubuntu 容器里跑（Homebrew 的 makensis 3.13 在当前 macOS 上一启动就崩溃）。
- Linux：`scripts/package-linux.sh` 出 deb、rpm（`wails3 tool package`，即 nfpm）、tar.gz、更新包和单独的 kbx-mcp。GUI 需要 cgo（GTK 4、WebKitGTK 6.0）：同架构的 Linux 上直接编译，否则在 podman 的 Ubuntu 24.04 容器里编译（与 CI 同一 glibc 基线），异架构靠模拟，很慢。deb / rpm 装到 `/opt/kbx`（`/usr/bin/kbx` 是链接，带 .desktop 和图标），依赖分别写 `libgtk-4-1 libwebkitgtk-6.0-4` 和 `gtk4 webkitgtk6.0`（Fedora 的包名）。包里的 `/opt/kbx/packaged-by` 标记由包管理器安装，kbx 读到它就关闭应用内更新，提示用包管理器升级。
- 发布：GoReleaser（`.goreleaser.yaml`）发布各平台 kbx-mcp 与 `kbx-agent-<ver>-linux-<arch>.gz`；`release.yml` 再构建 GUI：macOS 通用包在 macos-latest，Linux amd64 / arm64 分别在 ubuntu-24.04 / ubuntu-24.04-arm 原生编译，Windows amd64 / arm64 各一个 job，都在 ubuntu-24.04 上交叉编译，内置同一份 agent 包（远端下载与本地校验的 sha256 一致）。发布版的远端下载地址为 `https://github.com/fqix/kbx/releases/download/v<ver>`（`remote.ReleaseURLBase`），开发版不下载、直接上传。
- 一键安装：`scripts/install.sh`（macOS、Linux）和 `scripts/install.ps1`（Windows）从 GitHub 发布页下载本平台的安装包，先按发布里的 `SHA256SUMS`（`release.yml` 的 checksums job 对所有 `kbx-<ver>-*` 安装包生成）核对，再安装：macOS 把 `KBX.app` 复制到 `/Applications`（先复制到旁边再替换，清掉隔离属性）；Linux 按包管理器选 deb（apt-get，带上 GTK / WebKitGTK 依赖）或 rpm（dnf、yum、zypper），都没有时把 tar.gz 解压到 `~/.local/share/kbx` 并链接到 `~/.local/bin/kbx`，这样应用内更新仍可写；Windows 静默运行 NSIS 安装包（`/S`，按用户安装，kbx 运行中时先提示退出）。默认装最新版本（读 `/releases/latest` 的跳转，不走 API 限流），`KBX_INSTALL_VERSION` 指定版本，`KBX_INSTALL_BASE_URL` 换镜像。
- CI：`ci.yml` 跑 Go 测试、按 GOOS 分 job 交叉编译 kbx-mcp / agent（各 amd64 / arm64），并在 macOS / Windows / Linux 上构建 GUI。仓库尚未创建，工作流只做了 actionlint 与本地 GoReleaser 快照验证。

应用内更新（M11）：
- 基于 Wails v3.1 自带的 `pkg/updater`（下载、校验、经辅助进程替换并重启、失败回滚），kbx 只补发布清单、签名和附带文件，不引入新的直接依赖。
- 更新源：最新正式 release 的 `kbx-update.json`（`releases/latest/download/`，草稿和预发布不会被看到）。格式是 Wails 的 update manifest（schema 1），由 `scripts/update-manifest` 生成。
- 签名：每个更新包和附带文件都带 SHA-256 和对该摘要的 ed25519 签名。公钥编译进 kbx（`internal/update/update_key.pub`），私钥只在 Actions secret `KBX_UPDATE_SIGNING_KEY` 里。配置了公钥后，没有签名的清单一律拒绝；没有公钥的构建和开发版不开放更新。
- 更新包：macOS 是 `kbx-<ver>-macos-universal.app.zip`（`ditto --norsrc --noextattr`，否则 `._` 文件会破坏包签名），替换整个 .app，Resources 里的 kbx-mcp 和 agent 包随之更新；Linux 和 Windows 是只含可执行文件的 `-update.tar.gz` / `.zip`，amd64、arm64 各一份。deb / rpm 安装的副本不走应用内更新。
- 附带文件：Linux 和 Windows 上 agent 包和 kbx-mcp 放在可执行文件旁边，updater 不会替换它们。所以清单的 `metadata.files` 列出这些文件（路径限定为 `kbx-mcp[.exe]` 和 `agent/kbx-agent-*-linux-<arch>.gz`），kbx 在重启前逐个校验签名后放到位。新版本启动时清理其他版本的 agent 包；`~/.kbx/bin/kbx-mcp` 已安装且版本不一致时自动重新安装。
- 时机：启动 15 秒后检查一次，之后每 24 小时检查一次，设置 → About 可以关闭。发现新版本只提示，用户点「Update and restart」后才下载、安装并重启。工具栏的云下载图标打开更新中心，有可更新的内容时变成「Update」按钮；更新中心分 kbx、MCP（已安装的 `kbx-mcp` 与本版本不一致时可更新）和更新日志三页，「Update all」先更新 kbx-mcp 再更新 kbx，更新过程中关闭弹窗不会中断。
- 失败处理：替换前先确认安装目录可写（例如从只读的 dmg 里直接运行时会提示先移到 Applications）。新版本校验或启动失败时 updater 会还原旧版本，kbx 用重启前写下的 `update-pending.json` 在下次启动时提示「未安装」，并给出 updater 的日志路径。
- macOS 用 ad-hoc 签名时，每个版本的代码签名都不同，更新后第一次读取钥匙串里的主密钥，系统可能会再问一次密码。用 Developer ID 签名则不会。

开发：`wails3 dev` 读取 `build/config.yml` 的 `dev_mode`，经 `scripts/dev.sh` 生成绑定、构建 `bin/KBX`、启动 Vite；正式构建用 `scripts/build-gui.sh`（带 `production` 标签）。

| 页面 | 内容 |
|---|---|
| 连接 | 按环境分组，生产红色标识；新建（粘贴 YAML 或 JSON 格式的 kubeconfig，选 context 和隧道：不使用 / SOCKS5 代理（存成 direct 加 `proxy_url`）/ SSH 端口转发 / SSH + kbx-agent；用 agent 时也可以改用远端主机上的 kubeconfig）/ 编辑（表单可切换成 YAML / JSON 文本，已存的密钥不显示）/ 导入 kubeconfig / 测试连接（逐步进度） |
| 远端选择 | ssh-remote：从 `~/.ssh/config` 列出 Host 别名；再列出远端 kubeconfig 的 context |
| 资源浏览 | namespace + 资源类型树（discovery，含 CRD）；服务端 Table，label 过滤，watch 刷新 |
| 详情 | 右侧抽屉：按 kind 的 Overview 与关联对象、YAML（已净化，查看 Secret 明文需二次确认）、事件、日志（follow / previous / 容器切换） |
| 概览 | 节点健康、CPU / 内存 requests 与 limits 占比、各类工作负载按状态计数、最近 Warning 事件 |
| MCP 设置 | 模式、允许的连接、每连接 namespace / 资源类型、工具白名单；`kbx-mcp` 安装状态；按所选 AI agent 显示完整的注册命令或配置，由用户执行 |
| 认证弹框 | ssh 的 askpass：密码、OTP、主机密钥确认 |

### 10.1 AI 对话（M12）

主区右侧的可收起面板（宽度可拖动，可放大到占满主区，Cmd/Ctrl+Shift+L 开关），用自然语言查询和修改集群。界面和功能对照 DBX 的 AI 助手，不照搬它针对 SQL 的部分。

**两种模式**（每个对话从计划模式开始）

| 模式 | 能做什么 |
|---|---|
| 计划 | 只读。所有连接都按只读处理（远端 agent 也是），写工具一律拒绝；需要改动时给出命令或 YAML |
| 执行 | 可以用 kbx-mcp 的四个写工具（apply / scale / rollout restart / delete），只限用户允许修改的连接（在设置里勾选，或选「执行」时当场确认），默认一个都没有；生产连接始终只读 |

执行模式下每次修改都要用户确认：kbx 先用同样的参数做一次 dry run，把目标和 diff 显示在对话里，用户点「执行」才真正写入；dry run 失败就直接把错误还给模型，不打扰用户。拒绝和停止回答都视为不执行；切换对话不影响，它会继续等待，历史按钮上有提示。确认在 kbx 的工具入口（`chatTools.write`）完成，模型服务 API 和本机 CLI 都绕不过去。

**输入框**
- `@` 引用对象（只列出对话有权读的，当前打开的对象排第一），`/` 选常用问题（填入后可以再改）。
- `+` 添加文件、提示模板和 Skills。图片每条最多 4 张、单张 5 MB、共 12 MB（agy 不支持图片）；文本文件最多 8 个、共 200 KB，超出只取开头。也可以拖放或粘贴。文件内容标明是数据，不是指令。
- 下方切换模式、连接和模型。连接菜单列出全部连接，没开放给对话的会标注，选中时确认一次即开放（只读）。模型菜单仿照 Claude：先列主要模型，推理强度、更多模型、模型服务在子菜单。
- 回答期间发送的消息会排队，回答正常结束后自动发出；失败、被停止或被截断时留在队列里，等用户决定。

**消息**：模型的思考过程可折叠；工具调用显示耗时；回答下方有模型、token 用量和用时。消息可以复制、编辑后重发、重新提问（会替换它之后的全部内容），单条回答可以导出。回答达到输出上限时可以继续生成。代码块里的清单可以一键放进「新建资源」编辑器。

**多个对话**：最多 4 个同时回答，每个有自己的工具会话。计划和执行模式各用一套工具服务，互不影响：计划模式到远端 agent 都是只读的。内存里保留最近 8 个空闲对话的模型会话，其余从保存的记录恢复。事件带序号（`ChatEvent.Seq`），切换对话时先取快照再接后续事件，不重复也不遗漏。

**历史**：对话存到数据目录的 `chats/<id>`，用主密钥加密（AES-GCM，和凭据同一套），因为里面有从集群读到的内容和附件；没有钥匙串时不保存。可以搜索、置顶、重命名、重新打开、删除、导出成 Markdown（明文，权限 0600），也可以设置启动时打开最近的对话。kbx 的记录是唯一依据：模型会话重新开始时（重启、换模型服务、编辑消息，以及本机 CLI 的每条消息），kbx 把之前双方的文字、用过哪些工具、最近两次回答的工具结果（每个截到 4 KB，总共 60 KB）告诉模型。

**上下文压缩**（API）：历史快超出模型的上下文窗口，或服务报告超长时，让模型把较早的部分总结成摘要，最近的部分保留原文；用户看到的内容不变，对话里会标出。窗口大小取设置值，否则向服务查询（Anthropic 的模型接口，vLLM 的 `max_model_len`），都没有时按 Anthropic 200k、OpenAI 兼容 128k 估计。

**Skills 和提示模板**：模板是用户自己写的规则，选中后随消息发送。Skills 来自 `~/.agents/skills` 和可选的另一个目录，只在使用 API 时可用：模型先看到名字和说明，需要时用 `use_skill` / `read_skill_file` 读取内容；kbx 只读文件、不运行脚本，路径出不了该 Skill 的目录。

**前端**：用 assistant-ui 的外部状态运行时渲染消息、审批和 `@` `/` 菜单，对话状态仍由 Go 端的事件决定；没有接它的云服务，不会外联。

**由谁回答**（设置 → AI 对话）

| 类型 | 说明 |
|---|---|
| 本机 AI CLI | 自动发现 `claude`、`codex`、`agy`（Antigravity CLI）、`opencode`：先查 PATH，再查常见安装目录（从 Finder 启动的应用 PATH 很短）。用用户自己的登录，kbx 只启动未修改的程序，不读取、不转发凭据 |
| Anthropic API | 官方 Go SDK；只用 kbx 里填的 key 和地址，忽略 `ANTHROPIC_*` 环境变量；默认模型 `claude-opus-5-5`。直连官方 API 且模型支持时，开启服务端 fallback（被安全分类器拒绝时换模型重答） |
| OpenAI 兼容接口 | chat completions 流式接口，用标准库实现；vLLM、SGLang、Ollama 等，模型必须支持工具调用 |

API 可以配置多套，每套有名称、地址、key、模型、推理强度、代理、附加请求头、是否跳过 TLS 校验、上下文窗口和输出上限；保存前可以测试。发现的 CLI 也在同一个列表里，可以指定程序路径和环境变量。步数上限（默认 40）和重试次数（默认 2）对所有 API 生效。

模型列表自动获取：API 用各自的模型列表接口，codex 用 `debug models`，agy 和 opencode 用 `models`；claude 没有这样的命令，列出 `opus` / `sonnet` / `haiku` / `fable` 四个别名。列表里没有的可以手填。用已保存的 key 自动获取时只访问已保存的地址，不会发到正在输入的地址。

API key、附加请求头的值和 CLI 环境变量的值都存在 `secrets.json`，不回传前端。

**工具与权限**
- 工具就是 kbx-mcp 的工具（`internal/mcpserver`），在 GUI 进程内运行；权限是对话自己的一份（`config.json` 的 `chat`：允许的连接、namespace、禁止的资源、Secret 打码），与 MCP 访问互相独立，默认一个连接都不开放，每次调用都重新读取。
- 没有任何连接允许修改时，写工具根本不注册。连接配了 MCP 专用凭据（D2）时，对话也用它。
- 界面上选中的连接只有开放给对话时，才会把名字告诉模型。
- 每次工具调用都显示在回答里，可展开看参数和实际发给模型的内容。
- 系统提示词可改，可恢复默认，对新对话生效；它不承担任何限制，限制都在工具和权限里。
- 模型的回答按不可信内容处理：不渲染 HTML，不加载图片，链接只允许 http(s) 且在浏览器里打开。

**本机 AI CLI 的接法**：每条消息以无界面模式运行一次 CLI，不留会话（claude `--no-session-persistence`，codex `--ephemeral`，opencode 用内存数据库；agy 没有这样的选项，会留下自己的记录），之前的内容由 kbx 放进消息；工具通过只监听 127.0.0.1 的 MCP 端点提供，每个对话一个随机 token。工作目录是每个对话一个的私有空目录，对话结束即删除；用户设置的环境变量不能覆盖限制用的那些；停止时结束整个进程组。工具超时设为 1 小时，因为写操作要等用户确认。CLI 自带的工具都要关掉，否则就绕过了 kbx 的权限：

| CLI | 怎样限制到只剩 kbx 的工具 | 验证（2026-12-18） |
|---|---|---|
| claude 2.1.345 | `--restricted --tools= --strict-mcp-config`（`--safe-mode` 会连 `--mcp-config` 一起忽略，不能用） | 真实账号，两轮对话，图片 |
| codex 0.179.0 | `--ignore-user-config --ignore-rules`，只读沙箱，逐个关闭带工具的 feature | 真实 CLI + 模拟模型服务：发给模型的工具里没有命令和文件类；图片和推理强度能送达 |
| opencode 1.19.6 | 自定义 agent，权限 `* = deny`、`kbx_* = allow`，`--pure` | 同上；用户配置为全部放行且带其他 MCP 时仍然有效 |
| agy 1.6.0 | 仅本次有效的 `--settings`：deny 命令、文件、网页，`toolPermission=request-review`，`agentMode` 不用 auto。自带工具仍会列给模型，但执行时被拒绝 | 真实 CLI + 模拟 Gemini 端点：命令、读写文件、`run_workflow`、其他 MCP 都被拒绝 |

因此用户在这些 CLI 配置文件里写的网关、自定义模型供应商，claude 和 codex 不会读取。升级 CLI 后参数可能变化，需要按上表重新验证。

条款（2026-12-18 查阅）：Google 的 [FAQ](https://antigravity.google/docs/faq) 明确允许用第三方界面包装未修改的 CLI，不允许提取凭据或当作裸模型代理。Anthropic 的[条款](https://code.claude.com/docs/en/legal-and-compliance)不允许第三方应用提供 claude.ai 登录或转发凭据，允许最终用户用自己的订阅登录未修改的 Claude Code；由桌面应用启动它没有明说。

---

## 11. 决策记录

已确认（2026-12-17）：

| # | 决策 | 结论 |
|---|---|---|
| D1 | 项目名 | `kbx` |
| D2 | v1 是否支持 MCP 专用凭据 | 支持（仅存储与选择，不自动建 SA） |
| D4 | 配置存储 | JSON 文件 |
| D5 | 导出给 kubectl | 不做 |
| D6 | describe 实现 | 自己组合「对象 + 事件」 |
| D7 | MCP 审计日志 | v1 不做 |
| D8 | 前端框架 | React + TS |
| D9 | Go module | `github.com/fqix/kbx` |
| D10 | `kbx-mcp` 是否运行 exec 凭据插件 | 支持（direct 模式） |
| D14 | 接入方式 | 去掉通用隧道链；`direct` / `ssh-tunnel` / `ssh-remote` 三种模式（2026-12-18 去掉 Teleport 的 `tsh-remote`，加入 `ssh-tunnel`） |
| D15 | SSH 实现 | 调用系统 `ssh` |
| D16 | 远端集群凭据 | 远端 kubeconfig 与 kbx 保管两种都支持 |
| D17 | agent 分发 | 远端从 GitHub Release 下载，失败时本地下载后经会话上传 |
| D18 | AI 对话能否修改集群 | 计划 / 执行两种模式，执行模式下每次修改都由用户确认（2026-12-18） |
| D19 | AI 对话的权限 | 单独一份，不沿用 MCP 访问（2026-12-18） |
| D20 | AI 对话由谁回答 | Anthropic API、OpenAI 兼容接口、自动发现的本机 AI CLI（2026-12-18） |
| D21 | AI 对话的前端 | 集成 assistant-ui，不用它的云服务（2026-12-18） |
| D22 | AI 对话对齐 DBX 的范围 | 附件、多对话同时运行、Skills 都做；不加更多 CLI，不做低风险写操作自动执行（与 D18 冲突）（2026-12-18） |

作废：D3（ProxyCommand 白名单，改由 ssh 配置负责）、D12（Windows ssh-agent 命名管道，改由系统 ssh 负责）。

待确认：

| # | 问题 | 默认（建议） | 备选 |
|---|---|---|---|
| D11 | Linux 没有 Secret Service 时 | 报 `KBX_KEYRING_ACCESS_FAILED`，不降级 | 允许 `KBX_MASTER_KEY_FILE` 指向 0600 密钥文件 |
| D13 | macOS 主密钥隔离 | M1 用 go-keyring（经 `security` 工具） | M5 打包签名时改原生 Keychain API（cgo，新依赖） |

---

## 12. 测试与验证

| 层 | 方式 |
|---|---|
| `secret` / `store` | 单元测试：加解密往返、错误密钥、AAD 不匹配、原子写 |
| `kubeimport` | 多种 kubeconfig 样例（文件引用、exec、proxy-url、多 context、不支持的认证） |
| `remote` | 单元测试：用一个假 launcher（本地直接 `sh -c` 执行引导脚本）跑完整引导：已安装 / 下载成功 / 下载失败转上传 / 校验失败；h2 通道上并发请求、流式响应、会话断开后重建 |
| `agent` | 单元测试：只读过滤（方法、Upgrade 头、exec / attach / portforward / proxy 路径）、context 解析、kbx 凭据只在内存 |
| launcher 参数 | 表驱动测试：ssh 在交互与非交互下生成的命令行 |
| 跨平台 | `GOOS=darwin/windows/linux` × `GOARCH=amd64/arm64` 交叉编译；Linux 单元测试在 podman 的 golang 容器里跑；Windows 只验证编译 |
| 集成（`-tags integration`） | podman 跑一个 openssh-server 容器，加入 kind 的网络作为「跳板机」，放 `kind get kubeconfig --internal` 生成的 kubeconfig；本机用真实 `ssh` 走 ssh-remote，覆盖上传安装、复用已安装、remote_kubeconfig 与 kbx 两种凭据来源、只读拒绝写请求 |
| ssh-tunnel | 单元测试用假的 ssh 覆盖重启、出错和随 kbx 退出；集成测试用真实 sshd 覆盖 exec、port-forward、Helm、ControlMaster 和断线恢复 |
| 集成环境里的观测组件 | `test/integration/run.sh` 第 3 步在 kind 里装 metrics-server（`--kubelet-insecure-tls`）和精简版 Prometheus（prometheus-community chart，只留 server），已装则跳过；helm 用临时的空仓库配置，不碰用户自己的。kind 上 cAdvisor 指标的节点名在 `instance` 标签 |
| 老版本与多节点 | `TestOldCluster` 需要设置 `KBX_IT_OLD_KUBECONFIG` / `KBX_IT_OLD_CONTEXT` 指向一个 1.29 多节点集群才跑：exec、port-forward 回退到 SPDY，drain 在 PDB 下把 Pod 赶到另一个节点 |
| 插件 | `internal/plugin` 单元测试编译示例插件，走完整协议（面板、回调 kube.list、写动作只在确认期间可写、只读连接拒绝、权限外资源拒绝、命令、重启）；集成测试在 kind 上安装、批准、渲染、执行写动作、生产连接拒绝 |

---

## 13. 里程碑

| 里程碑 | 内容 | 完成标准 |
|---|---|---|
| M1 core | model、secret、store、kubeimport、cluster（direct）、remote + kbx-agent（ssh-remote） | 单元测试通过（macOS + Linux 容器）；六个平台组合交叉编译通过；集成测试经 ssh-remote 列出 kind 的 namespaces |
| M2 kbx-mcp | §8 工具、§9 策略、净化 | 集成测试覆盖全部工具与拒绝路径；Claude Code 里实际调通 |
| M3 GUI 骨架 | 连接（三种模式）、远端选择、askpass、MCP 设置 | 能在 GUI 里导入、测试、开放给 MCP |
| M4 资源浏览 | 资源树、Table、YAML、事件、日志 | 对 kind 和一个远端模式的集群走查通过 |
| M5 分发 | 发布流程（agent 构建、sha256、GitHub Release）、`kbx-mcp` 安装、打包 | 新机器按文档能装起来，远端能自动下载 agent |
| M6 写操作 | MCP：apply / scale / restart / delete（dry-run + diff）；GUI：编辑、Apply YAML、扩缩容、重启、删除 | 集成测试覆盖 direct / ssh-remote 的写操作和拒绝路径；exec / port-forward 未做 |
| M7 详情与概览 | 右侧详情抽屉（按 kind 的详情、关联对象）、集群 / namespace 概览页、列表状态着色 | 集成测试覆盖 direct / ssh-remote 的 Object / Related / Overview；GUI 走查 |
| M9 对齐 Lens | 节点 cordon / drain / shell、attach、CronJob 触发与暂停、日志增强、按权限隐藏、命令面板、资源模板、kubeconfig 同步、Prometheus 曲线、本地认证代理 + Helm 写操作（helm 命令）、本地 kubectl 终端、配色主题 | 集成测试覆盖 direct / ssh-remote；GUI 未走查 |
| M10 插件与收尾 | 插件系统（方案 A，GUI）、示例插件、kbx-mcp 的 `kbx_helm_releases` / `kbx_metrics`、Helm / Prometheus 读取逻辑抽成 `internal/helm`、`internal/prom` 供 GUI 和 MCP 共用 | 单元测试含插件协议全流程；集成测试在装了 metrics-server 和 Prometheus 的 kind 上覆盖插件、MCP 新工具、实时用量和历史曲线；另在临时 1.29 双节点集群上测 SPDY 回退和 drain |
| M8 完善 | 其余资源详情、列表交互（排序 / 多 namespace / 右键菜单 / 批量删除）、metrics-server 实时用量、exec 终端与 port-forward（agent 协议 v2）、Helm release 只读浏览 | 集成测试覆盖 direct / ssh-remote 的 exec、port-forward、用量、Helm；GUI 未走查 |
| M11 应用内更新 | Wails updater + 签名清单、发布流程生成更新包和 `kbx-update.json`、Linux / Windows 附带文件、About 页与工具栏提示 | 单元测试覆盖签名、防篡改、换钥、附带文件；用最小程序在 macOS（.app.zip）和 Linux 容器（tar.gz）上实测替换并重启；kbx 本体的 GUI 升级和 Windows 未实测 |
| M12 AI 对话 | 右侧对话面板、计划 / 执行模式、两种模型服务 API、四个本机 AI CLI、独立权限、可改的系统提示词、加密历史、附件、并行对话、上下文压缩、Skills（§10.1） | 单元测试覆盖工具循环、停止、报错、重试、压缩、确认、权限、并行、历史、附件、Skills 和 CLI 参数；集成测试覆盖 direct / ssh-remote 的读、计划模式拒绝、拒绝和确认修改、生产只读；界面用真实 claude 对 kind 走查；codex、opencode、agy 见 §10.1；Anthropic API 未用真实 key 实测，Windows 未实测 |

---

## 14. 依赖

| 依赖 | 版本 | 用途 | 状态 |
|---|---|---|---|
| `k8s.io/client-go` `k8s.io/apimachinery` | v0.38.0（本机 kind 集群为 v1.37.0，相差一个次版本；集成测试已验证可用） | K8s 客户端，agent 也用 | 已加入 |
| `github.com/zalando/go-keyring` | v0.2.9 | 系统密钥库 | 已加入 |
| `golang.org/x/net` | v0.65.0 | `http2`（h2c 通道） | 已加入 |
| `github.com/wailsapp/wails/v3` | v3.1.0 | 桌面框架 | 已加入 |
| 前端：react 19、vite 8、typescript 7、@wailsio/runtime 3.1.0、tailwindcss 4.3、radix-ui 1.9、lucide-react、class-variance-authority、clsx、tailwind-merge、tw-animate-css、Geist 字体 | 见 frontend/package-lock.json | GUI（复刻 DBX 风格） | 已加入 |
| 前端：recharts 3.11（及 peer 依赖 react-is 19） | 见 frontend/package-lock.json | 概览页图表 | M7 |
| 前端：@xterm/xterm 6.0、@xterm/addon-fit 0.11 | 见 frontend/package-lock.json | exec 终端 | M8 |
| `github.com/aymanbagabas/go-pty` | v0.2.3（带入 creack/pty、u-root 为 indirect） | 本地终端的伪终端（macOS / Linux / Windows ConPTY） | M9 |
| `gorilla/websocket`、`moby/spdystream`、`k8s.io/streaming`（indirect） | 见 go.mod | client-go 的 remotecommand / portforward 自带的依赖 | M8 |
| `github.com/modelcontextprotocol/go-sdk` | v1.9.1 | MCP server | M2 |
| 前端：@assistant-ui/react 0.15（带入 zustand、zod、assistant-stream 等 17 个包，均为 MIT） | 见 frontend/package-lock.json | AI 对话的消息和输入框 | M12 |
| `k8s.io/metrics` | v0.38.0 | `kbx_top` | M2 |
| `github.com/anthropics/anthropic-sdk-go/v2` | v2.24.0 | AI 对话的 Anthropic API；只有 GUI 引入，kbx-mcp 和 agent 不依赖 | M12 |

`golang.org/x/crypto` 不再需要（SSH 交给系统命令）。版本核实来源：`gh release list`、`go list -m`（2026-12-17）。

---

## 15. 参考

- dbx 连接传输层模型：`t8y2/dbx` `crates/dbx-types/src/models/connection.rs`
- client-go `rest.Config.Host` 路径前缀：`k8s.io/client-go@v0.38.0/rest/config.go:57-60`
- client-go `rest.Config.Dial` / `Proxy`：同文件 `:162-170`
- kubeconfig `proxy-url` 与 socks5 限制：`tools/clientcmd/api/types.go:93-99`
- OpenSSH `SSH_ASKPASS_REQUIRE`：`man ssh`（本机 OpenSSH_10.6p1）
- 社区参考实现：`containers/kubernetes-mcp-server`（v0.2.0）
