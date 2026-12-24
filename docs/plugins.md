# Theseus 插件系统

> 状态：已实现（M10，2026-12-18）。范围：方案 A，只做 GUI；插件不能扩展 theseus-mcp。2026-12-24 加上页面和官方插件列表。示例见 `examples/plugins/deployment-info`，正式的插件在 `plugins/`（目前有 `plugins/argocd`，随 Theseus 一起发版）。

## 1. 能做什么

让团队给 Theseus 加自己的东西，不必改 Theseus 本身：

- 侧栏里的页面，例如 Argo CD 所有应用的概况。
- 某类对象（含 CRD）的详情面板，例如 Volcano Job、Kubeflow TrainJob、HAMi 的 GPU 分配。
- 对象上的动作，例如「重新调度这个 TrainJob」「给节点打维护标签」。
- 命令面板里的命令，例如「打开这个集群的 Grafana」。

## 2. 安全边界

1. **插件拿不到凭据**：它访问集群只能请 Theseus 代办，Theseus 按清单里声明、并经用户批准的权限过滤；进程环境里也去掉了 `KUBECONFIG` 和 `THESEUS_*`。
2. **默认只读，写要确认**：写操作只在用户确认执行的「写动作」期间允许，并且只能写清单 `permissions.write` 里的资源；平时（面板、命令、只读动作）任何写请求都被拒绝。
3. **生产连接永远只读**：插件的写请求和写动作都会被拒绝。
4. **Secret 值打码**：插件读到的对象和 GUI 一样，Secret 的值被打码。
5. **插件代码不进 Theseus 的页面**：它只返回数据（界面块），由 Theseus 自己的组件渲染，不能执行脚本、加载外部资源；命令只能要求打开 http / https 网页。
6. **不是沙箱**：插件以当前用户身份运行在本机，理论上能读用户自己的文件（包括 `~/.kube/config`）。所以只安装信任的插件；安装页也这样提示。Theseus 能保证的是：它**经由 Theseus** 能做的事被限制在批准的范围内。
7. **权限变了要重新批准**：清单里的权限有哈希；新版本申请的权限与已批准的不同时，插件自动停用，直到再次批准。
8. **只能碰当前调用的连接**：插件回调只能读写 Theseus 正在调用它时给出的那个连接，后台无法凭记下的连接 ID 去读别的集群。
9. **面板和动作也要读权限**：只有当对象所属的资源在插件的 read 权限里时，Theseus 才会把对象交给插件渲染面板或执行动作。
10. **同一插件的写动作一次一个**：前一个没结束时，再启动会被拒绝，确保每个对话框里列出的改动都属于它自己。

## 3. 安装与管理

- 位置：`~/.theseus/plugins/<名字>/`，里面放 `theseus-plugin.json` 和可执行文件。
- 设置 → Plugins：
  - 「官方插件」：随当前版本的 Theseus 发布的插件，点「安装」下载、校验并安装，装好后同样要批准；已安装的版本不同时显示「更新」。开发版没有这一栏。见 3.1。
  - 「从文件夹安装」：复制整个文件夹（不跟随符号链接），装好后处于停用状态。
  - 「Review and approve」：列出可读、可写的资源、页面、面板、动作、命令，批准后启用。
  - 可开关、删除，查看插件最近 200 行 stderr 输出。
- 不能联网时，可以从发布页下载插件包（`theseus-plugin-<名字>_<版本>_<系统>_<架构>.zip`），解压后选里面的文件夹安装。

### 3.1 官方插件列表

- 每次发版，`release.yml` 用 `scripts/update-manifest plugins` 生成 `theseus-plugins.json`（插件的名称、版本、说明，各平台安装包的地址和 SHA-256）和它的签名 `theseus-plugins.json.sig`，与应用内更新用同一把密钥。
- Theseus 只读自己版本的那份（`releases/download/v<版本>/`），所以列出的插件一定和它兼容，不需要另外声明最低版本；代价是插件的修复要跟着 Theseus 发版。
- 对整份列表签名，并核对它写明的 Theseus 版本：只签安装包的话，旧版插件可以冒充新版。安装时再核对安装包的 SHA-256、插件名和版本；解压时拒绝文件夹以外的路径、链接和过大的内容。
- 打开设置里的插件页时才联网，不自动更新。新版本申请的权限不变时保持启用，变了要重新批准。
- 改了 `plugins/` 下的插件，要同时提高它清单里的 `version`，否则用户看不到更新。
- 新增官方插件：放进 `plugins/<名字>`，在 `.goreleaser.yaml` 里照 `plugin-argocd` 加一组 build 和 archive。

## 4. 清单 `theseus-plugin.json`

```json
{
  "name": "deployment-info",
  "version": "0.1.0",
  "description": "…",
  "command": ["./deployment-info"],
  "timeout_secs": 30,
  "permissions": {
    "read": ["apps/deployments", "pods"],
    "write": ["apps/deployments"]
  },
  "contributes": {
    "pages": [{ "id": "deployments", "title": "Deployments", "resource": "apps/deployments" }],
    "details": [{ "group": "apps", "kind": "Deployment", "title": "Deployment info" }],
    "actions": [{ "id": "mark-reviewed", "title": "Mark as reviewed", "group": "apps", "kind": "Deployment", "write": true }],
    "commands": [{ "id": "docs", "title": "Open the Deployment docs" }]
  }
}
```

