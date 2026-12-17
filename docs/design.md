# kbx 设计方案

> 状态：v0.2（2026-12-17），M1–M6 已实现
> 一句话：像 dbx 管数据库那样管 Kubernetes 集群——桌面客户端保存连接与加密凭据，可直连，也可仿照 VS Code Remote-SSH 在跳板机上放一个 agent 远程访问集群；附带一个受权限约束的 MCP server，让 AI 按连接名安全地查集群。
>
> v0.2 变更：去掉通用隧道链（SOCKS5 / HTTP CONNECT / direct-tcpip 串联），改为 `direct` / `ssh-remote` / `tsh-remote` 三种连接模式；补充跨平台。

---

## 0. 项目名称

**推荐：`kbx`**（Kube + box，与 dbx 对称）

| 用途 | 名称 |
|---|---|
| 桌面应用 | `kbx`（macOS 下为 `kbx.app`） |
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
   - `ssh-remote`：用本机 `ssh` 命令登录远端主机，启动 `kbx-agent`，由它在远端访问集群。
   - `tsh-remote`：同上，但用 Teleport 的 `tsh ssh` 登录远端节点。
2. 远端模式下的集群凭据两种来源：远端已有的 kubeconfig；或 kbx 保管的凭据，经 SSH 会话传给 agent，只在内存里。
3. 桌面 GUI：连接管理、资源浏览（含 CRD）、YAML、事件、日志、MCP 权限设置。
4. `kbx-mcp`：只读查询工具，默认最严权限，结果截断与打码。
5. 本地端支持 macOS / Windows / Linux。

**非目标（v1 不做）**
- GUI 的 exec 终端、port-forward（远端模式需要协议升级，agent 不支持，见 §6.3）。
- 远端 agent 支持 Linux 以外的系统。
- 多用户、服务端部署、Web 版；导出 kubeconfig 给 kubectl 用。

---

## 2. 总体架构

```
┌──────────────────── kbx.app（Wails v3）────────────────────┐   ┌──── kbx-mcp（stdio）────┐
│ React + TS 前端 ⇄ Go service                               │   │ 工具 → 策略 → 净化       │
└──────────────────────────────┬─────────────────────────────┘   └────────────┬───────────┘
                               └──────────── 共用 internal/* ─────────────────┘
                                                 │
                    ┌────────────────────────────┼─────────────────────────────┐
                    ▼ direct                     ▼ ssh-remote / tsh-remote      │
            client-go ──TLS──▶ API server   client-go ──h2c──▶ 本地 ssh / tsh 进程的 stdin/stdout
                                                                  │（一个远端主机一条会话）
                                                                  ▼
                                                   远端：kbx-agent serve --stdio
                                                     ├─ /k8s/<context>/… 反向代理到 API server
                                                     │   （client-go transport：TLS、token、exec 插件）
                                                     └─ 只读 context 只放行读请求（第二道防线）
```

- GUI 和 `kbx-mcp` 是两个独立进程，各自起自己的 ssh / tsh 会话，不互相通信；共享的只有数据目录。GUI 是唯一写方。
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
│   ├── remote/             # 本地侧：launcher（ssh / tsh）、引导、h2 传输、重连
│   ├── agent/              # 远端侧：引导脚本、反向代理、只读过滤
│   ├── cluster/            # 连接 → rest.Config → clients
│   ├── policy/  sanitize/  mcpserver/  service/   # M2 / M3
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
- SSH 主机密钥、SSH 凭据都交给系统 ssh / tsh 管，kbx 不存。

### 4.2 结构草图

```go
type Connection struct {
    ID, Name, Note string
    Env            string // dev / test / staging / prod，仅用于分组展示
    Production     bool   // 生产标记：MCP 强制只读，agent 也只放行读请求
    Mode           string // direct | ssh-remote | tsh-remote
    DefaultNamespace string

    Cluster *ClusterAccess // direct 必填；远端模式下 CredSource=kbx 时使用
    SSH     *SSHTarget     // Mode=ssh-remote
    Tsh     *TshTarget     // Mode=tsh-remote
    Remote  *RemoteKube    // 远端模式必填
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
    Exec     *ExecConfig // 仅 direct：command/args/env/apiVersion/interactiveMode
}

type SSHTarget struct {
    Host        string   // ~/.ssh/config 里的别名，或 user@host
    Port        int      // 0 表示由 ssh 配置决定
    ExtraArgs   []string // 例如 -J jump；GUI 里高级选项
}

type TshTarget struct {
    Node      string // 节点名（tsh ls 里的名字）
    Login     string // -l
    Proxy     string // --proxy，空表示用当前 tsh profile
    Cluster   string // -c，Teleport 叶子集群
}

type RemoteKube struct {
    CredSource     string // remote_kubeconfig | kbx
    Context        string // remote_kubeconfig：远端 kubeconfig 的 context，空表示 current-context
    KubeconfigPath string // remote_kubeconfig：远端路径，空表示 $KUBECONFIG 或 ~/.kube/config
}
```

