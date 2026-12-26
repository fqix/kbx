# Theseus 设计方案

> 状态：v0.2（2026-12-18），M1–M13 已实现（插件系统见 docs/plugins.md）
> 一句话：像 dbx 管数据库那样管 Kubernetes 集群——桌面客户端保存连接与加密凭据，可直连，也可经跳板机的 SSH 端口转发，或用跳板机上的 kubectl 访问集群；附带一个受权限约束的 MCP server，让 AI 按连接名安全地查集群。
>
> v0.2 变更：去掉通用隧道链（SOCKS5 / HTTP CONNECT / direct-tcpip 串联），改为 `direct` / `ssh-remote` / `tsh-remote` 三种连接模式；补充跨平台。
>
> 2026-12-18 变更：加入 `ssh-tunnel`（SSH 端口转发），去掉 `tsh-remote`（Teleport）；去掉 `ssh-remote` 和远端 agent `theseus-agent`，经 SSH 主机访问集群只用端口转发。
>
> 2026-12-18 变更：加入 `ssh-kubectl`（在 SSH 主机上执行 `kubectl get`，只读，§6.3），用于不支持端口转发的堡垒机；加入连接命令和断开命令（§7.1）。

---

## 0. 项目名称

**推荐：`theseus`**（Kube + box，与 dbx 对称）

| 用途 | 名称 |
|---|---|
| 桌面应用 | `theseus`（macOS 下为 `Theseus.app`；界面上的应用名是 Theseus） |
| MCP server | `theseus-mcp`，安装到 `~/.theseus/bin/theseus-mcp`（Windows 加 `.exe`） |
| MCP 工具前缀 | `theseus_`（如 `theseus_get`、`theseus_logs`） |
| 数据目录 | `os.UserConfigDir()/theseus`（各平台路径见 §5.1），可用 `--data-dir` 或 `THESEUS_DATA_DIR` 覆盖 |
| 系统密钥库服务名 | `theseus.secret-store.v1` |
| Go module | `github.com/fqix/theseus` |

撞名核查（2026-12-17，`gh search repos --match name`、`brew info`）：
- `theseus`：GitHub 同名项目都与 K8s 无关（ESP32 红外等），Homebrew 无同名 formula。
- 备选 `kubox`：已有 JS 状态管理库 `UpperCod/kubox`、`sciencebox/kuboxed`，容易混淆。
- 不建议 `kubedeck`：已有 `KubeDeckio/KubeDeck` 和一个 Tauri 写的 K8s 桌面客户端 `cardoso010/kubedeck`。

---

## 1. 目标与非目标

**目标（v1）**
1. 管理多个集群连接，三种模式：
   - `direct`：本机直连 API server，凭据由 Theseus 加密保管（可选 client-go 自带的 `proxy-url`）。
   - `ssh-tunnel`：同 `direct`，但经 SSH 主机的端口转发访问 API server，主机上不运行任何程序（§6）。
   - `ssh-kubectl`：在 SSH 主机上执行 `kubectl get`，用主机上的或 Theseus 保存的 kubeconfig，只读（§6.3）。
2. 桌面 GUI：连接管理、资源浏览（含 CRD）、YAML、事件、日志、MCP 权限设置。
3. `theseus-mcp`：只读查询工具，默认最严权限，结果截断与打码。
4. 支持 macOS / Windows / Linux。

**非目标（v1 不做）**
- 多用户、服务端部署、Web 版；导出 kubeconfig 给 kubectl 用。

---

## 2. 总体架构

```
┌────────────────── Theseus.app（Wails v3）──────────────────┐   ┌── theseus-mcp（stdio）──┐
│ React + TS 前端 ⇄ Go service                               │   │ 工具 → 策略 → 净化       │
└──────────────────────────────┬─────────────────────────────┘   └────────────┬───────────┘
                               └──────────── 共用 internal/* ─────────────────┘
                                                 │
                    ┌────────────────────────────┴─────────────────────────────┐
                    ▼ direct                                                   ▼ ssh-tunnel
        client-go ──TLS──▶ API server          client-go ──TLS──▶ 本进程的代理 ──▶ ssh -L ──▶ SSH 主机 ──▶ API server
```

- GUI 和 `theseus-mcp` 是两个独立进程，各自起自己的 ssh 进程，不互相通信；共享的只有数据目录。GUI 是唯一写方。
- 图中两种模式用的都是完整的 client-go，TLS 直接建到 API server；SSH 主机只转发加密后的数据。
- `ssh-kubectl`（图中未画）也用 client-go，但它的 HTTP 传输换成在 SSH 主机上执行 `kubectl get`。

---

## 3. 目录结构

以 Wails v3 模板生成的结构为准，业务代码统一放 `internal/`：

```
theseus/
├── main.go 等              # Wails v3 模板入口（M3）
├── frontend/               # React + TS + Vite（M3）
├── cmd/theseus-mcp/        # MCP server（M2）
├── cmd/theseus-tun/        # 集群网络的后台服务：虚拟网卡、路由和 DNS（§10.2）
├── cmd/theseus-relay/      # 集群中继，在集群里代替 Service 的 Pod（§10.3）
├── internal/
│   ├── model/              # Connection 等共享类型
│   ├── secret/             # 主密钥（KeyStore 接口）与 AES-GCM
│   ├── store/              # 配置与密文的读写
│   ├── kubeimport/         # 解析 kubeconfig
│   ├── remote/             # 启动 ssh、端口转发隧道、远端 kubectl
│   ├── conncmd/            # 连接命令和断开命令
│   ├── cluster/            # 连接 → rest.Config → clients
│   ├── podfile/            # 本地文件和 tar 流互转，供 Pod 文件传输用
│   ├── policy/  sanitize/  mcpserver/  service/   # M2 / M3
│   ├── kmcp/               # 内置的 kubernetes-mcp-server 工具及其权限检查（§8.2.2）
│   ├── chat/               # AI 对话：模型服务 API 与本机 AI CLI（M12）
│   ├── devnet/             # 集群网络：解析集群域名、选 Pod、建立连接（§10.2）
│   ├── access/             # 集群网络的中继 Pod：UDP 和端口转发到不了的地址（§10.2）
│   ├── packets/            # 在流里传 UDP 数据包
│   ├── tunctl/             # Theseus 与 theseus-tun 之间的协议
│   ├── intercept/          # 转到本机：接管 Service、还原和查找残留（§10.3）
│   ├── relay/              # 中继的转发规则、还原，以及它和 Theseus 之间的隧道（§10.3）
├── test/integration/       # build tag: integration
└── docs/design.md
```

---

## 4. 数据模型

### 4.1 存储布局

```
$THESEUS_DATA_DIR/
├── config.json    # 连接、MCP 策略；不含任何明文密钥
└── secrets.json   # { secret_id: base64(nonce|ciphertext) }，AES-256-GCM
```

- 写入：先写临时文件再 `rename`，保证 `theseus-mcp` 读到的总是完整文件（Windows 见 §5.1）。
- 配置带 `schema_version`，升级时迁移。
- SSH 主机密钥、SSH 凭据都交给系统 ssh 管，Theseus 不存。

### 4.2 结构草图

```go
type Connection struct {
    ID, Name, Note string
    Env            string // 所在环境（侧栏分组），如 dev / test / staging / prod
    Production     bool   // 生产标记：每条路径都只读
    Mode           string // direct | ssh-tunnel | ssh-kubectl
    DefaultNamespace string

    Cluster *ClusterAccess // 集群地址和凭据
    SSH     *SSHTarget     // Mode=ssh-tunnel 或 ssh-kubectl
    Kubectl *KubectlTarget // Mode=ssh-kubectl 且没有 Cluster 时：用主机上的 kubeconfig

    ConnectCommand, DisconnectCommand string // 在本机执行的 shell 命令，§7.1
}

// 环境的设置，存在 config.json 顶层的 environment_settings（按名称）；
// 顺序在 environments（名称列表，旧版本也读得懂）
type EnvironmentSettings struct {
    Color      string
    Production bool // 其中的连接全部是生产连接
}

// SSH 主机上的 kubectl 访问哪个集群
type KubectlTarget struct {
    Context    string
    Kubeconfig string // 主机上的路径，可以用 ~/ 开头；空表示 kubectl 的默认位置
}

// Theseus 保管的集群访问信息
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
    Exec     *ExecConfig // command/args/env/apiVersion/interactiveMode
}

type SSHTarget struct {
    Host        string   // ~/.ssh/config 里的别名，或 user@host
    Port        int      // 0 表示由 ssh 配置决定
    ProxyCommand string  // 空表示由 ssh 配置决定；单独成字段，因为 ExtraArgs 在界面上按空格切分
    ExtraArgs   []string // 例如 -J jump；GUI 里高级选项
}

// 常用端口转发，存在 config.json 顶层的 port_forwards，不放进 Connection：
// 连接的内容一变，cluster.Factory 会重建客户端
type SavedForward struct {
    ID, ConnID, Namespace string
    Kind      string // Service | Deployment | StatefulSet | DaemonSet | Pod
    Name      string
    Port      int    // Service 的端口，或容器端口
    LocalPort int    // 固定，地址不变
    AutoStart bool   // 连接第一次使用时自动启动
}
```

每个连接有自己的隧道，同一台主机上的多个连接也不共用 ssh 进程（要只登录一次，用 ssh 自己的 ControlMaster）。

---

## 5. 凭据与加密

- 主密钥：首次启动生成 32 字节随机数，base64 后存入系统密钥库（服务名 `theseus.secret-store.v1`，账号 `master-key`）。`theseus-mcp` 只读取，不创建。
- 每个密文独立 nonce，AES-256-GCM，附加数据（AAD）绑定 `secret_id`，防止密文互换。
- 读不到密钥库时报 `THESEUS_KEYRING_ACCESS_FAILED`，不降级为明文。
- 导入 kubeconfig：
  - 用 `clientcmd` 解析，每个 context 生成一个候选连接，用户挑选。
  - 一个文件里用 `---` 拼接的多份 kubeconfig 逐份解析，各用各的 clusters / users；后面的 context 重名时按出现顺序加编号，如 `name (2)`。kubeconfig 同步时重名的 context 按 server 地址对应已有连接，文件里增删或调换顺序不会让生产标记和权限转到别的集群。
  - `certificate-authority`、`client-key` 等文件引用读入后内联；token、私钥进加密存储。
  - 原 kubeconfig 只读，不修改。
  - `exec` 插件原样保存；`auth-provider`、用户名密码认证提示不支持。
  - kubeconfig 里有 `proxy-url` 时照搬到 `ClusterAccess.ProxyURL`。
- 日志、错误、MCP 输出中一律不出现密钥；类型提供 `Redacted()` 用于调试输出。

### 5.1 跨平台

目标：macOS、Windows、Linux，各 arm64 / amd64。

| 项 | macOS | Windows | Linux |
|---|---|---|---|
| 数据目录（`os.UserConfigDir()/theseus`） | `~/Library/Application Support/theseus` | `%AppData%\theseus` | `$XDG_CONFIG_HOME/theseus`，默认 `~/.config/theseus` |
| `theseus-mcp` 安装位置 | `~/.theseus/bin/theseus-mcp` | `%USERPROFILE%\.theseus\bin\theseus-mcp.exe` | `~/.theseus/bin/theseus-mcp` |
| 主密钥（go-keyring） | 钥匙串，经 `/usr/bin/security` 读写 | 凭据管理器（wincred） | Secret Service（D-Bus） |
| 文件权限 | 0600 / 0700 | 继承用户目录 ACL | 0600 / 0700 |
| 原子替换配置 | `rename` | `rename`（MoveFileEx 替换）；目标被读方短暂占用时重试 | `rename` |
| ssh | 系统 OpenSSH | 系统自带 OpenSSH（`ssh.exe`） | 系统 OpenSSH |

其他约定：
- 路径一律用 `filepath`、`os.UserHomeDir()`、`os.UserConfigDir()`，不手拼 `/`。
- 启动 ssh 直接 `exec`，参数逐个传，不经过 `sh -c` / `cmd /c`。例外：macOS / Linux 上的端口转发隧道由一段固定的 `sh` 脚本看管（§6.2），ssh 的参数仍作为位置参数逐个传。
- 🔍 go-keyring 在 macOS 上通过 `/usr/bin/security` 子进程读写（`keyring_darwin.go`），条目的访问控制挂在 `security` 工具上：不会弹授权框，但同一用户下的其他进程也能用 `security find-generic-password` 读到主密钥，隔离性弱于原生 API。主密钥读写封装在 `secret.KeyStore` 接口后，见 D13。
- Linux 无桌面环境（服务器、WSL、容器）时通常没有 Secret Service，见 D11。
- Windows 凭据管理器单条上限 2560 字节（go-keyring 源码注释），主密钥 base64 后 44 字节，不受影响。
- 📝 未核实：Windows 自带 OpenSSH 的版本是否支持 `SSH_ASKPASS_REQUIRE`（OpenSSH 8.4 引入），M3 做 GUI 认证弹框时验证。

---

## 6. 经 SSH 主机访问（ssh-tunnel、ssh-kubectl）

§6.1、§6.2 讲 `ssh-tunnel`，§6.3 讲 `ssh-kubectl`。`ssh-tunnel` 的远端主机只当跳板机：不装、不运行任何东西，凭据（包括 exec 插件）都在本机，其余与 direct 相同。实现在 `internal/remote`。

### 6.1 启动 ssh

| 项 | 做法 |
|---|---|
| 参数 | `-o RequestTTY=no -o RemoteCommand=none -o ServerAliveInterval=15 -o ServerAliveCountMax=3`，再加连接里的端口、ProxyCommand 和额外参数 |
| 非交互（theseus-mcp） | 加 `-o BatchMode=yes`：要输密码 / OTP / 确认主机密钥时直接失败 |
| 交互（GUI） | `SSH_ASKPASS=<theseus> askpass`、`SSH_ASKPASS_REQUIRE=force`，密码、OTP、主机密钥确认都弹到 GUI |
| 复用已有配置 | `~/.ssh/config` 的 ProxyJump、ProxyCommand（含 `autoflow proxy`）、ControlMaster、ssh-agent、known_hosts |
| 失败错误码 | `THESEUS_SSH_FAILED`（附 ssh 的 stderr 末尾几行） |

### 6.2 隧道

- 命令：`ssh -N -T -o ControlMaster=no -o ExitOnForwardFailure=no … -L <本地>:<API server 主机>:<端口> <host>`。API server 的名字由 SSH 主机解析。本地端是 0700 临时目录里的 unix socket；Windows 的 OpenSSH 没有这个功能，用 127.0.0.1 的空闲端口。
- 客户端怎么进隧道：本进程在 127.0.0.1 上起一个 HTTP CONNECT 代理，带随机密码，写进 `rest.Config.Proxy`。不用 `rest.Config.Dial`，因为 client-go 的 WebSocket 传输不支持它（`transport/websocket/roundtripper.go`），而 HTTP、WebSocket、SPDY 三种传输都支持带密码的代理；地址、TLS 名和 Host 头也都不变。只承载 TLS，所以 API server 必须是 `https://`。
- ControlMaster：已有主连接时直接用它，不再登录；这时 ssh 把转发交给主连接后以 0 退出，所以关闭时用 `ssh -O cancel` 收回。`ControlMaster=no` 保证隧道自己不会变成主连接而留在后台。
- 生命周期：第一个请求时启动，ssh 断开后下一个请求重新启动；关闭连接、退出时结束。连接被编辑后旧隧道保留到没有连接且空闲 2 分钟，已打开的终端不中断。
- 随 Theseus 退出：`ssh -N` 不读 stdin，Theseus 被强杀时它会留下。macOS / Linux 上由一段 `sh` 脚本看着与 Theseus 相连的管道，管道关闭就结束 ssh；Windows 上没有这层保护。
- 生产只读和 direct 一样，靠 Theseus 自己的检查和 RBAC。

### 6.3 远端 kubectl（ssh-kubectl）

用于不支持端口转发、但能在上面执行命令的堡垒机（如 JumpServer）。主机上只需要 `kubectl`：不装 agent，不写文件，没有常驻进程。实现是一个 `http.RoundTripper`（`internal/remote/kubectl.go`），上层代码不变。

| 项 | 做法 |
|---|---|
| 普通 GET | `kubectl --context <ctx> get --raw <路径>`；日志、指标、OpenAPI、Prometheus 的 service proxy 都走这条路 |
| 表格 | `--raw` 不能带 `Accept: …as=Table`，所以执行普通的 `kubectl get`，按表头位置切列，再拼回 `Table`。行里的元数据只有名字、namespace 和 owner 的 UID（同一会话里再执行一次 `kubectl get -o custom-columns` 取得，「相关对象」靠它过滤）。没有 NAME 列的（events）退回普通列表。要宽列时加 `-o wide`，它的输出不标明哪些是宽列，所以同一会话里再执行一次默认的 `kubectl get`，多出来的就是；要 label 列时加 `--label-columns`，值放进行的元数据。请求用 context（`remote.WithTableColumns`）告诉 transport 要哪些，HTTP 请求本身不变 |
| 条数上限 | `kubectl get` 没有上限：表格先取全量，再在本机截断 |
| watch、跟随日志 | 输出边来边转发。kubectl 在有数据前没有输出，所以 3 秒内没报错就当作已开始。watch 加 `timeoutSeconds=300`，ssh 断开后远端进程最多再留 5 分钟 |
| API 发现 | 打开 ssh 会话比执行 kubectl 慢几倍，而发现文档有几十份：收到 `/apis` 的结果后，分 6 个会话批量取回各组的文档，每份只用一次，再次查询仍是最新的 |
| 错误 | `Error from server (<reason>)` 还原成带状态码的 `Status`；退出码 255 是 ssh 自己的错误 |
| 并发 | 最多 6 个请求同时执行（sshd 默认 `MaxSessions 10`），watch 和跟随日志不计入 |
| ssh | 每个请求一个会话，会话里只有 `kubectl get` 和输出分隔符；能用已有的 ControlMaster，但自己不变成主连接（否则后台进程会占住输出管道） |

- **只读**：请求只会生成 `kubectl get`（另有编辑面板用的 `kubectl config view`，不访问集群）。其他方法和协议升级（exec、port-forward）在传输层直接拒绝，GUI、本地代理、插件和 MCP 也都按只读连接处理（`Connection.ReadOnly()`），MCP 设成可写也一样。
- **注入**：命令行经过远端 shell，每个词都用单引号转义；资源名和对象名放在 `--` 之后，不会被当成参数。
- **kubeconfig 两种来源**：
  - 连接里没有集群信息时用主机上的，凭据不离开主机。编辑这种连接时，面板用 `kubectl config view --minify` 读出来显示（kubectl 会隐去凭据）；文本没改就仍用主机上的。
  - 填了 kubeconfig 就用它：Theseus 加密保存，每次经 ssh 的标准输入交给 `kubectl --kubeconfig=/dev/stdin`，中间由 `sh` 内置的 `printf` 转交，所以不落盘，也不出现在任何进程的命令行里；但它会经过主机的内存，主机的管理员能拿到。
  - 带 exec 插件的 kubeconfig 会被拒绝：插件会在主机上执行，破坏「只执行 `kubectl get`」。

---

## 7. 集群访问（cluster 包）

- `cluster.Factory` 按连接 ID 缓存 `rest.Config`、`kubernetes.Interface`、`dynamic.Interface`、缓存型 discovery client；连接配置变更（按内容哈希）时重建。
- direct 模式：
  - `Proxy` **必须显式设置**：有 `ProxyURL` 时用它，`UseEnvProxy` 为 true 时用 `http.ProxyFromEnvironment`，否则返回 `nil`。client-go 注释写明 Proxy 为 nil 时会用 `http.ProxyFromEnvironment`（依据：`client-go/rest/config.go:165-170`），不显式设置的话继承的 `HTTPS_PROXY` 会让请求悄悄绕到别处。
  - SOCKS5 代理（`ProxyURL` 为 `socks5://`）下 exec、attach、port-forward 也可用：client-go v0.38 的 WebSocket 和 SPDY 传输都支持它（kubeconfig 注释里「不支持」的说法已过时），集成测试覆盖。集群域名由代理解析。代理地址里的密码和 kubeconfig 的 `proxy-url` 一样明文存在 `config.json`（0600），界面上打码。
- 资源列表用服务端 Table（`Accept: application/json;as=Table;v=v1;g=meta.k8s.io`），列与 `kubectl get` 一致。
- GUI 列表刷新用 list + watch（每个视图一个 watch，离开即停），不用 informer。
- 「测试连接」：请求 `/version`；ssh-tunnel 先显示隧道的建立进度。

### 7.1 连接命令和断开命令

每个连接可以设置两条 shell 命令，在本机执行（`internal/conncmd`）。