- `name`：小写字母、数字、连字符，和文件夹同名。
- `command`：程序及参数。相对路径表示插件文件夹里的文件，不能含 `..`。
- 资源写法：`group/resource`；核心组直接写 `pods`；`*` 表示任意。
- 页面的 `resource` 是它所关于的资源（不能用 `*`，且要在 read 权限里）：只有提供这种资源、并且用户能列出它的连接，侧栏才显示这个页面。
- 一个动作如果 `write: true`，清单必须申请 write 权限。
- 动作可以带 `choose`（要用户选什么，例如 `"Deployment to go back to"`）：运行前 Theseus 用 `action.options` 取选项让用户选一个，选中的 `value` 随 `action.run` 传给插件。
- `timeout_secs`：每次调用的超时，默认 30 秒，最长 300 秒。

## 5. 协议

JSON-RPC 2.0，走插件的 stdin / stdout，每行一条消息。stdout 只能写协议消息，日志写到 stderr。

### 5.1 Theseus 调用插件

| 方法 | 参数 | 返回 |
|---|---|---|
| `initialize` | `{theseus_version, protocol: 1}` | `{}` |
| `page.render` | `{id, connection}` | `{blocks: [...]}`；页面打开期间每 30 秒调用一次 |
| `details.render` | `{connection, object}` | `{blocks: [...]}` |
| `action.options` | `{id, connection, object}` | `{options: [{value, label, detail}, ...]}`；只对带 `choose` 的动作调用，此时不能写。没有可选的就返回错误说明原因 |
| `action.run` | `{id, connection, object, option}` | `{message}`；`option` 是用户选的 `value`，没有 `choose` 时为空。选择之后对象可能已经变了，插件要自己再核对 |
| `command.run` | `{id, connection}`（connection 是当前选中的连接，可能为空） | `{message?, open_url?}` |

### 5.2 插件回调 Theseus

回调可以在应答 Theseus 之前发出，所以插件读消息时要能并发处理。

| 方法 | 参数 | 说明 |
|---|---|---|
| `kube.get` | `{connection, resource, namespace, name}` | 读取对象；Secret 打码 |
| `kube.list` | `{connection, resource, namespace, label_selector, fields}` | namespace 为空表示全部；最多 2000 个。`fields` 可选，是要保留的字段路径（如 `status.sync.status`），其余去掉；一条消息最大 16 MB，列大对象时应当使用 |
| `kube.patch` | `{connection, resource, namespace, name, patch}` | JSON merge patch；field manager 为 `theseus-plugin-<名字>` |
| `kube.apply` | `{connection, manifest, namespace}` | server-side apply；清单里每个对象都必须在 write 权限内 |
| `kube.delete` | `{connection, resource, namespace, name}` | 后台级联删除 |
| `ui.progress` | `{text}` | 在动作对话框里显示一行进度 |

`resource` 可以用 kubectl 能识别的任何写法（`pods`、`deployments.apps`、`deployment.apps`、CRD 复数名）；Theseus 解析后再按权限检查。

错误码：`-32001` 表示没有权限或连接只读，`-32602` 表示参数错，`-32601` 表示没有这个方法，`-32000` 是其他错误。

### 5.3 界面块

| type | 字段 |
|---|---|
| `badge` | `text`，`tone`（success / warning / error / info / muted） |
| `stats` | `items: [{label, value, tone}, ...]`：一排数字 |
| `rows` | `rows: [[标签, 值], ...]` |
| `table` | `columns`、`rows`，可选：`title`；`links`，与行一一对应的 `{resource, kind, namespace, name}`，点击行在抽屉里打开该对象；`search: true`，加搜索框；`filters: [列号, ...]`，这些列可以按值筛选 |
| `markdown` | `text`：只支持标题、列表、代码块、粗体、斜体、行内代码和 http(s) 链接，不渲染 HTML |
| `chart` | `title`、`unit`、`points: [[unix 秒, 值], ...]` |

`rows` 的值和 `table` 的单元格可以是文字，也可以是带颜色的 `{text, tone}`（显示成标签，不折行，适合短的状态词）。

### 5.4 生命周期

- 第一次用到时启动并调用 `initialize`；空闲 5 分钟后退出；进程退出后下次调用时重新启动。
- 停用、删除插件或退出 Theseus 时进程会被结束。

## 6. 与草案相比的变化

- 草案里「写之前 Theseus 弹确认框给出 diff」改成了：写动作执行前确认一次，结束后在对话框里列出 Theseus 代插件做的每个改动（ChangeList）。原因是一个动作可能写多次，逐次打断不现实。
- 不支持插件扩展 theseus-mcp，不支持从任意 URL 安装（按你的选择）；能联网安装的只有签名列表里的官方插件。
