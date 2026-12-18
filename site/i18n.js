// Language switch for the kbx site. English is written in index.html; this file
// holds the other languages, keyed by the elements' data-i18n attributes.
(function () {
  var zh = {
    "meta.title": "kbx：跨堡垒机管理 Kubernetes，并为 AI agent 提供 MCP",
    "meta.desc": "kbx 是一款 Kubernetes 桌面应用，可直连集群，也可经 SSH 和 Teleport 主机访问；自带 MCP server，Claude Code、Codex、Cursor 等 AI agent 只能拿到你允许的权限。",
    "nav.remote": "远端集群",
    "nav.mcp": "AI agent",
    "nav.features": "功能",
    "nav.compare": "对比",
    "nav.install": "安装",
    "hero.eyebrow": "Kubernetes 桌面应用 + MCP server",
    "hero.title": "堡垒机和 Teleport 后面的集群，在一个窗口里管理。AI agent 也能用，权限由你定。",
    "hero.lead": "kbx 可以直连集群，也可以经你已经在用的 SSH、Teleport 主机访问，不用到处拷贝凭据。自带的 MCP server 让 Claude Code、Codex、Cursor 等 AI agent 查看同样的集群，默认只读。",
    "hero.download": "下载",
    "hero.github": "在 GitHub 上查看",
    "hero.platforms": "macOS（Apple 芯片和 Intel）· Windows · Linux",
    "shot.overview.alt": "kbx 集群概览：节点、CPU 和内存、按状态统计的工作负载，以及来自 Prometheus 的 CPU 曲线",
    "shot.overview.cap": "集群概览：实时用量来自 metrics-server，历史曲线来自集群里的 Prometheus。",
    "remote.kicker": "远端集群",
    "remote.title": "只有堡垒机能访问的集群，用起来和本地一样。",
    "remote.lead": "很多集群只能从跳板机或 Teleport 节点访问。kbx 替你经过这台主机：通过你自己的会话在主机上启动一个小 agent，再经它访问 API server。不会新开任何监听端口。",
    "remote.flow.ssh": "── 你的 ssh ──▶",
    "remote.flow.host": "~/.ssh/config 里的主机",
    "remote.flow.node": "Teleport 节点",
    "remote.c1.t": "沿用现有工具",
    "remote.c1.1": "用系统的 <code>ssh</code>，你的配置、密钥和跳板机都照常生效；或者用 <code>tsh</code>。",
    "remote.c1.2": "密码、OTP、主机密钥确认都以对话框弹出。",
    "remote.c2.t": "凭据不挪地方",
    "remote.c2.1": "直接用远端主机上已有的 kubeconfig。",
    "remote.c2.2": "也可以导入 kubeconfig，用存在系统钥匙串里的密钥加密保存。",
    "remote.c3.t": "所有功能都能远程用",
    "remote.c3.1": "浏览、日志、Shell、端口转发、Helm、监控指标。",
    "remote.c3.2": "连你自己的 <code>kubectl</code>、<code>helm</code> 也行，在 kbx 打开的终端里直接用。",
    "mcp.title": "让 AI agent 帮你排查集群，能做多少由你决定。",
    "mcp.lead": "kbx 自带 MCP server，支持 Claude Code、Codex、Cursor、VS Code、GitHub Copilot CLI、Gemini CLI、opencode、Qwen Code 和其他 MCP 客户端。它们使用你在 kbx 里保存的连接，包括经 SSH、Teleport 主机访问的集群，并遵守你给每个连接设定的限制。",
    "mcp.chat.q": "shop namespace 里的 checkout 为什么起不来？",
    "mcp.chat.a": "容器启动时报 “PAYMENTS_URL is not set” 后退出，而 Deployment 没有设置这个变量。把它加到容器的 env 里，Pod 就能正常启动。",
    "mcp.ctl.t": "能做什么由你决定",
    "mcp.ctl.1": "你不打开，就不共享任何连接。",
    "mcp.ctl.2": "默认只读，写工具要逐个打开。",
    "mcp.ctl.3": "每个连接可以限定 namespace、屏蔽资源类型、给 Secret 的值打码。",
    "mcp.ctl.4": "生产连接永远只读。",
    "shot.mcp.alt": "MCP 访问设置：只读模式，以及每个连接的 namespace 和禁止访问的资源",
    "shot.mcp.cap": "选择 AI agent 能用哪些连接、能用到什么程度。",
    "mcp.th.tool": "工具",
    "mcp.th.what": "作用",
    "mcp.t.get": "列出对象，或查看单个对象及其事件",
    "mcp.t.logs": "最近的事件和容器日志",
    "mcp.t.metrics": "当前用量，以及来自 Prometheus 的历史数据",
    "mcp.t.helm": "Helm release 及其历史版本",
    "mcp.t.explain": "查找资源类型和字段说明",
    "mcp.write": "写",
    "mcp.write2": "写",
    "mcp.t.apply": "apply 清单并给出 diff，调整副本数",
    "mcp.t.restart": "重启工作负载，删除单个对象",
    "safety.kicker": "安全",
    "safety.title": "连接标为生产后，每条路径都拒绝修改。",
    "safety.1.t": "应用本身",
    "safety.1.p": "编辑、删除、驱逐、Shell 和端口转发全部禁用。",
    "safety.2.t": "远端 agent",
    "safety.2.p": "在 SSH、Teleport 主机上，agent 自己就会拒绝修改。",
    "safety.3.t": "你的终端",
    "safety.3.p": "kbx 终端里的 <code>kubectl</code> 和 <code>helm</code> 经过同一套过滤。",
    "safety.4.t": "AI agent",
    "safety.4.p": "写工具在连接集群之前就拒绝。",
    "safety.note": "Kubernetes RBAC 仍是最后一道防线：对共享给 AI agent 的连接，可以单独给 kbx-mcp 配一份只读凭据。",
    "feat.kicker": "功能",
    "feat.title": "其他原本要开终端做的事，这里都有。",
    "shot.pods.alt": "Pod 列表和详情抽屉，显示状态、用量、节点和 conditions",
    "shot.pods.cap": "实时刷新的列表，每种资源都有详情抽屉。",
    "shot.logs.alt": "带时间戳实时跟随 Pod 日志",
    "shot.logs.cap": "跟随单个或全部容器的日志，可以搜索、保存。",
    "feat.browse.t": "浏览与查看",
    "feat.browse.1": "所有资源类型，包括自定义资源；没有 list 权限的类型会折叠起来。",
    "feat.browse.2": "排序、label 过滤、同时看多个 namespace、批量删除。",
    "feat.browse.3": "每种资源的专属详情、关联对象、YAML 和事件；Secret 的值默认打码。",
    "feat.change.t": "安全地修改",
    "feat.change.1": "编辑 YAML 前先看 diff，也可以从模板开始 apply。",
    "feat.change.2": "扩缩容、重启、删除；cordon 和 drain 节点，遵守 PodDisruptionBudget。",
    "feat.change.3": "立即运行 CronJob，暂停或恢复。",
    "feat.term.t": "Shell 与端口转发",
    "feat.term.1": "进入任意容器的 Shell，或者节点上的 root Shell。",
    "feat.term.2": "把 Pod、Service 的端口转发到本机。",
    "feat.term.3": "本地终端里的 <code>kubectl</code> 和 <code>helm</code> 已经指向这个集群，磁盘上不落真实凭据。",
    "feat.helm.t": "Helm",
    "feat.helm.1": "直接从集群读取 release：values、资源、历史版本和版本间 diff。",
    "feat.helm.2": "升级、回滚、卸载，以及从你的仓库安装 chart，调用本机的 <code>helm</code>。",
    "feat.metrics.t": "用量与指标",
    "feat.metrics.1": "requests、limits 与容量的对比，工作负载状态，最近的告警事件。",
    "feat.metrics.2": "CPU、内存、网络曲线，来自集群里已有的 Prometheus，自动发现。",
    "feat.more.t": "按你的习惯来",
    "feat.more.1": "命令面板（<code>⌘K</code> / <code>Ctrl+K</code>），kubeconfig 文件自动同步。",
    "feat.more.2": "八套配色主题，包括 Nord、Dracula、Solarized 和 Tokyo Night。",
    "feat.more.3": "插件可以为你自己的资源添加面板、动作和命令，只拿到你批准的权限。<a href=\"https://github.com/fqix/kbx/blob/main/docs/plugins.md\">插件文档</a>",
    "shot.helm.alt": "Helm release 详情：状态、chart、来源和它安装的资源",
    "shot.helm.cap": "Helm release 从集群读取；修改通过本机的 helm 执行。",
    "cmp.kicker": "对比",
    "cmp.title": "kbx 与 Lens、Freelens 的对比",
    "cmp.lead": "三者都能浏览集群、看监控、管理 Helm、打开 Shell。区别在于怎么访问集群、怎么保护生产环境，以及 AI 工具怎么接入。",
    "cmp.r.ssh": "SSH 堡垒机后面的集群",
    "cmp.kbx.ssh": "内置，沿用你的 ssh 配置",
    "cmp.lens.ssh": "文档未提及（直连或 HTTP 代理）",
    "cmp.fl.ssh": "未内置（可设 HTTP / SOCKS 代理）",
    "cmp.r.tsh": "Teleport 节点",
    "cmp.kbx.tsh": "内置，通过 tsh",
    "cmp.lens.tsh": "文档未提及",
    "cmp.fl.tsh": "未内置",
    "cmp.r.ro": "生产连接只读",
    "cmp.kbx.ro": "支持，应用、agent、终端、MCP 四处都拦",
    "cmp.lens.ro": "文档未提及；可用只读 RBAC 代替",
    "cmp.fl.ro": "未找到",
    "cmp.r.mcp": "面向 AI agent 的 MCP server",
    "cmp.kbx.mcp": "自带；默认只读，可按连接设限",
    "cmp.lens.mcp": "付费版提供",
    "cmp.fl.mcp": "社区扩展",
    "cmp.r.acct": "需要注册账号",
    "cmp.no1": "不需要",
    "cmp.no2": "不需要",
    "cmp.lens.acct": "需要 Lens ID",
    "cmp.r.ext": "扩展",
    "cmp.kbx.ext": "插件，权限需你批准",
    "cmp.lens.ext": "付费版提供",
    "cmp.yes0": "支持",
    "cmp.r.prom": "Prometheus 曲线",
    "cmp.kbx.prom": "自动发现集群里的 Prometheus",
    "cmp.lens.prom": "自动发现，或安装 Lens Metrics",
    "cmp.fl.prom": "自动发现",
    "cmp.r.helm": "Helm release 查看与修改",
    "cmp.r.shell": "Shell、端口转发、本地终端",
    "cmp.r.os": "macOS、Windows、Linux",
    "cmp.yes1": "支持", "cmp.yes2": "支持", "cmp.yes3": "支持",
    "cmp.yes4": "支持", "cmp.yes5": "支持", "cmp.yes6": "支持",
    "cmp.yes7": "支持", "cmp.yes8": "支持", "cmp.yes9": "支持",
    "cmp.note": "依据各项目截至 2026 年 12 月的公开文档：<a href=\"https://lenshq.io/pricing\">Lens 价格</a>、<a href=\"https://docs.lenshq.io/faq/technical-faq/\">Lens 技术 FAQ</a>、<a href=\"https://docs.lenshq.io/k8slens/premium-features/\">Lens 付费功能</a>、<a href=\"https://github.com/freelensapp/freelens\">Freelens</a>。“文档未提及”表示我们没有找到相关说明，不代表做不到。Lens 是 Mirantis 的商标；Freelens 归其作者所有。",
    "inst.kicker": "安装",
    "inst.title": "开始使用",
    "inst.1.t": "安装 kbx",
    "inst.1.p": "一条命令安装最新版本，下载后会按发布的校验和核对。",
    "inst.1.ps": "Windows 上在 PowerShell 里运行：",
    "inst.1.manual": "也可以到<a href=\"https://github.com/fqix/kbx/releases\">发布页</a>下载安装包：",
    "inst.1.mac": "<b>macOS：</b>打开 <code>.dmg</code>，把 kbx 拖进「应用程序」。如果首次打开被拦截，到「系统设置 → 隐私与安全性 → 仍要打开」放行。",
    "inst.1.win": "<b>Windows：</b>运行对应架构（amd64 或 arm64）的 <code>-setup.exe</code> 安装包，按当前用户安装，不需要管理员权限。",
    "inst.1.linux": "<b>Linux：</b>安装 <code>.deb</code> 或 <code>.rpm</code>（amd64 或 arm64），也可以解压 <code>.tar.gz</code>。装好的包用 apt 或 dnf 升级。",
    "inst.2.t": "添加集群",
    "inst.2.p": "导入 kubeconfig、自动同步 kubeconfig 文件，或者添加一个经 SSH、Teleport 主机访问的连接。",
    "inst.3.t": "接入 AI agent（可选）",
    "inst.3.p": "在 kbx 里打开「Settings → About → Install kbx-mcp」，然后注册到你用的 agent。Windows 上请在 kbx 里复制命令，因为需要完整路径：",
    "inst.3.others": "VS Code、Cursor、其他",
    "inst.3.copy": "在 kbx 里复制命令或 JSON 配置",
    "inst.3.p2": "再到「Settings → MCP access」打开允许它使用的连接。默认一个都不共享。",
    "foot.built": "kbx。基于 Go、client-go、Wails 和 React 构建。",
    "foot.releases": "版本发布",
    "foot.design": "设计文档"
  };
  var dicts = { zh: zh };
  var en = {};
  var nodes = document.querySelectorAll("[data-i18n]");
  var alts = document.querySelectorAll("[data-i18n-alt]");
  var metas = document.querySelectorAll("[data-i18n-content]");
  nodes.forEach(function (el) { en[el.getAttribute("data-i18n")] = el.innerHTML; });
  alts.forEach(function (el) { en[el.getAttribute("data-i18n-alt")] = el.getAttribute("alt"); });
  metas.forEach(function (el) { en[el.getAttribute("data-i18n-content")] = el.getAttribute("content"); });
  dicts.en = en;

  function apply(lang) {
    var d = dicts[lang] || en;
    nodes.forEach(function (el) { var k = el.getAttribute("data-i18n"); el.innerHTML = d[k] != null ? d[k] : en[k]; });
    alts.forEach(function (el) { var k = el.getAttribute("data-i18n-alt"); el.setAttribute("alt", d[k] != null ? d[k] : en[k]); });
    metas.forEach(function (el) { var k = el.getAttribute("data-i18n-content"); el.setAttribute("content", d[k] != null ? d[k] : en[k]); });
    document.documentElement.lang = lang === "zh" ? "zh-CN" : "en";
    btn.textContent = lang === "zh" ? "EN" : "中文";
    current = lang;
  }

  function initial() {
    var q = new URLSearchParams(location.search).get("lang");
    if (q && dicts[q]) return q;
    try { var s = localStorage.getItem("kbx-lang"); if (s && dicts[s]) return s; } catch (e) {}
    var langs = navigator.languages || [navigator.language || ""];
    return /^zh\b/i.test(langs[0] || "") ? "zh" : "en";
  }

  var btn = document.getElementById("lang");
  var current = "en";
  btn.addEventListener("click", function () {
    var next = current === "zh" ? "en" : "zh";
    apply(next);
    try { localStorage.setItem("kbx-lang", next); } catch (e) {}
  });
  var first = initial();
  if (first !== "en") apply(first);
})();