多个连接指向同一个远端主机（相同 `SSHTarget` / `TshTarget`）时，共用一条会话和一个 agent 进程。

---

## 5. 凭据与加密

- 主密钥：首次启动生成 32 字节随机数，base64 后存入系统密钥库（服务名 `kbx.secret-store.v1`，账号 `master-key`）。`kbx-mcp` 只读取，不创建。
- 每个密文独立 nonce，AES-256-GCM，附加数据（AAD）绑定 `secret_id`，防止密文互换。
- 读不到密钥库时报 `KBX_KEYRING_ACCESS_FAILED`，不降级为明文。
- 导入 kubeconfig（direct，或远端 `CredSource=kbx`）：
  - 用 `clientcmd` 解析，每个 context 生成一个候选连接，用户挑选。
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
| tsh | 用户安装的 `tsh` | `tsh.exe` | `tsh` |

其他约定：
- 路径一律用 `filepath`、`os.UserHomeDir()`、`os.UserConfigDir()`，不手拼 `/`。
- 启动 ssh / tsh 直接 `exec`，参数逐个传，不经过 `sh -c` / `cmd /c`。
- 🔍 go-keyring 在 macOS 上通过 `/usr/bin/security` 子进程读写（`keyring_darwin.go`），条目的访问控制挂在 `security` 工具上：不会弹授权框，但同一用户下的其他进程也能用 `security find-generic-password` 读到主密钥，隔离性弱于原生 API。主密钥读写封装在 `secret.KeyStore` 接口后，见 D13。
- Linux 无桌面环境（服务器、WSL、容器）时通常没有 Secret Service，见 D11。
- Windows 凭据管理器单条上限 2560 字节（go-keyring 源码注释），主密钥 base64 后 44 字节，不受影响。
- 📝 未核实：Windows 自带 OpenSSH 的版本是否支持 `SSH_ASKPASS_REQUIRE`（OpenSSH 8.4 引入），M3 做 GUI 认证弹框时验证。

---

## 6. 远端模式（ssh-remote / tsh-remote）

### 6.1 Launcher

两种模式只在「怎么启动远端命令」上不同，抽象成：

```go
type Launcher interface {
    // 返回执行远端命令的本地进程；stdin/stdout 是与远端命令之间的字节流
    Command(ctx context.Context, remoteCmd string, interactive bool) (*exec.Cmd, error)
    Key() string // 会话复用的键，如 "ssh:prod-jump" / "tsh:teleport.corp/leaf/node-1"
}
```

| | ssh-remote | tsh-remote |
|---|---|---|
| 命令 | `ssh -T -o RequestTTY=no -o RemoteCommand=none -o ServerAliveInterval=15 -o ServerAliveCountMax=3 [ExtraArgs] <host> <remoteCmd>` | `tsh ssh --no-tty [-c cluster] [--proxy p] [-l login] <node> <remoteCmd>` |
| 非交互（kbx-mcp） | 加 `-o BatchMode=yes`：要输密码 / OTP / 确认主机密钥时直接失败 | 加 `--no-relogin`：登录过期时直接失败 |
| 交互（GUI） | `SSH_ASKPASS=<kbx> askpass`、`SSH_ASKPASS_REQUIRE=force`，密码、OTP、主机密钥确认都弹到 GUI | 登录过期时提示用户执行 `tsh login`（或接入 autoflow 的 teleport flow） |
| 复用已有配置 | `~/.ssh/config` 的 ProxyJump、ProxyCommand（含 `autoflow proxy`）、ControlMaster、agent、known_hosts | 当前 tsh profile、Teleport RBAC、会话录像 |
| 失败错误码 | `KBX_SSH_FAILED`（附 ssh 的 stderr 末尾几行） | `KBX_TSH_LOGIN_REQUIRED` / `KBX_TSH_FAILED` |

💡 Teleport 节点也可以通过 `tsh config` 生成的 ssh 配置走 ssh-remote；单独做 tsh-remote 的好处是不用配 ssh config、能识别登录过期、GUI 能用 `tsh ls` 列节点供选择。

📝 未核实（M1 集成测试只覆盖 ssh-remote）：`tsh ssh --no-tty` 的 stdin/stdout 是否二进制安全、开启 per-session MFA 的节点在非交互下的行为。需要在一台 Teleport 节点上实测；往公司节点放 agent 属于修改远端主机，执行前会先征求你的批准。

### 6.2 引导与安装（一条会话完成）

