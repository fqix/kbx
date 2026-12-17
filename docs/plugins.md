# kbx 插件系统方案（草案，待确认）

> 状态：草案（2026-12-18），未实现。确认后作为 M10 实现。

## 1. 目标

让团队给 kbx 加自己的东西，而不必改 kbx 本身：

- 自己 CRD 的详情面板（例如 Volcano 的 Job、Kubeflow 的 TrainJob、HAMi 的 GPU 分配）。
- 资源上的自定义动作（例如「重新调度这个 TrainJob」「给这个节点打 GPU 维护标签」）。
- 命令面板里的命令（例如「打开这个集群的 Grafana」）。
- 给 kbx-mcp 加工具（让 AI 也能用到团队的运维动作）。

## 2. 关键约束

kbx 保管着集群凭据，插件是第三方代码，所以：

1. **插件拿不到凭据**。它对集群的所有访问都经过 kbx，kbx 按插件声明并经用户批准的权限过滤。
2. **默认只读**。写操作、exec、对哪些连接可用，都要在安装时由用户逐项批准。
3. **生产连接仍然只读**，插件不能绕过。
4. **插件代码不进 kbx 的 webview**：它不能调用 kbx 的前端绑定（那里能读 Secret、改设置）。

## 3. 方案对比

| | A. 独立进程 + 声明式界面（推荐） | B. 前端 JS 插件（类似 Lens 扩展） | C. 沙箱 iframe |
|---|---|---|---|
| 运行方式 | 插件是一个可执行文件，kbx 按需启动，stdin/stdout 上跑 JSON-RPC（类似 MCP / LSP） | JS 包加载进 kbx 的 webview | 插件提供 HTML，kbx 放进 `sandbox` iframe，postMessage 通信 |
| 界面能力 | kbx 提供固定的界面块：键值行、表格、Markdown、状态徽章、曲线、按钮 | 任意 React 组件 | 任意 HTML |
| 安全 | 进程隔离；集群访问只能经 kbx 的接口 | 和 kbx 同一个页面，能调所有绑定，无法隔离 | iframe 隔离，但 HTML 里可以藏外联、钓鱼界面 |
| 语言 | 任意（Go、Python、Shell 都行） | 只能 JS / TS | JS |
| 和 MCP 的关系 | 同一套工具描述可以直接暴露成 kbx-mcp 工具 | 无 | 无 |
| 实现量 | 中 | 中（但安全问题无解） | 大 |

推荐 A，界面受限换来安全和多语言。以后确实需要自定义界面时，再在 A 上加 C 作为可选的面板类型。

## 4. 方案 A 细节

### 4.1 安装与清单

- 位置：`~/.kbx/plugins/<名字>/`，里面放 `kbx-plugin.json` 和可执行文件（按平台分：`bin/<os>-<arch>/<名字>`）。
- 安装方式：设置 → Plugins 里「从文件夹安装」或「从 URL 安装」（.tar.gz，必须附 sha256）。安装时显示清单里申请的权限，用户批准后才启用；升级时权限变了要重新批准。
- `kbx-plugin.json` 示例：

```json
{
  "name": "volcano",
  "version": "0.1.0",
  "description": "Volcano Job 与 Queue 的详情和动作",
  "permissions": {
    "read": ["batch.volcano.sh/jobs", "scheduling.volcano.sh/queues", "pods"],
    "write": ["batch.volcano.sh/jobs"],
    "exec": false
  },
  "contributes": {
    "details": [{ "group": "batch.volcano.sh", "kind": "Job", "title": "Volcano" }],
    "actions": [{ "id": "restart-job", "title": "Restart job", "group": "batch.volcano.sh", "kind": "Job", "write": true }],
    "commands": [{ "id": "open-grafana", "title": "Open Grafana" }],
    "mcpTools": [{ "name": "volcano_queue_status", "description": "Queue capacity and usage", "readOnly": true }]
  }
}
```

### 4.2 协议（JSON-RPC 2.0，stdio）

kbx → 插件：

- `initialize {kbxVersion, protocol}` → `{capabilities}`
- `details.render {connection, object}` → `{blocks: [...]}`（界面块，见 4.3）
- `action.run {id, connection, object, input}` → `{message, changes?}`
- `command.run {id, connection?}` → `{message?, openURL?}`
- `mcp.call {tool, arguments}` → `{content}`

插件 → kbx（只能调这些，都按授权过滤）：

- `kube.get / kube.list / kube.watch`（只限 `permissions.read` 里的资源）
- `kube.apply / kube.patch / kube.delete`（只限 `permissions.write`，生产连接一律拒绝，写之前 kbx 弹确认框给出 diff）
- `ui.progress {text}`、`ui.confirm {title, text}`（由 kbx 弹出，插件不能自己画对话框）

### 4.3 界面块

`rows`（键值）、`table`（列和行，行可链接到对象）、`markdown`（不渲染 HTML 和外链图片）、`badge`（状态色）、`chart`（时序点）、`actions`（按钮，指向本插件的 action）。kbx 用自己的组件渲染，风格和内置详情一致。

### 4.4 生命周期与资源

- 按需启动（第一次用到时），空闲 5 分钟退出；每次调用默认超时 30 秒，可在清单里调高。
- 插件的 stderr 进日志，设置页里可查看。
- 崩溃不影响 kbx：调用报错，详情面板显示错误。
- kbx-mcp 也能加载同一个插件来暴露 `mcpTools`，再叠加 MCP 自身的策略（只读模式下只暴露 `readOnly` 的工具）。

### 4.5 远端模式

插件跑在本机，经 kbx 的接口访问集群，所以 ssh-remote / tsh-remote 自动可用，不需要在跳板机上装东西。

## 5. 需要确认的问题

1. 选方案 A（推荐）、B 还是 A+C？
2. 第一版要不要支持 `mcpTools`（让插件扩展 kbx-mcp）？
3. 安装来源：只允许本地文件夹，还是也允许 URL（必须附 sha256）？
4. 要不要先做一个示例插件（比如 Volcano 的 Job / Queue 详情）来验证接口？