- **连接命令**：首次使用连接前执行，典型用途是登录。请求因登录失效而失败时（401、exec 插件失败、ssh 会话失败）再执行一次，成功后只重试读请求，且只重试一次。刚成功执行过 1 分钟内不再执行：这时的失败另有原因。
- **不锁账号**：失败后 1 分钟内不再执行，失败时间记在锁文件里，所以对其他 Theseus 进程也有效。
- **跨进程互斥**：GUI 和多个 `theseus-mcp` 会同时用同一个登录，所以按命令内容在用户缓存目录的 `theseus/` 下加文件锁。命令应当可以重复执行，例如 `tsh status || tsh login`。
- **断开命令**：只在 GUI 里断开连接时执行；退出 Theseus、`theseus-mcp` 退出时都不执行。
- 用 `/bin/sh -c`（Windows 是 `cmd /C`）执行，没有终端，不能等待输入；`PATH` 后面补上常见的安装目录。输出写到临时文件而不是管道，这样命令留在后台的进程（如 ssh 主连接）不会让 Theseus 一直等待。
- **安全**：命令以用户身份执行，等同于 exec 插件，只能在 GUI 里设置；报错附带输出末尾，但不含命令本身。粘贴的 kubeconfig 带不进这两条命令。

---

## 8. MCP server（theseus-mcp）

### 8.1 运行方式

- stdio 传输，`github.com/modelcontextprotocol/go-sdk`。
- 每次工具调用都重新读取 `config.json` 中的策略。
- 工具列表按策略过滤，没有启用的工具不注册；变更后自动更新并通知客户端，不跟踪工具列表的客户端要重连。
- 每次调用默认超时 15s，可通过参数调大，上限 60s。
- ssh 用 `BatchMode=yes`，不会卡在交互提示上。
- 实现要点（M2）：
  - 命令行：Cobra + Viper。MCP 客户端不带参数启动它，这时标准输出只有协议内容，报错都写到标准错误。`--data-dir`（或环境变量 `THESEUS_DATA_DIR`）是数据目录；`version` 只输出版本号，Theseus 靠它判断已安装的版本。
  - 主密钥按需读取：只有用到 Theseus 保管的凭据时才访问系统密钥库；还没有主密钥时报 `THESEUS_KEYRING_ACCESS_FAILED` 并提示先打开一次 Theseus。
  - namespace 参数为空时用连接的默认 namespace，再没有就用 `default`；`all_namespaces=true` 才跨全部 namespace。
  - 只读靠不注册写工具和写工具自己的检查，以及 RBAC。
  - 代码中的注释和字符串（报错、工具描述、进度提示）一律英文。

### 8.2 只读工具

| 工具 | 说明 | 关键参数 / 限制 |
|---|---|---|
| `theseus_list_connections` | 列出允许的连接：名字、备注、环境、是否生产、模式（经 SSH 主机的给出主机别名） | — |
| `theseus_api_resources` | 按关键字搜资源类型（含 CRD） | `keyword` |
| `theseus_get` | 列表或单个对象 | `resource` `namespace` `name` `label_selector` `field_selector` `output=table\|yaml`；默认 100 条，上限 1000 |
| `theseus_describe` | 对象（净化后 YAML）+ 相关事件 | — |
| `theseus_events` | 事件 | `namespace` `involved_object` `type` `since`；默认 100 条 |
| `theseus_logs` | 容器日志；给 `grep` 时搜索整个日志（或 `since` 以来的部分），返回最后匹配的行，并写明读了多少行、匹配多少行 | `pod` `container` `previous` `since` `grep`（RE2 正则，边读边过滤）；`tail` 默认 200，上限 2000，有 `grep` 时只数匹配的行；前面还有日志、放不下 64 KiB 或搜索超时都会注明；kubelet 只给当前的日志文件，轮转出去的搜不到；不支持 follow |
| `theseus_top` | 节点 / Pod 资源用量 | 需要 metrics-server，没有时明确报错 |
| `theseus_explain` | 字段说明（OpenAPI v3） | `resource` `field_path` |
| `theseus_helm_releases`（M10） | Helm release 列表；指定 `name` 时给历史版本和安装的对象 | 读的是 Helm 存在 Secret 里的记录，所以连接必须允许读 secrets（含 namespace 限制）；values 和 notes 可能含机密，只在连接开了「显示 Secret 值」时给出 |
| `theseus_rollout_history` | Deployment / StatefulSet / DaemonSet 的历史版本，同 `kubectl rollout history`：版本号、时间、镜像、变更原因，标出当前版本；给 `revision` 时返回该版本的 Pod 模板，再给 `compare_to` 时返回两个版本之间的 diff | `resource`（默认 deployments） `name` `revision` `compare_to`；同时按工作负载和存历史的资源（replicasets 或 controllerrevisions）校验权限 |
| `theseus_gpus` | GPU 页的内容：按资源和节点的申请量 / 可分配量（含 DRA 驱动发布、ResourceClaim 分到的 GPU）、带污点的 DRA GPU、占用 GPU 的 Pod、等待 GPU 的 Pod 及调度器原因；Prometheus 里有 DCGM exporter 指标时附上每张卡的利用率、显存、温度、功耗和每个 Pod 的用量 | 无参数；要列所有 namespace 的 Pod，所以按 nodes 和全部 namespace 的 pods 校验权限，限定了 namespace 的连接会被拒绝 |
| `theseus_diagnose` | Pod 或工作负载为什么不健康、Service 和 Ingress 为什么通不到 Pod、PVC 为什么不绑定、CronJob 为什么没跑：读状态、事件、上次运行的日志、PVC 和节点，给出可能原因、依据和下一步（见 §10 一键诊断） | `resource`（默认 pods，也可以是 deployments、statefulsets、daemonsets、replicasets、jobs、cronjobs、services、ingresses、persistentvolumeclaims） `name`；按对象本身、events、pods、pods/log（PVC 不需要后两项）以及 services（Ingress）、jobs（CronJob）校验权限，其余用到的类型（endpointslices、storageclasses、persistentvolumes、ingressclasses、secrets 等）不允许读时跳过并注明；只读 |
| `theseus_metrics`（M10） | Prometheus 里 Pod、namespace、节点或整个集群的 CPU、内存、网络历史，有 DCGM exporter 指标时还有 GPU 利用率和显存（namespace 没有，见 §10 GPU），每项给最新值和区间内最小、平均、最大；已经停止上报的，最新值后面注明是多久以前的（`internal/prom` 判断，GUI 的用量图表也这样显示） | `kind` `namespace` `name` `minutes`（默认 60，上限 7 天）；Prometheus 按连接设置或自动查找；Pod / namespace 按 pods 资源、节点 / 集群按 nodes 资源校验权限 |
| `theseus_health` | 不知道该看哪里时先用它：节点、Pod（含 24 小时内还在反复重启的）、Deployment、StatefulSet、DaemonSet、Job、PVC（只是在等第一个 Pod 使用的不算）、TLS Secret 里已过期或快到期的证书、最近一小时的 Warning 事件（同一对象同一原因合并），查整个集群时还有正在触发的告警；只列出不健康的对象，原因用 `theseus_diagnose` 查（`internal/kube/health.go`） | `namespace`（空为整个集群） `limit`；至少要能读 pods，其余不允许读的类型跳过并注明；刚创建或刚删除不到一分钟的 Pod 不算 |
| `theseus_query` | 任意 PromQL：当前值，或给 `minutes` 时每个序列的最新、最小、平均、最大（`points` 给逐点的值）；所有序列都相同的标签只写一次 | `query` `minutes`（上限 30 天） `step_secs` `points` `limit`（默认 50 个序列，上限 500）；指标涉及所有 namespace，所以按 nodes 和全部 namespace 的 pods 校验权限，限定了 namespace 的连接会被拒绝 |
| `theseus_metric_names` | 按关键字找指标名（带类型和说明）；给 `metric` 时列出它的标签、取值和序列数 | `keyword` `metric` `label`；权限同 `theseus_query` |
| `theseus_alerts` | Prometheus 的告警，按严重程度排序；没有任何告警规则时明确说明，不让人误以为一切正常 | `state`（默认 firing） `severity` `namespace`；权限同 `theseus_query`；不读 Alertmanager，所以看不到静默 |
| `theseus_node_stats` | kubelet 的 stats/summary：CPU、内存、磁盘、inode、进程数、网络错误、PSI 压力，用得最多的 Pod，快满的 PVC | `node` `top`；权限同 `theseus_query`，另加 `nodes/proxy` |
| `theseus_node_logs` | 节点上系统服务的日志（如 kubelet），或 `/var/log` 下的文件和目录 | `node` `query` `tail` `since`；**默认不启用**，要在设置里勾选；权限同 `theseus_node_stats`，另加 `pods/log`。查服务日志要 kubelet 打开 `enableSystemLogHandler` 和 `enableSystemLogQuery`（1.36 之前还要 `NodeLogQuery` 特性开关），没打开时 kubelet 会忽略参数返回目录页，这里识别出来并报错 |