仿照 VS Code Remote-SSH：整个过程只开一个 ssh / tsh 进程，只过一次 MFA。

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
- watch、日志 follow 是普通的流式响应，HTTP/2 上没有问题；exec / attach / port-forward 需要协议升级，v1 不支持（agent 直接拒绝，见 §6.5）。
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
- 拒绝带 `Upgrade` / `Connection: upgrade` 头的请求，以及路径中含 `/exec`、`/attach`、`/portforward`、`/proxy` 子资源的请求（WebSocket exec 用的也是 GET）。
- 被拒时返回 `403` 与 K8s 风格的 `Status`，`reason: KbxReadOnly`。

---

## 7. 集群访问（cluster 包）

- `cluster.Factory` 按连接 ID 缓存 `rest.Config`、`kubernetes.Interface`、`dynamic.Interface`、缓存型 discovery client；连接配置变更（按内容哈希）时重建。远端会话按 `Launcher.Key()` 复用。
- direct 模式：
  - `Proxy` **必须显式设置**：有 `ProxyURL` 时用它，`UseEnvProxy` 为 true 时用 `http.ProxyFromEnvironment`，否则返回 `nil`。client-go 注释写明 Proxy 为 nil 时会用 `http.ProxyFromEnvironment`（依据：`client-go/rest/config.go:165-170`），不显式设置的话继承的 `HTTPS_PROXY` 会让请求悄悄绕到别处。
  - kubeconfig 注释写明 socks5 不支持 spdy 流式接口（exec / attach / port-forward），v1 不涉及。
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
- 远端模式下 ssh 用 `BatchMode=yes`、tsh 用 `--no-relogin`，不会卡在交互提示上。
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
| `KBX_TSH_LOGIN_REQUIRED` / `KBX_TSH_FAILED` | Teleport 登录过期 / 其他 tsh 失败 |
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

资源浏览（M4 实现）：侧栏展开连接后按 Workloads / Network / Config / Storage / Access / Cluster / Other / Custom Resources 分类列出可 list 的资源类型；点类型在主区以标签页打开服务端 Table（namespace 选择、label selector、按名过滤，watch 实时刷新，单次最多 2000 行）；点行打开对象标签页：YAML（隐藏 managedFields，Secret 默认打码、二次确认后显示）、事件、Pod 日志（容器切换、previous、实时跟随，每 100ms 批量推送）。GUI 与 kbx-mcp 共用 `internal/kube` 的资源解析与 Table 请求。

分发（M5 实现）：
- macOS：`scripts/package-macos.sh` 生成通用二进制（arm64 + x86_64）的 kbx.app 与 dmg，`Contents/Resources` 内置 kbx-mcp 与 agent 包；默认 ad-hoc 签名，设置 `KBX_SIGN_IDENTITY` / `KBX_NOTARY_PROFILE` 时走 Developer ID 签名与公证。
- GUI「设置 → About → Install kbx-mcp」把内置的 kbx-mcp 复制到 `~/.kbx/bin`、agent 包复制到 `~/.kbx/agent`（临时文件 + 改名，清理旧版本的包）；注册到 Claude Code 的命令只展示，由用户执行。
- 发布：GoReleaser（`.goreleaser.yaml`）发布各平台 kbx-mcp 与 `kbx-agent-<ver>-linux-<arch>.gz`；`release.yml` 再在三平台构建 GUI，内置同一份 agent 包（远端下载与本地校验的 sha256 一致）。发布版的远端下载地址为 `https://github.com/fqix/kbx/releases/download/v<ver>`（`remote.ReleaseURLBase`），开发版不下载、直接上传。
- CI：`ci.yml` 跑 Go 测试、三平台交叉编译 kbx-mcp / agent，并在 macOS / Windows / Linux 上构建 GUI。仓库尚未创建，工作流只做了 actionlint 与本地 GoReleaser 快照验证。

开发：`wails3 dev` 读取 `build/config.yml` 的 `dev_mode`，经 `scripts/dev.sh` 生成绑定、构建 `bin/kbx`、启动 Vite；正式构建用 `scripts/build-gui.sh`（带 `production` 标签）。

| 页面 | 内容 |
|---|---|
| 连接 | 按环境分组，生产红色标识；新建（三种模式）/ 导入 kubeconfig / 测试连接（逐步进度） |
| 远端选择 | ssh-remote：从 `~/.ssh/config` 列出 Host 别名；tsh-remote：`tsh ls` 列节点；再列出远端 kubeconfig 的 context |
| 资源浏览 | namespace + 资源类型树（discovery，含 CRD）；服务端 Table，label 过滤，watch 刷新 |
| 详情 | YAML（已净化，查看 Secret 明文需二次确认）、事件、日志（follow / previous / 容器切换） |
| MCP 设置 | 模式、允许的连接、每连接 namespace / 资源类型、工具白名单；`kbx-mcp` 安装状态；显示注册到 Claude Code 的完整命令，由用户执行 |
| 认证弹框 | ssh 的 askpass：密码、OTP、主机密钥确认 |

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
| D14 | 接入方式 | 去掉通用隧道链；`direct` / `ssh-remote` / `tsh-remote` 三种模式 |
| D15 | SSH 实现 | 调用系统 `ssh`（tsh-remote 调用 `tsh ssh`） |
| D16 | 远端集群凭据 | 远端 kubeconfig 与 kbx 保管两种都支持 |
| D17 | agent 分发 | 远端从 GitHub Release 下载，失败时本地下载后经会话上传 |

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
| launcher 参数 | 表驱动测试：ssh / tsh 在交互与非交互下生成的命令行 |
| 跨平台 | `GOOS=darwin/windows/linux` × `GOARCH=amd64/arm64` 交叉编译；Linux 单元测试在 podman 的 golang 容器里跑；Windows 只验证编译 |
| 集成（`-tags integration`） | podman 跑一个 openssh-server 容器，加入 kind 的网络作为「跳板机」，放 `kind get kubeconfig --internal` 生成的 kubeconfig；本机用真实 `ssh` 走 ssh-remote，覆盖上传安装、复用已安装、remote_kubeconfig 与 kbx 两种凭据来源、只读拒绝写请求 |
| tsh-remote | 只有参数测试；真实节点实测需你批准（§6.1） |

---

## 13. 里程碑

| 里程碑 | 内容 | 完成标准 |
|---|---|---|
| M1 core | model、secret、store、kubeimport、cluster（direct）、remote + kbx-agent（ssh-remote / tsh-remote） | 单元测试通过（macOS + Linux 容器）；六个平台组合交叉编译通过；集成测试经 ssh-remote 列出 kind 的 namespaces |
| M2 kbx-mcp | §8 工具、§9 策略、净化 | 集成测试覆盖全部工具与拒绝路径；Claude Code 里实际调通 |
| M3 GUI 骨架 | 连接（三种模式）、远端选择、askpass、MCP 设置 | 能在 GUI 里导入、测试、开放给 MCP |
| M4 资源浏览 | 资源树、Table、YAML、事件、日志 | 对 kind 和一个远端模式的集群走查通过 |
| M5 分发 | 发布流程（agent 构建、sha256、GitHub Release）、`kbx-mcp` 安装、打包 | 新机器按文档能装起来，远端能自动下载 agent |
| M6 写操作 | MCP：apply / scale / restart / delete（dry-run + diff）；GUI：编辑、Apply YAML、扩缩容、重启、删除 | 集成测试覆盖 direct / ssh-remote 的写操作和拒绝路径；exec / port-forward 未做 |

---

## 14. 依赖

| 依赖 | 版本 | 用途 | 状态 |
|---|---|---|---|
| `k8s.io/client-go` `k8s.io/apimachinery` | v0.38.0（本机 kind 集群为 v1.37.0，相差一个次版本；集成测试已验证可用） | K8s 客户端，agent 也用 | 已加入 |
| `github.com/zalando/go-keyring` | v0.2.9 | 系统密钥库 | 已加入 |
| `golang.org/x/net` | v0.65.0 | `http2`（h2c 通道） | 已加入 |
| `github.com/wailsapp/wails/v3` | v3.1.0 | 桌面框架 | 已加入 |
| 前端：react 18、vite 8、typescript 5、@wailsio/runtime 3.1.0、tailwindcss 4.3、radix-ui 1.9、lucide-react、class-variance-authority、clsx、tailwind-merge、tw-animate-css、Geist 字体 | 见 frontend/package-lock.json | GUI（复刻 DBX 风格） | 已加入 |
| `github.com/modelcontextprotocol/go-sdk` | v1.9.1 | MCP server | M2 |
| `k8s.io/metrics` | v0.38.0 | `kbx_top` | M2 |

`golang.org/x/crypto` 不再需要（SSH 交给系统命令）。版本核实来源：`gh release list`、`go list -m`（2026-12-17）。

---

## 15. 参考

- dbx 连接传输层模型：`t8y2/dbx` `crates/dbx-types/src/models/connection.rs`
- client-go `rest.Config.Host` 路径前缀：`k8s.io/client-go@v0.38.0/rest/config.go:57-60`
- client-go `rest.Config.Dial` / `Proxy`：同文件 `:162-170`
- kubeconfig `proxy-url` 与 socks5 限制：`tools/clientcmd/api/types.go:93-99`
- OpenSSH `SSH_ASKPASS_REQUIRE`：`man ssh`（本机 OpenSSH_10.6p1）
- tsh ssh 参数：本机 `tsh ssh --help`（Teleport v16.5.18）
- 社区参考实现：`containers/kubernetes-mcp-server`（v0.2.0）