- `theseus_get` 的结果不完整时给出续页标记，用 `continue` 参数取下一页。
- 提示词 `cluster-health-check`（参数 `connection`、`namespace`）：让 AI 依次用 `theseus_health` 和 `theseus_diagnose` 检查并汇报；在 Claude Code 里可以当命令用。随 `theseus_health` 一起启用。
- `nodes/proxy` 的 get 权限很大（kubelet 也能用它在容器里执行命令），所以只访问固定的路径，节点名和日志路径都检查过；日志路径不能跳出 `/var/log`。
- 上面 `theseus_health` 起的工具和分页参考了 [kubernetes-mcp-server](https://github.com/containers/kubernetes-mcp-server)（Apache-2.0）的功能，代码是自己写的。

### 8.2.1 写工具（M6）

默认不开放；在「Settings → Tools」里勾选，并把全局模式改为 read_write 后才生效。只对非生产、未设只读的连接执行；都支持 `dry_run`（服务端 dry-run，不落库）。

每次修改默认都要用户确认（`internal/mcpserver/confirm.go`）：先自动 dry-run，把结果通过 MCP 的 elicitation 弹给用户，同意后才执行；新旧两种协议（2026-07-28 起改为多轮请求）都支持。

- 客户端不能弹窗时拒绝执行（`THESEUS_NOT_CONFIRMED`），并把预览内容带给 AI 转述；不像 kubernetes-mcp-server 那样默认放行。
- 一次确认只对这一次调用、这一组参数有效，30 分钟过期。弹窗里的控制字符和零宽字符会替换掉。
- Claude Code（2.1.355 实测）只显示弹窗消息的前三行，每行超出终端宽度就截断，也不能展开。所以第一行写连接和操作，第二、三行（各 100 列，自己折行）写具体改动；放不下时第一行直接注明 `NOT ALL SHOWN`，长命令藏不住结尾。
- 可以在「Settings → MCP access」关掉（`mcp.skip_confirm`）。AI 对话有自己的确认（`chatTools.write`），不重复问。

| 工具 | 说明 | 关键参数 / 限制 |
|---|---|---|
| `theseus_apply` | server-side apply（field manager `theseus-mcp`），多文档；逐个对象检查策略，返回每个对象的 created / configured / unchanged 和 diff（Secret 打码） | `manifest` `namespace` `dry_run` `force_conflicts` |
| `theseus_scale` | 经 scale 子资源设置副本数 | `resource`（默认 deployments） `name` `replicas` |
| `theseus_rollout_restart` | 改 pod 模板注解 `kubectl.kubernetes.io/restartedAt`，仅 Deployment / StatefulSet / DaemonSet | `resource` `name` |
| `theseus_rollout_undo` | 恢复某个历史版本的 Pod 模板，同 `kubectl rollout undo`，副本数不变；返回 Pod 模板的 diff。暂停的 Deployment 拒绝 | `resource`（默认 deployments） `name` `to_revision`（默认上一个版本） |
| `theseus_delete` | 按名字删除一个对象，后台级联 | `resource` `name`；不支持选择器批量删除 |
| `theseus_exec` | 在容器里执行命令，同 `kubectl exec`，返回输出和退出码；没有标准输入和终端 | `pod` `container` `command`（数组，不经过 shell）；另按 `pods/exec` 校验权限。命令能读到容器里的一切，包括挂载的 Secret，不受 Secret 打码限制 |
| `theseus_run` | 用镜像创建一个 Pod，同 `kubectl run`；给 `port` 时常驻并建同名 Service，否则只运行一次 | `image` `name` `command` `env` `port`；同名对象已存在时拒绝，不会改动它 |
| `theseus_helm_install` | 安装 Helm chart；dry-run 返回渲染出的清单，包括钩子会运行的内容（Secret 打码），第一行写明 chart 来自哪里；安装后不显示 notes（可能含机密） | `name` `chart` `repo` `version` `values` `create_namespace`；chart 只能来自仓库、`oci://` 或 `https://`，不读本机磁盘 |
| `theseus_helm_uninstall` | 卸载 release；dry-run 列出会删除的对象 | `name` `keep_history` |

- 只读判断在连接集群之前做：生产 / 只读连接直接返回 `THESEUS_READ_ONLY`，不会为了拒绝而建立隧道。
- 连接限定了 namespace 时，不能写集群级资源（读时默认放行的 namespaces、nodes 等也不能写）。
- 多文档 apply 中途被拒或失败时，已写入的对象会在错误里列出。
- Helm 的两个工具调用本机的 `helm`，经本地代理（`internal/localproxy`，和界面共用）访问集群，helm 拿不到真实凭据。chart 里可以有任意资源，所以限定了 namespace 或禁止了某些资源的连接一律拒绝。
- 设置里增减工具后，`theseus-mcp` 几秒内更新工具列表并通知客户端（`Server.FollowTools`），支持 `list_changed` 的客户端不用重连。

GUI 写操作（M6）：对象页的 Edit（只把与打开时 YAML 的差异作为 JSON merge patch 发出，类似 `kubectl edit`，不会因 status 更新冲突，也保留隐藏的 managedFields / last-applied 注解；先 Preview 看 diff 再 Apply）、Scale、Restart、Delete，资源列表页的 Apply YAML。生产连接在 GUI 里同样只读。Secret 必须先显示值才能编辑，带打码值的 YAML 会被拒绝写回。

### 8.2.2 平台工具（内置 kubernetes-mcp-server）

Tekton、KubeVirt、Kiali（Istio）、Loki、Tempo 五组共 34 个工具，直接用 [kubernetes-mcp-server](https://github.com/containers/kubernetes-mcp-server)（Apache-2.0）的 Go 包，名字前加 `theseus_`。**默认全部关闭**，在「Settings → Tools」按组打开；AI 对话不提供。它的其余工具不用：核心资源、Prometheus 和我们自己的重复，Helm 工具集和 client-go 0.38 编译不过。

只用工具本身，不用它的 server、登录和 kubeconfig 处理。适配层在 `internal/kmcp`：

- **集群请求**：上游的处理函数用调用方给的客户端，我们给的客户端每个请求都先过 `guard.go`，再经本地代理（§8.2.1 Helm 同款）到集群。`guard` 按连接的策略检查资源、子资源和 namespace，给 Secret 打码（只认 JSON，认不出的格式直接报错），拒绝 exec、attach、portforward、proxy、console 和协议升级；标为只读的工具发出任何修改请求都会被拒绝。
- **预演**：上游的写工具没有 dry-run。预演时 `guard` 给修改请求加 `dryRun=All`，和修改前的对象比较得出 diff；同一次调用里先后改同一个对象时，后一次和前一次预演的结果比较。只对已知会遵守 dryRun 的组（`tekton.dev`、`kubevirt.io`、`clone.kubevirt.io` 和核心组）的完整对象这样做。其他请求**不发出**，例如 `subresources.kubevirt.io`（暂停虚拟机）由聚合 API server 处理，会忽略 dryRun 而真的执行（KubeVirt 1.10 实测，带 `dryRun=All` 请求暂停，虚拟机真的暂停了）；预演停在这里，确认框写明请求内容和「no dry run」。
- **确认**：和其他写工具走同一套（`addWriteTool`）。确认框写改了什么，加上完整参数。Kiali 改配置时自己还有一道确认：没有 `confirmed` 参数，删除只返回预览；用户在 Theseus 里同意后由适配层加上。
- **Loki、Tempo、Kiali** 有自己的 HTTP API，经 API server 的 service proxy 访问，不经过 `guard`。返回什么由后端决定，所以限定了 namespace 或禁止了某些资源的连接一律拒绝。按 `app.kubernetes.io/name` 标签找服务，也支持 Loki、Tempo operator 管理的实例；有多个时要指明（Kiali 用我们加的 `kialiNamespace` 参数）。
- 这三组用本地代理的另一个 token（`ServiceToken`），只能访问 service proxy 路径，响应里的 `Location` 会去掉。上游的客户端会跟随重定向并重新带上 token，而 API server 不改写相对地址，否则集群里一个恶意服务可以把请求引到 Secret，绕过打码。
- 本地代理在只读连接上额外放行 Loki 和 Tempo 的查询路径（只有 GET，见 `readonly.go`）。Kiali 的查询用 POST，所以生产连接和 ssh-kubectl 连接不能用。
- API server 会去掉凭据，所以要求登录的后端用不了：OpenShift 上 LokiStack / TempoStack 的多租户网关、认证方式不是 `anonymous` 的 Kiali。
- 工具名单在 `internal/policy` 里手写（GUI 和策略不依赖上游的包），`TestPlatformToolNames` 保证它和上游一致；升级上游版本时这个测试会指出增减。

### 8.3 输出净化

- 去掉 `metadata.managedFields` 和 `kubectl.kubernetes.io/last-applied-configuration` 注解。
- Secret：默认只返回名字、类型、key 列表，值替换为 `***(N bytes)`。
- 截断：条数、日志行数达到上限或单次响应超过 64 KiB 时，末尾附一行明确的截断说明。

### 8.4 错误码

| 错误码 | 含义 |
|---|---|
| `THESEUS_POLICY_DENIED` | 连接 / namespace / 资源类型不在允许范围 |
| `THESEUS_READ_ONLY` | 只读模式下请求写操作 |
| `THESEUS_NOT_CONFIRMED` | 用户没有同意这次修改，或客户端不能询问用户 |
| `THESEUS_SSH_FAILED` | ssh 会话失败（认证、主机密钥、网络），附 stderr 末尾 |
| `THESEUS_CONNECT_COMMAND_FAILED` | 连接命令失败（§7.1），附输出末尾；提示 AI 不要重试 |
| `THESEUS_KEYRING_ACCESS_FAILED` | 读不到系统密钥库 |
| `THESEUS_CLUSTER_ERROR` | API server 返回的错误（附 status reason） |

---

## 9. 权限模型

### 9.1 默认值（与 dbx 相反，默认最严）

dbx 从未配置过 MCP 权限时默认可写、所有连接与工具开放（dbx-core `persistence/storage.rs`）。Theseus 的默认值：

| 项 | 默认 |
|---|---|
| 模式 | `read_only` |
| 允许的连接 | 空 = **一个都不允许**；新建连接不会自动开放 |
| 工具白名单 | §8.2 的只读工具 |
| namespace | 全部。策略支持每连接白名单，界面暂不提供，只能写在 `config.json` 里 |
| 资源类型 | 全部，Secret 默认「仅名字」。策略支持每连接拒绝列表，界面同样暂不提供 |
| 集群级资源 | namespace 受限时只允许读 `namespaces` `nodes` `storageclasses` `ingressclasses` `customresourcedefinitions`，可配置 |

### 9.2 判定顺序

```
连接在允许列表? ──否──▶ DENIED
工具在白名单?   ──否──▶ DENIED
写工具 且 (全局只读 或 连接只读 或 Production 或 ssh-kubectl) ──▶ READ_ONLY
namespace / 资源类型命中限制 ──▶ DENIED
其余放行
```

生产标记、`ssh-kubectl` 模式与连接级只读是上限，任何全局设置都不能放宽。

### 9.3 RBAC 才是硬防线

工具层的限制只能约束经过 Theseus 的请求。对开放给 MCP 的连接，推荐使用只读 ServiceAccount 的 kubeconfig。

---

## 10. GUI

技术：Wails v3（2026-10-26 发布 v3.0.0，当前 Latest 为 v3.1.0）+ React + TS + Vite；最初的布局与风格借鉴 DBX（Apache-2.0，不拷贝其代码与品牌元素），现在改为 Linear / Raycast 式的工作区布局；技术栈同 shadcn/ui（Tailwind v4、Radix、lucide-react、Geist 字体），默认配色为偏靛蓝的灰阶。

布局（2026-12-21 起向 Claude Code 桌面版靠拢）：左侧是通高的侧栏，宽度可拖动，也可收起（连接树的展开状态保留）：顶部为收起按钮（macOS 上留出红绿灯按钮的位置）和通栏的「新建连接」入口（菜单里还有导入 kubeconfig、新建环境），中间是搜索和按环境分组的连接树（双击集群后换成这个集群的菜单，见「进入集群」），底部为 MCP 状态、刷新、亮 / 暗切换和设置。右侧是圆角的工作区卡片：顶栏放标签页（放不下时先缩窄再横向滚动，当前标签始终可见）、命令面板入口、更新中心，以及终端面板和右侧面板的开关（终端、AI 对话、本地联调、端口转发）；下面是主区（没有标签页时为欢迎页：统计、Quick Start、Shortcuts、MCP 注册命令），主区底部停靠终端面板（可拖高、收起时只留标签栏、可最大化占满主区），右边是右侧面板，两者可以同时打开。不再有状态栏。侧栏收起时，展开、新建、亮 / 暗切换和设置按钮移到顶栏。
- 右侧面板（`components/layout/SidePanel.tsx`）：一个面板放 AI 对话、本地联调（§10.2、§10.3）、端口转发、文件传输四个页签，顶栏上 AI 和本地联调各有一个按钮，一次显示一个；可拖宽（宽度记在 localStorage）、最大化（代替主区）、关闭，打开状态、当前页签和最大化也记住。对话在隐藏时保持挂载，回答不中断；`⇧⌘L` 切到对话页签，已经显示时再按则关闭面板。页签上显示正在运行的转发数和传输数。终端（2026-12-21 一度并进右侧面板，后又移回）停靠在主区底部，``Ctrl+` `` 打开或收起，打开 Shell、调试容器、Create resource 时自动展开；终端会话在收起时也保持挂载。
- 对象详情抽屉和页面内容并排，挤窄内容而不盖住它；页面宽度放不下「详情最小宽度 + 内容 240px」时改为盖在内容上。Helm release 抽屉上再打开的对象抽屉仍叠放在它上面。抽屉归各个标签页自己，切换标签页时各自保留。
- 配色：默认 Clay Light / Clay Dark（暖色纸张底、陶土色强调、大标题用衬线字体，`--display-font`），没选过主题时按系统浅色 / 深色二选一；亮暗切换按钮在一对主题之间切换。共 10 套主题，浅色深色两两成对（`themes.ts` 的 `pair`）。连接对话框为 Basic / Access / Cluster & TLS / MCP credentials 标签页，底部 Test Connection 可测试未保存的草稿；MCP 权限在设置对话框里。

资源浏览（M4 实现）：侧栏展开连接后按 Workloads / Network / Config / Storage / Access / Cluster / Other / Custom Resources 分类列出可 list 的资源类型；点类型在主区以标签页打开服务端 Table（namespace 选择、label selector、按名过滤，watch 实时刷新，单次最多 2000 行）；点行打开对象详情（M7 起改为右侧抽屉，见下）：YAML（隐藏 managedFields，Secret 默认打码、二次确认后显示）、事件、Pod 日志（容器切换、previous、实时跟随，每 100ms 批量推送）。GUI 与 theseus-mcp 共用 `internal/kube` 的资源解析与 Table 请求。

资源详情与概览（M7 实现，交互参考 Lens）：
- 详情抽屉：在列表或概览页上从右侧滑出，可拖动调宽（宽度记在 localStorage），按 Esc 或点击页面、侧栏的其他位置关闭；点击列表里的另一行是切换对象，终端、AI 对话面板里的点击不关闭它，YAML 有未应用的修改时也不自动关闭；标题栏的图钉可以固定抽屉（记在 localStorage，Helm release 的抽屉共用），固定后只能用 Esc 或关闭按钮关；标签为 Overview / YAML / Events / Logs（Pod）和 History（Deployment、StatefulSet、DaemonSet）。抽屉内的链接（所属对象、节点、Service、PVC、ConfigMap、Secret、关联对象等）压栈打开，Back 返回上一个。列表 watch 有变化时抽屉的 Overview 一并刷新。
- Overview 按 kind 展示：通用的 metadata（Namespace、创建时间、Controlled by、labels、annotations、finalizers）+ 专用详情：Pod（状态、节点、IP、QoS、容器的状态 / 镜像 / 端口 / requests / limits / 探针 / 挂载 / 环境变量来源、卷、容忍）、Deployment / StatefulSet / DaemonSet / ReplicaSet / ReplicationController / Job / CronJob（副本或完成情况、策略、selector、conditions、Pod 模板）、Service（类型、IP、端口、selector）、Ingress（规则、TLS）、ConfigMap（键值）、Secret（键与打码长度，可逐个显示和复制）、Node（地址、系统信息、capacity / allocatable、taints、conditions、镜像）、Namespace、PVC、PV；其他 kind 只显示 metadata 与 conditions。数据来自 `BrowseService.Object`（净化后的对象）。
- 关联对象（`BrowseService.Related`，复用服务端 Table）：Deployment → 它拥有的 ReplicaSet + selector 匹配的 Pod；ReplicaSet / StatefulSet / DaemonSet / Job / ReplicationController → selector 匹配且 ownerReference 指向它的 Pod；CronJob → 它拥有的 Job；Service → selector 匹配的 Pod；Node → `spec.nodeName` 为它的 Pod，以及集群有 DRA 时它的 ResourceSlice（字段选择器 `spec.nodeName`；一个也没有时不显示这一组）；PVC → 挂载它的 Pod（含通用临时卷）；Pod → 它用的 ResourceClaim（`spec.resourceClaims` 里点名的和 `status.resourceClaimStatuses` 里按模板生成的）；ResourceClaim → 用它的 Pod；ResourceClaimTemplate → 从它生成 claim 的 Pod。Gateway API（`internal/service/gatewayapi.go`，按 group `gateway.networking.k8s.io` 和 kind 判断，与版本无关）：GatewayClass → `spec.gatewayClassName` 为它的 Gateway；Gateway → 它的 GatewayClass、`parentRef` 指向它的 ListenerSet、`parentRefs` 指向它的各类 Route（HTTP / GRPC / TLS / TCP / UDP）；ListenerSet → 它的 Gateway 和指向它的 Route；Route → `parentRefs` 里的 Gateway、ListenerSet 和各规则 `backendRefs` 里的 Service；BackendTLSPolicy → `targetRefs` 里的 Service。CRD 在服务端只能按名字和 namespace 选，所以先读出完整对象在本地匹配再取 Table；只在 listener 允许的范围里找（`allowedRoutes.namespaces.from` 都是默认的 Same 时只查本 namespace，有 All / Selector 时查全部；ListenerSet 看 `allowedListeners`，默认 None 就不查），减少全集群 list 和权限报错。集群没有的类型、用户没有 list 权限的类型都跳过这一组，不影响其他组（角色可能只放行部分 Route 类型）；子对象（Route、ListenerSet）没有匹配时不显示这一组。没有做：Service → 指向它的 Route、经 ListenerSet 挂到 Gateway 的 Route 不算进 Gateway、ReferenceGrant 的关联、`gateway.networking.x-k8s.io` 的 X* 资源。准入策略（`internal/service/admission.go`，Validating / Mutating 两套相同）：AdmissionPolicy → `spec.policyName` 为它的 Binding（没有也显示空的一组，没有 Binding 的策略不生效）；Binding → 它的 Policy，以及 `paramRef` 选中的参数对象（Params）：类型取 Policy 的 `spec.paramKind`，按 `name`（字段选择器 `metadata.name`）或 `selector` 选；参数类型是 namespaced 而 `paramRef` 没写 namespace 时，参数取自每个请求所在的 namespace，所以查全部 namespace。Policy 已删除、没有 `paramKind`、集群没有这个参数类型时不显示 Params，没有 list 权限的组跳过。没有做：Webhook Configs 的关联（如 webhook 指向的 Service）。
- 概览页（侧栏每个连接下的 Overview，`BrowseService.Overview`）：全集群或单个 namespace；节点 Ready / 总数 / 已 cordon；CPU、内存的 requests、limits 占 allocatable 的比例（按调度器口径计算：app 容器与 sidecar 相加，取与 init 容器的较大值，加 overhead，不计还没调度到节点（没有 `spec.nodeName`）和已结束的 Pod；不是实时用量，实时用量需要 metrics-server，未做）；Pod / Deployment / StatefulSet / DaemonSet / ReplicaSet / Job / CronJob 按状态计数的环形图；最近 50 条 Warning 事件，可点开对象。每类最多统计 20000 个对象，超出时提示；连接无权读取的部分单独报错，其余照常显示；页面每 30 秒刷新一次。图表用 recharts。
- 健康检查（侧栏每个连接下的 Health，`BrowseService.Health`；检查本身在 `internal/kube/health.go`，和 `theseus_health` 共用）：全集群或单个 namespace，列出不健康的节点、Pod、工作负载、Job、PVC、证书，正在触发的告警（只在查整个集群时），以及最近一小时的 Warning 事件；对象可点开，支持的可直接诊断。只读，所以生产连接和 ssh-kubectl 连接也能用；没有读权限的项注明没查；没发现问题但有项目没查全时，不显示「正常」。列不出 namespace 的连接，下拉里只提供它的默认 namespace。要读的列表多，所以打开时和手动点击时才查，不定时刷新。每项最多返回 200 个问题。问题数不含 Warning 事件，也不含 `severity` 为 `none` 的告警（如一直触发的 Watchdog）。
  - 证书（`internal/kube/certificates.go`）：只看 `kubernetes.io/tls` 类型的 Secret，取链里最早到期的一张；剩余不足 30 天且不足有效期的三分之一才列出（短期证书本来就频繁续期，cert-manager 默认在剩三分之一时续），已过期和 `tls.crt` 解析不了的也列出，并注明哪些 Ingress 在用（没有 Ingress 的读权限时省略）。列 Secret 时 API server 会连私钥一起返回，但读到后只留证书的到期时间，私钥不进结果，GUI 和 MCP 都一样。Gateway 引用的证书会查到期，但不注明被谁使用。
  - 设备：DRA 设备（所有驱动，不只 GPU）带有 `NoSchedule` / `NoExecute` 污点时列出，注明节点、污点和使用它的 Pod；AMD 的显存分区冲突（`gpu.amd.com/memory-partition-conflict`）是正常状态，不列。只在查整个集群时有，集群没有 DRA 设备时不显示这一项。Pod 用的设备被报告为不健康时，即使 Pod 就绪也列在 Pod 一项里（`UnhealthyDevice`）。
  - 环境汇总（侧栏环境名旁的按钮或右键菜单，`pages/health/EnvironmentHealthPage.tsx`）：并排列出环境里每个集群的问题数。打开时只查已连接的，其余要点「检查」才连接，因为可能要登录；「全部检查」包括未连接的。
- GPU（`internal/kube/gpu.go`，GUI 和 `theseus_gpus` 共用；用量在 `internal/prom/gpu.go`）：概览页在有 GPU 时多一张卡片，Nodes 列表多一列「已申请 / 可分配」，点卡片标题或从命令面板打开 GPU 页（节点、占用 GPU 的 Pod、等待 GPU 的 Pod 及调度器给出的原因，有 DCGM exporter 时还有实际用量）。只读，每 30 秒刷新。
  - 数据：节点的 allocatable 和 Pod 的申请量，口径同概览页；不是实际用量。不同资源（整卡、各种 MIG 规格）分开列，不相加。空闲只算就绪且没有 cordon 的节点。kubelet 把故障设备只计入 capacity，所以 capacity 减 allocatable 显示为「不健康」，GPU 全坏的节点也会列出。节点列表先查节点，没有 GPU 就不再列 Pod。
  - 资源名：按各插件的默认名字识别（`gpuNames`），包括 NVIDIA（含 MIG、`.shared`）、AMD 的三种命名方式、Intel、昇腾、Volcano vGPU，以及 HAMi `values.yaml` 里的国产卡；改过名字的认不出来。带 `mem`、`core` 的是显存和算力，只在 Pod 的申请量里原样列出，单位由插件决定。
  - 共享：HAMi（默认每张卡报 10 份）、time-slicing 和 MPS 会让节点上报的数量多于物理卡数，所以标为「共享」。依据是资源名、HAMi 的节点注解 `hami.io/node-nvidia-register` / `hami.io/node-register-<型号>`，或 GFD 型号标签的 `-SHARED` 后缀；有 `nvidia.com/gpu.count` 标签时附上物理卡数（MIG single 策略下它是 MIG 设备数，不显示）。
  - DRA（2026-12-21，`internal/kube/dra.go`）：GPU 驱动在 ResourceSlice 里发布的设备和 ResourceClaim 分到的设备也计入，标为 DRA。只读 `resource.k8s.io/v1`（Kubernetes 1.34 起），集群不提供 v1 时（404）当作没有 DRA；1.32 / 1.33 的 beta 版本不读。这一组 API 用 JSON 读（`internal/cluster` 的 `clientset`），其他仍优先用 protobuf：Teleport 按角色过滤 namespace 内对象的列表时，不认识的类型无法用 protobuf 返回，会报 500。
    - 哪些算 GPU：按 driver 名，`gpu.nvidia.com`（NVIDIA k8s-dra-driver-gpu）、`gpu.amd.com`（AMD k8s-gpu-dra-driver）、`gpu.intel.com`（Intel intel-resource-drivers-for-kubernetes），都是各驱动源码里的默认值；改了名字的认不出来。
    - 资源名：整卡（设备属性 `type` 为 `gpu`（NVIDIA、Intel）、`amdgpu`（AMD）或没有这个属性）就是 driver 名，其余带上类型和规格（NVIDIA 的 `profile`、AMD 的 `partitionProfile`），如 `gpu.nvidia.com/mig-1g.5gb`、`gpu.amd.com/amdgpu-partition-cpx_nps1`、`gpu.nvidia.com/vfio`，不同规格的分区不相加，和设备插件的 MIG 资源一样分开列。属性名带不带 driver 域名都认。型号取 `productName`（NVIDIA、AMD）或 `model`（Intel），节点没有 GFD 标签时用它。
    - 可分配：每个 pool 只取 generation 最大的 slice（驱动更新时旧 slice 会短暂残留）。设备或 slice 指定了节点的算到那个节点，`allNodes` / `nodeSelector` 的（网络设备）只计入总数。消耗共享计数器（`consumesCounters`）的设备是同一张卡的分区，整卡和它的 MIG 分区可能同时上报，标为「共享」，数字有重叠。
    - 已分配：遍历所有已分配的 claim，按 (driver, pool, device) 去重，几个 claim 共用同一个设备（`allowMultipleAllocations`、同一个 claim 给几个 Pod 用）只算一次；`adminAccess` 的分配不占设备，不算。没有 slice 可查时（单个 namespace 的概览页）改为把 Pod 分到的数量相加。
    - Pod：按 `spec.resourceClaims` 找 claim（模板生成的名字在 `status.resourceClaimStatuses`）。已分配的列出分到的设备数；还没分配的按 claim（或还没生成时按模板）的请求数列，设备类靠它的 CEL selector 里的 `device.driver == "..."` 对应到 driver，`firstAvailable` 取第一个候选，`allocationMode: All` 显示为「全部」。
    - 权限：GPU 页和 Nodes 列表照常读；概览页没有 DRA 的读权限时静默跳过（设备插件的 GPU 仍然正确），其他错误照常提示。`theseus_gpus` 要求四种 DRA 资源（resourceclaims、resourceclaimtemplates、resourceslices、deviceclasses）都允许读，否则不读 DRA 并在输出里说明。
    - 污点（2026-12-24，`internal/kube/taints.go`）：看驱动写在 ResourceSlice 里的 `devices[].taints` 和管理员建的 DeviceTaintRule（`resource.k8s.io/v1`，Kubernetes 1.37 起，更早的版本没有就跳过）。带 `NoSchedule` / `NoExecute` 又没被分配的设备计为「不可用」：仍在可分配数里，但从空闲里扣掉，和 Kubernetes 的 ResourcePoolStatusRequest 口径一致；已分配的只算已分配。`None` 和不认识的 effect 只作提示。不看 claim 的 toleration，能容忍的 Pod 其实还能用。GPU 页另有一张表列出带污点的设备、污点原文、来自哪条规则和正在使用它的 Pod，最多 200 个。
      - 不写成「不健康」，因为含义由设置污点的一方决定：NVIDIA 驱动对致命 XID 和掉卡用 `NoSchedule`，对应用级 XID 用 `None`，默认不开健康检查（`NVMLDeviceHealthCheck`）；AMD 驱动用 `NoExecute` 标出和当前显存模式冲突的分区，不是故障。
      - 没有 DeviceTaintRule 的读权限时照常显示，并说明可能把不可用的算成空闲（概览页不提示）；`theseus_gpus` 同样处理，不会因此不读 DRA。
    - 没有做：v1beta1 / v1beta2、Intel 驱动在集群不支持污点时只写在 `health` 属性里的故障、KEP-5004 的扩展资源映射（Pod 以 `nvidia.com/gpu` 申请、由 DRA 满足时，设备插件那一行只有申请量没有可分配量）、DRA 设备的 DCGM 用量与 Pod 对应。
  - 实际用量（2026-12-21）：经已有的 Prometheus 通道读 NVIDIA DCGM exporter 的指标。GPU 页多一张按卡列出的「实际用量」表（利用率、显存已用 / 总量、温度、功耗），占用 GPU 的 Pod 多两列（各卡平均利用率、显存合计）；Pod、工作负载、节点详情的 Metrics 曲线在有数据时多 GPU 利用率和 GPU 显存两张图。没有 DCGM 指标时 GPU 页只显示一行说明，曲线不显示。
    - 指标名：DCGM exporter 4.9.0 起改名并换单位（`DCGM_FI_DEV_GPU_UTIL` 百分比 → `DCGM_FI_DEV_GPU_UTIL_RATIO` 比值，`DCGM_FI_DEV_FB_USED` MiB → `DCGM_FI_DEV_FB_USED_BYTES` 字节，温度、功耗同理），每个查询都写成「新名 or 旧名换算」，并且先按卡合并两种名字再求和或平均：各节点的 exporter 版本可能不同，在外层 `or` 会让有新名的结果把旧名的整个丢掉（集成测试发现的）。显存总量是已用、空闲加驱动保留（`DCGM_FI_DEV_FB_RESERVED_BYTES`，4.9.0 起默认导出），和 `nvidia-smi` 的总量一致；旧版默认不导出保留的部分，总量会略小。节点标签新版是 `hostname`，旧版是 `Hostname`，两个都认；用 `-n` 去掉了这个标签的 exporter 按节点查不到。
    - Pod 归属：exporter 给被占用的卡加 `namespace` / `pod`。Prometheus 以 `honor_labels: false` 抓取时（官方 chart 的 ServiceMonitor 默认如此）它们和 exporter 自己的目标标签冲突，被改名为 `exported_namespace` / `exported_pod`，所以按 Pod 查时两种都试，汇总时用 `label_replace` 改回来；空闲的卡，以及 exporter 对应不上 Pod 的卡（WSL2 上设备编号只有 `all`），带的是 exporter 自己的 namespace 和 Pod，和同一采集目标的 `up` 标签相同，所以按 Pod 查时用 `unless on (job, instance, namespace, pod) up` 去掉，不算在 exporter 头上。namespace 级的曲线不加 GPU：exporter 所在的 namespace 会把所有空闲卡算进去。
    - 去重：time-slicing 共享的卡对每个共享它的 Pod 各出一条序列，先按 `hostname, Hostname, gpu, UUID, GPU_I_ID` 取一条再求和或平均（有 UUID，exporter 用 `-n` 去掉节点标签时各节点的卡也不会混在一起），节点和集群的显存不会重复计算；但每个 Pod 看到的都是整卡的利用率和显存，界面上注明。
    - 没有做：HAMi 的显存总量（只在节点注解里）和 HAMi 自己的 `hami_*` 用量指标、DCGM exporter 以 `--use-old-namespace` 输出的 `pod_name` / `pod_namespace`、改了 UUID 标签名时的 UUID、MIG 实例的利用率（DCGM 对 MIG 实例不给 `GPU_UTIL`）。
- 列表着色：Status / Phase 列按状态着色（Running 绿、Pending 黄、CrashLoopBackOff 等红），Ready / Completions 的 `a/b` 未满时为黄色，Restarts 非 0 为黄色。

完善（M8 实现）：
- 详情补齐：HPA、NetworkPolicy、Endpoints、EndpointSlice、IngressClass、ResourceQuota、LimitRange、PDB、PriorityClass、ServiceAccount、Role / ClusterRole、RoleBinding / ClusterRoleBinding、StorageClass、CRD；没有专用详情的 kind（主要是自定义资源）把 spec 和 status 展开成键值树。关联对象新增 PDB / NetworkPolicy → selector 选中的 Pod（PDB 没有 selector 时不列）。
- 列表交互：点表头排序（数字感知，Age 按时长，CPU / 内存按数值），三态切换；namespace 可多选（每个 namespace 各请求一次、各开一个 watch 再合并）；行右键菜单（详情、日志、Shell、YAML、事件、复制名称、复制 namespace/name（有 namespace 的资源才有，复制后底部状态栏提示）、扩缩容、重启、删除）；勾选多行批量删除（逐个删除并显示每项结果）。
- Secret 的值（`BrowseService.SecretValue`）：默认打码，概览里每个键可以单独显示或复制，点了才向集群取这一个值。第一次显示前要确认，抽屉的概览开着时只问一次；复制不经过屏幕，所以不问。不是 UTF-8 文本的按 Base64 显示和复制。Secret 有变化或切换标签后重新打码。
- 语法高亮：历史版本的 Pod 模板用只读的 YAML 编辑器。ConfigMap 和显示出来的 Secret 值，键名以 `.yaml`、`.yml`、`.json`、`.toml` 结尾的上色（`components/common/HighlightedText.tsx`）：只借用 Monaco 的分词，不建编辑器，也不标语法错误，因为值可能是模板；超过 5 万字符的不上色。Monaco 没有 TOML，分词规则在 `utils/monaco.ts`。差异（`DiffView`：历史版本、回滚、编辑、apply、Helm、AI 对话的确认）也按 YAML 上色，增删行保留底色和红绿的行首符号；每个差异块按 `@@` 里的行数切出来，新旧两侧分开分词，免得一侧没闭合的括号带歪另一侧。
- 复制按钮（`frontend/src/components/common/Copy.tsx`）：抽屉里这些内容旁边有复制按钮：对象名称和 namespace，Pod 的 Node、Pod IP、Host IP，Node 的各个地址，Service 的 Cluster IP、外部 IP、负载均衡器地址，Ingress 的地址和 host，Endpoints / EndpointSlice 的各个地址，容器镜像（Pod 和工作负载的 Pod 模板），ConfigMap 每个 key 的值（折叠时也复制完整内容，`binaryData` 不加）。有多个地址时各有一个按钮。点击后图标变成对勾 1.5 秒，端口转发地址和 theseus-mcp 注册命令的复制按钮也一样；剪贴板走 Wails 的 `Clipboard`。Secret 的值不加按钮。
  - Service 的端口表多一列「集群内地址」`<name>.<namespace>.svc:<port>`，不带集群域名（前端不知道它是不是 `cluster.local`）。headless Service 的名称直接解析到 Pod，不经过端口转换，所以用 `targetPort`；它是端口名时这里不知道端口号，只给主机名。
- 选择列（`frontend/src/utils/columns.ts`、`pages/resource/ColumnPicker.tsx`）：列表工具栏的「列」菜单可以隐藏默认列、调整顺序、显示宽列（服务端 Table 里 `priority > 0` 的列，等于 `kubectl get -o wide`，含 CRD 的 `additionalPrinterColumns`），也可以按 label key 加列（等于 `kubectl get -L`）。第一列（一般是 Name，events 是 Last Seen）固定，Namespace 列仍按所选 namespace 自动显示，CPU / 内存 / GPU 列有数据时才出现在菜单里。
  - 设置按资源类型存在 localStorage（`theseus.columns`，不分版本，所有连接共用），只记与默认的差别，恢复默认就删除。列名忽略大小写，因为 ssh-kubectl 从打印的大写表头还原，`IP` 会变成 `Ip`；集群没有的列不显示，但设置和顺序保留。
  - 数据：`BrowseService.List` 的 `ExtraColumns`。API server 总是返回宽列和带 label 的元数据，所以 direct 和 ssh-tunnel 不增加请求；前端只在显示了宽列或打开菜单时才要宽列。改列不重开 watch，只在表里缺这些列时重新读一次列表。排序记列的 key 而不是位置，正在排序的列被隐藏后就不排序。
  - 没有服务端 Table 的类型（如 metrics.k8s.io）和 ssh-kubectl 的 events 没有宽列，label 列可用。关联对象的表格和 MCP 的输出不受影响。没有做：annotation 列、JSONPath 列、列宽调整。
- 实时用量（metrics-server，`BrowseService.Usage` / `ContainerUsage`）：Pod、Node 列表加 CPU / 内存列（Node 带占 allocatable 的比例），Pod 详情显示整体和每个容器的用量，Node 详情显示占 allocatable 的比例，概览页加「Usage」环。读不到 metrics API（没装 metrics-server、无权限）时 `available=false`，界面隐藏这些内容，不算错误。每 30 秒刷新，列表变化时最多 10 秒刷新一次。
- exec 终端：Pod 抽屉的 Shell 标签（xterm.js），可选容器；默认命令先找 bash，没有就用 sh；输出每 20ms 合并成一个事件（base64）推给前端；切换标签不断开，Reconnect 重建。生产连接禁用。
- 调试容器（`internal/service/debug.go`，`BrowseService.StartDebug`）：Pod 抽屉的 Debug 按钮和列表右键菜单，往运行中的 Pod 加一个临时容器（ephemeral container），在终端面板里打开它的 shell，用于没有 shell 的镜像，相当于 `kubectl debug -it --target`。
  - 选项：镜像（留空用默认的 Node Shell 镜像，也可以从 Node Shell 镜像列表里选，上次填的记在 localStorage）；共享哪个容器的进程（只能选正在运行的，否则运行时拒绝，容器会一直停在 ContainerCreating）；权限为通用（root 加 `SYS_PTRACE`）、受限（满足 restricted 级别，用目标容器的 `runAsUser`，没有就用 65534）、特权。
  - 结束：主进程只等标准输入来一行，shell 由 exec 另开。exec 的连接断开后 shell 会留在容器里，所以关闭标签页、断开连接或退出 Theseus 时经 attach 送一个换行，主进程退出，运行时把其余进程一并结束。不能发信号：共享进程空间时 1 号进程是目标容器的。Theseus 崩溃时 6 小时后自己结束。不共享进程时主进程自己是 1 号进程，所以用 `trap` 处理 SIGTERM，否则删除 Pod 要等满宽限期。Reconnect 在同一个容器里再开一个 shell。
  - 限制：Kubernetes 不能移除加进去的临时容器，结束后仍列在 Pod 里，对话框里先说明。静态 Pod、已结束的 Pod、生产连接和 ssh-kubectl 连接拒绝。需要 `pods/ephemeralcontainers` 的 patch 权限，默认的 admin、edit 角色没有，报错时说明；收尾要用 `pods/attach`，没有这个权限时容器会运行到 6 小时的上限；被 Pod Security 拒绝时提示改用受限权限。
  - 详情页列出临时容器；日志和 Shell 的容器列表里只有还在运行的。没有做：复制 Pod 来调试（`--copy-to`）、自定义命令、MCP 工具。
- 一键诊断（`internal/kube/diagnose.go`，GUI 的 `BrowseService.Diagnose` 和 MCP 的 `theseus_diagnose` 共用；前端 `pages/object/DiagnoseDialog.tsx`）：Pod、工作负载（Deployment、StatefulSet、DaemonSet、ReplicaSet、Job、CronJob）、Service、Ingress 和 PVC 的抽屉上有「诊断」按钮，列表右键菜单也有。读状态、事件、上次运行的日志（最后 500 行，挑出像报错的行和最后一行，最多 12 行；Python 嵌套异常的 traceback 会把根因推到一百多行之前）、PVC 和所在节点，按常见原因给出判断，每条附依据和下一步建议；只读，所以生产连接和 ssh-kubectl 连接也能用，建议只是文字，不替用户执行。
  - 覆盖：调度不上（按调度器消息拆出资源不足、节点被 cordon（列出是哪些）、污点、亲和性、PVC 未绑定、卷的可用区，GPU 不足时附上各资源的空闲数；Volcano 等 gang 调度看事件）；镜像拉取（镜像不存在、仓库认证并检查 imagePullSecret 是否存在、证书、网络、限流、名字非法、Never 策略；Docker Hub 对不存在和私有仓库给同一条消息，归为不存在并在建议里提到私有）；配置引用（ConfigMap、Secret 或其中的 key 不存在）；容器启动失败、卷挂载失败；崩溃（OOMKilled 附 limit 和 Prometheus 里 7 天的内存峰值，存活探针杀掉、127/126 命令找不到、139 段错误、137 被杀、其他退出码看日志）；就绪探针失败；init 容器运行超过 5 分钟；卡在 Terminating（finalizer）；被驱逐；节点未就绪或有压力。工作负载先看自己的条件（发布卡住、配额不够建不出 Pod、准入拒绝、Job 失败），再诊断最多 3 个不健康的 Pod（最新的优先）。
  - 设备：Pod 正在用的设备被报告为不健康时指出（容器状态的 `allocatedResourcesStatus`，Kubernetes 1.36 起默认有，设备插件和 DRA 都算），工作负载里就绪的 Pod 也查。只认 `Unhealthy`：驱动不上报健康时 kubelet 写的就是 `Unknown`。Pod 因 ResourceClaim 分不到设备而调度不上时，附上 DRA GPU 的空闲数和带污点的设备。
  - Service（M13，`diagnose_service.go`）：以 EndpointSlice 为准判断有没有就绪的后端。选择器选不中 Pod（列出 namespace 里 Pod 在这些标签上的实际取值；如果是模板匹配的 Deployment / StatefulSet 缩到了 0，直接指出）；选中的 Pod 都没就绪（接着诊断这些 Pod）；`targetPort` 写的端口名没有容器声明——这时 EndpointSlice 里 endpoint 仍是 ready，只是 `ports` 为空，最难看出来；端口号没有容器声明只作说明，因为声明端口不是必须的，正常的 Service 也常这样；LoadBalancer 没有地址；没有选择器也没有后端。headless Service 不检查端口。
  - Ingress（M13）：没有指定 class、IngressClass 不存在、没有地址（有的控制器不上报，所以只是警告）；TLS Secret、后端 Service 或它的端口不存在；然后对后端 Service 做上面的诊断，一路到 Pod（最多 10 个 Service，其余注明没有诊断）。没有做：Gateway API 的 Route、`backend.resource`、证书内容。
  - PVC（M13，`diagnose_claim.go`）：StorageClass 不存在、存储插件报错（`ProvisioningFailed` 事件原文）、没有适合的 PV（逐个列出空闲 PV 差在哪里）、卷丢失、在等存储插件。`WaitForFirstConsumer` 还没有 Pod 使用时算正常；有 Pod 在用但没调度上时指出是哪个 Pod。Pod 因 PVC 调度不上时用同一套判断。
  - CronJob（M13，`diagnose_cronjob.go`）：已暂停、调度表达式或时区无效、建不出 Job、错过调度、`Forbid` 时上一个 Job 没跑完挡住了后面的；然后诊断还在运行的和最近结束的那个 Job 的 Pod。上次成功启动 Job 之前的事件不算；还在运行的 Job 只看最新 3 个。
  - 这四类对象删除后 30 秒还在，会指出挡住删除的 finalizer；PVC 还会列出正在使用它的 Pod。
  - 文案：后端每条判断带 `code` 和参数，界面按 code 取中英文案，没有的用后端的英文；MCP 和交给 AI 的报告用英文。
  - 交给 AI：诊断框里「交给 AI 分析」会打开右侧对话、新开一个计划模式的对话，诊断报告作为 Markdown 附件、说明文字放进输入框，由用户点发送；对话还不能用这个连接时先弹出允许的提示。前端用 `utils/askAI.ts` 交接，对话面板还没挂载时等它挂载后取走。
  - 没有做：网络连通性检查（要在 Pod 里执行命令，就不是只读了）；NetworkPolicy 是否挡住了流量。
- 版本历史与回滚（`internal/kube/rollout.go`，`BrowseService.RolloutHistory` / `RolloutDiff` / `Rollback`）：Deployment、StatefulSet、DaemonSet 抽屉的 History 标签，列出历史版本（版本号、创建时间、镜像、变更原因，Deployment 还有各版本的 Pod 数），可以查看某个版本的 Pod 模板、对比任意两个版本，回滚到某个版本。
  - 数据：Deployment 的历史是它控制的 ReplicaSet（版本号在注解 `deployment.kubernetes.io/revision`），StatefulSet 和 DaemonSet 的是 ControllerRevision；都按 selector 列出再用 ownerReference 过滤，版本号最大的是当前版本。全部经 `kubernetes.Interface` 读写，所以 ssh-kubectl 连接也能看历史。
  - 回滚：照搬 `kubectl rollout undo`（kubectl v0.36 的 `polymorphichelpers/rollback.go`）。Deployment 用 JSON patch 替换 `spec.template`（去掉 ReplicaSet 的 `pod-template-hash` 标签）和注解（Deployment 自己的版本号、last-applied 等保留，其余取 ReplicaSet 的）；StatefulSet、DaemonSet 直接发 ControllerRevision 里存的 strategic merge patch。只改 Pod 模板，不改副本数。暂停的 Deployment 拒绝；目标版本和当前模板相同时什么都不发，返回 `unchanged`。控制器随后把回滚到的版本重新编号为最新版本，和 kubectl 一样。
  - 确认：先以服务端 dry-run 发一次，对话框里给出当前模板到目标版本的 diff，用户确认后再执行；生产和 ssh-kubectl 连接只能看不能回滚。由 Helm 或 GitOps 工具管理的工作负载，下次升级或同步可能把回滚覆盖掉，对话框里提示。
  - 没有做：Argo Rollouts 等 CRD、按版本回滚副本数、`kubectl rollout pause` / `resume`。
- Pod 文件传输：Pod 抽屉的 Files 按钮和列表右键菜单，在本机和容器之间上传、下载文件或目录（像 `scp` / `kubectl cp`，不是 scp 协议）。打包、解包在 `internal/podfile`，任务在 `internal/service/transfer.go`、`transferrun.go`。
  - 入口和任务：对话框里选方向和容器，选本机的文件或目录，容器一侧在对话框里浏览目录来选（`ListContainerDir`，从工作目录开始，最多列 2000 项），也可以直接填绝对路径。列目录只用 shell 内建命令，所以没有 `ls` 的镜像也能用，`stat` 只用来补文件大小；没有 shell 的容器列不出来，只能填路径。上传目标是已有目录时放到它里面，否则就是目标路径本身。`StartTransfer` 先检查两端，目标已存在时返回 `conflict`，用户同意后带 `overwrite` 再调一次。开始后在后台运行，可以同时有多个；右侧面板的「文件传输」页签列出任务，有进度、速度、暂停、继续、取消、打开所在文件夹、清除已结束的。任务只在内存里，重启后没有。
  - 命令：单个文件用 `cat` / `tail` 经 exec 直接传，目录用 `tar`。所以容器有 shell 没有 `tar` 时只能传单个文件；有 `tar` 没有 shell 时都能传，但上传前检查不了目标（先问用户），也不能续传；两者都没有（distroless）时报错。
  - 截断：远端命令把自己的 stdout 重定向走（`sh -c 'cat > f'`）时，exec 会提前结束输入，退出码可能还是 0（2026-12-18 在 containerd 2.3.4 上实测，WebSocket 和 SPDY 都会；`tar` 和外层还有 shell 时不会）。所以 `cat >>` 外面总留着 shell，而且不以退出码为准：单个文件核对大小，容器里有 `sha256sum` 时再核对校验和；上传目录看归档的最后一个标记条目有没有到；下载目录看归档的结束标记。`/proc` 下的文件有内容但大小报 0，没法核对，直接拒绝。
  - 不留半个文件：单个文件和新目录先写到目标旁边的 `.theseus-<随机>`，核对后改名；下载到已有目录时先完整解包再逐个文件合并。例外是上传到已有目录，`tar` 直接写进去，失败时已写入的文件保留。
  - 续传：只支持单个文件。暂停、出错或断开连接后保留 `.theseus-` 文件，继续时核对源文件的大小和修改时间，没变就从断点接着传，变了就重新传。取消、清除失败的任务和退出 Theseus 会删除它；退出时连接已断的，容器里会残留。有传输在跑时退出会先询问；Linux 桌面没有托盘时关窗也会退出，所以同样先问，窗口保留到用户同意。有传输在跑时不能安装更新，因为更新的辅助进程只等 30 秒。
  - 取消下载：连接断开后，正在写 stdout 的远端命令不会被杀掉，会一直阻塞。所以下载命令外面的 shell 用一个读 stdin 的进程看着，stdin 关闭就结束它；没有 shell 的容器做不到，界面会提示。
  - 安全：解包经 `os.Root`，拒绝绝对路径和 `..`；符号链接和特殊文件跳过并计数，硬链接存成副本。上传时符号链接原样发送，不带文件的属主。生产连接和 ssh-kubectl 连接两个方向都拒绝（下载也要 exec），`StartTransfer`、`ResumeTransfer` 和每条命令执行前都检查。
- port-forward：Pod / Service 抽屉的 Forward 按钮，只监听 127.0.0.1，本地端口可留空自动分配；Service 每条新连接都重新选 Pod（ready 的 Pod 轮流用），并解析具名 targetPort；到 Pod 的隧道在连接正常结束后保留一分钟，给下一条连接复用（`internal/kstream/forward.go`），省去重新握手。一条隧道同时只承载一条连接：Kubernetes 用的 SPDY 没有流量控制，多条连接共用时，一个程序停止读取会让其他连接全部卡住；右侧面板的「端口转发」页签列出正在运行的转发，可打开、复制、保存、停止。生产连接禁用；退出 Theseus 时全部关闭。
- 常用端口转发（`internal/service/savedforward.go`）：转发对话框可以勾选「保存为常用」和「连接第一次使用时自动启动」，右侧面板「端口转发」页签里正在运行的转发也可以保存。这个页签还列出没在运行的常用转发（启动、切换自动启动、删除），连接页有这个连接的常用转发和「全部启动」。
  - 保存：存在 `config.json` 顶层的 `port_forwards`（§4.2），删除连接时一并删除。本地端口固定下来（自动分配的记下实际端口），两个常用转发不能用同一个本地端口。由 Deployment、StatefulSet、DaemonSet 管理的 Pod 保存成这个工作负载，启动时和每条新连接都在它的 Pod 里挑一个 ready 的，同 `kubectl port-forward deploy/x`，所以 Pod 重建后也能用；单独的 Pod 按名字保存。从正在运行的转发保存时，它就算作从这条常用转发启动的，不会再启动一个去抢端口。
  - 自动启动：连接开始被使用（展开侧栏、打开会连集群的标签页、打开终端，或有转发在运行）时，前端调用 `AutoStartForwards` 启动它设了自动启动且没在运行的转发；断开后再使用会再启动一次。失败的逐条列出，其余照常启动。
  - 只读：生产和 ssh-kubectl 连接不能保存，也不能启动。
  - 从连接页启动的转发可能没有任何标签页在用这个连接，所以正在运行的转发也算连接在用：连接页显示「关闭连接」，关闭时一并停止。
- 工作区恢复（`frontend/src/utils/workspace.ts`）：打开的标签页和当前标签页存在 localStorage（`theseus.workspace`），重启后恢复；连接已删除的标签页丢弃。主区只渲染当前标签页，所以只有它会连集群；恢复出来、还没打开过的标签页不算在用（`dormant`），不会让侧栏把它的连接显示为已连接，也不触发自动启动。终端、抽屉里打开的对象和侧栏的展开状态不恢复：终端要重新 exec，展开会加载资源类型。
- 选的 namespace（`frontend/src/utils/namespaces.ts`）：每个连接只有一份，存在 localStorage（`theseus.namespaces`），这个连接的资源列表、Helm 的 Releases、概览页和健康检查都显示它，在任何一处改了，其余的跟着变，重启后也还在；没选过时是连接的默认 namespace，没有默认 namespace 就是全部；选的 namespace 不存在了就去掉，一个都不剩时退回默认。概览页和健康检查只能看一个 namespace 或全部，选了多个时显示第一个，在这两页上改选会把选择换成那一个；环境健康页数的是整个集群的问题，所以从那里打开某个集群的健康检查时，把这个连接的选择改成全部。需要填一个 namespace 的地方拿第一个选中的（没有就用连接的默认 namespace）作默认值：应用 YAML、新建资源、安装 chart、把本机程序暴露成新的 Service、还没保存过设置的集群网络，以及查不了整个集群时清理中继的对话框；终端面板新建 Pod Shell 的菜单把选中的排在最前。集群网络保存过的 namespace 不跟着变：它决定哪些 Service 可以只写名字，只在集群网络的面板里改，免得切换 namespace 时动到正在用的网络。
- Helm（只读）：侧栏每个连接下的「Helm releases」。直接读 Helm 3 存在集群里的 release 记录（`owner=helm` 的 `helm.sh/release.v1` Secret，以及 ConfigMap 驱动），解 base64 + gzip + JSON，不引入 Helm SDK。列表显示每个 release 的最新版本；抽屉显示状态、chart、notes、manifest 里的资源（可点开）、hooks、用户 values 与 chart 默认 values、渲染后的 manifest（其中 Secret 的值默认打码，二次确认后显示）、历史版本，以及任意两个版本的 values + manifest diff。卸载、回滚、升级不做。

对齐 Lens（M9 实现）：
- 运维动作：Node 抽屉的 Cordon / Uncordon、Drain（先 cordon，再用 Eviction API 逐个驱逐以遵守 PDB，被 PDB 挡住时每 5 秒重试直到超时；跳过 DaemonSet 和静态 Pod；无控制器的 Pod、带 emptyDir 的 Pod 需要勾选对应选项，缺选项时一次列出每个 Pod 还需要的全部选项；逐步进度显示在对话框）、Node Shell（在该节点建一个特权 Pod，hostPID / hostNetwork / hostIPC、容忍所有污点，再 `nsenter -t 1` 进宿主机；会话结束删除 Pod，Pod 本身 6 小时后自动结束）。镜像在设置里用一个下拉框维护列表（`node_shell_images`，下拉框里选中的是默认、排在第一，其余可删除，最后一项「添加镜像…」；没设置过时是内置的 `model.DefaultNodeShellImages`：Docker Hub 上的 alpine:latest（默认）、ubuntu:latest、netshoot:latest，以及它们在 `registry.cn-beijing.aliyuncs.com/gh-mirror` 的副本；工作流 `.github/workflows/sync-images.yml` 每周一 03:17 UTC 把 alpine、ubuntu、netshoot 同步到 `registry.cn-beijing.aliyuncs.com/gh-mirror`，也可以手动触发并选择只预演；中继镜像 `ghcr.io/fqix/theseus-relay`（§10.3）也在其中，矩阵里不写标签，表示它的每个标签都同步，发版工作流结束后还会再跑一次（`workflow_run`），新版本的标签不用等到周一；账号来自仓库密钥 `ALIYUN_REGISTRY_USERNAME` / `ALIYUN_REGISTRY_PASSWORD`。副本名是源路径的最后一段（`gh-mirror/alpine`、`gh-mirror/netshoot`）：阿里云个人版的仓库名里不能再有 `/`，`gh-mirror/nicolaka/netshoot` 推送时被拒（`requested access to the resource is denied`），所以不同组织的同名镜像会冲突，加镜像时要留意。只复制 linux/amd64 和 linux/arm64：阿里云拒收新式构建证明（config 为 `application/vnd.oci.empty.v1+json` 的 OCI artifact），所以清单列表要去掉没复制的条目（skopeo 的 `--strip-removed-platforms`，要求同时 `--remove-list-signatures`），列表的 digest 因此和上游不同，复制后按平台逐个核对 digest；目标已经一致时不复制，省下 Docker Hub 的匿名拉取次数。runner 自带的 skopeo 1.13 不支持按平台列表复制，复制用官方镜像 `quay.io/skopeo/stable:v1.25.1`，查看和核对用 runner 上的 skopeo 和 jq。下拉框内置的阿里云地址就是它同步出来的副本，两边的镜像要一起改；旧版本的单个 `node_shell_image` 读进来就是列表的唯一一项），有多个时点 Shell 按钮先弹出镜像下拉，选了才打开，同一节点不同镜像各开一个标签页。终端面板的「+」菜单也能打开这些：终端会话、节点 Shell（节点 ▸ 镜像）、Pod Shell 和调试 Pod（namespace ▸ 运行中的 Pod，默认 namespace 排第一；调试 Pod 打开调试对话框）、新建资源；节点在菜单打开时加载，Pod 在展开某个 namespace 时才加载；只读连接上除终端会话外都不可用。因为 `nsenter -m` 进了宿主机的挂载命名空间，进去后用的是节点自己的文件系统和命令，镜像只需提供 `sh`、`nsenter`、`sleep`；节点 Shell 的 Pod 和调试容器都用 `imagePullPolicy: IfNotPresent`（内置镜像是 latest 标签，默认会是 Always，每次都要问镜像仓库，Docker Hub 限流或连不上时即使节点上已有镜像也起不来），选镜像的意义在于从哪里能拉到（镜像源、自建仓库），而不是带哪些工具；要用镜像里的工具（如 netshoot 的 tcpdump）应该用调试容器。Pod Shell 标签可切换 Attach，按容器自己的 `tty`、`stdin` 设置去连（同 `kubectl attach`）：容器没开 tty 时请求 TTY，kubelet 会等到超时（2026-12-21 走查时发现）；没开 stdin 时只看输出，按键丢弃；没有 TTY 时 stderr 并到同一个终端里，换行补上回车（否则输出成阶梯状）。CronJob 抽屉有 Run now（按模板建 Job，ownerReference 指向 CronJob，标注 `cronjob.kubernetes.io/instantiate=manual`）和 Suspend / Resume。生产连接全部禁用。
- 日志：全部容器（每行前缀 `[容器名]`）、时间戳、自动折行开关（默认开，记在 localStorage）、搜索（只显示匹配行并高亮）、保存完整日志到文件（系统保存对话框，不只是当前视图）。超过 1 MB 的行拆成几行。
- 工作负载聚合日志（`internal/service/workloadlogs.go`）：Deployment、StatefulSet、DaemonSet、ReplicaSet、ReplicationController、Job 的抽屉也有 Logs 标签，列表右键菜单可直接打开；前端按 kind 加 API group 判断，Volcano 的 Job 不算。
  - 内容：跟随它所有 Pod 的日志，每行前缀 `[pod]`，选全部容器时为 `[pod/容器]`（总是可选，因为 Pod 里可能有模板没写的注入 sidecar）；按到达顺序显示，不按时间重排。开始时每个容器取最近 100 行。「上一次运行」只在单个 Pod 里有。
  - 新 Pod 和重启：每 5 秒列一次 Pod，按容器 ID 识别每次运行，所以重启后的容器会接上，已经读完的不会重读。新出现的容器最多补 1000 行。日志连接断了时，从收到最后一行的时间（按系统时钟，睡眠期间也算）用 `sinceSeconds` 接上，可能重复一两行；已退出的容器如果日志读到一半出错，也会接着读。
  - 上限：同时最多跟随 20 个容器，`ssh-kubectl` 为 3 个（每个占一个 ssh 会话，不计入 `kubectlSessions`，而 sshd 的 `MaxSessions` 默认是 10）。较新的 Pod 优先，有容器结束就补上下一个；超出时界面写明正在跟随几个、共几个。
  - 保存：逐个 Pod 写入完整日志，不受上限限制；读不到的写一行说明，全部读不到才算失败。
- 按权限隐藏：ResourceTypes 发一次 SelfSubjectRulesReview（连接的默认 namespace，没有就用 default；ClusterRoleBinding 的规则在任何 namespace 都生效），本地匹配每个类型的 list 权限；没权限的类型在侧栏折叠，可展开。Helm 的 Releases 读的是存 release 记录的 Secret，所以不能 list Secret 时这一项也随之隐藏，Charts 不受影响。审查失败或结果不完整（某些授权器列不出规则）时视为有权限。逐个类型发 SelfSubjectAccessReview 会被 client-go 默认 5 QPS 限流，85 个类型要十几秒，所以不用。
- 侧栏菜单对齐 Lens（`frontend/src/utils/sidebarMenu.ts`）：连接展开后依次为 Cluster（概览页）、Nodes、Workloads（Overview / Pods / Deployments / Daemon Sets / Stateful Sets / Replica Sets / Replication Controllers / Jobs / Cron Jobs）、Config（末尾是 Mutating Webhook Configurations / Validating Webhook Configurations 和二级分组 Admission Policies：Validating Admission Policies / Validating Admission Policy Bindings / Mutating Admission Policies / Mutating Admission Policy Bindings，同 Lens；都是内置的 `admissionregistration.k8s.io`，Kyverno、Gatekeeper 等策略引擎的 CRD 不收进来，仍在 Custom Resources）、Network（Services / Endpoints / Ingresses / Ingress Classes / Network Policies，之后是二级分组 Gateway API：Gateway Classes / Gateways / Listener Sets / HTTP Routes / GRPC Routes / TLS Routes / TCP Routes / UDP Routes / Reference Grants / Backend TLS Policies，默认折叠，按 `name.group` 匹配，集群装了哪个 CRD 就显示哪个，一个都没有时整个分组不显示，v1 / v1beta1 / v1alpha2 都按服务端的首选版本打开）、Storage、Dynamic Resources（Resource Claims / Resource Claim Templates / Device Classes / Resource Slices / Device Taint Rules，集群没有 `resource.k8s.io` 时整组不显示）、Namespaces、Events、Helm（Charts / Releases）、Access Control、Custom Resources（Definitions，其余 CRD 按 API group 分子目录）；顺序和显示名固定，连接没有的类型不显示。Lens 菜单里没有的内置类型（EndpointSlices、CSI、APIServices、VolumeAttachments、FlowSchemas 等）不在侧栏出现，只能从命令面板打开。内置 API group 用明确清单判断，`gateway.networking.k8s.io`、`snapshot.storage.k8s.io` 这类 `*.k8s.io` 的 CRD 归入 Custom Resources；其中已列在固定条目里的（Gateway API、Vertical Pod Autoscalers）不再在 Custom Resources 的子目录重复出现，`gateway.networking.x-k8s.io` 的 X* 资源和各实现自己的 CRD（如 `gateway.envoyproxy.io`）仍在 Custom Resources。
- 进入集群：双击连接树里的集群（或右键「进入集群」）后，侧栏只显示这个集群：顶部「所有集群」返回连接树（树只是隐藏，展开状态、搜索词和滚动位置都保留），下面是集群名（环境、生产标记、只读；点击弹出可搜索的列表直接换到另一个集群，右键菜单与树里的相同）、资源类型搜索框和同一份菜单。进入即连接，失败时显示原因和「重试」。单击仍只打开连接页，不连接；箭头仍在树里展开，可同时看多个集群。
  - 显示哪个集群由当前标签页决定（`App.tsx` 只多存一个是否已进入，记在 localStorage `theseus.sidebar.focus`，重启后恢复），所以从命令面板等处打开别的集群的页面时，侧栏和标签栏跟着换；那个集群没有菜单时，只有当前标签页本来就要读它才自动加载，否则显示「连接」按钮，免得切换标签页就弹出登录。环境汇总页不属于某个集群，打开它或集群被删除时回到连接树。
  - 标签栏跟着集群走：进入后只显示这个集群的标签页，换集群时一起换，回到连接树才显示全部。重新进入一个集群时回到上次停留的标签页（连接页不算，没有别的标签页才打开连接页）。关闭标签页只在本集群的标签页之间接替，全部关掉后留下连接页，它是最后一个时不能关闭。「关闭全部」等也只作用于看得见的标签页。底部终端的标签不受影响。
- 环境：连接的 `env` 字段决定它在侧栏的分组；`config.json` 顶层的 `environments` 另存用户新建的环境，没有连接时也显示；没设环境的连接归在 `default` 下，这个名字保留，不能新建、编辑或删除，没有连接时不显示。`environments` 的顺序就是侧栏的顺序，不在其中的环境按连接的先后排在后面。侧栏空白处右键新建环境；环境上右键可在其中新建连接、编辑（名称、颜色、生产标记；改名时其中的连接一起改）、上移、下移、删除（仅限没有连接的环境），也可以拖动标题调整顺序。连接可以拖到别的环境，或用右键的「移到环境」；最后一个连接移走后，环境仍保留。新建和编辑连接时，环境就在名称旁边；导入 kubeconfig 时可为这次导入的所有 context 选一个环境（kubeconfig 同步新建的连接仍在 `default`）。两处都可选已有环境或直接填新名称，选到生产环境时提示会只读。拖动用 pointer 事件实现，不依赖各平台 WebView 对 HTML 拖放的支持。颜色显示为侧栏环境名前和非生产连接标签页上的圆点。
- 生产环境：环境标为生产后，其中的连接全部是生产连接，新建和移入的也一样，不能单独关闭。`store` 在读和写 `config.json` 时把标记补到每个连接的 `production` 上，所以各处的只读检查不用改，不认识 `environment_settings` 的旧版 `theseus-mcp` 也照样只读。取消环境的标记会一并取消其中连接的标记，对话框先列出哪些连接会变成可写；把连接移出生产环境不会取消它的标记，要在连接设置里关。标为生产时，已经打开的终端和端口转发里已经建立的连接不会中断，但正在运行的端口转发立即拒绝新连接，和单独标记连接时一样。
- 别名：连接可以另设 `alias`，导入 kubeconfig 时可逐个填写，之后在编辑对话框里改；侧栏、标签页、命令面板等界面位置优先显示别名，连接页和 MCP / AI 对话权限列表同时显示原名称，侧栏搜索两者都匹配。`name` 不变，`theseus-mcp`、AI 对话的工具和本地终端的 context 仍用它；kubeconfig 同步不改别名。
- 连接 / 关闭连接（侧栏右键菜单和连接页，`BrowseService.Disconnect`）：连接即加载资源类型。关闭时取消该连接的 watch、日志和终端，停掉端口转发和本地代理，等 Node Shell 的 Pod 删除（最多 5 秒）后关闭全部 TCP 连接和它的隧道，AI 对话持有的连接一并关闭；前端关闭它的资源标签页和终端，保留连接页和 Create resource 编辑器。之后再使用会自动重新连接。独立进程 `theseus-mcp` 不受影响。
- 自动重连：正在用的连接连不上集群时自动重试，间隔 2、5、10、20、30 秒，之后每 60 秒一次；系统报告网络恢复时立即重试；关闭连接就停止。侧栏、连接页和该集群的页面上方显示「正在连接」或倒计时，都可以立即「重新连接」。
  - 只对「网络不通」重试（`cluster.Unreachable`：拒绝连接、超时、域名解析失败、连接中断、502 / 503 / 504，以及 ssh 报告连不上主机）。登录类失败（401、403、连接命令、exec 插件、ssh 认证、证书）和没人回答的登录询问不自动重试，避免锁账号或反复弹窗，由用户点「重新连接」。连接命令可能就是用来连 VPN 或建隧道的，所以连不上 SSH 主机时仍会再执行它；它失败了就不再自动重试。分类经错误的 cause（`{"unreachable": true}`）传给前端。
  - 使用中断线由列表页发现（watch 结束后重新加载失败）；连上后列表重新建立 watch 并刷新，保留抽屉和筛选。概览和 GPU 页本来就每 30 秒刷新；健康检查和 Helm 页要手动刷新；已断开的终端不自动重开。
- 系统托盘（`cmd/theseus/tray*.go`）：菜单只有 Open Theseus 和 Quit Theseus；macOS 点图标弹菜单，Windows / Linux 左键直接打开窗口、右键弹菜单。关闭窗口（含 Cmd+W）只是隐藏到托盘，端口转发、终端和 kubeconfig 同步继续运行；真正退出用托盘的 Quit 或 Cmd+Q。macOS 点 Dock 图标也能重新打开，全屏时先退出全屏再隐藏。隐藏期间 ssh 要密码、OTP 时自动把窗口显示出来。Linux 桌面没有托盘服务（D-Bus 上没有 `org.kde.StatusNotifierWatcher`，例如没装扩展的 GNOME）时，关窗仍直接退出，否则窗口找不回来。Windows / Linux 上按数据目录只运行一个实例，再次启动会显示已有窗口，版本不同（刚用包管理器升级过）时提示先退出旧版；开发版不限制。Windows 的安装和卸载程序发现 Theseus 还在运行时，会要求先从托盘退出。
- 命令面板：Cmd/Ctrl+K，搜索连接、概览、Helm、终端、新建资源（只读连接除外）、资源类型和应用命令（子序列模糊匹配）。
- 文本选择：界面默认不可选，只有输入框和带 `selectable` 类的只读文本（日志、ConfigMap / Secret 的值、Helm notes、diff、详情字段、报错等）可选。Cmd/Ctrl+A 由 `App.tsx` 统一接管：只选中最后点进去的那块 `selectable` 文本，没点进任何一块时什么都不选；输入框、Monaco 编辑器、xterm 终端保留各自的全选。右键菜单用 Wails 默认行为：开发版（debug）始终显示 WebView 菜单，正式构建只在选中文本和输入框上显示系统菜单。YAML 编辑器（Monaco）关掉了 Monaco 自带的右键菜单（只有代码跳转类的项，且它渲染在 Shadow DOM 里，拿不到只定义在 `.monaco-editor` 上的主题变量，背景是透明的），改用应用自己的菜单：剪切、复制、粘贴、全选、查找、替换、切换行注释、全部折叠 / 展开，每项旁边显示 Monaco 的默认快捷键（按平台显示 ⌘ 或 Ctrl）；剪贴板走 Wails 的 `Clipboard`，没有选中内容时剪切、复制不可用。只读编辑器（查看 YAML、生产连接和 `ssh-kubectl` 连接下始终如此）只有复制、全选、查找和折叠 / 展开。查找框里的输入框保留系统菜单。
- 资源模板（每个模板一个 YAML 文件，放在 `frontend/src/templates/`，以 `?raw` 导入；顺序和显示名在 `frontend/src/utils/templates.ts`）：Apply YAML 可从 Pod、Deployment、StatefulSet（带 headless Service）、DaemonSet、Service、Ingress、NetworkPolicy（默认拒绝入站 + 放行同 namespace）、ConfigMap、Secret、Job、CronJob、申请 GPU 的 Job、vLLM 推理服务（Deployment + Service）、PVC、StorageClass、Namespace、ServiceAccount+Role+Binding、HPA、PDB、ResourceQuota、LimitRange、PriorityClass 模板开始。内置 API 一律用 v1 稳定版；镜像写明 tag。GPU Job 照搬 NVIDIA k8s-device-plugin README 的测试（`nvcr.io/nvidia/k8s/cuda-sample:vectoradd-cuda12.5.0`，`limits` 里 `nvidia.com/gpu: 1`，容忍 `nvidia.com/gpu` 污点）；vLLM 参照 vLLM 文档的 Kubernetes 部署（`vllm/vllm-openai:v0.35.0`，镜像入口就是 `vllm serve`，模型 `Qwen/Qwen3-0.6B` 不需要 HF token；`/dev/shm` 用内存 emptyDir，`/health` 做探针，另加 startupProbe（最长 10 分钟）免得下载、加载模型时被存活探针杀掉，`Recreate` 避免滚动更新时要第二张 GPU）。不提供 CRD 模板（Volcano、Kubeflow Trainer、Gateway API 等），模板列表与集群无关。
- kubeconfig 同步：设置 → General 里列文件或目录；启动时和每 30 秒同步一次，也可手动 Sync now。新 context 自动建连接（记录 `synced` 来源和内容哈希），内容变了就更新集群设置（名称、环境、生产标记、MCP 设置保留）；默认 namespace 只在文件里这个 context 的 namespace 变了时才跟着改（`synced.namespace` 记下上次同步时文件里的值），其他内容变化（如 token 轮换）不动用户自己改过的 namespace，记录这个值之前同步来的连接第一次只补记、不改，context 消失则删除连接；文件读不到时保留它的连接；不碰用户自己建的连接。
- Prometheus 曲线：经 API server 的 service proxy 访问集群里的 Prometheus（自动找 prometheus-operated、prometheus-k8s、kube-prometheus-stack-prometheus、prometheus-server 等）。用 cAdvisor 指标画 CPU、内存、网络收发曲线（1h / 6h / 24h / 7d，约 240 个点，每分钟刷新）：Pod、工作负载（它的 Pod）、Node（`node` 或 `instance` 标签）、Namespace、整个集群。有 DCGM exporter 指标时，除 Namespace 外再画 GPU 利用率和显存（见上文 GPU）。读不到时显示原因，不报错。
- 本地认证代理：每个连接按需在 127.0.0.1 随机端口起一个 HTTPS 反向代理（证书由本进程自签，CA 写进 kubeconfig；client-go 只在 TLS 下发送凭据，见 `clientcmd/client_config.go` 的 `IsConfigTransportTLS`），只认随机 token；给本地工具的临时 kubeconfig（权限 0600，退出时删除）里只有这个 token，不落真实凭据。请求经连接自己的客户端转发，两种模式都能用；协议升级（kubectl exec / port-forward）改用只走 HTTP/1.1 的 transport 转发。生产连接只读（`internal/service/readonly.go`）：只放行 `GET` / `HEAD`，拒绝协议升级和 `exec`、`attach`、`portforward`、`proxy` 子资源；例外是 `selfsubjectaccessreviews`、`selfsubjectrulesreviews`（只问授权，不改状态）和经 service proxy 的 Prometheus `query` / `query_range`。
- Helm 写操作：调用本机 helm（PATH 或 /opt/homebrew/bin、/usr/local/bin 等常见目录）指向本地代理：升级（选仓库里的 chart 和版本，编辑 values，可先 Preview 即 `--dry-run=server`）、按历史版本回滚、卸载（可保留历史）、从仓库搜索 chart 并安装（默认 values 取自 `helm show values`）、管理 helm 自己的仓库（列出、添加、删除、更新）。生产连接拒绝。
- 本地终端：连接菜单或命令面板「Open terminal」，用 go-pty 起用户的登录 shell（Windows 为 PowerShell），`KUBECONFIG` 指向本地代理，kubectl、helm 等工具直接可用；切换标签不断开。
- 主题（5 对，每对一浅一深）：Clay、Dracula、One Light / One Dark Pro、Light / Dark Plus Moon Lite（深色版取自 VS Code 主题 moondevaa.darkplusmoonlite，终端默认文字是绿色；它没有浅色版，浅色版是按它的色相自己配的）、GitHub。Dracula 和 Dracula Light 仿照 IntelliJ IDEA 自带的 Darcula 和 IntelliJ Light（界面、控制台和 YAML 语法色取自 intellij-community 源码），不是 Dracula 官方的紫色配色。取自别处的配色里文字、状态色和终端常规色不够清晰的，按原色相调深或调浅，浅色版的对比度至少 4.5:1。YAML 编辑器默认用 Monaco 自带的语法色，主题可用 `syntax` 另设。Linear、Catppuccin、Kubernetes Blue、Nord、Solarized、Tokyo Night 已删除，选着它们的用户回到默认的 Clay。主题覆盖 CSS 变量（背景、文字、边框、侧栏、主色、状态色），并给终端和日志视图提供背景、前景和 16 色 ANSI 配色；图表用 CSS 变量所以跟着变。设置 → General 里用色块预览选择，命令面板也能切换，立即生效并记住；侧栏底部的按钮在当前主题的浅色和深色版之间切换。

分发（M5 实现）：
- macOS：`scripts/package-macos.sh` 按架构（arm64、amd64）各生成一个 Theseus.app、dmg 和更新包，`Contents/Resources` 内置 theseus-mcp；只做 ad-hoc 签名，没有 Developer ID 签名和公证。
- GUI「设置 → About → Install theseus-mcp」把内置的 theseus-mcp 复制到 `~/.theseus/bin`（临时文件 + 改名）；注册到 AI agent 的方法只展示，由用户执行：可选 Claude Code、Codex、VS Code、GitHub Copilot CLI、Gemini CLI、opencode、Qwen Code（给一条命令，用户级生效；Windows 上 VS Code 改给 `mcp.json` 的内容，因为 PowerShell 和 cmd 对 JSON 的引号规则不同），Cursor 和其他 agent（给 `mcpServers` JSON）；列表在 `internal/service/mcpclients.go`，欢迎页和设置页共用。
- Windows：`scripts/package-windows.sh` 交叉编译 amd64 / arm64（Wails 在 Windows 上不需要 cgo），每个架构出 NSIS 安装包（`-setup.exe`）、zip、更新包和单独的 theseus-mcp。安装包按用户安装到 `%LOCALAPPDATA%\Programs\theseus`，不需要管理员，目录可写，应用内更新照常工作；建开始菜单快捷方式，在「应用和功能」里登记卸载项（HKCU），卸载不删数据目录和 `~/.theseus`。arm64 安装包在非 ARM 的 Windows 上拒绝安装。NSIS 在 Linux 上直接用 `makensis`，其他系统在 podman 的 Ubuntu 容器里跑（Homebrew 的 makensis 3.13 在当前 macOS 上一启动就崩溃）。
- Linux：`scripts/package-linux.sh` 出 deb、rpm（`wails3 tool package`，即 nfpm）、tar.gz、更新包和单独的 theseus-mcp。GUI 需要 cgo（GTK 4、WebKitGTK 6.0）：同架构的 Linux 上直接编译，否则在 podman 的 Ubuntu 24.04 容器里编译（与 CI 同一 glibc 基线），异架构靠模拟，很慢。deb / rpm 装到 `/opt/theseus`（包名和命令都是 `theseus-desktop`，因为 Debian / Ubuntu 已有生物信息学软件包 `theseus`，也占用 `/usr/bin/theseus`；`/usr/bin/theseus-desktop` 是链接，带 .desktop 和图标），依赖分别写 `libgtk-4-1 libwebkitgtk-6.0-4` 和 `gtk4 webkitgtk6.0`（Fedora 的包名）。包里的 `/opt/theseus/packaged-by` 标记由包管理器安装，Theseus 读到它就关闭应用内更新，提示用包管理器升级。 Ubuntu 24.04 起只允许有 AppArmor 规则的程序创建用户命名空间（`kernel.apparmor_restrict_unprivileged_userns=1`），WebKitGTK 给网页进程建沙箱要用它，建不成就让整个程序退出（`bwrap: setting up uid map: Permission denied`，随后 SIGTRAP；2026-12-26 在 Ubuntu 24.04 的虚拟机里实测，0.11.0 和 0.12.0 都一启动就崩溃，Launchpad 2060810 是同一回事）。所以 deb 带一份规则（`build/linux/apparmor-theseus-desktop`，写法和 Ubuntu 自带的那些一样：不限制任何东西，只给 Theseus 一个名字并允许用户命名空间），放在 `/opt/theseus/apparmor-profile`；安装后脚本在系统的 AppArmor 认识这种规则时（有 `/etc/apparmor.d/abi/4.0`）把它复制成 `/etc/apparmor.d/theseus-desktop` 并立即加载，卸载时删掉。不直接装进 `/etc/apparmor.d`，是因为更早的 AppArmor 解析不了它，每次开机都会报错，而那些系统本来也没有这个限制。tar.gz 装在用户目录里，没有管理员权限加不了规则：Theseus 启动前（读钥匙串之前）先看这个限制是否开着、自己有没有规则（`cmd/theseus/sandbox_linux.go`），没有就说明原因并给出要执行的两条命令，而不是崩溃；路径里有引号、通配符之类的字符时只说明、不给命令，因为那两条命令是以 root 执行的。root 和设置了 `WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS` 的不拦。给用户目录里的程序加规则，等于谁能改这个文件谁就得到同样的许可，提示里写明了，并且先推荐 deb。`install.sh` 用 tar 方式安装时也提一句。rpm 不带规则，Fedora 没有这个限制。
- 发布：GoReleaser（`.goreleaser.yaml`）发布各平台 theseus-mcp；`release.yml` 再构建 GUI：macOS arm64 / amd64 各一个 job，都在 macos-latest（amd64 交叉编译），Linux amd64 / arm64 分别在 ubuntu-24.04 / ubuntu-24.04-arm 原生编译，Windows amd64 / arm64 各一个 job，都在 ubuntu-24.04 上交叉编译，内置同一份 theseus-mcp。
- 一键安装：`scripts/install.sh`（macOS、Linux）和 `scripts/install.ps1`（Windows）从 GitHub 发布页下载本平台的安装包，先按发布里的 `SHA256SUMS`（`release.yml` 的 checksums job 对所有 `theseus-<ver>-*` 安装包生成）核对，再安装：macOS 下载本机架构的 dmg（Rosetta 下的 shell 也按 arm64 算；v0.1.0 只有 universal 包，单独处理），把 `Theseus.app` 复制到 `/Applications`（先复制到旁边再替换，清掉隔离属性）；Linux 按包管理器选 deb（apt-get，带上 GTK / WebKitGTK 依赖）或 rpm（dnf、yum、zypper），都没有时把 tar.gz 解压到 `~/.local/share/theseus` 并链接到 `~/.local/bin/theseus-desktop`，这样应用内更新仍可写；Windows 静默运行 NSIS 安装包（`/S`，按用户安装，Theseus 运行中时先提示退出）。默认装最新版本（读 `/releases/latest` 的跳转，不走 API 限流），`THESEUS_INSTALL_VERSION` 指定版本，`THESEUS_INSTALL_BASE_URL` 换镜像。
- CI：`ci.yml` 跑 Go 测试、按 GOOS 分 job 交叉编译 theseus-mcp（ amd64 / arm64），并在 macOS / Windows / Linux 上构建 GUI。仓库尚未创建，工作流只做了 actionlint 与本地 GoReleaser 快照验证。

应用内更新（M11）：
- 基于 Wails v3.1 自带的 `pkg/updater`（下载、校验、经辅助进程替换并重启、失败回滚），Theseus 只补发布清单、签名和附带文件，不引入新的直接依赖。
- 更新源：最新正式 release 的 `theseus-update.json`（`releases/latest/download/`，草稿和预发布不会被看到）。格式是 Wails 的 update manifest（schema 1），由 `scripts/update-manifest` 生成。 更新源自己的 HTTP 客户端 30 秒就放弃，连下载更新包也算在内，网速低于约 1 MB/s 就更新不了（2026-12-26 在 Ubuntu 24.04 的虚拟机里碰到），所以传给它一个总超时 30 分钟的。
- 签名：每个更新包和附带文件都带 SHA-256 和对该摘要的 ed25519 签名。公钥编译进 Theseus（`internal/update/update_key.pub`），私钥只在 Actions secret `THESEUS_UPDATE_SIGNING_KEY` 里。配置了公钥后，没有签名的清单一律拒绝；没有公钥的构建和开发版不开放更新。
- 更新包（每个平台都是 amd64、arm64 各一份，按运行中的 Theseus 的架构选）：macOS 是 `theseus-<ver>-macos-<arch>.app.zip`（`ditto --norsrc --noextattr`，否则 `._` 文件会破坏包签名），替换整个 .app，Resources 里的 theseus-mcp 随之更新；Linux 和 Windows 是只含可执行文件的 `-update.tar.gz` / `.zip`。deb / rpm 安装的副本不走应用内更新。
- 附带文件：Linux 和 Windows 上 theseus-mcp、theseus-tun（Windows 还有 `wintun.dll`）放在可执行文件旁边，updater 不会替换它们。所以清单的 `metadata.files` 列出 theseus-mcp，`metadata.moreFiles` 列出其余的（路径只允许这几个文件名；分成两个字段，是因为 v0.11.0 及以前的版本遇到 `files` 里有别的文件会拒绝更新），Theseus 在重启前校验签名后放到位。`~/.theseus/bin/theseus-mcp` 已安装且版本不一致时自动重新安装。 v0.11.0 及以前的版本不认 `moreFiles`，从它们更新上来的副本没有 theseus-tun（Windows 上还缺 `wintun.dll`），0.12.0 只是提示重新安装。所以新版本启动时看一眼该有的附带文件（`update.Programs`）在不在，缺了就取本版本自己的清单（`releases/download/v<版本>/theseus-update.json`，版本号要对得上），只下载缺的那几个，校验和更新时一样（`UpdateService.CompleteFiles`）；没下成时「本地联调」面板里有「下载」按钮可以再试；关掉了自动检查更新的用户启动时不自动下载，只有这个按钮。先下别的、最后下 theseus-tun，面板以它在不在为准。更新自己时装附带文件和这里用同一把锁，免得本版本的文件盖掉刚装好的新版本的。不更新自己的副本（deb / rpm、开发版）不下载，面板照旧提示重新安装。没下完就退出时留下的 `.<名字>.update-*` 在下次启动时删掉。
- 时机：启动 15 秒后检查一次，之后每 24 小时检查一次，设置 → About 可以关闭。发现新版本只提示，用户点「Update and restart」后才下载、安装并重启。工具栏的云下载图标打开更新中心，有可更新的内容时变成「Update」按钮；更新中心分 Theseus、MCP（已安装的 `theseus-mcp` 与本版本不一致时可更新）和更新日志三页，「Update all」先更新 theseus-mcp 再更新 Theseus，更新过程中关闭弹窗不会中断。
- 失败处理：替换前先确认安装目录可写（例如从只读的 dmg 里直接运行时会提示先移到 Applications）。新版本校验或启动失败时 updater 会还原旧版本，Theseus 用重启前写下的 `update-pending.json` 在下次启动时提示「未安装」，并给出 updater 的日志路径。 Windows 上 updater 删不掉还在运行的旧 exe，把它改名成 `theseus.exe.old.<时间>`，要到下一次更新才清理；Theseus 每次启动时删掉它们（`RemoveReplaced`），卸载程序也删，否则安装目录删不干净。
- macOS 用 ad-hoc 签名时，每个版本的代码签名都不同，更新后第一次读取钥匙串里的主密钥，系统可能会再问一次密码。用 Developer ID 签名则不会。

开发：`wails3 dev` 读取 `build/config.yml` 的 `dev_mode`，经 `scripts/dev.sh` 生成绑定、构建 `bin/Theseus`、启动 Vite；正式构建用 `scripts/build-gui.sh`（带 `production` 标签）。

| 页面 | 内容 |
|---|---|
| 连接 | 按环境分组，生产红色标识；新建和编辑用同一个面板：上面是 kubeconfig 文本框（YAML / JSON 可切换，有多个 context 时可选；已存的 token、私钥显示为 `<stored>`，不改就保持原值；没改过的文本不重新解析），下面是访问方式、连接命令、名称、环境和 namespace，其余收在「更多设置」里；`ssh-kubectl` 的 kubeconfig 可选，留空时填主机上的 context。集群、TLS、代理（`proxy-url`，支持 SOCKS5）和凭据都在 kubeconfig 里改/ 导入 kubeconfig / 测试连接（逐步进度） |
| SSH 主机 | 从 `~/.ssh/config` 列出 Host 别名供选择 |
| 资源浏览 | namespace + 资源类型树（discovery，含 CRD）；服务端 Table，label 过滤，watch 刷新 |
| 详情 | 右侧抽屉：按 kind 的 Overview 与关联对象、YAML（已净化，查看 Secret 明文需二次确认）、事件、日志（follow / previous / 容器切换；工作负载为全部 Pod 的日志） |
| 概览 | 节点健康、CPU / 内存 requests 与 limits 占比、各类工作负载按状态计数、最近 Warning 事件；有 GPU 时显示申请量，可打开 GPU 页 |
| 健康检查 | 不健康的对象、快到期的证书、正在触发的告警、最近一小时的 Warning 事件；另有按环境汇总的页面 |
| MCP 设置 | 模式、允许的连接、工具白名单；`theseus-mcp` 安装状态；按所选 AI agent 显示完整的注册命令或配置，由用户执行 |
| 认证弹框 | ssh 的 askpass：密码、OTP、主机密钥确认 |

### 10.1 AI 对话（M12）

主区右侧的可收起面板（宽度可拖动，可放大到占满主区，Cmd/Ctrl+Shift+L 开关），用自然语言查询和修改集群。界面和功能对照 DBX 的 AI 助手，不照搬它针对 SQL 的部分。

**两种模式**（每个对话从计划模式开始）

| 模式 | 能做什么 |
|---|---|
| 计划 | 只读。所有连接都按只读处理，写工具一律拒绝；需要改动时给出命令或 YAML |
| 执行 | 可以用 theseus-mcp 的四个写工具（apply / scale / rollout restart / delete），只限用户允许修改的连接（选「执行」时当场确认；在设置里关闭这个连接即收回），默认一个都没有；生产连接始终只读 |

执行模式下每次修改都要用户确认：Theseus 先用同样的参数做一次 dry run，把目标和 diff 显示在对话里，用户点「执行」才真正写入；dry run 失败就直接把错误还给模型，不打扰用户。拒绝和停止回答都视为不执行；切换对话不影响，它会继续等待，历史按钮上有提示。确认在 Theseus 的工具入口（`chatTools.write`）完成，模型服务 API 和本机 CLI 都绕不过去。

**输入框**
- `@` 引用对象（只列出对话有权读的，当前打开的对象排第一），`/` 选常用问题（填入后可以再改）。
- `+` 添加文件、提示模板和 Skills。图片每条最多 4 张、单张 5 MB、共 12 MB（agy 不支持图片）；文本文件最多 8 个、共 200 KB，超出只取开头。也可以拖放或粘贴。文件内容标明是数据，不是指令。
- 下方切换模式、连接和模型。连接菜单列出全部连接，没开放给对话的会标注，选中时确认一次即开放（只读）。模型菜单仿照 Claude：先列主要模型，推理强度、更多模型、模型服务在子菜单。
- 回答期间发送的消息会排队，回答正常结束后自动发出；失败、被停止或被截断时留在队列里，等用户决定。

**消息**：模型的思考过程可折叠；工具调用显示耗时；回答下方有模型、token 用量和用时。消息可以复制、编辑后重发、重新提问（会替换它之后的全部内容），单条回答可以导出。回答达到输出上限时可以继续生成。代码块里的清单可以一键放进「新建资源」编辑器。

**多个对话**：最多 4 个同时回答，每个有自己的工具会话。计划和执行模式各用一套工具服务，互不影响。内存里保留最近 8 个空闲对话的模型会话，其余从保存的记录恢复。事件带序号（`ChatEvent.Seq`），切换对话时先取快照再接后续事件，不重复也不遗漏。

**历史**：对话存到数据目录的 `chats/<id>`，用主密钥加密（AES-GCM，和凭据同一套），因为里面有从集群读到的内容和附件；没有钥匙串时不保存。可以搜索、置顶、重命名、重新打开、删除、导出成 Markdown（明文，权限 0600），也可以设置启动时打开最近的对话。Theseus 的记录是唯一依据：模型会话重新开始时（重启、换模型服务、编辑消息，以及本机 CLI 的每条消息），Theseus 把之前双方的文字、用过哪些工具、最近两次回答的工具结果（每个截到 4 KB，总共 60 KB）告诉模型。

**上下文压缩**（API）：历史快超出模型的上下文窗口，或服务报告超长时，让模型把较早的部分总结成摘要，最近的部分保留原文；用户看到的内容不变，对话里会标出。窗口大小取设置值，否则向服务查询（Anthropic 的模型接口，vLLM 的 `max_model_len`），都没有时按 Anthropic 200k、OpenAI 兼容 128k 估计。

**Skills 和提示模板**：模板是用户自己写的规则，选中后随消息发送。Skills 来自 `~/.agents/skills` 和可选的另一个目录，只在使用 API 时可用：模型先看到名字和说明，需要时用 `use_skill` / `read_skill_file` 读取内容；Theseus 只读文件、不运行脚本，路径出不了该 Skill 的目录。

**前端**：用 assistant-ui 的外部状态运行时渲染消息、审批和 `@` `/` 菜单，对话状态仍由 Go 端的事件决定；没有接它的云服务，不会外联。

**由谁回答**（设置 → AI 对话）

| 类型 | 说明 |
|---|---|
| 本机 AI CLI | 自动发现 `claude`、`codex`、`agy`（Antigravity CLI）、`opencode`：先查 PATH，再查常见安装目录（从 Finder 启动的应用 PATH 很短）。用用户自己的登录，Theseus 只启动未修改的程序，不读取、不转发凭据 |
| Anthropic API | 官方 Go SDK；只用 Theseus 里填的 key 和地址，忽略 `ANTHROPIC_*` 环境变量；默认模型 `claude-opus-5-5`。直连官方 API 且模型支持时，开启服务端 fallback（被安全分类器拒绝时换模型重答） |
| OpenAI 兼容接口 | chat completions 流式接口，用标准库实现；vLLM、SGLang、Ollama 等，模型必须支持工具调用 |

API 可以配置多套，每套有名称、地址、key、模型、推理强度、代理、附加请求头、是否跳过 TLS 校验、上下文窗口和输出上限；保存前可以测试。发现的 CLI 也在同一个列表里，可以指定程序路径和环境变量。步数上限（默认 40）和重试次数（默认 2）对所有 API 生效。

模型列表自动获取：API 用各自的模型列表接口，codex 用 `debug models`，agy 和 opencode 用 `models`；claude 没有这样的命令，列出 `opus` / `sonnet` / `haiku` / `fable` 四个别名。列表里没有的可以手填。用已保存的 key 自动获取时只访问已保存的地址，不会发到正在输入的地址。

API key、附加请求头的值和 CLI 环境变量的值都存在 `secrets.json`，不回传前端。

**工具与权限**
- 工具就是 theseus-mcp 的工具（`internal/mcpserver`），在 GUI 进程内运行；权限是对话自己的一份（`config.json` 的 `chat`：允许的连接、namespace、禁止的资源、Secret 打码），与 MCP 访问互相独立，默认一个连接都不开放，每次调用都重新读取。
- 没有任何连接允许修改时，写工具根本不注册。
- 界面上选中的连接只有开放给对话时，才会把名字告诉模型。
- 每次工具调用都显示在回答里，可展开看参数和实际发给模型的内容。
- 系统提示词可改，可恢复默认，对新对话生效；它不承担任何限制，限制都在工具和权限里。
- 模型的回答按不可信内容处理：不渲染 HTML，不加载图片，链接只允许 http(s) 且在浏览器里打开。

**本机 AI CLI 的接法**：每条消息以无界面模式运行一次 CLI，不留会话（claude `--no-session-persistence`，codex `--ephemeral`，opencode 用内存数据库；agy 没有这样的选项，会留下自己的记录），之前的内容由 Theseus 放进消息；工具通过只监听 127.0.0.1 的 MCP 端点提供，每个对话一个随机 token。工作目录是每个对话一个的私有空目录，对话结束即删除；用户设置的环境变量不能覆盖限制用的那些；停止时结束整个进程组。工具超时设为 1 小时，因为写操作要等用户确认。CLI 自带的工具都要关掉，否则就绕过了 Theseus 的权限：

| CLI | 怎样限制到只剩 Theseus 的工具 | 验证（2026-12-18） |
|---|---|---|
| claude 2.1.345 | `--restricted --tools= --strict-mcp-config`（`--safe-mode` 会连 `--mcp-config` 一起忽略，不能用） | 真实账号，两轮对话，图片 |
| codex 0.179.0 | `--ignore-user-config --ignore-rules`，只读沙箱，逐个关闭带工具的 feature | 真实 CLI + 模拟模型服务：发给模型的工具里没有命令和文件类；图片和推理强度能送达 |
| opencode 1.19.6 | 自定义 agent，权限 `* = deny`、`theseus_* = allow`，`--pure` | 同上；用户配置为全部放行且带其他 MCP 时仍然有效 |
| agy 1.6.0 | 仅本次有效的 `--settings`：deny 命令、文件、网页，`toolPermission=request-review`，`agentMode` 不用 auto。自带工具仍会列给模型，但执行时被拒绝 | 真实 CLI + 模拟 Gemini 端点：命令、读写文件、`run_workflow`、其他 MCP 都被拒绝 |

因此用户在这些 CLI 配置文件里写的网关、自定义模型供应商，claude 和 codex 不会读取。升级 CLI 后参数可能变化，需要按上表重新验证。

条款（2026-12-18 查阅）：Google 的 [FAQ](https://antigravity.google/docs/faq) 明确允许用第三方界面包装未修改的 CLI，不允许提取凭据或当作裸模型代理。Anthropic 的[条款](https://code.claude.com/docs/en/legal-and-compliance)不允许第三方应用提供 claude.ai 登录或转发凭据，允许最终用户用自己的订阅登录未修改的 Claude Code；由桌面应用启动它没有明说。

### 10.2 连接集群网络（本地联调）

右侧面板的「本地联调」页签把本机接入一个集群的网络：之后本机所有程序都能直接用 Service 的名字、Pod IP 和 Service IP 访问集群，不用配置代理。支持 macOS、Linux 和 Windows，同一时间只连接一个集群。Linux 和 Windows 是实验性支持（2026-12-25）：只在 CI 的 Ubuntu 24.04 和 Windows Server 2025 上跑过 `TestSystem`，2026-12-26 又在 UTM 虚拟机里的 ARM 版 Windows 11 和 Ubuntu 24.04 上试用过（安装后台服务、按名字和地址访问、UDP、断开和强制结束后的清理；Linux 的授权框没有输过密码）。界面上有标记并写明没试过的情况，在真机上测过后再去掉。只用 TCP 访问有 Pod 的 Service 时，集群里不新增任何东西，用户需要 `pods/portforward` 权限，以及 Service 和 Pod 的读权限。

```
程序 ──DNS──▶ 系统解析 ──按域名分流──▶ Theseus（internal/devnet）──▶ 虚拟地址 198.19.x.x
程序 ──TCP──▶ 虚拟网卡 ──▶ theseus-tun ──本地套接字──▶ Theseus ──▶ 选 Pod ──端口转发──▶ Pod
程序 ──UDP──▶ 虚拟网卡 ──▶ theseus-tun ──本地套接字──▶ Theseus ──端口转发──▶ 中继 Pod ──▶ Service 或 Pod
```

- 分工：`cmd/theseus-tun` 是以 root（Windows 上是 LocalSystem）运行的后台服务，只管虚拟网卡、路由和 DNS 分流，不接触集群凭据；解析名字、选 Pod、建立连接都在 Theseus 里（`internal/devnet`，由 `DevService` 开关）。网络协议栈用 tun2socks，只编进 `theseus-tun`。
- 名字：`order`（面板选中的 namespace）、`order.dev`、`order.dev.svc`、`order.dev.svc.cluster.local`，以及 StatefulSet 的 `mysql-0.mysql.dev`。和公网顶级域重名的 namespace（`dev`、`app`、`data` 等，用 `golang.org/x/net/publicsuffix` 判断）除了当前选中的，要用户勾选才接管 `order.dev` 这种写法，避免集群里的服务冒充公网网站。不是集群的名字转给系统原来的 DNS（UDP 和 TCP 都支持）。浏览器只用 HTTPS 打开 `.dev`、`.app`，所以界面给浏览器用的地址一律写 `.svc` 结尾的。
- 地址：每个名字分到 `198.19.0.0/16`（可改）里的一个虚拟地址，不碰默认路由。集群自己的 Pod / Service 网段（Nacos、Dubbo 会直接连 Pod IP）默认自动识别并接管，见下一条；用户也可以改为手动填写，或者手动但留空，即不接管。手动填写的网段和现有路由重叠，或包含 API server、它前面的代理或 SSH 主机时拒绝连接。虚拟地址在切换集群后不会改给别的 Service，因为程序会缓存解析结果。
- 自动识别网段（`internal/devnet/networks.go`，2026-12-25）：接管错了会让本机访问不到公司内网，所以只用集群自己说明是给 Pod 或 Service 用的网段，并且要真的有 Pod 的 IP 在里面，拿不准就少接管。
  - Pod 网段依次看：kube-controller-manager 的 `--cluster-cidr`（kubeadm、kind 等能看到控制面 Pod 的集群）、各节点的 `spec.podCIDRs`（相邻的合并）、Calico 的 IPPool、Cilium 的 CiliumNode，直到看过的 Pod（最多 500 个）都有归属。CNI 不用的网段里没有 Pod，因此不会被采用。
  - Service 网段依次看：ServiceCIDR API（1.33 起）、控制面的 `--service-cluster-ip-range`、包含所有看得到的 ClusterIP 的最小网段（ClusterIP 都出自同一个网段，所以不会比它大，但可能漏掉以后新建的）。
  - 找不到归属的 Pod（云厂商把 Pod 放在 VPC 网段里，其中还有别的机器；或者用户只有几个 namespace 的权限，看不到节点）只接管这些 Pod 自己的 IP，最多 128 个，所选 namespace 的优先。每 30 秒更新一次，Pod 没了就放弃它的 IP，因为那个 IP 可能分给别的机器。
  - 跳过而不是报错：包含节点、API server、代理、SSH 主机（用 `ssh -G` 找出别名和跳板机的真实地址）或本机 DNS 服务器的网段；公网网段和过大的网段；和本机现有路由重叠的网段。界面列出实际接管了哪些、跳过了哪些和原因。识别失败也不影响按名字访问。
  - 连接期间每 2 分钟重新识别一次，新节点、新网段会加上；后来连上的 VPN 用到的网段会让出来。
- 权限有限的账号：不能列出 namespace 时，界面让用户填写还要用到的 namespace（存在 `public_namespaces`）。连接时用 SelfSubjectAccessReview 检查 `create pods/portforward`、`create pods` 和 `delete pods`，缺少时说明哪些访问会失败，不中断连接。
- 查询集群：按 namespace 用普通的 List，结果用 5 秒；查询可能触发登录，所以不随 DNS 请求的 5 秒超时一起取消；不用 informer，因为经 Teleport 时它的首次同步不会结束。连不上的 Pod 会重新查一次再换一个 Pod。
- 中继（`internal/access`，程序是 §10.3 的 `theseus-relay`，以 `--token-hash` 运行）：端口转发只支持 TCP、只能到 Pod，其余的经中继 Pod 走：UDP（始终支持，没有开关）；没有 selector 的 Service 和 ExternalName；接管网段里不属于任何 Pod 或 Service 的地址；只监听 Pod IP 的程序（端口转发被拒绝过一次后，5 分钟内改走中继）。第一次用到时才在所选 namespace 里创建，名字是 `theseus-network-<用户名>-<随机>`，用户需要创建和删除 Pod 的权限；没有权限或起不来时只有这些连接失败，30 秒后再试，其他 TCP 不受影响。中继只服务知道随机口令的人，Pod 里只有口令的 SHA-256。没有连接在用 5 分钟后删除，再用到时重建（要等几秒）；删除后 30 分钟内又用到，就把这个时间加倍，最长 1 小时，隔得更久才用到则恢复成 5 分钟，避免周期性的小流量让它反复删建。断开和切换时也删除；Theseus 被强制结束时，中继空闲 10 分钟后自己退出，下次用到时清掉。UDP 在本地套接字和隧道里都是「两字节长度 + 数据包」，60 秒没有数据就结束。
- 切换集群：先只检查新集群（登录、读 namespace 和 Service），不改本机设置，不通就留在旧集群；通过后断开旧的，确认网卡已撤掉、中继 Pod 已删除，再连新的，任何时候都没有两个集群的设置同时存在。旧集群有东西没清掉时不连新的，记在 `DevStatus.Left` 里，可以用 `CleanUp` 重试；用户看过以后再次切换，只要本机已清理干净就继续。「转到本机」不受切换影响。
- 协议（`internal/tunctl`）：一条本地套接字，每条消息是一行 JSON。会话期间可以更换 DNS 域名（`zones`）和自动识别的网段（`routes`）；后者每次都重新和其他网卡的路由比较，有重叠就跳过并告诉 Theseus。macOS 会为访问过的每个地址从别的路由复制出一条（`RTF_WASCLONED`），这些不算冲突。发起会话的那条连接一断，无论 Theseus 怎么退出，服务都撤销网卡、路由和 DNS 设置。服务只监听、从不主动连接别处：有新连接时它通知 Theseus，由 Theseus 连过来接走，这样普通程序不能借它以 root 身份连接别的套接字。
- 服务的限制：只接受安装它的那个用户；只接受私有网段（前缀至少 12 位，虚拟网段还不能超过 28 位），拒绝 `com`、`local` 等域名；不覆盖已有的 `/etc/resolver` 文件，也不删除不是自己建的文件和目录。被强制结束后，launchd 约 10 秒内重启它，启动时先清理残留。
- 命令行用 Cobra，每个子命令一个文件：`install --uid UID`、`uninstall`、`serve --uid UID`。参数绑定到 Viper，也可以用环境变量 `THESEUS_TUN_UID`；不读任何配置文件，因为它以 root 运行，普通用户能改的文件不能决定谁可以使用服务。
- 安装：首次使用时用系统的密码框授权一次，把程序复制到只有 root 能改的 `/Library/PrivilegedHelperTools`。`tunctl.Version` 是它和协议的版本，两者有改动时加一，只有版本变了才要用户再授权一次。面板里可以卸载，不留文件（包括日志）；先在对话框里确认，输入密码后才断开网络，取消输入则一切照旧。
- 自检：开启后用一个集群里不存在的名字 `theseus-check.svc.cluster.local` 走一遍系统解析和连接，不通就全部撤销，并说明可能是 VPN 或代理软件接管了 DNS 或路由。开着系统代理时提示把 `*.svc` 加入排除列表。
- 只读约束：生产和 `ssh-kubectl` 连接不能开启；开启期间连接被改成生产时，新连接立即拒绝，会话在 2 秒内断开。断开连接和退出 Theseus 会先撤销网络再关闭集群连接。MCP、AI 对话和插件都不能开启它。
- 限制：不支持 ICMP：`ping` 有回复，但那是 `theseus-tun` 里的网络协议栈自己答的，对接管网段里不存在的地址也一样，说明不了对方通不通（2026-12-26 在 Windows 11 和 Ubuntu 24.04 的虚拟机里看到；让它不回复要改 `theseus-tun`，用户得重新授权一次，不值得）；UDP 包在 TCP 里传输，不适合测延迟和丢包；TCP 连接不经过 Service，所以 NetworkPolicy 不生效；`dig` 等不走系统解析的程序查不到集群域名。

各系统的做法（以上没有注明的地方按 macOS 写）：

| | macOS | Linux | Windows |
|---|---|---|---|
| 网卡 | utun | TUN，固定叫 `theseus0` | Wintun，固定叫 `Theseus`，GUID 也固定，免得每次都被当成新网络 |
| DNS 分流 | `/etc/resolver` 下每个域名一个文件 | systemd-resolved 给这块网卡的 DNS 服务器和域名（`resolvectl`） | NRPT 规则（注册表，每条最多 50 个域名） |
| 只写服务名（`order`） | 每个 Service 一个域名 | 搜索域 `<namespace>.svc.cluster.local`（`tunctl.Config.Search`） | 同 Linux，设为网卡的 DNS 后缀 |
| 后台服务 | launchd | systemd，`theseus-tun.service` | Windows 服务 `theseus-tun` |
| 程序位置 | `/Library/PrivilegedHelperTools` | `/usr/local/sbin/theseus-tun` | `%ProgramFiles%\theseus-tun`（含 `wintun.dll`、日志和套接字） |
| 授权 | `osascript` 的密码框 | `pkexec` | UAC |
| 只认安装它的用户 | `--uid`，核对套接字对端的 UID | 同 macOS | `--sid`，套接字所在目录的权限，加上对端进程的用户 |
| 被强制结束后 | 重启时删掉自己写的文件 | 网卡、路由和分流随进程消失；重启时让 systemd-resolved 重写 resolv.conf，去掉残留的搜索域 | 网卡和路由随进程消失；重启时删掉自己的规则 |

- Linux 只支持 systemd 加 systemd-resolved，并且 `/etc/resolv.conf` 要指向它。不满足时直接报错并说明怎么启用，不去改 `/etc/resolv.conf`。systemd-resolved 不会把不带点的名字原样发给 DNS 服务器，所以要用搜索域；它每块网卡最多收 256 个域名（换域名时旧的也算在内），超出的 namespace 列为没有接管，`*.svc` 和 `*.cluster.local` 总是保留。
- Linux 上关闭时要先让网络协议栈停止读网卡，再关设备，否则内核会一直留着网卡；还要先 `resolvectl revert`，因为网卡消失时 systemd-resolved 不会重写它生成的 resolv.conf。
- UDP：发给广播和组播地址的包（Windows 会在每块网卡上找打印机等设备）由 `theseus-tun` 直接丢掉，不交给 Theseus，否则会为它们在集群里建中继 Pod。macOS 上要给网卡写明虚拟网段的掩码：不写时系统按地址的类别取 /24，NetBIOS 广播就发到 `198.19.0.255`，认不出来，面板的错误列表里会一直有它（2026-12-25 在 0.12.0-beta.2 上见到）。回给程序的大包要拆成几个 IP 分片，gVisor 默认给它们的编号都是 0，同时到达时会被系统拼错，所以 `newStack`（`stack.go`）改掉了这个设置。
- 端口重用：系统会把已结束的连接用过的本地端口再分给新连接。gVisor 默认把结束的连接再记 60 秒（TIME_WAIT），这段时间里同一端口到同一地址的新连接得不到回应，程序会一直等到超时；短时间内连接很多时三个系统都会碰到（2026-12-25 在 Windows CI 上 5000 个连接里有 4 个）。所以 `newStack` 把这个时间设成 0：包只在本机内部传递，不会有迟到的旧包，不需要等。
- Windows 上短时间内开很多连接时，系统偶尔不给其中一个连接分配本地端口：Go 在连接前先 `bind`，这一步报 `WSAENOBUFS`（the system lacked sufficient buffer space or because a queue was full），连接还没有到虚拟网卡。不是端口用完了，也不是 Theseus 占着连接：2026-12-26 在 CI 的 Windows Server 2025 上，系统测试的 5000 个连接里每次只有 1 个这样，约十几轮出现一次，出错时整台机器只有 77 个连接（没有一个连着集群，`TIME_WAIT` 25 个），动态端口有 16384 个；在 Windows 11 虚拟机里，这 5000 个连接期间同时占用的动态端口最多 72 个，结束后没有堆积。别的程序连别的地址也会碰到，Theseus 没有可改的；系统测试遇到时记下当时的端口状况并重连一次，一轮里超过 5 次才算失败。
- Windows 的 DNS 服务器只能用 53 端口，所以规则指向虚拟网段里的第 3 个地址，`theseus-tun` 把发到那里的查询转给 Theseus（`dnsrelay.go`），不占用本机的 53 端口。
- Windows 上只写服务名（`order`）能解析，但慢：Windows 先等广播方式的解析（LLMNR、NetBIOS）超时，才用这块网卡的 DNS 后缀去查，不在缓存里的名字每次约 2.7 秒，带 namespace 的写法是几毫秒（2026-12-26，Windows 11 和 CI 的 Windows Server 2025 都一样，和代理软件无关）。**不改这个行为，只在面板上提示写成 `order.<namespace>.svc`**（2026-12-26 定的）。试过两种改法，都放弃了（[#56](https://github.com/fqix/theseus/pull/56)，没合并）：一是给这块网卡设 DNS 服务器并把 IPv4 跃点数调到 9000，Windows 11 上能到 50 毫秒，但 Windows 会把所有域名都发给这块网卡，绕过了规则对域名的限制，而且快不快取决于各网卡 IPv6 跃点数的先后，Windows Server 2025 上仍是 2.7 秒；二是连接期间把后缀放进系统的 DNS 后缀搜索列表（`Tcpip\Parameters` 的 `SearchList`）最前面，两个系统上都快，但搜索列表会取代各网卡自己的后缀，连接期间新接入的网络（换 Wi-Fi、后连的 VPN）的后缀用不上，而且同名的 Service 会排到局域网主机前面。
- Theseus 和 `theseus-tun` 之间的本地套接字（AF_UNIX）在 Windows 上有两处不同（2026-12-25 在 Windows Server 2025 上测得）：同时连进来的太多时，系统直接拒绝而不是排队，所以遇到 `WSAENOBUFS` 要重试；一方发完数据马上关闭时，另一方偶尔（约千分之四）永远收不到关闭的通知，程序会一直等，所以在 Windows 上数据分段发送、用空的一段表示结束（`tunctl.Stream`），不依赖关闭通知。
- 等 `theseus-tun` 的时间：建网卡、改路由和 DNS 设置都要运行系统的程序（Windows 上是 netsh），系统忙时很慢，一台刚装完更新的 Windows 11 虚拟机建网卡用了 75 秒（2026-12-25）。原先每个请求一律只等 20 秒：建网卡超过了就报 `read from theseus-tun: … i/o timeout`；连上以后加路由超过了，Theseus 就断开并报「the background service stopped」，其实服务没有停（2026-12-26 在虚拟机里把 netsh 放慢后两种都能复现）。现在这两类请求等 3 分钟（`tunctl` 的 `setUpTimeout`）；还是等不到就照实说是服务没有应答。建网卡时点取消立刻返回；改路由、改 DNS 设置时断开，再等服务 20 秒，让它做完，网卡才拆得干净。连接变成只读的检查从此单独进行，不被这些等待挡住。只改了 Theseus 这一侧，`theseus-tun` 不变，所以 `tunctl.Version` 不升。取消以后服务仍会把那次网卡建完再拆掉，慢机器上拆网卡也可能要一分钟；这期间再连，服务答的是「already in use by another Theseus」，Theseus 看到服务没有网卡就知道它只是在收尾，等它忙完再连，有网卡（真的被另一个 Theseus 用着）才报错。
- Windows 上只要有 NRPT 的组策略（注册表键存在，哪怕是空的），系统就忽略其他规则，这时拒绝开启并说明原因，不去改组策略。别人的规则已经用了的域名不接管；只删除带自己标记的规则。只写服务名需要 Windows 10 2004 以上。
- 转发给原来 DNS 的查询，在 Linux 上读 `/run/systemd/resolve/resolv.conf`，在 Windows 上读各网卡的设置：再问系统会绕回 Theseus。
- 卸载 Theseus 时，deb、rpm 和 Windows 安装程序会一并卸载后台服务；tar.gz、zip 和 macOS 需要先在面板里卸载。没先卸载就删了 Theseus 的，只剩装好的那份 `theseus-tun` 可以用来卸载：Windows 不让删正在运行的程序，所以它从 `C:\Program Files\theseus-tun` 里运行时，在服务停掉并删除之后先把自己挪到旁边（`C:\Program Files\theseus-tun-<进程号>.old`，同一个盘，也只有管理员能写），登记成下次开机时删除，再删目录（2026-12-26 之前会报删不掉自己，目录留着）。rpm 只删它名下的目录，所以包里把 `/opt/theseus` 也算上；dpkg 会自己删空目录。面板在打开时和窗口重新获得焦点时重新查后台服务的状态，这样从终端装上或卸掉的服务也看得到。

### 10.3 转到本机

把集群里发给一个 Service 的请求送到本机，对应 kt-connect 的 mesh、exchange 和 preview。不依赖 §10.2 的集群网络，可以在多个集群同时用，也不需要管理员权限。入口在 `DevService`（`internal/service/intercept.go`）。

| 方式 | 到本机的请求 | 协议 |
|---|---|---|
| `header` | 带指定请求头（默认 `X-Theseus-Route`）或 `baggage: theseus-route=<值>` 的 | HTTP/1.1、明文 HTTP/2、gRPC、WebSocket |
| `all` | 全部；别人用 `header` 转走的除外 | 任意 TCP、UDP |
| `preview` | 新建的 Service 的全部请求 | 任意 TCP、UDP |

```
调用方 ──▶ Service（selector 改为指向中继）──▶ theseus-relay ──┬─ 隧道（端口转发 + smux）──▶ Theseus ──▶ 本机程序
                                                          └─ <service>-theseus-origin ──▶ 原来的 Pod
```

- 界面：从 Service 的右键菜单和详情页发起（`InterceptDialog.tsx`），确认框列出会改什么、提醒、断线后怎样，并显示本机端口上有没有程序（每 2 秒查一次）；每个连接第一次用时在这里勾选允许。「本地联调」页签（`Intercepts.tsx`）只看状态和停止，以及把本机服务暴露给集群。Service 列表标出哪些在转到本机、谁在用；没有人用的中继隔 8 秒再查一次才提示，因为最后一个人离开后中继要几秒才删掉自己。计数由中继给出：HTTP 按请求、其他 TCP 按连接、UDP 按数据包，本机没有程序而由 Pod 应答的算 Pod 的，中继重启后归零。测试请求经端口转发发给中继，和集群里的请求走同一条路。菜单栏图标列出可以切换的集群和正在转到本机的服务，可以全部停止。
- 接管（`internal/intercept`）：建中继和指向原 Pod 的 `<service>-theseus-origin`，中继就绪并接受本用户后才改 selector，原值写进注解 `theseus.fqix.io/original-selector`。中继声明和原 Pod 相同的端口名和端口号，所以 Service 的端口不变。所有新建对象归一个 ServiceAccount 所有，删它就全部清除；不归 Deployment，是因为有人手动删 Deployment 时，中继还要用 Role 还原 Service。
- 隧道（`internal/relay`）：中继的隧道端口只监听 Pod 内的 `127.0.0.1`，能连的人由 `pods/portforward` 权限决定。一条端口转发上用 smux 传双向的流，每个流有自己的窗口，一个连接卡住不影响其他。smux 在连接断开时不会自己关闭，所以中继一直等在 `AcceptStream` 上。每个流先确认本机程序连得上再传数据，此前断线的请求可以安全地转给原 Pod；已经交给本机的请求，只有 GET、HEAD、OPTIONS 会重试。
- 判断协议：看连接开头的 8 个字节，像 HTTP 就逐个请求转发，否则整条连接原样转发，所以给 MySQL 端口开 `header` 也不会弄坏它。服务端先发数据的协议因此每次建连会多等 1 秒（`all` 是 0.1 秒）。UDP 按客户端地址分成流，60 秒没有数据就结束。
- 本机没有程序监听：`header` 返回 502；`all` 转回原来的 Pod，界面提示。`all` 在没有程序时不能开始。Windows 上无法判断 UDP 端口有没有程序。
- 断线：本机程序退出时立即转回原 Pod；睡眠或断网时每个请求最多等 5 秒，10 秒判定断线。10 分钟没有重连，中继用带 `test` 的 JSON Patch 还原 selector，被别人改过就整个失败、不覆盖，然后删掉自己的 ServiceAccount。中继被正常停止（节点排空、被删除）时先还原再退出，新的中继 Pod 起来后 Theseus 重新接管。中继崩溃时约 1 秒内新连接会失败。
- 接管期间重新应用 Service：`kubectl apply`、`helm upgrade` 和 Argo CD 的三方合并只把原来的标签加回 selector，不删中继的标签，合并后没有 Pod 匹配，服务会中断。中继每秒检查一次并去掉自己的标签（没有 Role 时由 Theseus 每 5 秒做一次），实测约 0.8 秒恢复；之后接管结束，Service 按新的 selector 工作。
- 停止、断开连接、退出 Theseus：告诉中继自己离开，最后一个人离开时由中继还原，所以退出不用等；有人只是断线、可能回来时不提前还原。
- 自己结束的情况：别人恢复了、selector 被 Helm 或 Argo CD 改了、连接被标为生产（这时会还原）、断开太久。状态保留到用户看过。自己结束时也和停止一样告诉中继自己离开：不说的话中继会等这个人回来，10 分钟内别人（或同一个人再次开启）用过再停止，Service 仍留在中继上，到中继等满 10 分钟才还原（2026-12-25 在 0.12.0-beta.2 上实测）。
- 没有创建 Role 的权限时也能用，但中继不能自己还原：Theseus 正常停止时由它还原，否则要手动恢复。清理失败时记录留在列表里并写明原因。
- 残留：`TakenServices` 按标签列出每个中继和在线的人，以及指向已不存在的中继的 Service；`RestoreService` 恢复，有人在线或状态未知时要强制。
- 拒绝：headless、ExternalName、没有 selector、含 SCTP 端口、流量策略为 `Local`（中继只在一个节点上）的 Service；各 Pod 里同名端口号不同的；已有中继但 Service 的端口变了的（先恢复）。提醒：Argo CD 或 Flux 管理、有 NetworkPolicy、有服务网格、开了会话保持。
- 只读约束：生产和 `ssh-kubectl` 连接全部拒绝；其他连接也要用户先允许一次（`config.json` 的 `intercepts`；`preview` 不改已有的对象，不用），撤销时停掉该连接的全部接管。MCP、AI 对话和插件都不能使用。
- 限制：接管前建立的长连接留在原 Pod；原 Pod 看到的来源 IP 是中继的；请求头要由上游服务一路传下来。
- 资源：申请 5m CPU、16 MiB 内存，上限 256 MiB，`GOMEMLIMIT` 为 144 MiB。2026-12-25 在 kind 上实测：空闲 4 MiB、1m；5000 个请求（100 并发）或 10 个 100 MB 的下载 18 MiB；150 个不读数据的客户端 153 MiB，其中约 87 MiB 是内核的套接字缓冲区。
- 镜像 `ghcr.io/fqix/theseus-relay`，标签跟随 Theseus 版本，在设置的「通用」页可改（`relay_image`，集群网络的中继也用它）：不写标签时补上当前版本的标签（开发版是 `latest`），写了标签或 digest 就原样使用；输入框旁的按钮填入阿里云的副本 `registry.cn-beijing.aliyuncs.com/gh-mirror/theseus-relay`（`sync-images.yml` 同步每个标签，见 §10 运维动作里的节点 Shell 镜像），给拉不到 ghcr.io 的集群用。改动对之后新建的中继生效。非 root、只读文件系统、去掉全部 capabilities，符合 restricted 标准。协议版本（`relay.Version`）不同时拒绝连接。

---

## 11. 决策记录

已确认（2026-12-17）：

| # | 决策 | 结论 |
|---|---|---|
| D1 | 项目名 | `theseus` |
| D4 | 配置存储 | JSON 文件 |
| D5 | 导出给 kubectl | 不做 |
| D6 | describe 实现 | 自己组合「对象 + 事件」 |
| D7 | MCP 审计日志 | v1 不做 |
| D8 | 前端框架 | React + TS |
| D9 | Go module | `github.com/fqix/theseus` |
| D10 | `theseus-mcp` 是否运行 exec 凭据插件 | 支持（direct 模式） |
| D14 | 接入方式 | 去掉通用隧道链；`direct` / `ssh-tunnel` / `ssh-kubectl` 三种模式（2026-12-18 加入 `ssh-tunnel`，去掉 Teleport 的 `tsh-remote` 和要在远端运行 agent 的 `ssh-remote`；同日加入只读的 `ssh-kubectl`，它不用在远端安装任何东西） |
| D15 | SSH 实现 | 调用系统 `ssh` |
| D18 | AI 对话能否修改集群 | 计划 / 执行两种模式，执行模式下每次修改都由用户确认（2026-12-18） |
| D19 | AI 对话的权限 | 单独一份，不沿用 MCP 访问（2026-12-18） |
| D20 | AI 对话由谁回答 | Anthropic API、OpenAI 兼容接口、自动发现的本机 AI CLI（2026-12-18） |
| D21 | AI 对话的前端 | 集成 assistant-ui，不用它的云服务（2026-12-18） |
| D22 | AI 对话对齐 DBX 的范围 | 附件、多对话同时运行、Skills 都做；不加更多 CLI，不做低风险写操作自动执行（与 D18 冲突）（2026-12-18） |
| D23 | 登录失效怎么办 | 每个连接可设连接命令和断开命令，Theseus 不内置任何登录方式（2026-12-18） |
| D24 | Pod 文件传输 | 在 GUI 内上传 / 下载，容器一侧可以浏览目录（2026-12-19 加）；生产连接两个方向都拒绝；只有单个文件能续传（2026-12-18） |
| D25 | 项目名 | Theseus，原名 kbx；全部改名，不兼容旧版的数据目录、钥匙串、更新清单、MCP 工具名和插件清单（2026-12-20） |

作废：D2（MCP 专用凭据，2026-12-18 去掉，改为给连接用只读的 kubeconfig）、D3（ProxyCommand 白名单，改由 ssh 配置负责）、D12（Windows ssh-agent 命名管道，改由系统 ssh 负责）、D16（远端集群凭据）和 D17（agent 分发），两项随 `ssh-remote` 去掉。

待确认：

| # | 问题 | 默认（建议） | 备选 |
|---|---|---|---|
| D11 | Linux 没有 Secret Service 时 | 报 `THESEUS_KEYRING_ACCESS_FAILED`，不降级 | 允许 `THESEUS_MASTER_KEY_FILE` 指向 0600 密钥文件 |
| D13 | macOS 主密钥隔离 | M1 用 go-keyring（经 `security` 工具） | M5 打包签名时改原生 Keychain API（cgo，新依赖） |

---

## 12. 测试与验证

| 层 | 方式 |
|---|---|
| `secret` / `store` | 单元测试：加解密往返、错误密钥、AAD 不匹配、原子写 |
| `kubeimport` | 多种 kubeconfig 样例（文件引用、exec、proxy-url、多 context、不支持的认证） |
| 只读过滤 | 单元测试：方法、Upgrade 头、exec / attach / portforward / proxy 路径、Prometheus 查询例外 |
| ssh 参数 | 表驱动测试：ssh 在交互与非交互下生成的命令行 |
| 跨平台 | `GOOS=darwin/windows/linux` × `GOARCH=amd64/arm64` 交叉编译；Linux 单元测试在 podman 的 golang 容器里跑；Windows 只验证编译 |
| 集成（`-tags integration`） | podman 跑一个 openssh-server 容器，加入 kind 的网络作为「跳板机」；本机用真实 `ssh` 经它的端口转发访问 API server，读、写、终端、MCP 和 AI 对话都在 direct 和 ssh-tunnel 两种连接上各跑一遍 |
| ssh-tunnel | 单元测试用假的 ssh 覆盖重启、出错和随 Theseus 退出；集成测试用真实 sshd 覆盖 exec、port-forward、Helm、ControlMaster 和断线恢复 |
| 集成环境里的观测组件 | `test/integration/run.sh` 第 2 步在 kind 里装 metrics-server（`--kubelet-insecure-tls`）和精简版 Prometheus（prometheus-community chart，只留 server），已装则跳过；helm 用临时的空仓库配置，不碰用户自己的。kind 上 cAdvisor 指标的节点名在 `instance` 标签 |
| 老版本与多节点 | `TestOldCluster` 需要设置 `THESEUS_IT_OLD_KUBECONFIG` / `THESEUS_IT_OLD_CONTEXT` 指向一个 1.29 多节点集群才跑：exec、port-forward 回退到 SPDY，drain 在 PDB 下把 Pod 赶到另一个节点 |
| 集群网络 | `internal/devnet` 单元测试覆盖每种名字、换 Pod 和缓存；`cmd/theseus-tun` 用两个内存里的网络协议栈代替虚拟网卡，覆盖会话、并发、半关闭和清理；集成测试在 direct 和 ssh-tunnel 上按名字和地址访问 kind 里的服务，本机装了 `theseus-tun` 时再用真实网卡走一遍。安装、睡眠唤醒、与其他 VPN 共存要在真机上手动测。Linux 和 Windows 的网卡、路由、DNS 和后台服务由 `TestSystem` 在真实系统上验证：安装、连接、UDP、切换域名、切换集群、强制结束服务、卸载，每一步核对没有残留。它会改动系统，所以只在设了 `THESEUS_TUN_SYSTEM_TEST` 时运行（CI 的 `tun-system`） |
| Pod 文件传输 | `internal/podfile` 单元测试覆盖路径穿越、链接逃逸、归档截断；`internal/service` 用本机的 sh 和 tar 代替容器，覆盖只读拒绝、冲突、续传、截断、取消、断开和退出；集成测试在 direct 和 ssh-tunnel 上对 BusyBox、GNU、没有 tar 和 distroless 的容器跑 |
| 平台工具 | `internal/kmcp`、`internal/mcpserver` 单元测试用模拟的 API server 覆盖权限、打码、预演不落库、确认和后端发现。2026-12-23 在 Google Cloud Shell 的 kind 1.37 上对真实组件手工测过：Tekton、KubeVirt 1.10（软件模拟）、Istio 1.32 + Kiali 2.34、官方 chart 装的 Loki 3.6 和 Tempo 2.9；没测 Loki / Tempo operator 管理的实例和 SSH 连接 |
| 插件 | `internal/plugin` 单元测试编译示例插件，走完整协议（面板、回调 kube.list、写动作只在确认期间可写、只读连接拒绝、权限外资源拒绝、命令、重启）；集成测试在 kind 上安装、批准、渲染、执行写动作、生产连接拒绝 |

---

## 13. 里程碑

> 下表按完成时的情况记录。其中的 `ssh-remote` 和 agent 已在 2026-12-18 去掉，相应的集成测试改在 `ssh-tunnel` 上跑。

| 里程碑 | 内容 | 完成标准 |
|---|---|---|
| M1 core | model、secret、store、kubeimport、cluster（direct）、remote + theseus-agent（ssh-remote） | 单元测试通过（macOS + Linux 容器）；六个平台组合交叉编译通过；集成测试经 ssh-remote 列出 kind 的 namespaces |
| M2 theseus-mcp | §8 工具、§9 策略、净化 | 集成测试覆盖全部工具与拒绝路径；Claude Code 里实际调通 |
| M3 GUI 骨架 | 连接（三种模式）、远端选择、askpass、MCP 设置 | 能在 GUI 里导入、测试、开放给 MCP |
| M4 资源浏览 | 资源树、Table、YAML、事件、日志 | 对 kind 和一个远端模式的集群走查通过 |
| M5 分发 | 发布流程（agent 构建、sha256、GitHub Release）、`theseus-mcp` 安装、打包 | 新机器按文档能装起来，远端能自动下载 agent |
| M6 写操作 | MCP：apply / scale / restart / delete（dry-run + diff）；GUI：编辑、Apply YAML、扩缩容、重启、删除 | 集成测试覆盖 direct / ssh-remote 的写操作和拒绝路径；exec / port-forward 未做 |
| M7 详情与概览 | 右侧详情抽屉（按 kind 的详情、关联对象）、集群 / namespace 概览页、列表状态着色 | 集成测试覆盖 direct / ssh-remote 的 Object / Related / Overview；GUI 走查 |
| M9 对齐 Lens | 节点 cordon / drain / shell、attach、CronJob 触发与暂停、日志增强、按权限隐藏、命令面板、资源模板、kubeconfig 同步、Prometheus 曲线、本地认证代理 + Helm 写操作（helm 命令）、本地 kubectl 终端、配色主题 | 集成测试覆盖 direct / ssh-remote；GUI 于 2026-12-21 在 kind 上走查（drain 只看了对话框，没在单节点集群上执行），修了 attach 不带 TTY 的容器连不上、没权限时 Helm Releases 仍显示 |
| M10 插件与收尾 | 插件系统（方案 A，GUI）、示例插件、theseus-mcp 的 `theseus_helm_releases` / `theseus_metrics`、Helm / Prometheus 读取逻辑抽成 `internal/helm`、`internal/prom` 供 GUI 和 MCP 共用 | 单元测试含插件协议全流程；集成测试在装了 metrics-server 和 Prometheus 的 kind 上覆盖插件、MCP 新工具、实时用量和历史曲线；另在临时 1.29 双节点集群上测 SPDY 回退和 drain |
| M8 完善 | 其余资源详情、列表交互（排序 / 多 namespace / 右键菜单 / 批量删除）、metrics-server 实时用量、exec 终端与 port-forward（agent 协议 v2）、Helm release 只读浏览 | 集成测试覆盖 direct / ssh-remote 的 exec、port-forward、用量、Helm；GUI 于 2026-12-21 在 kind 上走查，修了批量删除的结果框随列表清空 |
| M11 应用内更新 | Wails updater + 签名清单、发布流程生成更新包和 `theseus-update.json`、Linux / Windows 附带文件、About 页与工具栏提示 | 单元测试覆盖签名、防篡改、换钥、附带文件；用最小程序在 macOS（.app.zip）和 Linux 容器（tar.gz）上实测替换并重启；Theseus 本体于 2026-12-22 在 macOS 上从 0.7.0 升到 0.8.0 实测通过（约 9 秒，theseus-mcp 随后自动更新）；Windows、Linux 本体和更新失败时的回退未实测 |
| M12 AI 对话 | 右侧对话面板、计划 / 执行模式、两种模型服务 API、四个本机 AI CLI、独立权限、可改的系统提示词、加密历史、附件、并行对话、上下文压缩、Skills（§10.1） | 单元测试覆盖工具循环、停止、报错、重试、压缩、确认、权限、并行、历史、附件、Skills 和 CLI 参数；集成测试覆盖 direct / ssh-remote 的读、计划模式拒绝、拒绝和确认修改、生产只读；界面用真实 claude 对 kind 走查；codex、opencode、agy 见 §10.1；Anthropic API 未用真实 key 实测，Windows 未实测 |
| M13 诊断扩展 | 一键诊断从 Pod 和工作负载扩展到 Service、Ingress、PVC、CronJob，GUI 和 `theseus_diagnose` 共用（§10 一键诊断） | 单元测试覆盖每条规则；集成测试在 kind 上造出这些故障，在 direct / ssh-tunnel / ssh-kubectl 和 MCP 上各跑一遍；GUI 于 2026-12-22 在 kind 上走查（中英文、亮色和暗色主题） |

---

## 14. 依赖

| 依赖 | 版本 | 用途 | 状态 |
|---|---|---|---|
| `k8s.io/client-go` `k8s.io/apimachinery` | v0.38.0（本机 kind 集群为 v1.37.0，相差一个次版本；集成测试已验证可用） | K8s 客户端 | 已加入 |
| `github.com/zalando/go-keyring` | v0.2.9 | 系统密钥库 | 已加入 |
| `golang.org/x/net` | v0.65.0 | `http2`（h2c 通道）；集群网络的 DNS 报文、公共域名列表和 macOS 路由表 | 已加入 |
| `github.com/spf13/cobra`、`github.com/spf13/viper` | v1.10.2（原来就是间接依赖）、v1.21.0 | 四个程序的命令行和参数（`cmd/*/root.go`；Theseus 和 theseus-mcp 共用 `internal/cli`）。Theseus 忽略 macOS 自己加的单横线参数 | 2026-12-25 |
| `github.com/xjasonlyu/tun2socks/v2` | v2.7.0（MIT；带入 gVisor 和 wireguard-go） | `theseus-tun` 的虚拟网卡和网络协议栈；Theseus 和 theseus-mcp 不依赖 | 2026-12-25 |
| `golang.zx2c4.com/wireguard` | tun2socks 带入的版本（MIT） | 设定 Wintun 网卡的 GUID | 2026-12-25 |
| Wintun（`wintun.dll`） | 0.14.1，官方签名的预编译文件，打包时下载并核对 SHA-256 | Windows 的虚拟网卡驱动，只随 `theseus-tun.exe` 分发 | 2026-12-25 |
| `github.com/xtaci/smux` | v1.5.63（MIT；带入 xlib-go、xsync、pion/transport） | 中继隧道里的多路复用（§10.3）；只有 GUI 和 `theseus-relay` 引入 | 2026-12-25 |
| `github.com/wailsapp/wails/v3` | v3.1.0 | 桌面框架 | 已加入 |
| 前端：react 19、vite 8、typescript 7、@wailsio/runtime 3.1.0、tailwindcss 4.3、radix-ui 1.9、lucide-react、class-variance-authority、clsx、tailwind-merge、tw-animate-css、Geist 字体 | 见 frontend/package-lock.json | GUI（复刻 DBX 风格） | 已加入 |
| 前端：recharts 3.11（及 peer 依赖 react-is 19） | 见 frontend/package-lock.json | 概览页图表 | M7 |
| 前端：@xterm/xterm 6.0、@xterm/addon-fit 0.11 | 见 frontend/package-lock.json | exec 终端 | M8 |
| `github.com/aymanbagabas/go-pty` | v0.2.3（带入 creack/pty、u-root 为 indirect） | 本地终端的伪终端（macOS / Linux / Windows ConPTY） | M9 |
| `gorilla/websocket`、`moby/spdystream`、`k8s.io/streaming`（indirect） | 见 go.mod | client-go 的 remotecommand / portforward 自带的依赖 | M8 |
| `github.com/modelcontextprotocol/go-sdk` | v1.9.1 | MCP server | M2 |
| 前端：@assistant-ui/react 0.15（带入 zustand、zod、assistant-stream 等 17 个包，均为 MIT） | 见 frontend/package-lock.json | AI 对话的消息和输入框 | M12 |
| `k8s.io/metrics` | v0.38.0 | `theseus_top` | M2 |
| `github.com/containers/kubernetes-mcp-server` | v0.2.0（Apache-2.0；0.x 版本，升级时可能要改适配层） | 平台工具（§8.2.2）；带入 tekton、prometheus、opentelemetry 等间接依赖，theseus-mcp 从约 32 MB 增加到约 60 MB | 2026-12-23 |
| `github.com/google/jsonschema-go`、`github.com/go-logr/logr` | 见 go.mod | 平台工具的参数 schema 和关掉上游日志；原来就是间接依赖 | 2026-12-23 |
| `github.com/anthropics/anthropic-sdk-go/v2` | v2.24.0 | AI 对话的 Anthropic API；只有 GUI 引入，theseus-mcp 不依赖 | M12 |

`golang.org/x/crypto` 不再需要（SSH 交给系统命令）。版本核实来源：`gh release list`、`go list -m`（2026-12-17）。

---

## 15. 参考

- dbx 连接传输层模型：`t8y2/dbx` `crates/dbx-types/src/models/connection.rs`
- client-go `rest.Config.Host` 路径前缀：`k8s.io/client-go@v0.38.0/rest/config.go:57-60`
- client-go `rest.Config.Dial` / `Proxy`：同文件 `:162-170`
- kubeconfig `proxy-url` 与 socks5 限制：`tools/clientcmd/api/types.go:93-99`
- OpenSSH `SSH_ASKPASS_REQUIRE`：`man ssh`（本机 OpenSSH_10.6p1）
- 社区参考实现：`containers/kubernetes-mcp-server`（v0.2.0）
